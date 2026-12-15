// arcingest imports local documents into the archive and reports archive status.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"msearch/internal/archive"
	"msearch/internal/arcimport"
	"msearch/internal/config"
)

const (
	cmdImport = "import"
	cmdStatus = "status"

	maxPrintedIssues = 20
	recordTimeout    = 5 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "arcingest:", err)
		os.Exit(1)
	}
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "Usage: arcingest import -config PATH -dir DIR -source ID [-path DIR]")
	fmt.Fprintln(w, "       arcingest status -dir DIR")
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		usage(stderr)
		return errors.New("missing subcommand")
	}
	switch args[0] {
	case cmdImport:
		return runImport(ctx, args[1:], stdout, stderr)
	case cmdStatus:
		return runStatus(ctx, args[1:], stdout, stderr)
	case "-h", "-help", "--help":
		usage(stderr)
		return nil
	}
	usage(stderr)
	return fmt.Errorf("unknown subcommand %q", args[0])
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet("arcingest "+name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		usage(stderr)
		flags.PrintDefaults()
	}
	return flags
}

// parse returns done=true when the caller should return err (help is a nil error).
func parse(flags *flag.FlagSet, args []string) (done bool, err error) {
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, nil
		}
		return true, err
	}
	if flags.NArg() != 0 {
		return true, errors.New("unexpected positional arguments")
	}
	return false, nil
}

func runImport(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	flags := newFlags(cmdImport, stderr)
	cfgPath := flags.String("config", "", "archive configuration file (required)")
	dir := flags.String("dir", "", "existing archive directory (required)")
	sourceID := flags.String("source", "", "source id to import (required)")
	path := flags.String("path", "", "absolute directory inside the source root (default: the root)")
	if done, err := parse(flags, args); done {
		return err
	}
	if *cfgPath == "" || *dir == "" || *sourceID == "" {
		return errors.New("-config, -dir and -source are required")
	}
	if *path != "" && (!filepath.IsAbs(*path) || filepath.Clean(*path) != *path) {
		return errors.New("-path must be a clean absolute path")
	}

	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	src, err := findSource(cfg, *sourceID)
	if err != nil {
		return err
	}

	store, err := archive.Open(ctx, *dir, cfg.Limits)
	if errors.Is(err, archive.ErrLocked) {
		return fmt.Errorf("archive directory %s is in use by another arcingest or arcindex run", *dir)
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()

	rec, err := store.Reconcile(ctx)
	if err != nil {
		return err
	}
	if rec != (archive.ReconcileReport{}) {
		fmt.Fprintf(stderr, "reconcile: added=%d updated=%d removed=%d rolled_forward=%d rolled_back=%d inconsistent=%d skipped=%d\n",
			rec.Added, rec.Updated, rec.Removed, rec.RolledForward, rec.RolledBack, rec.Inconsistent, rec.Skipped)
	}

	rep, runErr := arcimport.Run(ctx, store, src, *path, cfg.Limits, time.Now)
	if runErr != nil && rep.Status == "" {
		return runErr
	}
	recCtx := ctx
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		recCtx, cancel = context.WithTimeout(context.Background(), recordTimeout)
		defer cancel()
	}
	id, recErr := store.RecordRun(recCtx, rep)
	if recErr != nil {
		return errors.Join(runErr, recErr)
	}
	printReport(stdout, stderr, rep, id)

	switch {
	case rep.Status != archive.RunCompleted:
		msg := fmt.Sprintf("import %s", rep.Status)
		if rep.Error != "" {
			msg += ": " + rep.Error
		}
		return errors.New(msg)
	case rep.Failed > 0:
		return fmt.Errorf("%d files failed", rep.Failed)
	}
	return runErr
}

func loadConfig(path string) (config.ArchiveConfig, error) {
	f, err := os.Open(path)
	if err != nil {
		return config.ArchiveConfig{}, err
	}
	defer f.Close()
	return config.LoadArchive(f)
}

func findSource(cfg config.ArchiveConfig, id string) (config.ArchiveSource, error) {
	for _, s := range cfg.Sources {
		if s.ID != id {
			continue
		}
		if !s.Enabled {
			return s, fmt.Errorf("source %s is disabled", id)
		}
		if s.Type != config.ArchiveTypeLocalHTML && s.Type != config.ArchiveTypeLocalMarkdown {
			return s, fmt.Errorf("source %s has type %s; only %s and %s can be imported",
				id, s.Type, config.ArchiveTypeLocalHTML, config.ArchiveTypeLocalMarkdown)
		}
		return s, nil
	}
	return config.ArchiveSource{}, fmt.Errorf("unknown source %q", id)
}

func printReport(stdout, stderr io.Writer, rep archive.RunReport, id int64) {
	line := fmt.Sprintf("source=%s status=%s fetched=%d archived=%d unchanged=%d partial=%d skipped=%d failed=%d assets_stored=%d assets_reused=%d assets_failed=%d bytes=%d asset_bytes=%d duration=%s run=%d",
		rep.SourceID, rep.Status, rep.Fetched, rep.Archived, rep.Unchanged, rep.Partial, rep.Skipped, rep.Failed,
		rep.AssetsStored, rep.AssetsReused, rep.AssetsFailed, rep.BytesStored, rep.AssetBytesStored, rep.FinishedAt.Sub(rep.StartedAt).Round(time.Millisecond), id)
	if rep.Error != "" {
		line += fmt.Sprintf(" error=%q", rep.Error)
	}
	fmt.Fprintln(stdout, line)
	for i, is := range rep.Issues {
		if i == maxPrintedIssues {
			break
		}
		fmt.Fprintf(stderr, "%s %s: %s\n", is.Kind, is.Path, is.Reason)
	}
	if more := len(rep.Issues) + rep.IssuesDropped - maxPrintedIssues; more > 0 {
		fmt.Fprintf(stderr, "... %d more issues\n", more)
	}
}

func runStatus(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := newFlags(cmdStatus, stderr)
	dir := flags.String("dir", "", "archive directory (required)")
	if done, err := parse(flags, args); done {
		return err
	}
	if *dir == "" {
		return errors.New("-dir is required")
	}
	rep, err := archive.Status(ctx, *dir)
	if err != nil {
		return err
	}
	if len(rep.Sources) == 0 {
		_, err = fmt.Fprintln(stdout, "no documents or runs")
		return err
	}
	for _, s := range rep.Sources {
		fmt.Fprintf(stdout, "collection=%s source=%s complete=%d partial=%d", s.Collection, s.SourceID, s.Complete, s.Partial)
		if r := s.LastRun; r != nil {
			fmt.Fprintf(stdout, " last_run=%s last_status=%s last_failed=%d last_assets_stored=%d last_assets_reused=%d last_assets_failed=%d",
				r.StartedAt.Format(time.RFC3339), r.Status, r.Failed, r.AssetsStored, r.AssetsReused, r.AssetsFailed)
		}
		success := "never"
		if r := s.LastCompleted; r != nil {
			success = r.FinishedAt.Format(time.RFC3339)
		}
		fmt.Fprintf(stdout, " last_success=%s\n", success)
		if r := s.LastRun; r != nil {
			for i, is := range r.Issues {
				if i == maxPrintedIssues {
					break
				}
				fmt.Fprintf(stdout, "  %s %s: %s\n", is.Kind, is.Path, is.Reason)
			}
		}
	}
	return nil
}
