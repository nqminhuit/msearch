package search_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"msearch/internal/config"
	"msearch/internal/index"
	"msearch/internal/search"
	"msearch/internal/sources"
	"msearch/internal/state"
)

// Titles share one word per test so a query matches only the intended hymns.
const (
	sharedWord  = "yorvane"
	bodyWord    = "quelmar"
	pagingWord  = "kellorin"
	fillerQuery = "sheet nhạc"
)

type row struct {
	ID  int64
	URL string
}

func syntheticSource(t *testing.T) config.Source {
	t.Helper()
	cfg, err := sources.LoadConfig(filepath.Join("..", "..", "config", "sources.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Sources[0]
}

func hymnAt(src config.Source, slug, title string, assets ...state.Asset) state.Hymn {
	return state.Hymn{SourceID: src.ID, URL: src.Origin + "/hymns/" + slug, Title: title, Assets: assets, ParserVersion: "asset-test"}
}

func image(origin, name string) state.Asset {
	return state.Asset{URL: origin + "/sheets/" + name + ".jpg", Label: "Ảnh", Type: "image"}
}

func pdf(origin, name string) state.Asset {
	return state.Asset{URL: origin + "/sheets/" + name + ".pdf", Label: "Bản PDF", Type: "pdf"}
}

// buildIndex stores the hymns and runs index.Build, returning the build error.
func buildIndex(t *testing.T, src config.Source, hymns ...state.Hymn) (string, error) {
	t.Helper()
	dir := t.TempDir()
	statePath, indexPath := filepath.Join(dir, "state.sqlite"), filepath.Join(dir, "search.sqlite")
	store, err := state.Open(t.Context(), statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertSource(t.Context(), state.Source{ID: src.ID, Origin: src.Origin, Enabled: true, ConfigHash: "asset-test"}); err != nil {
		t.Fatal(err)
	}
	for _, h := range hymns {
		if err := store.UpsertHymn(t.Context(), h); err != nil {
			return "", err
		}
	}
	_, err = index.Build(t.Context(), statePath, indexPath)
	return indexPath, err
}

func openIndex(t *testing.T, src config.Source, hymns ...state.Hymn) *search.Index {
	t.Helper()
	indexPath, err := buildIndex(t, src, hymns...)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := search.Open(t.Context(), indexPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	return reader
}

func search1(t *testing.T, i *search.Index, q search.Query) search.Page {
	t.Helper()
	page, err := i.Search(t.Context(), q)
	if err != nil {
		t.Fatalf("Search(%+v): %v", q, err)
	}
	return page
}

func rowsOf(page search.Page) []row {
	out := make([]row, 0, len(page.Results))
	for _, r := range page.Results {
		u := ""
		if r.Asset != nil {
			u = r.Asset.URL
		}
		out = append(out, row{r.ID, u})
	}
	return out
}

// fixtureHymns returns A (2 images and a PDF), B (one image) and C (no assets).
func fixtureHymns(src config.Source) (a, b, c state.Hymn) {
	o := src.Origin
	a = hymnAt(src, "a", sharedWord+" "+bodyWord, image(o, "a-1"), pdf(o, "a-2"), image(o, "a-3"))
	b = hymnAt(src, "b", sharedWord+" brixnoth", image(o, "b-1"))
	c = hymnAt(src, "c", sharedWord+" velthrun")
	return a, b, c
}

func TestAssetModeImagesReturnOneRowPerImage(t *testing.T) {
	src := syntheticSource(t)
	a, b, c := fixtureHymns(src)
	reader := openIndex(t, src, a, b, c)
	page := search1(t, reader, search.Query{Text: bodyWord, Assets: search.AssetImage})
	o := src.Origin
	want := []string{o + "/sheets/a-1.jpg", o + "/sheets/a-3.jpg"}
	if len(page.Results) != len(want) {
		t.Fatalf("got %d rows, want %d", len(page.Results), len(want))
	}
	for i, r := range page.Results {
		if r.Asset == nil || r.Asset.URL != want[i] {
			t.Fatalf("row %d asset = %+v, want %s", i, r.Asset, want[i])
		}
		if r.ID != page.Results[0].ID {
			t.Fatalf("row %d hymn ID = %d, want %d", i, r.ID, page.Results[0].ID)
		}
	}
}

func TestAssetModePDFOnlyReturnsPDFRows(t *testing.T) {
	src := syntheticSource(t)
	a, b, c := fixtureHymns(src)
	reader := openIndex(t, src, a, b, c)
	page := search1(t, reader, search.Query{Text: sharedWord, Assets: search.AssetPDF})
	want := src.Origin + "/sheets/a-2.pdf"
	if len(page.Results) != 1 {
		t.Fatalf("got %d rows, want only the PDF of hymn A", len(page.Results))
	}
	if got := rowsOf(page)[0].URL; got != want {
		t.Fatalf("PDF row asset = %s, want %s", got, want)
	}
}

func TestAssetModeUnionKeepsAssetOrder(t *testing.T) {
	src := syntheticSource(t)
	a, b, c := fixtureHymns(src)
	reader := openIndex(t, src, a, b, c)
	page := search1(t, reader, search.Query{Text: bodyWord, Assets: search.AssetImage | search.AssetPDF})
	o := src.Origin
	want := []string{o + "/sheets/a-1.jpg", o + "/sheets/a-2.pdf", o + "/sheets/a-3.jpg"}
	got := rowsOf(page)
	if len(got) != len(want) {
		t.Fatalf("got %d rows, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].URL != want[i] || got[i].ID != got[0].ID {
			t.Fatalf("row %d = %+v, want asset %s of one hymn", i, got[i], want[i])
		}
	}
}

func TestAssetModePagesOverAssetRows(t *testing.T) {
	src := syntheticSource(t)
	titles := []string{"Kellorin One", "Kellorin Two", "Kellorin Three"}
	hymns := make([]state.Hymn, 0, len(titles))
	for h, title := range titles {
		var assets []state.Asset
		for i := range 8 {
			assets = append(assets, image(src.Origin, fmt.Sprintf("p%d-%d", h, i)))
		}
		hymns = append(hymns, hymnAt(src, fmt.Sprintf("p%d", h), title, assets...))
	}
	reader := openIndex(t, src, hymns...)
	q := search.Query{Text: pagingWord, Assets: search.AssetImage}
	first := search1(t, reader, q)
	if len(first.Results) != search.PageSize || !first.HasNext {
		t.Fatalf("page 1: %d rows, HasNext=%v; want %d rows and HasNext", len(first.Results), first.HasNext, search.PageSize)
	}
	q.Page = 2
	second := search1(t, reader, q)
	if len(second.Results) != 4 || second.HasNext {
		t.Fatalf("page 2: %d rows, HasNext=%v; want 4 rows and no next", len(second.Results), second.HasNext)
	}
	all := append(rowsOf(first), rowsOf(second)...)
	seen := map[string]bool{}
	for _, r := range all {
		if seen[r.URL] {
			t.Fatalf("asset %s appears twice across pages", r.URL)
		}
		seen[r.URL] = true
	}
	// Equal bm25 scores fall back to hymn ID, then asset order.
	for i := 1; i < len(all); i++ {
		if all[i].ID < all[i-1].ID {
			t.Fatalf("row %d hymn ID %d precedes %d", i, all[i].ID, all[i-1].ID)
		}
	}
	groups := map[int64]int{}
	for _, r := range all {
		groups[r.ID]++
	}
	if len(groups) != 3 {
		t.Fatalf("rows span %d hymns, want 3", len(groups))
	}
	q.Page = 51
	if _, err := reader.Search(t.Context(), q); !errors.Is(err, search.ErrInvalidPage) {
		t.Fatalf("page 51 error = %v, want ErrInvalidPage", err)
	}
}

func TestAssetModeFillerTokens(t *testing.T) {
	src := syntheticSource(t)
	a, b, c := fixtureHymns(src)
	reader := openIndex(t, src, a, b, c)
	plain := rowsOf(search1(t, reader, search.Query{Text: bodyWord, Assets: search.AssetImage}))
	withFillers := rowsOf(search1(t, reader, search.Query{Text: bodyWord + " " + fillerQuery, Assets: search.AssetImage}))
	if len(plain) == 0 || !reflect.DeepEqual(withFillers, plain) {
		t.Fatalf("query with fillers = %v, want %v", withFillers, plain)
	}
	plainPDF := rowsOf(search1(t, reader, search.Query{Text: bodyWord, Assets: search.AssetPDF}))
	withPDF := rowsOf(search1(t, reader, search.Query{Text: bodyWord + " pdf", Assets: search.AssetPDF}))
	if len(plainPDF) == 0 || !reflect.DeepEqual(withPDF, plainPDF) {
		t.Fatalf("query with pdf = %v, want %v", withPDF, plainPDF)
	}
	if _, err := reader.Search(t.Context(), search.Query{Text: fillerQuery, Assets: search.AssetImage}); err != nil {
		t.Fatalf("all-filler query: %v", err)
	}
}

func TestAssetModeTokenLimitCountsAfterFillers(t *testing.T) {
	src := syntheticSource(t)
	a, b, c := fixtureHymns(src)
	reader := openIndex(t, src, a, b, c)
	twelve := "alpha bravo charlie delta echo foxtrot golf hotel india juliet kilo lima"
	if _, err := reader.Search(t.Context(), search.Query{Text: twelve + " " + fillerQuery, Assets: search.AssetImage}); err != nil {
		t.Fatalf("12 words plus fillers: %v", err)
	}
	thirteen := twelve + " mike"
	if _, err := reader.Search(t.Context(), search.Query{Text: thirteen, Assets: search.AssetImage}); !errors.Is(err, search.ErrInvalidQuery) {
		t.Fatalf("13 words error = %v, want ErrInvalidQuery", err)
	}
}

func TestPageModeKeepsPDFToken(t *testing.T) {
	src := syntheticSource(t)
	a, b, c := fixtureHymns(src)
	reader := openIndex(t, src, a, b, c)
	page := search1(t, reader, search.Query{Text: bodyWord + " pdf"})
	if len(page.Results) != 0 {
		t.Fatalf("page mode returned %d rows for a query with pdf, want 0", len(page.Results))
	}
	asset := search1(t, reader, search.Query{Text: bodyWord + " pdf", Assets: search.AssetPDF})
	if len(asset.Results) == 0 {
		t.Fatal("asset mode returned no rows for the same query")
	}
}

func TestAssetModeRejectsCrossOriginAsset(t *testing.T) {
	src := syntheticSource(t)
	bad := hymnAt(src, "bad", sharedWord+" hostile", state.Asset{URL: "https://evil.example/x.pdf", Label: "x", Type: "pdf"})
	// The state store rejects the cross-origin asset on write, before index.Build runs.
	if _, err := buildIndex(t, src, bad); err == nil || !strings.Contains(err.Error(), "not on the source origin") {
		t.Fatalf("buildIndex error = %v, want the asset rejected as off-origin", err)
	}
}

const (
	driveSourceID = "drive-text-src"
	driveOrigin   = "https://text.example"
	driveHost     = "https://drive.google.com"
	driveWord     = "vaelondre"
)

// openTextIndex is openIndex for a text-mode source with allowlisted asset hosts.
func openTextIndex(t *testing.T, src config.Source, hosts []string, hymns ...state.Hymn) *search.Index {
	t.Helper()
	dir := t.TempDir()
	statePath, indexPath := filepath.Join(dir, "state.sqlite"), filepath.Join(dir, "search.sqlite")
	store, err := state.Open(t.Context(), statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertSource(t.Context(), state.Source{ID: src.ID, Origin: src.Origin, Enabled: true, ConfigHash: "asset-test",
		LyricMode: config.LyricModeText, AssetHosts: hosts}); err != nil {
		t.Fatal(err)
	}
	for _, h := range hymns {
		if err := store.UpsertHymn(t.Context(), h); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := index.Build(t.Context(), statePath, indexPath); err != nil {
		t.Fatal(err)
	}
	reader, err := search.Open(t.Context(), indexPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	return reader
}

func TestAssetModeAllowsAllowlistedDriveHost(t *testing.T) {
	src := config.Source{ID: driveSourceID, Origin: driveOrigin}
	driveURL := driveHost + "/uc?export=download&id=Dv7Qz1"
	imageURL := driveOrigin + "/sheets/x.jpg"
	hymn := state.Hymn{SourceID: src.ID, URL: driveOrigin + "/hymns/drive-song", Title: driveWord + " bản Drive", ParserVersion: "asset-test",
		Assets: []state.Asset{{URL: driveURL, Label: "Bản Drive", Type: "pdf"}, {URL: imageURL, Label: "Ảnh", Type: "image"}}}
	reader := openTextIndex(t, src, []string{driveHost}, hymn)

	pdfs := rowsOf(search1(t, reader, search.Query{Text: driveWord, Assets: search.AssetPDF}))
	if len(pdfs) != 1 || pdfs[0].URL != driveURL {
		t.Fatalf("PDF rows = %v, want only %s", pdfs, driveURL)
	}
	images := rowsOf(search1(t, reader, search.Query{Text: driveWord, Assets: search.AssetImage}))
	if len(images) != 1 || images[0].URL != imageURL {
		t.Fatalf("image rows = %v, want only %s", images, imageURL)
	}
	both := rowsOf(search1(t, reader, search.Query{Text: driveWord, Assets: search.AssetImage | search.AssetPDF}))
	want := []string{driveURL, imageURL}
	if len(both) != len(want) {
		t.Fatalf("union rows = %v, want %v", both, want)
	}
	for i := range want {
		if both[i].URL != want[i] {
			t.Fatalf("union row %d = %s, want %s", i, both[i].URL, want[i])
		}
	}
}
