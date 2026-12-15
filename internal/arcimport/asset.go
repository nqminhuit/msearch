package arcimport

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"msearch/internal/arcdoc"
	"msearch/internal/archive"
)

// Image failure reasons not shared with document issues. Words in warnings replace "_" with a space.
const (
	assetMissing     = "missing"
	assetOutsideRoot = "outside_root"
	assetHidden      = "hidden"
	assetUnsupported = "unsupported_type"
	assetUnreadable  = "unreadable"
	assetBadURL      = "bad_url"

	dataImageLabel = "data image"
	dataPrefix     = "data:"
	base64Marker   = ";base64"
)

// assetOutcome is the cached result of resolving one image: its archive URL, or the failure reason.
type assetOutcome struct{ url, reason string }

// imageFunc returns the resolver for images in the document at docRel (root-relative).
func (r *run) imageFunc(docRel string) arcdoc.ImageFunc {
	return func(src string) (string, string, error) {
		if isDataURI(src) {
			return r.resolveData(src)
		}
		return r.resolveLocal(docRel, src)
	}
}

// trimURI drops the tabs and newlines browsers ignore inside URLs, and surrounding space.
func trimURI(src string) string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if c == '\t' || c == '\n' || c == '\r' {
			return -1
		}
		return c
	}, src))
}

func isDataURI(src string) bool {
	s := trimURI(src)
	return len(s) >= len(dataPrefix) && strings.EqualFold(s[:len(dataPrefix)], dataPrefix)
}

// finish turns an outcome into the ImageFunc result, warning with label (a path or the authored src).
func finish(o assetOutcome, label string) (string, string, error) {
	if o.reason == "" {
		return o.url, "", nil
	}
	return "", fmt.Sprintf("image %s: %s", strings.ReplaceAll(o.reason, "_", " "), safeLabel(label)), nil
}

// maxLabelBytes caps an image warning label, which comes from untrusted document text.
const maxLabelBytes = 200

// safeLabel quotes labels with non-printable runes and caps the length on a rune boundary.
func safeLabel(label string) string {
	if strings.ContainsFunc(label, func(r rune) bool { return !unicode.IsPrint(r) }) {
		label = strconv.Quote(label)
	}
	if len(label) <= maxLabelBytes {
		return label
	}
	cut := maxLabelBytes
	for cut > 0 && !utf8.RuneStart(label[cut]) {
		cut--
	}
	return label[:cut] + "…"
}

// record caches o under cacheKey (skipped when empty), counts a failure once per distinct
// key (failKey when there is no cache key) and returns the ImageFunc result labelled with label.
func (r *run) record(cacheKey, failKey string, o assetOutcome, label string) (string, string, error) {
	if cacheKey != "" {
		r.assets[cacheKey] = o
		failKey = cacheKey
	}
	if o.reason != "" {
		if _, seen := r.failedAssets[failKey]; !seen {
			r.failedAssets[failKey] = struct{}{}
			r.rep.AssetsFailed = len(r.failedAssets)
		}
	}
	return finish(o, label)
}

func (r *run) resolveLocal(docRel, src string) (string, string, error) {
	// No cache key: the outcome depends on the document, and no path exists to key on.
	failKey := "\x00" + src
	bad := func(reason string) (string, string, error) {
		return r.record("", failKey, assetOutcome{reason: reason}, src)
	}
	p, _, _ := strings.Cut(trimURI(src), "?")
	p, _, _ = strings.Cut(p, "#")
	p, err := url.PathUnescape(p)
	if err != nil || strings.ContainsAny(p, "\x00\\") || p == "" {
		return bad(assetBadURL)
	}
	var rel string
	if rest, ok := strings.CutPrefix(p, "/"); ok {
		rel = path.Clean(rest)
	} else {
		rel = path.Join(path.Dir(docRel), p)
	}
	switch {
	case rel == ".":
		return bad(assetBadURL)
	case rel == ".." || strings.HasPrefix(rel, "../"):
		return bad(assetOutsideRoot)
	}
	if o, ok := r.assets[rel]; ok {
		return finish(o, rel)
	}
	data, reason, err := r.readAsset(rel)
	if err != nil {
		return "", "", err
	}
	o := assetOutcome{reason: reason}
	if reason == "" {
		if o, err = r.putAsset(data); err != nil {
			return "", "", err
		}
	}
	return r.record(rel, "", o, rel)
}

// readAsset reads the image at the root-relative rel. It never follows symlinks and stays inside the root.
func (r *run) readAsset(rel string) (data []byte, reason string, err error) {
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		if strings.HasPrefix(part, ".") {
			return nil, assetHidden, nil
		}
		st, lerr := r.root.Lstat(strings.Join(parts[:i+1], "/"))
		switch {
		case errors.Is(lerr, fs.ErrNotExist), errors.Is(lerr, syscall.ENOTDIR):
			return nil, assetMissing, nil
		case lerr != nil:
			return nil, assetUnreadable, nil
		case st.Mode()&fs.ModeSymlink != 0:
			return nil, ReasonSymlink, nil
		case i == len(parts)-1 && !st.Mode().IsRegular():
			return nil, ReasonNotRegular, nil
		}
	}
	f, oerr := r.root.Open(rel)
	if oerr != nil {
		return nil, assetUnreadable, nil
	}
	defer f.Close()
	st, serr := f.Stat()
	switch {
	case serr != nil:
		return nil, assetUnreadable, nil
	case !st.Mode().IsRegular():
		return nil, ReasonNotRegular, nil
	case st.Size() > r.limits.MaxAssetBytes:
		return nil, ReasonTooLarge, nil
	}
	data, rerr := io.ReadAll(io.LimitReader(f, r.limits.MaxAssetBytes+1))
	switch {
	case rerr != nil:
		return nil, assetUnreadable, nil
	case int64(len(data)) > r.limits.MaxAssetBytes:
		return nil, ReasonTooLarge, nil
	}
	return data, "", nil
}

// putAsset puts data into the archive. Quota, disk and context errors are returned as fatal.
func (r *run) putAsset(data []byte) (assetOutcome, error) {
	res, err := r.store.PutAsset(r.ctx, data)
	switch {
	case err == nil:
	case errors.Is(err, archive.ErrAssetTooLarge):
		return assetOutcome{reason: ReasonTooLarge}, nil
	case errors.Is(err, archive.ErrUnsupportedAsset):
		return assetOutcome{reason: assetUnsupported}, nil
	default:
		return assetOutcome{}, err
	}
	if res.Existing {
		r.rep.AssetsReused++
	} else {
		r.rep.AssetsStored++
		r.rep.AssetBytesStored += res.Size
	}
	return assetOutcome{url: archive.AssetURLPrefix + res.SHA256}, nil
}

func (r *run) resolveData(src string) (string, string, error) {
	sum := sha256.Sum256([]byte(src))
	key := "data:" + hex.EncodeToString(sum[:])
	if o, ok := r.assets[key]; ok {
		return finish(o, dataImageLabel)
	}
	data, reason := r.decodeData(src)
	o := assetOutcome{reason: reason}
	if reason == "" {
		var err error
		if o, err = r.putAsset(data); err != nil {
			return "", "", err
		}
	}
	return r.record(key, "", o, dataImageLabel)
}

// decodeData decodes a data: URI (base64 or percent-encoded) without trusting its media type.
func (r *run) decodeData(src string) ([]byte, string) {
	meta, payload, ok := strings.Cut(trimURI(src)[len(dataPrefix):], ",")
	if !ok {
		return nil, assetBadURL
	}
	// Reject before decoding: base64 expands by 4/3 and percent-encoding only grows.
	if int64(len(payload)) > r.limits.MaxAssetBytes*4/3+4 {
		return nil, ReasonTooLarge
	}
	payload, err := url.PathUnescape(payload)
	if err != nil {
		return nil, assetBadURL
	}
	if !strings.HasSuffix(strings.ToLower(meta), base64Marker) {
		return []byte(payload), ""
	}
	payload = strings.Join(strings.Fields(payload), "")
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		if data, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "=")); err != nil {
			return nil, assetBadURL
		}
	}
	return data, ""
}
