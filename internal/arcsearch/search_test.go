package arcsearch

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"msearch/internal/archive"
	"msearch/internal/config"
)

const (
	testSourceID     = "synthetic-docs"
	testVersion      = "v1"
	testVersionTwo   = "v2"
	testLicense      = "CC-BY-4.0"
	testAttribution  = "Synthetic contributors"
	testArchivesDir  = "archives"
	testSourceAlpha  = "alpha"
	testSourceBeta   = "beta"
	readerPrefix     = "/archive/doc/"
	pageWord         = "pagination"
	testBody         = "<p>text</p>"
	sharedHTML       = "<p>shared phrase</p>"
	sharedPhrase     = "shared phrase"
	titleSharedOne   = "Shared one"
	titleSharedTwo   = "Shared two"
	titleSharedThree = "Shared three"
)

var testFetchedAt = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)

// testDoc is one invented archive document.
type testDoc struct {
	collection, source, version, key, title, html string
}

// doc returns a document in the given collection, source and version.
func doc(collection, source, version, key, title, html string) testDoc {
	return testDoc{collection, source, version, key, title, html}
}

// tdoc returns a document in docs/synthetic-docs version v1.
func tdoc(key, title, html string) testDoc {
	return doc(config.CollectionDocs, testSourceID, testVersion, key, title, html)
}

func testLimits() config.ArchiveLimits {
	return config.ArchiveLimits{MaxTotalBytes: 1 << 30, MaxResponseBytes: 1 << 20, MaxAssetBytes: 1 << 20, MinFreeDiskBytes: 1 << 20}
}

func writeDoc(t testing.TB, store *archive.Store, d testDoc) {
	t.Helper()
	m := archive.Metadata{Collection: d.collection, SourceID: d.source, Version: d.version, SourceDocumentID: d.key,
		Title: d.title, Status: archive.StatusComplete, FetchedAt: testFetchedAt, License: testLicense,
		Attribution: testAttribution}
	m.ID = archive.DocumentID(d.collection, d.source, d.version, d.key)
	if _, err := store.WriteDocument(t.Context(), m, []byte(d.html)); err != nil {
		t.Fatalf("WriteDocument %s: %v", d.key, err)
	}
}

// makeArchive writes docs into a new archive directory and releases its writer lock.
func makeArchive(t testing.TB, docs ...testDoc) string {
	t.Helper()
	dir := t.TempDir()
	store, err := archive.Open(t.Context(), dir, testLimits())
	if err != nil {
		t.Fatalf("archive.Open: %v", err)
	}
	for _, d := range docs {
		writeDoc(t, store, d)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("archive Close: %v", err)
	}
	return dir
}

func buildIndex(t testing.TB, dir string) string {
	t.Helper()
	out := filepath.Join(dir, archive.SnapshotName)
	if _, err := Build(t.Context(), dir, out); err != nil {
		t.Fatalf("Build: %v", err)
	}
	return out
}

func openIndex(t testing.TB, path string) *Index {
	t.Helper()
	idx, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	return idx
}

// indexArchive builds an index over docs and opens it.
func indexArchive(t testing.TB, docs ...testDoc) *Index {
	t.Helper()
	return openIndex(t, buildIndex(t, makeArchive(t, docs...)))
}

func search(t testing.TB, idx *Index, q Query) Page {
	t.Helper()
	page, err := idx.Search(t.Context(), q)
	if err != nil {
		t.Fatalf("Search(%+v): %v", q, err)
	}
	return page
}

func titles(p Page) []string {
	out := make([]string, 0, len(p.Results))
	for _, r := range p.Results {
		out = append(out, r.Title)
	}
	return out
}

func snippetText(r Result) string {
	var b strings.Builder
	for _, part := range r.Snippet {
		b.WriteString(part.Text)
	}
	return b.String()
}

func TestSearchPunctuationTable(t *testing.T) {
	idx := indexArchive(t,
		tdoc("ctx-target", "Cancellation", "<pre>ctx, cancel := context.WithCancel(parent)</pre>"),
		tdoc("ctx-prose", "Context notes", "<p>the context is with a cancel</p>"),
		tdoc("cme-target", "Iteration errors", "<p>throws java.util.ConcurrentModificationException</p>"),
		tdoc("cme-prose", "Loop advice", "<p>concurrent modification happens in loops</p>"),
		tdoc("mod-target", "Module file", "<p>edit the go.mod file</p>"),
		tdoc("mod-prose", "Shop trip", "<p>go to the mod shop</p>"),
		tdoc("reset-target", "Undo changes", "<pre>git reset --hard HEAD</pre>"),
		tdoc("reset-prose", "Disk notes", "<p>reset the git hard drive</p>"),
		tdoc("cpp-target", "Generics", "<p>templates in C++</p>"),
		tdoc("cpp-prose", "Language facts", "<p>C is old. C is small. C has pointers. C is fast.</p>"),
	)
	cases := []struct {
		query, target, distractor string
		present                   bool
	}{
		{"context.WithCancel", "Cancellation", "Context notes", false},
		{"ConcurrentModificationException", "Iteration errors", "Loop advice", false},
		{"go.mod", "Module file", "Shop trip", false},
		{"git reset --hard", "Undo changes", "Disk notes", true},
		{"C++", "Generics", "Language facts", true},
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			got := titles(search(t, idx, Query{Text: c.query}))
			if len(got) == 0 || got[0] != c.target {
				t.Fatalf("results = %q, want %q first", got, c.target)
			}
			pos := slices.Index(got, c.distractor)
			if !c.present && pos >= 0 {
				t.Fatalf("results = %q include %q, want it absent", got, c.distractor)
			}
			if c.present && pos < 1 {
				t.Fatalf("results = %q: %q missing or not ranked below %q", got, c.distractor, c.target)
			}
		})
	}
}

func TestSearchTitleOutranksBody(t *testing.T) {
	idx := indexArchive(t,
		tdoc("body-doc", "Notes", "<p>widget tuning widget tuning widget tuning</p>"),
		tdoc("title-doc", "Widget Tuning", "<p>general remarks</p>"),
	)
	got := titles(search(t, idx, Query{Text: "widget tuning"}))
	if len(got) != 2 || got[0] != "Widget Tuning" {
		t.Fatalf("results = %q, want Widget Tuning first", got)
	}
}

func TestSearchHeadingsAndCodeAreSearchable(t *testing.T) {
	idx := indexArchive(t,
		tdoc("headed", "Plain title", "<h2>Quillwork guide</h2><pre>frobnicate()</pre>"),
		tdoc("other", "Other", "<p>unrelated words</p>"),
	)
	for _, word := range []string{"Quillwork", "frobnicate"} {
		got := titles(search(t, idx, Query{Text: word}))
		if len(got) != 1 || got[0] != "Plain title" {
			t.Fatalf("Search(%q) = %q, want only Plain title", word, got)
		}
	}
}

func TestSearchFilters(t *testing.T) {
	idx := indexArchive(t,
		doc(config.CollectionDocs, testSourceAlpha, testVersion, "a1", titleSharedOne, sharedHTML),
		doc(config.CollectionDocs, testSourceAlpha, testVersionTwo, "a2", titleSharedTwo, sharedHTML),
		doc(config.CollectionNotes, testSourceBeta, testVersion, "b1", titleSharedThree, sharedHTML),
	)
	cases := []struct {
		name string
		q    Query
		want []string
	}{
		{"unfiltered", Query{}, []string{titleSharedOne, titleSharedTwo, titleSharedThree}},
		{"collection docs", Query{Collection: config.CollectionDocs}, []string{titleSharedOne, titleSharedTwo}},
		{"collection notes", Query{Collection: config.CollectionNotes}, []string{titleSharedThree}},
		{"source alpha", Query{Source: testSourceAlpha}, []string{titleSharedOne, titleSharedTwo}},
		{"source beta", Query{Source: testSourceBeta}, []string{titleSharedThree}},
		{"version v1", Query{Version: testVersion}, []string{titleSharedOne, titleSharedThree}},
		{"version v2", Query{Version: testVersionTwo}, []string{titleSharedTwo}},
		{"version isolated by source", Query{Source: testSourceAlpha, Version: testVersionTwo}, []string{titleSharedTwo}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q := c.q
			q.Text = sharedPhrase
			got := titles(search(t, idx, q))
			slices.Sort(got)
			want := slices.Clone(c.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("results = %q, want %q", got, want)
			}
		})
	}
}

func TestSearchPagination(t *testing.T) {
	var docs []testDoc
	for i := range 45 {
		docs = append(docs, tdoc(fmt.Sprintf("page-%02d", i), fmt.Sprintf("Paged %02d", i), "<p>"+pageWord+" sentinel</p>"))
	}
	idx := indexArchive(t, docs...)
	first := search(t, idx, Query{Text: pageWord, Page: 1})
	second := search(t, idx, Query{Text: pageWord, Page: 2})
	third := search(t, idx, Query{Text: pageWord, Page: 3})
	if len(first.Results) != 20 || !first.HasNext || first.Page != 1 {
		t.Fatalf("page 1 = %d results, HasNext %t, Page %d", len(first.Results), first.HasNext, first.Page)
	}
	if len(second.Results) != 20 || !second.HasNext {
		t.Fatalf("page 2 = %d results, HasNext %t", len(second.Results), second.HasNext)
	}
	if len(third.Results) != 5 || third.HasNext {
		t.Fatalf("page 3 = %d results, HasNext %t, want 5 and false", len(third.Results), third.HasNext)
	}
	seen := map[string]bool{}
	for _, p := range []Page{first, second, third} {
		for _, r := range p.Results {
			seen[r.ID] = true
		}
	}
	if len(seen) != 45 {
		t.Fatalf("pages hold %d distinct documents, want 45", len(seen))
	}
	defaulted := search(t, idx, Query{Text: pageWord})
	if !reflect.DeepEqual(titles(defaulted), titles(first)) || defaulted.Page != 1 {
		t.Fatalf("page 0 = %q (Page %d), want page 1", titles(defaulted), defaulted.Page)
	}
	if _, err := idx.Search(t.Context(), Query{Text: pageWord, Page: 51}); !errors.Is(err, ErrInvalidPage) {
		t.Fatalf("page 51 error = %v, want ErrInvalidPage", err)
	}
}

func TestSearchLimitsRejectInvalidQueries(t *testing.T) {
	idx := indexArchive(t, tdoc("limits", "Limits", "<p>alpha</p>"))
	cases := []struct {
		name    string
		text    string
		wantErr error
	}{
		{"500 runes", strings.Repeat("a", 500), nil},
		{"501 runes", strings.Repeat("a", 501), ErrInvalidQuery},
		{"32 words", strings.Repeat("alpha ", 32), nil},
		{"33 words", strings.Repeat("alpha ", 33), ErrInvalidQuery},
		{"empty", "", ErrInvalidQuery},
		{"spaces only", "   ", ErrInvalidQuery},
		{"punctuation only", "++ --", ErrInvalidQuery},
		{"invalid utf-8", "\xff", ErrInvalidQuery},
		{"nul byte", "alpha\x00", ErrInvalidQuery},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := idx.Search(t.Context(), Query{Text: c.text})
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("error = %v, want %v", err, c.wantErr)
			}
		})
	}
}

func TestSearchRejectsInvalidFilters(t *testing.T) {
	idx := indexArchive(t, tdoc("filters", "Filters", "<p>alpha</p>"))
	cases := []struct {
		name string
		q    Query
	}{
		{"unknown collection", Query{Text: "alpha", Collection: "hymns"}},
		{"bad source pattern", Query{Text: "alpha", Source: "Bad_Source"}},
		{"65-rune version", Query{Text: "alpha", Version: strings.Repeat("v", 65)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := idx.Search(t.Context(), c.q); !errors.Is(err, ErrInvalidFilter) {
				t.Fatalf("error = %v, want ErrInvalidFilter", err)
			}
		})
	}
}

func TestSearchFTSSyntaxIsInert(t *testing.T) {
	idx := indexArchive(t,
		tdoc("or-doc", "Letters", "<p>a or b are letters</p>"),
		tdoc("plain", "Plain", "<p>nothing special</p>"),
	)
	for _, text := range []string{"NEAR(a b)", "title:foo", "a OR b", `"unbalanced`, "foo*"} {
		if _, err := idx.Search(t.Context(), Query{Text: text}); err != nil {
			t.Fatalf("Search(%q) error = %v, want none", text, err)
		}
	}
	if got := titles(search(t, idx, Query{Text: "a OR b"})); !slices.Contains(got, "Letters") {
		t.Fatalf("Search(a OR b) = %q, want the literal words to match", got)
	}
}

func TestSearchSnippetAndResultFields(t *testing.T) {
	const key = "quartz-key"
	idx := indexArchive(t, tdoc(key, "Engine notes", "<p>The quartz engine renders frames</p>"))
	page := search(t, idx, Query{Text: "quartz"})
	if len(page.Results) != 1 {
		t.Fatalf("results = %d, want 1", len(page.Results))
	}
	r := page.Results[0]
	wantID := archive.DocumentID(config.CollectionDocs, testSourceID, testVersion, key)
	if r.ID != wantID || r.ReaderPath != readerPrefix+wantID {
		t.Fatalf("ID = %q, ReaderPath = %q, want %q and %q", r.ID, r.ReaderPath, wantID, readerPrefix+wantID)
	}
	if r.Collection != config.CollectionDocs || r.SourceID != testSourceID || r.Version != testVersion {
		t.Fatalf("location = %s/%s/%s", r.Collection, r.SourceID, r.Version)
	}
	if r.Status != archive.StatusComplete || r.License != testLicense || r.Attribution != testAttribution {
		t.Fatalf("status %q, license %q, attribution %q", r.Status, r.License, r.Attribution)
	}
	matched := false
	for _, part := range r.Snippet {
		matched = matched || (part.Match && part.Text == "quartz")
	}
	if !matched {
		t.Fatalf("snippet %+v has no match part for quartz", r.Snippet)
	}
}

func TestDocumentLookup(t *testing.T) {
	idx := indexArchive(t, doc(config.CollectionNotes, testSourceBeta, testVersionTwo, "ref-key", "Reference doc", "<p>ref text</p>"))
	id := archive.DocumentID(config.CollectionNotes, testSourceBeta, testVersionTwo, "ref-key")
	ref, err := idx.Document(t.Context(), id)
	if err != nil {
		t.Fatalf("Document: %v", err)
	}
	if ref.ID != id || ref.Collection != config.CollectionNotes || ref.SourceID != testSourceBeta || ref.Version != testVersionTwo {
		t.Fatalf("Document = %+v", ref)
	}
	for _, bad := range []string{strings.Repeat("0", 32), "not-a-document-id"} {
		if _, err := idx.Document(t.Context(), bad); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Document(%q) error = %v, want ErrNotFound", bad, err)
		}
	}
}

func TestFacetsCountsDocuments(t *testing.T) {
	idx := indexArchive(t,
		doc(config.CollectionDocs, testSourceAlpha, testVersion, "f1", "Facet one", "<p>x</p>"),
		doc(config.CollectionDocs, testSourceAlpha, testVersion, "f2", "Facet two", "<p>y</p>"),
		doc(config.CollectionDocs, testSourceAlpha, testVersionTwo, "f3", "Facet three", "<p>z</p>"),
		doc(config.CollectionNotes, testSourceBeta, testVersion, "f4", "Facet four", "<p>w</p>"),
	)
	want := []Facet{
		{Collection: config.CollectionDocs, SourceID: testSourceAlpha, Version: testVersion, Count: 2},
		{Collection: config.CollectionDocs, SourceID: testSourceAlpha, Version: testVersionTwo, Count: 1},
		{Collection: config.CollectionNotes, SourceID: testSourceBeta, Version: testVersion, Count: 1},
	}
	if got := idx.Facets(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Facets = %+v, want %+v", got, want)
	}
}

func TestExistingReportsIndexedDocuments(t *testing.T) {
	const total = 1201
	present := map[int]bool{0: true, 499: true, 500: true, 1000: true, 1200: true}
	ids := make([]string, total)
	var docs []testDoc
	for i := range total {
		key := fmt.Sprintf("k%04d.html", i)
		ids[i] = archive.DocumentID(config.CollectionDocs, testSourceID, testVersion, key)
		if present[i] {
			docs = append(docs, tdoc(key, "Doc "+key, testBody))
		}
	}
	idx := indexArchive(t, docs...)
	found, err := idx.Existing(t.Context(), ids)
	if err != nil {
		t.Fatalf("Existing: %v", err)
	}
	for i, id := range ids {
		if found[id] != present[i] {
			t.Errorf("id %d present = %v, want %v", i, found[id], present[i])
		}
	}
	if len(found) != len(present) {
		t.Errorf("found %d ids, want %d", len(found), len(present))
	}
}

func TestExistingIgnoresMalformedAndDuplicateIDs(t *testing.T) {
	idx := indexArchive(t, tdoc("only", "Only", testBody))
	id := archive.DocumentID(config.CollectionDocs, testSourceID, testVersion, "only")
	missing := archive.DocumentID(config.CollectionDocs, testSourceID, testVersion, "missing")
	found, err := idx.Existing(t.Context(), []string{"", "../x", strings.ToUpper(id), id, id, missing, "x"})
	if err != nil {
		t.Fatalf("Existing: %v", err)
	}
	if !reflect.DeepEqual(found, map[string]bool{id: true}) {
		t.Fatalf("Existing = %v, want only %s", found, id)
	}
}

func TestExistingCanceledContextReturnsError(t *testing.T) {
	idx := indexArchive(t, tdoc("only", "Only", testBody))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := idx.Existing(ctx, []string{archive.DocumentID(config.CollectionDocs, testSourceID, testVersion, "only")}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Existing error = %v, want context.Canceled", err)
	}
}
