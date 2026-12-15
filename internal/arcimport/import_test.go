package arcimport

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/html"

	"msearch/internal/archive"
	"msearch/internal/config"
)

const (
	fixtureHTML      = "../../testdata/archive/html"
	fixtureMarkdown  = "../../testdata/archive/markdown"
	fixtureMalicious = "../../testdata/archive/malicious"

	testSourceID         = "local-docs"
	testVersion          = "v1"
	testLicense          = "CC-BY-4.0"
	attributionSynthetic = "Synthetic contributors"
	reasonWarnRmt        = "remote image omitted"
	titleIndex           = "Synthetic Guide Introduction"
	titleReadme          = "Synthetic Readme"
	leakMarker           = "SECRETLEAK"
	fileIndex            = "index.html"
	fileA                = "a.html"
	fileSetup            = "guide/setup.html"
	fileNoMain           = "nomain.html"
	fileEmpty            = "empty.html"
	fileLink             = "link.html"
	fileLinkDir          = "linkdir"
	filePipeHTML         = "pipe.html"
	fileBig              = "big.html"
	fileSmall            = "small.html"
	smallPage            = `<html><head><title>Small</title></head><body><main><p>Small synthetic page.</p></main></body></html>`
	emptyIndexPage       = `<html><body><main> </main></body></html>`
)

var (
	importTime = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
)

func testLimits() config.ArchiveLimits {
	return config.ArchiveLimits{MaxTotalBytes: 1 << 30, MaxResponseBytes: 1 << 20, MaxAssetBytes: 1 << 20, MinFreeDiskBytes: 1}
}

func mainSelectors(t *testing.T) []config.Selector {
	t.Helper()
	sel, err := config.ParseSelector("main")
	if err != nil {
		t.Fatal(err)
	}
	return []config.Selector{sel}
}

func htmlSource(t *testing.T, root string) config.ArchiveSource {
	return config.ArchiveSource{ID: testSourceID, Collection: config.CollectionDocs, Type: config.ArchiveTypeLocalHTML,
		Enabled: true, Root: root, Version: testVersion, License: testLicense, Attribution: attributionSynthetic,
		Content: mainSelectors(t)}
}

func markdownSource(root string) config.ArchiveSource {
	return config.ArchiveSource{ID: testSourceID, Collection: config.CollectionDocs, Type: config.ArchiveTypeLocalMarkdown,
		Enabled: true, Root: root, Version: testVersion, License: testLicense, Attribution: attributionSynthetic}
}

// copyFixture copies a fixture tree into a fresh temporary root that tests may mutate.
func copyFixture(t *testing.T, fixture string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(fixture)); err != nil {
		t.Fatal(err)
	}
	return root
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
}

func openStore(t *testing.T, dir string, limits config.ArchiveLimits) *archive.Store {
	t.Helper()
	s, err := archive.Open(t.Context(), dir, limits)
	if err != nil {
		t.Fatalf("archive.Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func importOnce(t *testing.T, s *archive.Store, src config.ArchiveSource, path string, limits config.ArchiveLimits, at time.Time) archive.RunReport {
	t.Helper()
	rep, err := Run(t.Context(), s, src, path, limits, func() time.Time { return at })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return rep
}

// archiveTree maps every file under archives/ and assets/ to its bytes; the state database is excluded.
func archiveTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	for _, sub := range []string{"archives", "assets"} {
		base := filepath.Join(dir, sub)
		if _, err := os.Stat(base); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(dir, p)
			tree[rel] = string(raw)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return tree
}

func docID(key string) string {
	return archive.DocumentID(config.CollectionDocs, testSourceID, testVersion, key)
}

func readContent(t *testing.T, dir, key string) (archive.Metadata, string) {
	t.Helper()
	meta, content, err := archive.ReadDocument(dir, config.CollectionDocs, testSourceID, docID(key))
	if err != nil {
		t.Fatalf("ReadDocument(%s): %v", key, err)
	}
	return meta, string(content)
}

func hasIssue(rep archive.RunReport, want archive.Issue) bool {
	return slices.Contains(rep.Issues, want)
}

func assertNotArchived(t *testing.T, dir, key string) {
	t.Helper()
	if _, _, err := archive.ReadDocument(dir, config.CollectionDocs, testSourceID, docID(key)); !errors.Is(err, archive.ErrNotFound) {
		t.Fatalf("ReadDocument(%s) error = %v, want ErrNotFound", key, err)
	}
}

func assertNoLeak(t *testing.T, dir, marker string) {
	t.Helper()
	for p, content := range archiveTree(t, dir) {
		if strings.Contains(content, marker) {
			t.Fatalf("%s contains %q", p, marker)
		}
	}
}

func TestReimportingUnchangedHTMLIsByteIdentical(t *testing.T) {
	root := copyFixture(t, fixtureHTML)
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	src := htmlSource(t, root)

	first := importOnce(t, s, src, "", testLimits(), importTime)
	before := archiveTree(t, dir)
	second := importOnce(t, s, src, "", testLimits(), importTime.Add(time.Hour))
	after := archiveTree(t, dir)

	if first.Archived != 2 || second.Archived != 0 || second.Unchanged != first.Archived || second.AssetsStored != 0 {
		t.Fatalf("first = %+v, second = %+v; want 2 archived then all unchanged", first, second)
	}
	if len(before) == 0 || len(after) != len(before) {
		t.Fatalf("archive has %d files before and %d after", len(before), len(after))
	}
	for p, content := range before {
		if after[p] != content {
			t.Errorf("%s changed on rerun", p)
		}
	}
}

func TestHTMLImportReportCounts(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	rep := importOnce(t, s, htmlSource(t, copyFixture(t, fixtureHTML)), "", testLimits(), importTime)

	if rep.Status != archive.RunCompleted || rep.SourceID != testSourceID || rep.Collection != config.CollectionDocs {
		t.Fatalf("report = %+v", rep)
	}
	if rep.Fetched != 4 || rep.Archived != 2 || rep.Unchanged != 0 || rep.Partial != 1 || rep.Skipped != 0 || rep.Failed != 2 {
		t.Fatalf("counts = fetched %d archived %d unchanged %d partial %d skipped %d failed %d",
			rep.Fetched, rep.Archived, rep.Unchanged, rep.Partial, rep.Skipped, rep.Failed)
	}
	want := []archive.Issue{
		{Path: fileEmpty, Kind: archive.IssueFailed, Reason: ReasonEmpty},
		{Path: fileIndex, Kind: archive.IssueWarning, Reason: reasonWarnRmt},
		{Path: fileIndex, Kind: archive.IssueWarning, Reason: warnMissingGone},
		{Path: fileIndex, Kind: archive.IssueWarning, Reason: warnUnsupportedFake},
		{Path: fileNoMain, Kind: archive.IssueFailed, Reason: ReasonNoContentMatch},
	}
	if !slices.Equal(rep.Issues, want) || rep.IssuesDropped != 0 {
		t.Fatalf("issues = %+v (dropped %d), want %+v", rep.Issues, rep.IssuesDropped, want)
	}
	_, index := readContent(t, dir, fileIndex)
	_, setup := readContent(t, dir, fileSetup)
	if rep.BytesStored != int64(len(index)+len(setup)) {
		t.Fatalf("BytesStored = %d, want %d", rep.BytesStored, len(index)+len(setup))
	}
	if rep.AssetsStored != 3 || rep.AssetsReused != 0 || rep.AssetsFailed != 2 {
		t.Fatalf("asset counts = stored %d reused %d failed %d, want 3 0 2", rep.AssetsStored, rep.AssetsReused, rep.AssetsFailed)
	}
}

func TestFailedReimportKeepsLastGoodCopy(t *testing.T) {
	root := copyFixture(t, fixtureHTML)
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	src := htmlSource(t, root)
	importOnce(t, s, src, "", testLimits(), importTime)
	goodMeta, good := readContent(t, dir, fileIndex)

	writeFile(t, filepath.Join(root, fileIndex), emptyIndexPage)
	rep := importOnce(t, s, src, "", testLimits(), importTime.Add(time.Hour))

	if rep.Unchanged != 1 || !hasIssue(rep, archive.Issue{Path: fileIndex, Kind: archive.IssueFailed, Reason: ReasonEmpty}) {
		t.Fatalf("report = %+v, want index.html failed as empty and setup.html unchanged", rep)
	}
	meta, content := readContent(t, dir, fileIndex)
	if content != good || meta.Title != goodMeta.Title || meta.Title != titleIndex {
		t.Fatalf("last good copy changed: title %q, content differs = %v", meta.Title, content != good)
	}
}

func TestSymlinkToFileOutsideRootIsSkipped(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(outside, "secret.html"), `<html><head><title>S</title></head><body><main><p>`+leakMarker+`</p></main></body></html>`)
	if err := os.Symlink(filepath.Join(outside, "secret.html"), filepath.Join(root, fileLink)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	rep := importOnce(t, s, htmlSource(t, root), "", testLimits(), importTime)

	if rep.Skipped != 1 || rep.Fetched != 0 || rep.Failed != 0 || !hasIssue(rep, archive.Issue{Path: fileLink, Kind: archive.IssueSkipped, Reason: ReasonSymlink}) {
		t.Fatalf("report = %+v, want link.html skipped as symlink and never read", rep)
	}
	assertNotArchived(t, dir, fileLink)
	assertNoLeak(t, dir, leakMarker)
}

func TestSymlinkedDirectoryIsNotFollowed(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(outside, "page.html"), `<html><head><title>P</title></head><body><main><p>`+leakMarker+`</p></main></body></html>`)
	if err := os.Symlink(outside, filepath.Join(root, fileLinkDir)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	rep := importOnce(t, s, htmlSource(t, root), "", testLimits(), importTime)

	if rep.Skipped != 1 || rep.Fetched != 0 || !hasIssue(rep, archive.Issue{Path: fileLinkDir, Kind: archive.IssueSkipped, Reason: ReasonSymlink}) {
		t.Fatalf("report = %+v, want linkdir skipped as symlink", rep)
	}
	assertNotArchived(t, dir, fileLinkDir+"/page.html")
	assertNoLeak(t, dir, leakMarker)
}

func TestFIFOIsSkippedWithoutBlocking(t *testing.T) {
	root := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(root, filePipeHTML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(root, "pipe.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	rep := importOnce(t, s, htmlSource(t, root), "", testLimits(), importTime)

	if rep.Skipped != 1 || rep.Fetched != 0 || !hasIssue(rep, archive.Issue{Path: filePipeHTML, Kind: archive.IssueSkipped, Reason: ReasonNotRegular}) {
		t.Fatalf("report = %+v, want pipe.html skipped as not_regular and pipe.txt ignored", rep)
	}
}

func TestOversizedFileFailsAsTooLarge(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, fileSmall), smallPage)
	writeFile(t, filepath.Join(root, fileBig), `<html><head><title>Big</title></head><body><main><p>`+strings.Repeat("x", 8192)+`</p></main></body></html>`)
	limits := testLimits()
	limits.MaxResponseBytes = 4096
	limits.MaxAssetBytes = 4096
	dir := t.TempDir()
	s := openStore(t, dir, limits)
	rep := importOnce(t, s, htmlSource(t, root), "", limits, importTime)

	if rep.Archived != 1 || rep.Failed != 1 || !hasIssue(rep, archive.Issue{Path: fileBig, Kind: archive.IssueFailed, Reason: ReasonTooLarge}) {
		t.Fatalf("report = %+v, want small archived and big.html failed as too_large", rep)
	}
	assertNotArchived(t, dir, fileBig)
	readContent(t, dir, fileSmall)
}

func TestQuotaStopsRunAndKeepsEarlierDocuments(t *testing.T) {
	rootA := t.TempDir()
	writeFile(t, filepath.Join(rootA, fileA), `<html><head><title>A</title></head><body><main><p>First synthetic page.</p></main></body></html>`)
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	importOnce(t, s, htmlSource(t, rootA), "", testLimits(), importTime)
	_, firstContent := readContent(t, dir, fileA)
	usage := s.Usage()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	rootB := copyFixture(t, rootA)
	writeFile(t, filepath.Join(rootB, "b.html"), `<html><head><title>B</title></head><body><main><p>Second synthetic page, longer than the budget.</p></main></body></html>`)
	limits := testLimits()
	limits.MaxTotalBytes = usage + 1
	s = openStore(t, dir, limits)
	rep := importOnce(t, s, htmlSource(t, rootB), "", limits, importTime.Add(time.Hour))

	if rep.Status != archive.RunStopped || !strings.Contains(rep.Error, "archive budget exceeded") {
		t.Fatalf("report status = %q, error = %q; want stopped for the budget", rep.Status, rep.Error)
	}
	assertNotArchived(t, dir, "b.html")
	if _, content := readContent(t, dir, fileA); content != firstContent {
		t.Fatal("the earlier document changed during the stopped run")
	}
}

func TestCancelledRunIsInterrupted(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rep, err := Run(ctx, s, htmlSource(t, copyFixture(t, fixtureHTML)), "", testLimits(), func() time.Time { return importTime })
	if err != nil {
		t.Fatalf("Run returned a setup error for a cancelled context: %v", err)
	}
	if rep.Status != archive.RunInterrupted || rep.Error != interruptedMsg || rep.Archived != 0 || rep.Fetched != 0 {
		t.Fatalf("report = %+v, want interrupted with nothing imported", rep)
	}
}

func TestMarkdownImportUsesRootRelativeKeys(t *testing.T) {
	root := copyFixture(t, fixtureMarkdown)
	writeFile(t, filepath.Join(root, "sub", "nested.md"), "# Nested Note\n\nNested body text.\n")
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	rep := importOnce(t, s, markdownSource(root), "", testLimits(), importTime)

	if rep.Status != archive.RunCompleted || rep.Archived != 4 || rep.Failed != 0 {
		t.Fatalf("report = %+v, want 4 archived", rep)
	}
	want := map[string]string{
		"README.md":     titleReadme,
		"other.md":      "Other Synthetic Page",
		"notitle.md":    "notitle",
		"sub/nested.md": "Nested Note",
	}
	for key, title := range want {
		meta, _ := readContent(t, dir, key)
		if meta.SourceDocumentID != key || meta.ID != docID(key) || meta.Title != title {
			t.Errorf("%s: metadata = key %q id %q title %q; want key %q, title %q", key, meta.SourceDocumentID, meta.ID, meta.Title, key, title)
		}
		if meta.Version != testVersion || meta.License != testLicense {
			t.Errorf("%s: version %q license %q", key, meta.Version, meta.License)
		}
		if meta.Attribution != attributionSynthetic {
			t.Errorf("%s: attribution %q, want %q", key, meta.Attribution, attributionSynthetic)
		}
	}
}

func TestMaliciousFixturesStoreOnlySanitizedContent(t *testing.T) {
	root := copyFixture(t, fixtureMalicious)

	htmlDir := t.TempDir()
	hs := openStore(t, htmlDir, testLimits())
	src := htmlSource(t, root)
	src.Content = nil
	htmlRep := importOnce(t, hs, src, "", testLimits(), importTime)
	if htmlRep.Archived != 1 || htmlRep.Partial != 1 {
		t.Fatalf("html report = %+v, want page.html archived and partial", htmlRep)
	}
	for _, w := range []string{"inline svg omitted", warnDataUnsupported, warnPicMissing, warnXMissing} {
		if !hasIssue(htmlRep, archive.Issue{Path: "page.html", Kind: archive.IssueWarning, Reason: w}) {
			t.Errorf("html report lacks warning %q: %+v", w, htmlRep.Issues)
		}
	}

	mdDir := t.TempDir()
	ms := openStore(t, mdDir, testLimits())
	mdRep := importOnce(t, ms, markdownSource(root), "", testLimits(), importTime)
	if mdRep.Archived != 1 || mdRep.Partial != 1 {
		t.Fatalf("markdown report = %+v, want notes.md archived and partial", mdRep)
	}

	stored := 0
	for _, dir := range []string{htmlDir, mdDir} {
		for p, content := range archiveTree(t, dir) {
			if !strings.HasSuffix(p, archive.ContentName) {
				continue
			}
			stored++
			assertSanitized(t, p, content)
		}
	}
	if stored != 2 {
		t.Fatalf("stored content files = %d, want 2", stored)
	}
}

var allowedElements = map[string]bool{
	"html": true, "head": true, "body": true, "h1": true, "h2": true, "h3": true, "p": true, "pre": true, "code": true,
	"ul": true, "ol": true, "li": true, "table": true, "thead": true, "tbody": true, "tr": true, "th": true, "td": true,
	"blockquote": true, "details": true, "summary": true, "a": true, "img": true, "em": true, "del": true, "span": true,
	"div": true, "section": true, "article": true, "dl": true, "dt": true, "dd": true, "br": true, "hr": true,
	"strong": true, "b": true, "i": true, "u": true, "s": true, "sub": true, "sup": true, "mark": true, "small": true,
	"abbr": true, "cite": true, "q": true, "dfn": true, "kbd": true, "samp": true, "var": true, "ins": true,
	"caption": true, "colgroup": true, "col": true, "figure": true, "figcaption": true, "tfoot": true,
	"h4": true, "h5": true, "h6": true,
}

// hostileText are fragments of the malicious fixtures that must never be stored.
var hostileText = []string{
	"FORMTEXT", "IFRAMETEXT", "OBJECTTEXT", "SVGTEXT", "SVGSCRIPT", "MATHTEXT", "TPLTEXT", "NOSCRIPTTEXT",
	"SCRIPTTEXT", "STYLEMARK", "JSLINK", "ENTJS", "WSJS", "DATAURL", "alert(", "steal(", "evil.example.net",
	"file:///", "MDSCRIPTTEXT", "MDIFRAMETEXT", "MDJS", "MDONERROR", "MXSSNOSCRIPT", "MXSSTPL",
}

// assertSanitized checks one stored content file: allowed elements and attributes, safe URLs, no hostile text.
func assertSanitized(t *testing.T, name string, content string) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if n.Namespace != "" || !allowedElements[n.Data] {
				t.Errorf("%s: disallowed element <%s>", name, n.Data)
			}
			for _, a := range n.Attr {
				if strings.HasPrefix(a.Key, "on") || a.Key == "style" || (a.Key == "href" && unsafeURL(a.Val, "http", "https", "mailto")) ||
					(a.Key == "src" && unsafeURL(a.Val)) {
					t.Errorf("%s: <%s> keeps %s=%q", name, n.Data, a.Key, a.Val)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	for _, m := range hostileText {
		if strings.Contains(content, m) {
			t.Errorf("%s: contains %q", name, m)
		}
	}
}

// unsafeURL reports a protocol-relative URL or a scheme outside allowed.
func unsafeURL(raw string, allowed ...string) bool {
	s := strings.ToLower(strings.Map(func(r rune) rune {
		if r <= ' ' || r == 0x7f {
			return -1
		}
		return r
	}, raw))
	if strings.HasPrefix(s, "//") {
		return true
	}
	if i := strings.IndexAny(s, ":/?#"); i >= 0 && s[i] == ':' {
		return !slices.Contains(allowed, s[:i])
	}
	return false
}

const framesetPage = `<html><head><title>Frames</title></head><frameset><frame src="a.html"></frameset></html>`

func TestFramesetPageWithoutSelectorsFailsEmptyAndRunCompletes(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "frames.html"), framesetPage)
	writeFile(t, filepath.Join(root, fileA), smallPage)
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	src := htmlSource(t, root)
	src.Content = nil
	rep := importOnce(t, s, src, "", testLimits(), importTime)

	if rep.Status != archive.RunCompleted || rep.Failed != 1 || rep.Archived != 1 {
		t.Fatalf("report = %+v, want completed with 1 failed and 1 archived", rep)
	}
	if !hasIssue(rep, archive.Issue{Path: "frames.html", Kind: archive.IssueFailed, Reason: ReasonEmpty}) {
		t.Fatalf("issues = %+v, want frames.html failed as empty", rep.Issues)
	}
}

func TestReimportingUnchangedMarkdownIsByteIdentical(t *testing.T) {
	root := copyFixture(t, fixtureMarkdown)
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	src := markdownSource(root)

	first := importOnce(t, s, src, "", testLimits(), importTime)
	before := archiveTree(t, dir)
	second := importOnce(t, s, src, "", testLimits(), importTime.Add(time.Hour))
	after := archiveTree(t, dir)

	if first.Archived != 3 || second.Archived != 0 || second.Unchanged != 3 || second.AssetsStored != 0 {
		t.Fatalf("first = %+v, second = %+v; want 3 archived then 3 unchanged", first, second)
	}
	if len(before) == 0 || len(after) != len(before) {
		t.Fatalf("archive has %d files before and %d after", len(before), len(after))
	}
	for p, content := range before {
		if after[p] != content {
			t.Errorf("%s changed on rerun", p)
		}
	}
}
