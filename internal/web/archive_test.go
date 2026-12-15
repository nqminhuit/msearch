package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"msearch/internal/archive"
	"msearch/internal/arcimport"
	"msearch/internal/arcsearch"
	"msearch/internal/config"
	"msearch/internal/index/snapshot"
	"msearch/internal/search"
)

const (
	headerCSP        = "Content-Security-Policy"
	headerRetryAfter = "Retry-After"
	arcSource        = "local"
	arcVersion       = "v1"
	arcVersionTwo    = "v2"
	arcLicense       = "CC-BY-4.0"
	arcAttribution   = "Synthetic contributors"
	arcGuideKey      = "guide/a.html"
	arcPartialKey    = "partial.html"
	arcRemoteKey     = "https://example.org/docs/p.html"
	arcMissingKey    = "gone.html"
	arcSHAZero       = "0000000000000000000000000000000000000000000000000000000000000000"
	arcSnapshotV1    = archive.SnapshotName
	arcSnapshotV2    = "archive-new.sqlite"

	msgSearchTimeout    = "Tìm kiếm đã hết thời gian chờ. Vui lòng thử lại."
	msgSearchFailed     = "Hiện không thể tìm kiếm. Vui lòng thử lại sau."
	msgInvalidQuery     = "Hãy nhập từ khóa, tối đa 500 ký tự và 32 từ, và chọn trang từ 1 đến 50."
	msgInvalidFilter    = "Bộ lọc không hợp lệ."
	msgPartialNotice    = "Bản lưu chưa đầy đủ: một số hình ảnh hoặc nội dung không lưu được."
	msgOriginalLink     = "Bản gốc trực tuyến"
	msgSourceFile       = "Tệp gốc: "
	msgArchivedOn       = "2026-12-01"
	msgIndexSummary     = "Kho có 7 tài liệu; chỉ mục tạo lúc 2026-12-01 09:30 (UTC)."
	classUnarchivedName = "arc-unarchived"
	classExternalName   = "arc-external"
)

var (
	arcFetchedAt = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	arcLimits    = config.ArchiveLimits{MaxTotalBytes: 1 << 30, MaxResponseBytes: 1 << 20, MaxAssetBytes: 1 << 20, MinFreeDiskBytes: 1}
)

// arcTestDoc is one invented archived document; canonical is set for fetched (remote) documents, whose key is the URL.
type arcTestDoc struct {
	version, key, title, status, canonical, html string
}

func arcID(version, key string) string {
	return archive.DocumentID(config.CollectionDocs, arcSource, version, key)
}

// arcFake returns an enabled archive with the given search and empty reader and asset lookups.
func arcFake(fn func(context.Context, arcsearch.Query) (arcsearch.Page, error)) *archiveHandler {
	return &archiveHandler{
		search: fn,
		document: func(context.Context, string) (arcsearch.DocRef, error) {
			return arcsearch.DocRef{}, arcsearch.ErrNotFound
		},
		existing: func(context.Context, []string) (map[string]bool, error) { return map[string]bool{}, nil },
		slots:    make(chan struct{}, maxArchive),
	}
}

func arcEmptySearch(context.Context, arcsearch.Query) (arcsearch.Page, error) {
	return arcsearch.Page{Page: 1}, nil
}

// arcHandler serves a hymn handler with the archive wired in.
func arcHandler(a *archiveHandler) http.Handler {
	h := newHandler(emptyFind, snapshot.Metadata{})
	h.archive = a
	return h
}

// arcWriteDocs writes docs into a new archive directory and releases its writer lock.
func arcWriteDocs(t *testing.T, docs ...arcTestDoc) string {
	t.Helper()
	dir := t.TempDir()
	store, err := archive.Open(t.Context(), dir, arcLimits)
	if err != nil {
		t.Fatalf("archive.Open: %v", err)
	}
	defer store.Close()
	for _, d := range docs {
		m := archive.Metadata{ID: arcID(d.version, d.key), Collection: config.CollectionDocs, SourceID: arcSource,
			Version: d.version, Title: d.title, Status: d.status, FetchedAt: arcFetchedAt,
			License: arcLicense, Attribution: arcAttribution}
		if d.canonical != "" {
			m.CanonicalURL = d.key
		} else {
			m.SourceDocumentID = d.key
		}
		if _, err := store.WriteDocument(t.Context(), m, []byte(d.html)); err != nil {
			t.Fatalf("WriteDocument %s: %v", d.key, err)
		}
	}
	return dir
}

// arcDocRefs makes the index lookup find each doc, including docs that were never written to disk.
func arcDocRefs(a *archiveHandler, dir string, docs ...arcTestDoc) {
	refs := map[string]arcsearch.DocRef{}
	for _, d := range docs {
		ref := arcsearch.DocRef{ID: arcID(d.version, d.key), Collection: config.CollectionDocs, SourceID: arcSource,
			Version: d.version, Title: d.title, Status: d.status, FetchedAt: arcFetchedAt}
		if d.canonical != "" {
			ref.CanonicalURL = d.key
		} else {
			ref.SourceDocumentID = d.key
		}
		refs[ref.ID] = ref
	}
	a.dir = dir
	a.document = func(_ context.Context, id string) (arcsearch.DocRef, error) {
		if ref, ok := refs[id]; ok {
			return ref, nil
		}
		return arcsearch.DocRef{}, arcsearch.ErrNotFound
	}
}

func arcPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func wantBody(t *testing.T, w *httptest.ResponseRecorder, want string) {
	t.Helper()
	if !strings.Contains(w.Body.String(), want) {
		t.Fatalf("body missing %q: %s", want, w.Body)
	}
}

func wantNoBody(t *testing.T, w *httptest.ResponseRecorder, banned string) {
	t.Helper()
	if strings.Contains(w.Body.String(), banned) {
		t.Fatalf("body contains %q: %s", banned, w.Body)
	}
}

func wantHeader(t *testing.T, w *httptest.ResponseRecorder, key, want string) {
	t.Helper()
	if got := w.Header().Get(key); got != want {
		t.Fatalf("%s = %q, want %q", key, got, want)
	}
}

func arcParse(t *testing.T, w *httptest.ResponseRecorder) *html.Node {
	t.Helper()
	root, err := html.Parse(strings.NewReader(w.Body.String()))
	if err != nil {
		t.Fatalf("html.Parse: %v", err)
	}
	return root
}

// arcElements returns every element with the tag in document order.
func arcElements(n *html.Node, tag string) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(c *html.Node) {
		if c.Type == html.ElementNode && c.Data == tag {
			out = append(out, c)
		}
		for k := c.FirstChild; k != nil; k = k.NextSibling {
			walk(k)
		}
	}
	walk(n)
	return out
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

func TestArchiveDisabledIsNotFound(t *testing.T) {
	h := New(nil, nil)
	for _, target := range []string{"/archive", "/archive/", "/archive/doc/" + arcID(arcVersion, "x.html"), "/archive/asset/" + arcSHAZero} {
		w := get(h, target)
		wantStatus(t, w, http.StatusNotFound)
		wantHeader(t, w, headerCSP, hymnCSP)
	}
}

func TestArchiveUnavailableReturns503(t *testing.T) {
	h := NewWithArchive(nil, Archive{Dir: t.TempDir()}, nil)
	for _, target := range []string{"/archive/", "/archive/doc/" + arcID(arcVersion, "x.html"), "/archive/asset/" + arcSHAZero, "/archive/nope"} {
		w := get(h, target)
		wantStatus(t, w, http.StatusServiceUnavailable)
		wantHeader(t, w, headerCSP, archiveCSP)
		wantBody(t, w, msgArchiveUnavailable)
	}
}

func TestArchiveUnavailableKeepsHymnRoutes(t *testing.T) {
	plain, withArchive := New(nil, nil), NewWithArchive(nil, Archive{Dir: t.TempDir()}, nil)
	for _, target := range []string{"/", "/readyz", "/about", "/healthz"} {
		want, got := get(plain, target), get(withArchive, target)
		if got.Code != want.Code || got.Body.String() != want.Body.String() {
			t.Errorf("%s: status %d body %q, want status %d body %q", target, got.Code, got.Body, want.Code, want.Body)
		}
		wantHeader(t, got, headerCSP, hymnCSP)
	}
}

func TestArchiveUsesItsOwnCSP(t *testing.T) {
	h := arcHandler(arcFake(arcEmptySearch))
	wantHeader(t, get(h, archiveRoot), headerCSP, archiveCSP)
	wantHeader(t, get(h, "/"), headerCSP, hymnCSP)
}

func TestArchiveRootRedirectKeepsQuery(t *testing.T) {
	h := arcHandler(arcFake(arcEmptySearch))
	w := get(h, "/archive")
	wantStatus(t, w, http.StatusMovedPermanently)
	wantHeader(t, w, "Location", archiveRoot)
	w = get(h, "/archive?q=x")
	wantStatus(t, w, http.StatusMovedPermanently)
	wantHeader(t, w, "Location", archiveRoot+"?q=x")
}

func TestArchiveSearchRejectsBadParams(t *testing.T) {
	var calls int
	h := arcHandler(arcFake(func(ctx context.Context, q arcsearch.Query) (arcsearch.Page, error) {
		calls++
		return arcEmptySearch(ctx, q)
	}))
	for name, target := range map[string]string{
		"duplicate q":          "/archive/?q=a&q=b",
		"q over 500 runes":     "/archive/?" + url.Values{"q": {strings.Repeat("é", 501)}}.Encode(),
		"filter over 64 runes": "/archive/?" + url.Values{"collection": {strings.Repeat("c", 65)}}.Encode(),
		"control character":    "/archive/?" + url.Values{"q": {"a\x01b"}}.Encode(),
		"invalid UTF-8":        "/archive/?q=%FF",
		"page zero":            "/archive/?q=x&page=0",
		"page over limit":      "/archive/?q=x&page=51",
		"page not digits":      "/archive/?q=x&page=1x",
	} {
		t.Run(name, func(t *testing.T) {
			w := get(h, target)
			wantStatus(t, w, http.StatusBadRequest)
			wantBody(t, w, msgBadParams)
		})
	}
	if calls != 0 {
		t.Fatalf("search called %d times for rejected parameters", calls)
	}
}

func TestArchiveEmptyQueryShowsSummaryWithoutSearch(t *testing.T) {
	var calls int
	a := arcFake(func(ctx context.Context, q arcsearch.Query) (arcsearch.Page, error) {
		calls++
		return arcEmptySearch(ctx, q)
	})
	a.meta = arcsearch.Metadata{DocumentCount: 7, BuiltAt: arcFetchedAt}
	h := arcHandler(a)
	for _, target := range []string{"/archive/", "/archive/?q=%20%20"} {
		w := get(h, target)
		wantStatus(t, w, http.StatusOK)
		wantBody(t, w, msgIndexSummary)
	}
	if calls != 0 {
		t.Fatalf("search called %d times for an empty query", calls)
	}
}

func TestArchiveSearchErrorsMapToStatus(t *testing.T) {
	for _, tt := range []struct {
		name   string
		err    error
		status int
		notice string
	}{
		{"invalid query", fmt.Errorf("bad: %w", arcsearch.ErrInvalidQuery), http.StatusBadRequest, msgInvalidQuery},
		{"invalid page", fmt.Errorf("bad: %w", arcsearch.ErrInvalidPage), http.StatusBadRequest, msgInvalidQuery},
		{"invalid filter", fmt.Errorf("bad: %w", arcsearch.ErrInvalidFilter), http.StatusBadRequest, msgInvalidFilter},
		{"deadline", context.DeadlineExceeded, http.StatusGatewayTimeout, msgSearchTimeout},
		{"failure", errors.New("disk I/O"), http.StatusServiceUnavailable, msgSearchFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := arcHandler(arcFake(func(context.Context, arcsearch.Query) (arcsearch.Page, error) {
				return arcsearch.Page{}, tt.err
			}))
			w := get(h, "/archive/?q=x")
			wantStatus(t, w, tt.status)
			wantBody(t, w, tt.notice)
		})
	}
}

func TestArchiveBusyPoolDoesNotBlockHymn(t *testing.T) {
	var archiveCalls, hymnCalls int
	a := arcFake(func(ctx context.Context, q arcsearch.Query) (arcsearch.Page, error) {
		archiveCalls++
		return arcEmptySearch(ctx, q)
	})
	a.slots <- struct{}{}
	a.slots <- struct{}{}
	h := newHandler(func(ctx context.Context, q search.Query) (search.Page, error) {
		hymnCalls++
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	h.archive = a

	w := get(h, "/archive/?q=x")
	wantStatus(t, w, http.StatusServiceUnavailable)
	wantHeader(t, w, headerRetryAfter, "1")
	wantBody(t, w, msgArchiveBusy)

	w = get(h, archiveDocRoot+arcID(arcVersion, arcGuideKey))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("busy reader status = %d, want 503", w.Code)
	}
	wantHeader(t, w, headerRetryAfter, "1")

	wantStatus(t, get(h, "/?q=x"), http.StatusOK)
	if hymnCalls != 1 || archiveCalls != 0 {
		t.Fatalf("hymn calls = %d, archive calls = %d; want 1 and 0", hymnCalls, archiveCalls)
	}
}

func TestArchiveResultsPaginationKeepsFilters(t *testing.T) {
	h := arcHandler(arcFake(func(context.Context, arcsearch.Query) (arcsearch.Page, error) {
		return arcsearch.Page{Page: 2, HasNext: true, Results: []arcsearch.Result{{Title: "Result", ReaderPath: archiveDocRoot + "x"}}}, nil
	}))
	target := archiveRoot + "?" + url.Values{"q": {"harbor"}, "collection": {"docs"}, "source": {"local"}, "version": {arcVersion}, "page": {"2"}}.Encode()
	w := get(h, target)
	wantStatus(t, w, http.StatusOK)
	wantPaging := map[string]string{"prev": "1", "next": "3"}
	for _, a := range arcElements(arcParse(t, w), "a") {
		rel := attr(a, "rel")
		page, ok := wantPaging[rel]
		if !ok {
			continue
		}
		u, err := url.Parse(attr(a, "href"))
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if u.Path != archiveRoot || q.Get("q") != "harbor" || q.Get("collection") != "docs" || q.Get("source") != "local" ||
			q.Get("version") != arcVersion || q.Get("page") != page {
			t.Errorf("%s link = %s, want page %s with filters kept", rel, u, page)
		}
		delete(wantPaging, rel)
	}
	if len(wantPaging) != 0 {
		t.Fatalf("missing pagination links: %v", wantPaging)
	}
}

func TestArchiveSnippetIsEscaped(t *testing.T) {
	h := arcHandler(arcFake(func(context.Context, arcsearch.Query) (arcsearch.Page, error) {
		return arcsearch.Page{Page: 1, Results: []arcsearch.Result{{Title: "Hostile", ReaderPath: archiveDocRoot + "x",
			Snippet: []arcsearch.SnippetPart{{Text: "<script>x</script> "}, {Text: "term", Match: true}}}}}, nil
	}))
	w := get(h, "/archive/?q=term")
	wantStatus(t, w, http.StatusOK)
	wantBody(t, w, "&lt;script&gt;x&lt;/script&gt; ")
	wantBody(t, w, "<mark>term</mark>")
	wantNoBody(t, w, "<script>x")
}

func TestArchiveFacetsListSortedAndSelected(t *testing.T) {
	a := arcFake(arcEmptySearch)
	a.facets = []arcsearch.Facet{{Collection: "docs", SourceID: "b", Version: "v2"}, {Collection: "docs", SourceID: "a", Version: "v1"}}
	w := get(arcHandler(a), "/archive/?q=x&source=b")
	wantStatus(t, w, http.StatusOK)
	wantBody(t, w, `<option value="b" selected>b</option>`)
	wantBody(t, w, `<option value="docs">docs</option>`)
	if strings.Index(w.Body.String(), `<option value="a">`) > strings.Index(w.Body.String(), `<option value="b" selected>`) {
		t.Fatalf("source options not sorted: %s", w.Body)
	}
}

func TestArchiveReaderRendersDocument(t *testing.T) {
	guide := arcTestDoc{version: arcVersion, key: arcGuideKey, title: "Guide Page A", status: archive.StatusComplete,
		html: `<h2 id="part">Part</h2><p><a href="../index.html">home</a> and <a href="missing.html">gone</a></p>`}
	partial := arcTestDoc{version: arcVersion, key: arcPartialKey, title: "Partial Page", status: archive.StatusPartial,
		html: "<p>partial body</p>"}
	remote := arcTestDoc{version: arcVersion, key: arcRemoteKey, canonical: arcRemoteKey, title: "Remote Page", status: archive.StatusComplete,
		html: "<p>remote body</p>"}
	dir := arcWriteDocs(t, guide, partial, remote)
	a := arcFake(arcEmptySearch)
	arcDocRefs(a, dir, guide, partial, remote)
	h := arcHandler(a)

	w := get(h, archiveDocRoot+arcID(arcVersion, arcGuideKey))
	wantStatus(t, w, http.StatusOK)
	wantHeader(t, w, headerCSP, archiveCSP)
	wantBody(t, w, `id="part"`)
	wantBody(t, w, msgSourceFile+arcGuideKey)
	wantBody(t, w, msgArchivedOn)
	wantNoBody(t, w, msgOriginalLink)
	wantNoBody(t, w, msgPartialNotice)

	w = get(h, archiveDocRoot+arcID(arcVersion, arcPartialKey))
	wantStatus(t, w, http.StatusOK)
	wantBody(t, w, msgPartialNotice)

	w = get(h, archiveDocRoot+arcID(arcVersion, arcRemoteKey))
	wantStatus(t, w, http.StatusOK)
	wantBody(t, w, msgOriginalLink)
	wantBody(t, w, `href="`+arcRemoteKey+`"`)
	wantNoBody(t, w, msgSourceFile)
}

func TestArchiveReaderErrors(t *testing.T) {
	guide := arcTestDoc{version: arcVersion, key: arcGuideKey, title: "Guide Page A", status: archive.StatusComplete,
		html: `<p><a href="../index.html">home</a></p>`}
	missing := arcTestDoc{version: arcVersion, key: arcMissingKey, title: "Gone", status: archive.StatusComplete, html: "<p>x</p>"}
	guideTarget := archiveDocRoot + arcID(arcVersion, arcGuideKey)
	tests := []struct {
		name   string
		setup  func(t *testing.T) (*archiveHandler, string)
		status int
		body   string
		retry  bool
	}{
		{"unknown id", func(t *testing.T) (*archiveHandler, string) {
			a := arcFake(arcEmptySearch)
			arcDocRefs(a, arcWriteDocs(t, guide))
			return a, archiveDocRoot + arcID(arcVersion, "nope.html")
		}, http.StatusNotFound, msgDocNotFound, false},
		{"extra path segment", func(t *testing.T) (*archiveHandler, string) {
			a := arcFake(arcEmptySearch)
			arcDocRefs(a, arcWriteDocs(t, guide))
			return a, guideTarget + "/extra"
		}, http.StatusNotFound, msgDocNotFound, false},
		{"indexed but file missing", func(t *testing.T) (*archiveHandler, string) {
			a := arcFake(arcEmptySearch)
			arcDocRefs(a, t.TempDir(), missing)
			return a, archiveDocRoot + arcID(arcVersion, arcMissingKey)
		}, http.StatusNotFound, msgDocMissingFile, false},
		{"corrupted content", func(t *testing.T) (*archiveHandler, string) {
			dir := arcWriteDocs(t, guide)
			content := filepath.Join(dir, "archives", config.CollectionDocs, arcSource, arcID(arcVersion, arcGuideKey), archive.ContentName)
			if err := os.WriteFile(content, []byte("tampered"), 0o640); err != nil {
				t.Fatal(err)
			}
			a := arcFake(arcEmptySearch)
			arcDocRefs(a, dir, guide)
			return a, guideTarget
		}, http.StatusServiceUnavailable, msgDocUpdating, true},
		{"corrupted metadata", func(t *testing.T) (*archiveHandler, string) {
			dir := arcWriteDocs(t, guide)
			meta := filepath.Join(dir, "archives", config.CollectionDocs, arcSource, arcID(arcVersion, arcGuideKey), archive.MetadataName)
			if err := os.WriteFile(meta, []byte("{not json"), 0o640); err != nil {
				t.Fatal(err)
			}
			a := arcFake(arcEmptySearch)
			arcDocRefs(a, dir, guide)
			return a, guideTarget
		}, http.StatusServiceUnavailable, msgDocUpdating, true},
		{"reader deadline", func(t *testing.T) (*archiveHandler, string) {
			a := arcFake(arcEmptySearch)
			a.document = func(context.Context, string) (arcsearch.DocRef, error) {
				return arcsearch.DocRef{}, context.DeadlineExceeded
			}
			return a, guideTarget
		}, http.StatusGatewayTimeout, msgArchiveTimeout, false},
		{"document lookup failure", func(t *testing.T) (*archiveHandler, string) {
			a := arcFake(arcEmptySearch)
			a.document = func(context.Context, string) (arcsearch.DocRef, error) { return arcsearch.DocRef{}, errors.New("db") }
			return a, guideTarget
		}, http.StatusServiceUnavailable, msgArchiveFailed, false},
		{"link lookup failure", func(t *testing.T) (*archiveHandler, string) {
			dir := arcWriteDocs(t, guide)
			a := arcFake(arcEmptySearch)
			arcDocRefs(a, dir, guide)
			a.existing = func(context.Context, []string) (map[string]bool, error) { return nil, errors.New("db") }
			return a, guideTarget
		}, http.StatusServiceUnavailable, msgArchiveFailed, false},
		{"busy", func(t *testing.T) (*archiveHandler, string) {
			a := arcFake(arcEmptySearch)
			a.slots <- struct{}{}
			a.slots <- struct{}{}
			return a, guideTarget
		}, http.StatusServiceUnavailable, msgArchiveBusy, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, target := tt.setup(t)
			w := get(arcHandler(a), target)
			wantStatus(t, w, tt.status)
			wantBody(t, w, tt.body)
			if tt.retry {
				wantHeader(t, w, headerRetryAfter, "1")
			}
		})
	}
}

func TestArchiveAssets(t *testing.T) {
	dir := t.TempDir()
	store, err := archive.Open(t.Context(), dir, arcLimits)
	if err != nil {
		t.Fatal(err)
	}
	data := arcPNG(t)
	res, err := store.PutAsset(t.Context(), data)
	if err != nil {
		t.Fatalf("PutAsset: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	a := arcFake(arcEmptySearch)
	a.dir = dir
	h := arcHandler(a)

	w := get(h, archiveAsset+res.SHA256)
	wantStatus(t, w, http.StatusOK)
	wantHeader(t, w, "Content-Type", "image/png")
	wantHeader(t, w, "X-Content-Type-Options", "nosniff")
	wantHeader(t, w, "Cache-Control", "private, max-age=31536000, immutable")
	if !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatal("asset body differs from stored bytes")
	}
	for _, target := range []string{archiveAsset + arcSHAZero, archiveAsset + "xyz", archiveAsset + strings.Repeat("A", 64)} {
		wantStatus(t, get(h, target), http.StatusNotFound)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, archiveAsset+res.SHA256, nil))
	wantStatus(t, w, http.StatusMethodNotAllowed)
}

func arcFixtureRoot(t *testing.T) string {
	t.Helper()
	fixture, err := filepath.Abs(filepath.Join("..", "..", "testdata", "archive", "reader"))
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

// arcImport imports one source version of root; an empty path walks the whole root.
func arcImport(t *testing.T, store *archive.Store, root, version, path string) {
	t.Helper()
	sel, err := config.ParseSelector("main")
	if err != nil {
		t.Fatal(err)
	}
	src := config.ArchiveSource{ID: arcSource, Collection: config.CollectionDocs, Type: config.ArchiveTypeLocalHTML,
		Enabled: true, Root: root, Version: version, License: arcLicense, Attribution: arcAttribution,
		Content: []config.Selector{sel}}
	rep, err := arcimport.Run(t.Context(), store, src, path, arcLimits, func() time.Time { return arcFetchedAt })
	if err != nil {
		t.Fatalf("arcimport.Run: %v", err)
	}
	if rep.Status != archive.RunCompleted {
		t.Fatalf("import status = %q, want %q", rep.Status, archive.RunCompleted)
	}
}

func arcOpenStore(t *testing.T, dir string) *archive.Store {
	t.Helper()
	store, err := archive.Open(t.Context(), dir, arcLimits)
	if err != nil {
		t.Fatalf("archive.Open: %v", err)
	}
	return store
}

// arcServe builds a snapshot in out, opens it and serves the archive over HTTP.
func arcServe(t *testing.T, dir, out string) *httptest.Server {
	t.Helper()
	if _, err := arcsearch.Build(t.Context(), dir, out); err != nil {
		t.Fatalf("arcsearch.Build: %v", err)
	}
	idx, err := arcsearch.Open(t.Context(), out)
	if err != nil {
		t.Fatalf("arcsearch.Open: %v", err)
	}
	t.Cleanup(func() { idx.Close() })
	srv := httptest.NewServer(NewWithArchive(nil, Archive{Dir: dir, Index: idx}, nil))
	t.Cleanup(srv.Close)
	return srv
}

// arcFetch GETs a path on srv, dropping any fragment, and returns the body.
func arcFetch(t *testing.T, srv *httptest.Server, href string) (int, string, http.Header) {
	t.Helper()
	u, err := url.Parse(href)
	if err != nil {
		t.Fatal(err)
	}
	u.Fragment = ""
	resp, err := srv.Client().Get(srv.URL + u.String())
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body), resp.Header
}

func arcBody(t *testing.T, srv *httptest.Server, target string) *html.Node {
	t.Helper()
	status, body, _ := arcFetch(t, srv, target)
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", target, status, body)
	}
	root, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// arcAnchor returns the anchor whose text is text, failing if there is none.
func arcAnchor(t *testing.T, root *html.Node, text string) *html.Node {
	t.Helper()
	for _, a := range arcElements(root, "a") {
		if textContent(a) == text {
			return a
		}
	}
	t.Fatalf("no link %q", text)
	return nil
}

func TestArchiveReaderEndToEnd(t *testing.T) {
	fixture := arcFixtureRoot(t)
	// The copy without later/ lets the first import leave that directory out.
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(fixture)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "later")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	store := arcOpenStore(t, dir)
	arcImport(t, store, root, arcVersion, "")
	arcImport(t, store, root, arcVersionTwo, "")
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	srv := arcServe(t, dir, filepath.Join(dir, arcSnapshotV1))

	wantSearch := arcBody(t, srv, archiveRoot+"?q=harborlight")
	if !strings.Contains(textContent(wantSearch), "Reader Fixture Home") {
		t.Fatal("search did not find the reader fixture")
	}

	home := arcBody(t, srv, archiveDocRoot+arcID(arcVersion, "index.html"))
	guideHref := attr(arcAnchor(t, home, "guide page with fragment"), "href")
	if want := archiveDocRoot + arcID(arcVersion, arcGuideKey) + "#part"; guideHref != want {
		t.Errorf("guide link = %q, want %q", guideHref, want)
	}
	if got := attr(arcAnchor(t, home, "guide directory"), "href"); got != archiveDocRoot+arcID(arcVersion, "guide/index.html") {
		t.Errorf("guide directory link = %q", got)
	}
	if got := attr(arcAnchor(t, home, "encoded name"), "href"); got != archiveDocRoot+arcID(arcVersion, "my page.html") {
		t.Errorf("encoded name link = %q", got)
	}
	if got := attr(arcAnchor(t, home, "root-relative guide page"), "href"); got != archiveDocRoot+arcID(arcVersion, arcGuideKey) {
		t.Errorf("root-relative link = %q", got)
	}
	for _, text := range []string{"missing page", "outside the root", "later page"} {
		if a := arcAnchor(t, home, text); hasAttr(a, "href") || attr(a, "class") != classUnarchivedName {
			t.Errorf("%q link should be unarchived without href: %v", text, a.Attr)
		}
	}
	ext := arcAnchor(t, home, "external page")
	if attr(ext, "href") != "https://example.org/ext" || attr(ext, "class") != classExternalName || attr(ext, "rel") != "noopener noreferrer" {
		t.Errorf("external link attributes = %v", ext.Attr)
	}
	if got := attr(arcAnchor(t, home, "back to top"), "href"); got != "#top" {
		t.Errorf("fragment link = %q, want #top", got)
	}
	img := arcElements(home, "img")
	if len(img) != 1 || !strings.HasPrefix(attr(img[0], "src"), archive.AssetURLPrefix) {
		t.Fatalf("image not rewritten to an asset: %v", img)
	}
	dot, err := os.ReadFile(filepath.Join(fixture, "images", "dot.png"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(dot)
	if want := archive.AssetURLPrefix + hex.EncodeToString(sum[:]); attr(img[0], "src") != want {
		t.Errorf("image src = %q, want %q", attr(img[0], "src"), want)
	}
	status, body, headers := arcFetch(t, srv, attr(img[0], "src"))
	if status != http.StatusOK || headers.Get("Content-Type") != "image/png" || !bytes.Equal([]byte(body), dot) {
		t.Errorf("asset GET = %d %q, want 200 image/png with the stored bytes", status, headers.Get("Content-Type"))
	}

	for _, target := range []string{
		attr(arcAnchor(t, home, "guide page with fragment"), "href"),
		attr(arcAnchor(t, home, "guide directory"), "href"),
		attr(arcAnchor(t, home, "encoded name"), "href"),
	} {
		arcBody(t, srv, target)
	}
	if guide := arcBody(t, srv, guideHref); !strings.Contains(textContent(guide), "Guide Page A") {
		t.Error("guide link did not reach Guide Page A")
	}
	if dirPage := arcBody(t, srv, archiveDocRoot+arcID(arcVersion, "guide/index.html")); !strings.Contains(textContent(dirPage), "Guide Directory Page") {
		t.Error("guide directory link did not reach Guide Directory Page")
	}
	if page := arcBody(t, srv, archiveDocRoot+arcID(arcVersion, "my page.html")); !strings.Contains(textContent(page), "Page With A Space") {
		t.Error("encoded link did not reach Page With A Space")
	}
	v2Home := arcBody(t, srv, archiveDocRoot+arcID(arcVersionTwo, "index.html"))
	v2Guide := attr(arcAnchor(t, v2Home, "guide page with fragment"), "href")
	if want := archiveDocRoot + arcID(arcVersionTwo, arcGuideKey) + "#part"; v2Guide != want || v2Guide == guideHref {
		t.Errorf("v2 guide link = %q, want %q and not the v1 link", v2Guide, want)
	}

	// Importing later/ only, then rebuilding, makes its link local without re-importing index.html.
	store = arcOpenStore(t, dir)
	arcImport(t, store, arcFixtureRoot(t), arcVersion, filepath.Join(fixture, "later"))
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	srv2 := arcServe(t, dir, filepath.Join(dir, arcSnapshotV2))
	home2 := arcBody(t, srv2, archiveDocRoot+arcID(arcVersion, "index.html"))
	laterHref := attr(arcAnchor(t, home2, "later page"), "href")
	if want := archiveDocRoot + arcID(arcVersion, "later/b.html"); laterHref != want {
		t.Fatalf("later link = %q, want %q", laterHref, want)
	}
	if later := arcBody(t, srv2, laterHref); !strings.Contains(textContent(later), "Later Page B") {
		t.Error("later link did not reach Later Page B")
	}
	if got := attr(arcAnchor(t, arcBody(t, srv2, archiveDocRoot+arcID(arcVersionTwo, "index.html")), "later page"), "href"); got != "" {
		t.Errorf("v2 later link = %q, want unarchived because v2 never imported later/", got)
	}

	for _, s := range []*httptest.Server{srv, srv2} {
		page := arcBody(t, s, archiveDocRoot+arcID(arcVersion, "index.html"))
		for _, n := range append(arcElements(page, "img"), arcElements(page, "link")...) {
			for _, key := range []string{"src", "href"} {
				if v := attr(n, key); (key == "src" || n.Data == "link") && (strings.HasPrefix(v, "http:") || strings.HasPrefix(v, "https:") || strings.HasPrefix(v, "//")) {
					t.Errorf("remote %s %s=%q", n.Data, key, v)
				}
			}
		}
	}
}
