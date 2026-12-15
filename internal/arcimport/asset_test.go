package arcimport

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"msearch/internal/archive"
	"msearch/internal/config"
)

const (
	warnMissingGone     = "image missing: images/gone.png"
	warnUnsupportedFake = "image unsupported type: images/fake.png"
	warnDataUnsupported = "image unsupported type: data image"
	warnDataBadURL      = "image bad url: data image"
	warnDataTooLarge    = "image too large: data image"
	warnPicMissing      = "image missing: pic.png"
	warnXMissing        = "image missing: x"
	pathDiagram         = "images/diagram.png"
	pathPhoto           = "images/photo.jpg"
	pathLargeWebP       = "images/large.webp"
	assetPrefixDir      = "assets/"
	pageBody            = "<p>Synthetic text.</p>"
)

var pngMagic = []byte("\x89PNG\r\n\x1a\n")

// pngImage encodes a tiny solid PNG whose bytes depend on shade.
func pngImage(t *testing.T, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for i := range img.Pix {
		img.Pix[i] = shade
	}
	img.Set(0, 0, color.RGBA{R: shade, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// paddedAsset returns size bytes starting with magic, so only the sniffed type and the size matter.
func paddedAsset(magic []byte, size int) []byte {
	data := make([]byte, size)
	copy(data, magic)
	return data
}

// page wraps body in a document with a title and a main element.
func page(body string) string {
	return `<html><head><title>Asset Page</title></head><body><main>` + body + pageBody + `</main></body></html>`
}

func rawSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fixtureBytes reads an image from the shared HTML fixture.
func fixtureBytes(t *testing.T, rel string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixtureHTML, rel))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// assetURLOf is the archive URL of an image with these bytes.
func assetURLOf(data []byte) string {
	return archive.AssetURLPrefix + rawSHA(data)
}

// assetKeys lists the stored asset files, staged ones included.
func assetKeys(t *testing.T, dir string) []string {
	t.Helper()
	var keys []string
	for k := range archiveTree(t, dir) {
		if strings.HasPrefix(k, assetPrefixDir) {
			keys = append(keys, k)
		}
	}
	return keys
}

// runImport imports root as an HTML source into a fresh archive and returns the report and archive directory.
func runImport(t *testing.T, root string, limits config.ArchiveLimits) (archive.RunReport, string) {
	t.Helper()
	dir := t.TempDir()
	s := openStore(t, dir, limits)
	return importOnce(t, s, htmlSource(t, root), "", limits, importTime), dir
}

// writeIndex writes index.html under root with the page body.
func writeIndex(t *testing.T, root, body string) {
	t.Helper()
	writeFile(t, filepath.Join(root, fileIndex), page(body))
}

func TestHTMLImportStoresEachImageOnceAndRerunsReuseIt(t *testing.T) {
	root := copyFixture(t, fixtureHTML)
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	src := htmlSource(t, root)

	first := importOnce(t, s, src, "", testLimits(), importTime)
	wantBytes := int64(len(fixtureBytes(t, "images/diagram.png")) + len(fixtureBytes(t, "images/photo.jpg")) +
		len(fixtureBytes(t, "images/large.webp")))
	if first.AssetsStored != 3 || first.AssetBytesStored != wantBytes || first.AssetsReused != 0 {
		t.Fatalf("first run assets = stored %d (%d bytes) reused %d, want 3 (%d bytes) reused 0",
			first.AssetsStored, first.AssetBytesStored, first.AssetsReused, wantBytes)
	}
	if n := len(assetKeys(t, dir)); n != 3 {
		t.Fatalf("asset files = %d, want 3", n)
	}
	before := archiveTree(t, dir)

	second := importOnce(t, s, src, "", testLimits(), importTime.Add(time.Hour))
	if second.AssetsStored != 0 || second.AssetBytesStored != 0 || second.AssetsReused != 3 {
		t.Fatalf("rerun assets = stored %d (%d bytes) reused %d, want 0 (0 bytes) reused 3",
			second.AssetsStored, second.AssetBytesStored, second.AssetsReused)
	}
	if n := len(assetKeys(t, dir)); n != 3 {
		t.Fatalf("asset files after rerun = %d, want 3", n)
	}
	for p, content := range before {
		if got, ok := archiveTree(t, dir)[p]; !ok || got != content {
			t.Errorf("%s changed on rerun", p)
		}
	}
}

func TestSharedImageIsStoredOnceAcrossDocumentsAndSources(t *testing.T) {
	htmlRoot, mdRoot := copyFixture(t, fixtureHTML), copyFixture(t, fixtureMarkdown)
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	importOnce(t, s, htmlSource(t, htmlRoot), "", testLimits(), importTime)
	md := importOnce(t, s, markdownSource(mdRoot), "", testLimits(), importTime)

	if md.AssetsStored != 0 || md.AssetsReused != 1 {
		t.Fatalf("markdown assets = stored %d reused %d, want 0 and 1 reused", md.AssetsStored, md.AssetsReused)
	}
	if n := len(assetKeys(t, dir)); n != 3 {
		t.Fatalf("asset files = %d, want 3 with the diagram shared", n)
	}
	url := assetURLOf(fixtureBytes(t, pathDiagram))
	for _, key := range []string{fileIndex, fileSetup} {
		if _, content := readContent(t, dir, key); !strings.Contains(content, url) {
			t.Errorf("%s does not reference %s", key, url)
		}
	}
	if _, content := readContent(t, dir, "README.md"); !strings.Contains(content, url) {
		t.Errorf("README.md does not reference %s", url)
	}
}

func TestMissingImageLeavesDocumentPartialAndOthersRewritten(t *testing.T) {
	root := copyFixture(t, fixtureHTML)
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	rep := importOnce(t, s, htmlSource(t, root), "", testLimits(), importTime)

	if !hasIssue(rep, archive.Issue{Path: fileIndex, Kind: archive.IssueWarning, Reason: warnMissingGone}) {
		t.Fatalf("issues = %+v, want the missing image warning", rep.Issues)
	}
	meta, content := readContent(t, dir, fileIndex)
	if meta.Status != archive.StatusPartial {
		t.Fatalf("status = %q, want partial", meta.Status)
	}
	for _, p := range []string{pathDiagram, pathPhoto, pathLargeWebP} {
		if !strings.Contains(content, assetURLOf(fixtureBytes(t, p))) {
			t.Errorf("index.html lacks the rewritten %s", p)
		}
	}
	if strings.Contains(content, "gone.png") {
		t.Fatalf("index.html keeps the missing image path:\n%s", content)
	}
}

func TestImagePathsResolveRelativeToTheDocument(t *testing.T) {
	root := t.TempDir()
	top, spaced := pngImage(t, 1), pngImage(t, 2)
	writeFile(t, filepath.Join(root, "top.png"), string(top))
	writeFile(t, filepath.Join(root, "my pic.png"), string(spaced))
	writeFile(t, filepath.Join(root, "sub", fileIndex), page(
		`<img src="../top.png"><img src="/top.png?v=1"><img src="/my%20pic.png">`))

	rep, dir := runImport(t, root, testLimits())
	if rep.Archived != 1 || rep.AssetsStored != 2 {
		t.Fatalf("report = %+v, want the page archived with 2 assets stored", rep)
	}
	_, content := readContent(t, dir, "sub/index.html")
	for _, data := range [][]byte{top, spaced} {
		if !strings.Contains(content, assetURLOf(data)) {
			t.Errorf("page lacks %s", assetURLOf(data))
		}
	}
}

func TestImagePathsOutsideRootOrEmptyAreDropped(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "sub", fileIndex), page(`<img src="../../outside.png"><img src="?v=1">`))
	writeIndex(t, root, `<img src=".">`)

	rep, dir := runImport(t, root, testLimits())
	for _, want := range []archive.Issue{
		{Path: "sub/index.html", Kind: archive.IssueWarning, Reason: "image outside root: ../../outside.png"},
		{Path: "sub/index.html", Kind: archive.IssueWarning, Reason: "image bad url: ?v=1"},
		{Path: fileIndex, Kind: archive.IssueWarning, Reason: "image bad url: ."},
	} {
		if !hasIssue(rep, want) {
			t.Errorf("issues = %+v, want %+v", rep.Issues, want)
		}
	}
	if n := len(assetKeys(t, dir)); n != 0 || rep.AssetsStored != 0 {
		t.Fatalf("assets stored = %d (files %d), want none", rep.AssetsStored, n)
	}
}

func TestHiddenImagePathIsDropped(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".hidden", "a.png"), string(pngImage(t, 3)))
	writeIndex(t, root, `<img src=".hidden/a.png">`)

	rep, dir := runImport(t, root, testLimits())
	if !hasIssue(rep, archive.Issue{Path: fileIndex, Kind: archive.IssueWarning, Reason: "image hidden: .hidden/a.png"}) {
		t.Fatalf("issues = %+v, want the hidden path warning", rep.Issues)
	}
	if n := len(assetKeys(t, dir)); n != 0 {
		t.Fatalf("asset files = %d, want none", n)
	}
}

func TestSpecialImageFilesAreDropped(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(outside, "out.png"), string(pngImage(t, 4)))
	writeFile(t, filepath.Join(outside, "pic.png"), string(pngImage(t, 5)))
	writeFile(t, filepath.Join(root, "real.png"), string(pngImage(t, 6)))
	mustSymlink(t, filepath.Join(outside, "out.png"), filepath.Join(root, "link-out.png"))
	mustSymlink(t, filepath.Join(root, "real.png"), filepath.Join(root, "link-in.png"))
	mustSymlink(t, outside, filepath.Join(root, "linkdir"))
	if err := syscall.Mkfifo(filepath.Join(root, "pipe.png"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "adir.png"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeIndex(t, root, `<img src="link-out.png"><img src="link-in.png"><img src="linkdir/pic.png">`+
		`<img src="pipe.png"><img src="adir.png">`)

	rep, dir := runImport(t, root, testLimits())
	for _, reason := range []string{
		"image symlink: link-out.png", "image symlink: link-in.png", "image symlink: linkdir/pic.png",
		"image not regular: pipe.png", "image not regular: adir.png",
	} {
		if !hasIssue(rep, archive.Issue{Path: fileIndex, Kind: archive.IssueWarning, Reason: reason}) {
			t.Errorf("issues = %+v, want %q", rep.Issues, reason)
		}
	}
	if n := len(assetKeys(t, dir)); n != 0 || rep.AssetsStored != 0 {
		t.Fatalf("assets stored = %d (files %d), want none", rep.AssetsStored, n)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestOversizedImageIsDroppedAndDocumentStaysPartial(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "big.png"), string(paddedAsset(pngMagic, 8192)))
	writeIndex(t, root, `<img src="big.png">`)
	limits := testLimits()
	limits.MaxAssetBytes = 4096

	rep, dir := runImport(t, root, limits)
	if rep.Archived != 1 || rep.Partial != 1 || rep.AssetsStored != 0 {
		t.Fatalf("report = %+v, want the page archived partial with no asset", rep)
	}
	if !hasIssue(rep, archive.Issue{Path: fileIndex, Kind: archive.IssueWarning, Reason: "image too large: big.png"}) {
		t.Fatalf("issues = %+v, want the too large warning", rep.Issues)
	}
	if meta, _ := readContent(t, dir, fileIndex); meta.Status != archive.StatusPartial {
		t.Fatalf("status = %q, want partial", meta.Status)
	}
}

func TestQuotaRefusesAssetAndStopsRun(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, fileA), smallPage)
	dir := t.TempDir()
	s := openStore(t, dir, testLimits())
	importOnce(t, s, htmlSource(t, root), "", testLimits(), importTime)
	_, firstContent := readContent(t, dir, fileA)
	usage := s.Usage()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	writeIndex(t, root, `<img src="pic.png">`)
	writeFile(t, filepath.Join(root, "pic.png"), string(paddedAsset(pngMagic, 2048)))
	limits := testLimits()
	limits.MaxTotalBytes = usage + 1024
	s = openStore(t, dir, limits)
	rep := importOnce(t, s, htmlSource(t, root), "", limits, importTime.Add(time.Hour))

	if rep.Status != archive.RunStopped || !strings.Contains(rep.Error, "archive budget exceeded") {
		t.Fatalf("report status = %q, error = %q; want stopped for the budget", rep.Status, rep.Error)
	}
	assertNotArchived(t, dir, fileIndex)
	if n := len(assetKeys(t, dir)); n != 0 {
		t.Fatalf("asset files after the refused write = %d, want none, not even a staged file", n)
	}
	if _, content := readContent(t, dir, fileA); content != firstContent {
		t.Fatal("the earlier document changed during the stopped run")
	}
}

func TestUnsupportedImageDisguisedAsPNGIsDropped(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "disguised.png"), `<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"></svg>`)
	writeIndex(t, root, `<img src="disguised.png">`)

	rep, dir := runImport(t, root, testLimits())
	if !hasIssue(rep, archive.Issue{Path: fileIndex, Kind: archive.IssueWarning, Reason: "image unsupported type: disguised.png"}) {
		t.Fatalf("issues = %+v, want the unsupported type warning", rep.Issues)
	}
	if n := len(assetKeys(t, dir)); n != 0 {
		t.Fatalf("asset files = %d, want none", n)
	}
}

// importDataImage imports one page whose body holds a data: image and returns the report and archive directory.
func importDataImage(t *testing.T, body string, limits config.ArchiveLimits, extra ...string) (archive.RunReport, string) {
	t.Helper()
	root := t.TempDir()
	for _, name := range extra {
		writeFile(t, filepath.Join(root, name), string(pngImage(t, 7)))
	}
	writeIndex(t, root, body)
	return runImport(t, root, limits)
}

func TestBase64DataURIImageBecomesAsset(t *testing.T) {
	data := pngImage(t, 20)
	uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
	rep, dir := importDataImage(t, `<img src="`+uri+`">`, testLimits())

	if rep.AssetsStored != 1 || rep.AssetBytesStored != int64(len(data)) || rep.Partial != 0 {
		t.Fatalf("report = %+v, want one asset of %d bytes and no warnings", rep, len(data))
	}
	_, content := readContent(t, dir, fileIndex)
	if !strings.Contains(content, assetURLOf(data)) || strings.Contains(content, "data:") {
		t.Fatalf("page = %q, want the data image rewritten to its asset", content)
	}
}

func TestPercentEncodedDataURIImageBecomesAsset(t *testing.T) {
	data := pngImage(t, 21)
	var enc strings.Builder
	for _, b := range data {
		fmt.Fprintf(&enc, "%%%02X", b)
	}
	rep, dir := importDataImage(t, `<img src="data:image/png,`+enc.String()+`">`, testLimits())

	if rep.AssetsStored != 1 || rep.Partial != 0 {
		t.Fatalf("report = %+v, want one stored asset and no warnings", rep)
	}
	if _, content := readContent(t, dir, fileIndex); !strings.Contains(content, assetURLOf(data)) {
		t.Fatalf("page lacks %s", assetURLOf(data))
	}
}

func TestDataURIWithSameBytesAsFileSharesAsset(t *testing.T) {
	data := pngImage(t, 7)
	uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
	rep, dir := importDataImage(t, `<img src="pic.png"><img src="`+uri+`">`, testLimits(), "pic.png")

	if rep.AssetsStored != 1 || rep.AssetsReused != 1 {
		t.Fatalf("assets = stored %d reused %d, want 1 stored and 1 reused", rep.AssetsStored, rep.AssetsReused)
	}
	if n := len(assetKeys(t, dir)); n != 1 {
		t.Fatalf("asset files = %d, want one shared asset", n)
	}
	if _, content := readContent(t, dir, fileIndex); strings.Count(content, assetURLOf(data)) != 2 {
		t.Fatalf("page does not reference the shared asset twice: %q", content)
	}
}

func TestBadDataURIImagesWarnWithoutStoring(t *testing.T) {
	smallLimits := testLimits()
	smallLimits.MaxAssetBytes = 1024
	cases := []struct {
		name, body string
		limits     config.ArchiveLimits
		want       string
	}{
		{"invalid base64", `<img src="data:image/png;base64,!!!notbase64!!!">`, testLimits(), warnDataBadURL},
		{"oversized payload", `<img src="data:image/png;base64,` + strings.Repeat("A", 2048) + `">`, smallLimits, warnDataTooLarge},
		{"oversized invalid payload", `<img src="data:image/png;base64,` + strings.Repeat("!", 2048) + `">`, smallLimits, warnDataTooLarge},
		{"unsupported type", `<img src="data:image/png;base64,AAAA">`, testLimits(), warnDataUnsupported},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rep, dir := importDataImage(t, c.body, c.limits)
			if !hasIssue(rep, archive.Issue{Path: fileIndex, Kind: archive.IssueWarning, Reason: c.want}) {
				t.Fatalf("issues = %+v, want %q", rep.Issues, c.want)
			}
			if rep.AssetsStored != 0 || len(assetKeys(t, dir)) != 0 {
				t.Fatalf("assets stored = %d, want none", rep.AssetsStored)
			}
		})
	}
}

// missingReason imports a page whose only image is src and returns the reason of its missing-image warning.
func missingReason(t *testing.T, src string) string {
	t.Helper()
	root := t.TempDir()
	writeIndex(t, root, `<img src="`+src+`">`)
	rep, _ := runImport(t, root, testLimits())
	for _, is := range rep.Issues {
		if is.Path == fileIndex && is.Kind == archive.IssueWarning && strings.HasPrefix(is.Reason, "image missing: ") {
			return is.Reason
		}
	}
	t.Fatalf("issues = %+v, want an image missing warning", rep.Issues)
	return ""
}

func TestImageLabelsWithControlCharactersAreQuoted(t *testing.T) {
	cases := []struct{ name, src, label string }{
		{"newline", "a%0Ab.png", "a\nb.png"},
		{"escape sequence", "%1b[31mred.png", "\x1b[31mred.png"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reason := missingReason(t, c.src)
			if want := "image missing: " + strconv.Quote(c.label); reason != want {
				t.Fatalf("reason = %q, want %q", reason, want)
			}
			if strings.ContainsAny(reason, "\n\x1b") {
				t.Fatalf("reason %q keeps a raw control character", reason)
			}
		})
	}
}

func TestLongImageLabelIsCappedOnRuneBoundary(t *testing.T) {
	const suffix = "…"
	// Components stay under the file name limit, so the image is reported missing, not unreadable.
	t.Run("ascii", func(t *testing.T) {
		reason := missingReason(t, strings.Repeat("x/", 150)+"x.png")
		if want := "image missing: " + strings.Repeat("x/", 100) + suffix; reason != want {
			t.Fatalf("reason = %q, want the 200-byte label and an ellipsis", reason)
		}
	})
	t.Run("multibyte", func(t *testing.T) {
		// The 200-byte cut lands inside a two-byte rune, so the label backs up to 199 bytes.
		reason := missingReason(t, "a"+strings.Repeat("é/", 150)+"x.png")
		if want := "image missing: a" + strings.Repeat("é/", 66) + suffix; reason != want {
			t.Fatalf("reason = %q, want the label cut on a rune boundary", reason)
		}
		if !utf8.ValidString(reason) {
			t.Fatalf("reason %q is not valid UTF-8", reason)
		}
	})
}
