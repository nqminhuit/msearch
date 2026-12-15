// Package arcimport imports local HTML and Markdown trees into the archive.
package arcimport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"msearch/internal/arcdoc"
	"msearch/internal/archive"
	"msearch/internal/config"
)

// Issue reasons.
const (
	ReasonSymlink        = "symlink"
	ReasonNotRegular     = "not_regular"
	ReasonTooLarge       = "too_large"
	ReasonNoContentMatch = "selector_no_match"
	ReasonEmpty          = "empty"
	ReasonNoTitle        = "no_title"
	ReasonRead           = "read_error"

	interruptedMsg = "interrupted"
)

// run holds the state of one import.
type run struct {
	ctx    context.Context
	store  *archive.Store
	src    config.ArchiveSource
	limits config.ArchiveLimits
	root   *os.Root
	start  time.Time
	exts   map[string]bool
	rules  arcdoc.Rules
	rep    archive.RunReport
	stop   bool

	assets       map[string]assetOutcome
	failedAssets map[string]struct{}
}

// Run imports the files under path (the source root when empty) and returns the report.
// It does not record the report. The error is for setup failures only; the report then has Status failed.
func Run(ctx context.Context, store *archive.Store, src config.ArchiveSource, path string, limits config.ArchiveLimits, now func() time.Time) (archive.RunReport, error) {
	r := &run{ctx: ctx, store: store, src: src, limits: limits, start: now(),
		assets: map[string]assetOutcome{}, failedAssets: map[string]struct{}{}}
	r.rep = archive.RunReport{SourceID: src.ID, Collection: src.Collection, StartedAt: r.start}
	fail := func(err error) (archive.RunReport, error) {
		r.rep.Status, r.rep.Error, r.rep.FinishedAt = archive.RunFailed, err.Error(), now()
		return r.rep, err
	}

	switch src.Type {
	case config.ArchiveTypeLocalHTML:
		r.exts = map[string]bool{".html": true, ".htm": true}
	case config.ArchiveTypeLocalMarkdown:
		r.exts = map[string]bool{".md": true, ".markdown": true}
	default:
		return fail(fmt.Errorf("arcimport: source type %q is not a local type", src.Type))
	}
	if src.Root == "" {
		return fail(errors.New("arcimport: source has no root"))
	}
	if path == "" {
		path = src.Root
	}
	startRel, err := ResolvePath(src.Root, path)
	if err != nil {
		return fail(err)
	}
	if r.root, err = OpenRoot(src.Root); err != nil {
		return fail(err)
	}
	defer r.root.Close()
	r.rules = arcdoc.Rules{Content: src.Content, Exclude: src.Exclude, Title: src.Title}

	r.rep.Status = archive.RunCompleted
	// The callback never returns an error, so WalkDir's result carries nothing.
	_ = fs.WalkDir(r.root.FS(), startRel, func(p string, d fs.DirEntry, err error) error {
		return r.visit(startRel, p, d, err)
	})
	r.rep.FinishedAt = now()
	return r.rep, nil
}

func (r *run) issue(p, kind, reason string) {
	if len(r.rep.Issues) >= archive.MaxRunIssues {
		r.rep.IssuesDropped++
		return
	}
	r.rep.Issues = append(r.rep.Issues, archive.Issue{Path: p, Kind: kind, Reason: reason})
}

func (r *run) failed(p, reason string) {
	r.rep.Failed++
	r.issue(p, archive.IssueFailed, reason)
}

func (r *run) skipped(p, reason string) {
	r.rep.Skipped++
	r.issue(p, archive.IssueSkipped, reason)
}

func (r *run) halt(status, msg string) error {
	r.rep.Status, r.rep.Error = status, msg
	return fs.SkipAll
}

func (r *run) visit(startRel, p string, d fs.DirEntry, err error) error {
	if r.ctx.Err() != nil {
		return r.halt(archive.RunInterrupted, interruptedMsg)
	}
	if err != nil {
		r.failed(p, ReasonRead)
		if d != nil && d.IsDir() {
			return fs.SkipDir
		}
		return nil
	}
	if p != startRel && strings.HasPrefix(d.Name(), ".") {
		if d.IsDir() {
			return fs.SkipDir
		}
		return nil
	}
	switch typ := d.Type(); {
	case typ&fs.ModeSymlink != 0:
		r.skipped(p, ReasonSymlink)
		return nil
	case d.IsDir():
		return nil
	case !typ.IsRegular():
		if r.exts[strings.ToLower(path.Ext(p))] {
			r.skipped(p, ReasonNotRegular)
		}
		return nil
	}
	if !r.exts[strings.ToLower(path.Ext(p))] {
		return nil
	}
	return r.file(p)
}

// file imports one regular file; it returns fs.SkipAll when the run must stop.
func (r *run) file(rel string) error {
	raw, reason := r.read(rel)
	switch reason {
	case "":
	case ReasonNotRegular:
		r.skipped(rel, reason)
		return nil
	default:
		r.failed(rel, reason)
		return nil
	}
	r.rep.Fetched++

	base := path.Base(rel)
	rules := r.rules
	rules.Fallback = strings.TrimSuffix(base, path.Ext(base))
	rules.Images = r.imageFunc(rel)
	convert := arcdoc.FromHTML
	if r.src.Type == config.ArchiveTypeLocalMarkdown {
		convert = arcdoc.FromMarkdown
	}
	doc, err := convert(raw, rules)
	switch {
	case errors.Is(err, arcdoc.ErrNoContentMatch):
		r.failed(rel, ReasonNoContentMatch)
		return nil
	case errors.Is(err, arcdoc.ErrEmpty):
		r.failed(rel, ReasonEmpty)
		return nil
	case errors.Is(err, arcdoc.ErrNoTitle):
		r.failed(rel, ReasonNoTitle)
		return nil
	case errors.Is(err, archive.ErrQuotaExceeded), errors.Is(err, archive.ErrLowDiskSpace):
		return r.halt(archive.RunStopped, err.Error())
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return r.halt(archive.RunInterrupted, interruptedMsg)
	case err != nil:
		r.failed(rel, ReasonRead)
		return nil
	}
	return r.write(rel, doc)
}

// read returns the file bytes, or a non-empty reason when it cannot be imported.
func (r *run) read(rel string) ([]byte, string) {
	f, err := r.root.Open(rel)
	if err != nil {
		return nil, ReasonRead
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, ReasonRead
	}
	if !fi.Mode().IsRegular() {
		return nil, ReasonNotRegular
	}
	if fi.Size() > r.limits.MaxResponseBytes {
		return nil, ReasonTooLarge
	}
	raw, err := io.ReadAll(io.LimitReader(f, r.limits.MaxResponseBytes+1))
	if err != nil {
		return nil, ReasonRead
	}
	if int64(len(raw)) > r.limits.MaxResponseBytes {
		return nil, ReasonTooLarge
	}
	return raw, ""
}

func (r *run) write(rel string, doc arcdoc.Doc) error {
	status := archive.StatusComplete
	if doc.Partial {
		status = archive.StatusPartial
	}
	meta := archive.Metadata{
		ID:               archive.DocumentID(r.src.Collection, r.src.ID, r.src.Version, rel),
		Collection:       r.src.Collection,
		SourceID:         r.src.ID,
		SourceDocumentID: rel,
		Title:            doc.Title,
		Version:          r.src.Version,
		License:          r.src.License,
		Attribution:      r.src.Attribution,
		FetchedAt:        r.start,
		Status:           status,
	}
	res, err := r.store.WriteDocument(r.ctx, meta, doc.HTML)
	switch {
	case err == nil:
	case errors.Is(err, archive.ErrTooLarge):
		r.failed(rel, ReasonTooLarge)
		return nil
	case errors.Is(err, archive.ErrQuotaExceeded), errors.Is(err, archive.ErrLowDiskSpace):
		return r.halt(archive.RunStopped, err.Error())
	case r.ctx.Err() != nil:
		return r.halt(archive.RunInterrupted, interruptedMsg)
	default:
		return r.halt(archive.RunFailed, err.Error())
	}
	if res.Unchanged {
		r.rep.Unchanged++
	} else {
		r.rep.Archived++
		r.rep.BytesStored += int64(len(doc.HTML))
	}
	if doc.Partial {
		r.rep.Partial++
		for _, w := range doc.Warnings {
			r.issue(rel, archive.IssueWarning, w)
		}
	}
	return nil
}
