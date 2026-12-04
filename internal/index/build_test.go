package index_test

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"msearch/internal/config"
	"msearch/internal/index"
	"msearch/internal/index/snapshot"
	"msearch/internal/normalize"
	"msearch/internal/search"
	"msearch/internal/sources"
	"msearch/internal/state"
)

const fixtureConfigHash = "private-state-metadata-not-for-snapshots"

func fixtureState(t *testing.T) (string, []state.ActiveHymn) {
	t.Helper()
	cfg, err := sources.LoadConfig(filepath.Join("..", "..", "config", "sources.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := cfg.Sources[0]
	hymns, err := sources.LoadFixtures(t.Context(), source, filepath.Join("..", "..", "testdata", "sources", "synthetic"))
	if err != nil {
		t.Fatal(err)
	}
	filename := "state.sqlite"
	if runtime.GOOS != "windows" {
		filename = "state hát %2F #?mode=memory.sqlite"
	}
	path := filepath.Join(t.TempDir(), filename)
	store, err := state.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertSource(t.Context(), state.Source{
		ID: source.ID, Origin: source.Origin, Enabled: true, ConfigHash: fixtureConfigHash,
	}); err != nil {
		t.Fatal(err)
	}
	for _, hymn := range hymns {
		if err := store.UpsertHymn(t.Context(), hymn); err != nil {
			t.Fatal(err)
		}
	}
	active, err := store.ReadActiveHymns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return path, active
}

func build(t *testing.T, src, dst string) index.Artifact {
	t.Helper()
	artifact, err := index.Build(t.Context(), src, dst)
	if err != nil {
		t.Fatal(err)
	}
	return artifact
}

func openSearch(t *testing.T, path string) *search.Index {
	t.Helper()
	reader, err := search.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	return reader
}

func searchPage(t *testing.T, reader *search.Index, q search.Query) search.Page {
	t.Helper()
	page, err := reader.Search(t.Context(), q)
	if err != nil {
		t.Fatalf("search %q: %v", q.Text, err)
	}
	return page
}

func fileBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func requireMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file %s should not exist: %v", path, err)
	}
}

func TestFixtureIndexAndRelevance(t *testing.T) {
	src, hymns := fixtureState(t)
	stateBefore := fileBytes(t, src)
	filename := "index.sqlite"
	if runtime.GOOS != "windows" {
		filename = "index ca %2F #?mode=rw.sqlite"
	}
	out := filepath.Join(t.TempDir(), filename)
	artifact := build(t, src, out)
	if !bytes.Equal(fileBytes(t, src), stateBefore) {
		t.Fatal("builder wrote to state")
	}
	data := fileBytes(t, out)
	if artifact.Size != int64(len(data)) || artifact.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("incorrect artifact checksum or size: %+v", artifact)
	}
	if entries, err := os.ReadDir(filepath.Dir(out)); err != nil || len(entries) != 1 {
		t.Fatalf("unexpected SQLite sidecars or temporary files: %v, %v", entries, err)
	}
	for _, private := range []string{fixtureConfigHash, "<!doctype html>", "robots_cache", "crawl_runs"} {
		if bytes.Contains(data, []byte(private)) {
			t.Errorf("snapshot contains %q", private)
		}
	}

	reader := openSearch(t, out)
	meta := reader.Metadata()
	if !reflect.DeepEqual(meta, artifact.Metadata) || meta.DocumentCount != 14 || meta.DocumentCount != len(hymns) ||
		meta.SourceCounts[config.SyntheticSourceID] != 14 || meta.NormalizationVersion != normalize.Version ||
		meta.SchemaVersion != snapshot.SchemaVersion || meta.BuilderVersion != index.BuilderVersion || meta.BuiltAt.IsZero() {
		t.Fatalf("unexpected metadata: reader %+v; built %+v", meta, artifact.Metadata)
	}
	meta.SourceCounts[config.SyntheticSourceID] = 0
	if reader.Metadata().SourceCounts[config.SyntheticSourceID] != 14 {
		t.Error("Metadata allowed modification of the reader's source counts")
	}

	// Curated queries exercise title, alternate title, author, opening and
	// lyric matches, including collisions across fields and across titles.
	for _, tt := range []struct{ query, slug string }{
		{"Đức Mẹ", "manh-trang"},
		{"duc me", "manh-trang"},
		{"Đu\u031b\u0301c Me\u0323", "manh-trang"},
		{"  đỨc—Mẹ?!  ", "manh-trang"},
		{"manh trang", "manh-trang"},
		{"Trăng Cất Trong Túi", "manh-trang"},
		{"Bút Lam Mơ", "manh-trang"},
		{"duc me muc khoi", "manh-trang"},
		{"Con treo mảnh trăng nhỏ", "manh-trang"},
		{"Thánh Ca", "hat-suong"},
		{"thanh ca", "hat-suong"},
		{"THANH-CA HAT SUONG", "hat-suong"},
		{"Sương Cất Lời", "hat-suong"},
		{"Phim Reu Day La Non", "hat-suong"},
		{"đường chỉ bạc", "hat-suong"},
		{"Đèn Vườn Lam", "den-vuon"},
		{"Ai quên ngọn đèn giữa luống cúc", "den-vuon"},
		{"vet xanh chin muon", "den-vuon"},
		{"DAI MAY TIM", "dai-may"},
		{"Mây Gấp Tư", "dai-may"},
		{"Soi Vai Biec", "dai-may"},
		{"chuong giay", "chuong-giay"},
		{"nếp gấp thứ bảy", "chuong-giay"},
		{"to nhac gio nau", "gio-nau"},
		{"bụi quế", "gio-nau"},
		{"nhip go", "them-mua"},
		{"thềm ướt nghiêng", "them-mua"},
		{"Lọ Thủy Tinh Thức Giấc", "vet-nang"},
		{"rot ra mot vet nang mem", "vet-nang"},
		{"hạt sương ru vườn", "ru-vuon"},
		{"hat cai nam mo", "ru-vuon"},
		{"ban do mua gio", "ban-do"},
		{"la bàn bằng vỏ bưởi", "ban-do"},
		{"muc xanh", "muc-xanh"},
		{"Ngòi Cỏ", "muc-xanh"},
		{"Lối Nhỏ Ướt Vai", "loi-gach"},
		{"con thuyen giay lat bong", "dong-kenh"},
		{"Nốt Mầm", "mam-nhac"},
	} {
		t.Run(tt.query, func(t *testing.T) {
			p := searchPage(t, reader, search.Query{Text: tt.query})
			target := meta.SourceOrigins[config.SyntheticSourceID] + "/hymns/" + tt.slug
			if p.Page != 1 || p.HasNext || len(p.Results) == 0 || p.Results[0].URL != target {
				t.Fatalf("wanted first result %s, got %+v", target, p)
			}
		})
	}

	collisions := searchPage(t, reader, search.Query{Text: "den vuon lam"})
	urls := make([]string, 0, len(collisions.Results))
	for _, result := range collisions.Results {
		urls = append(urls, result.URL)
	}
	// These all have the same words, but in different weighted fields.
	for _, slug := range []string{"den-vuon", "gio-nau", "vet-nang"} {
		if !slices.Contains(urls, meta.SourceOrigins[config.SyntheticSourceID]+"/hymns/"+slug) {
			t.Errorf("ranking collision %s was not indexed: %v", slug, urls)
		}
	}
	if len(urls) == 0 || urls[0] != meta.SourceOrigins[config.SyntheticSourceID]+"/hymns/den-vuon" {
		t.Fatalf("title did not outrank the author and lyric matches: %v", urls)
	}
	p := searchPage(t, reader, search.Query{Text: "den vuon lam", Source: config.SyntheticSourceID, Category: "Đức Mẹ"})
	if len(p.Results) != 1 || p.Results[0].URL != meta.SourceOrigins[config.SyntheticSourceID]+"/hymns/gio-nau" {
		t.Fatalf("unexpected filtered results: %+v", p)
	}

	r := searchPage(t, reader, search.Query{Text: "duc me"}).Results[0]
	i := slices.IndexFunc(hymns, func(h state.ActiveHymn) bool { return r.URL == h.URL })
	if i < 0 {
		t.Fatalf("no active hymn for result %+v", r)
	}
	h := hymns[i]
	if r.Title != "Mảnh Trăng Dành Đức Mẹ" || r.Title != h.Title || r.ID != h.ID || r.URLID != h.URLID ||
		r.SourceID != h.SourceID || r.AlternateTitles != h.AlternateTitles || r.Composer != h.Composer || r.Lyricist != h.Lyricist ||
		r.OpeningLine != h.OpeningLine || r.Language != h.Language || !slices.Equal(r.Categories, h.Categories) || len(r.Assets) != len(h.Assets) {
		t.Fatalf("result did not preserve original display text and IDs: %+v", r)
	}
	for i, a := range h.Assets {
		if r.Assets[i] != (search.Asset{URL: a.URL, Label: a.Label, Type: a.Type}) {
			t.Errorf("asset %d differs: %+v vs %+v", i, r.Assets[i], a)
		}
	}
}

func TestQueryBoundsAndLiteralSyntax(t *testing.T) {
	src, _ := fixtureState(t)
	out := filepath.Join(t.TempDir(), "index.sqlite")
	build(t, src, out)
	reader := openSearch(t, out)

	for _, q := range []search.Query{
		{Text: ""}, {Text: " \t--* 🪷"}, {Text: "\x00"}, {Text: "\xff"},
		{Text: strings.Repeat("é", search.MaxQueryRunes+1)},
		{Text: strings.Repeat("ca ", search.MaxQueryTokens+1)},
		{Text: "duc me", Source: strings.Repeat("x", search.MaxQueryRunes+1)},
		{Text: "duc me", Category: "\x00"},
	} {
		if _, err := reader.Search(t.Context(), q); !errors.Is(err, search.ErrInvalidQuery) {
			t.Errorf("invalid query returned %v, want ErrInvalidQuery", err)
		}
	}
	for _, page := range []int{-1, search.MaxPage + 1} {
		if _, err := reader.Search(t.Context(), search.Query{Text: "duc me", Page: page}); !errors.Is(err, search.ErrInvalidPage) {
			t.Errorf("invalid page %d returned %v, want ErrInvalidPage", page, err)
		}
	}
	for _, q := range []search.Query{
		{Text: `duc OR me`}, {Text: `title: "Đức Mẹ"`}, {Text: `Đứ* Mẹ`},
		{Text: "duc me", Source: "synthetic' OR 1=1 --"},
		{Text: "duc me", Category: "Đức Mẹ' OR 1=1 --"},
		{Text: "duc me", Category: "duc me"}, // exact category, not normalized text
		{Text: strings.Repeat("è", search.MaxQueryRunes)},
	} {
		p := searchPage(t, reader, q)
		if p.Results == nil || len(p.Results) != 0 || p.HasNext {
			t.Errorf("wanted an empty results list from literal query %+v, got %+v", q, p)
		}
	}
	for _, text := range []string{`"Đức" + "Mẹ"`, strings.Repeat("duc ", search.MaxQueryTokens-1) + "me"} {
		if p := searchPage(t, reader, search.Query{Text: text}); len(p.Results) == 0 {
			t.Errorf("valid search %q returned no matches", text)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := reader.Search(ctx, search.Query{Text: "duc me"}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled search: %v", err)
	}
}

func updateSQLite(t *testing.T, path, stmt string, args ...any) {
	t.Helper()
	dsn, err := snapshot.FileURI(path, "mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, execErr := db.ExecContext(t.Context(), stmt, args...)
	if err := errors.Join(execErr, db.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestContentIDTracksOnlySearchableContent(t *testing.T) {
	src, _ := fixtureState(t)
	dir := t.TempDir()
	first := build(t, src, filepath.Join(dir, "one.sqlite"))
	updateSQLite(t, src, `UPDATE hymns SET parser_version = 'new-parser', content_hash = 'new-hash',
		extracted_at = 7, updated_at = 9; UPDATE urls SET last_fetch_at = 100, http_status = 304`)
	second := build(t, src, filepath.Join(dir, "two.sqlite"))
	if first.ContentID != second.ContentID {
		t.Fatalf("state-only changes changed searchable content ID: %s vs %s", first.ContentID, second.ContentID)
	}
	updateSQLite(t, src, `UPDATE hymns SET title = 'Bản Đồ Mùa Gió mới' WHERE id = 1`)
	third := build(t, src, filepath.Join(dir, "three.sqlite"))
	if third.ContentID == first.ContentID || third.DocumentCount != first.DocumentCount {
		t.Fatal("display change must change content ID without dropping the document")
	}
}

func TestBuildRejectsInvalidStateAndEmptyIndex(t *testing.T) {
	dir := t.TempDir()
	src, out := filepath.Join(dir, "state.sqlite"), filepath.Join(dir, "index.sqlite")
	if _, err := index.Build(t.Context(), src, out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("building with missing state: %v", err)
	}
	requireMissing(t, src)
	requireMissing(t, out)
	if err := os.WriteFile(src, []byte("not SQLite"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := index.Build(t.Context(), src, out); err == nil {
		t.Fatal("built with non-SQLite input")
	}
	requireMissing(t, out)
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	store, err := state.Open(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := index.Build(t.Context(), src, out); err == nil || !strings.Contains(err.Error(), "no active hymns") {
		t.Fatalf("building an empty index: %v", err)
	}
	requireMissing(t, out)
}

func TestSearchRejectsMissingOrUnusableSnapshots(t *testing.T) {
	src, _ := fixtureState(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "missing.sqlite")
	if reader, err := search.Open(t.Context(), path); !errors.Is(err, os.ErrNotExist) {
		if reader != nil {
			reader.Close()
		}
		t.Fatalf("opening missing index: %v", err)
	}
	requireMissing(t, path)
	good := filepath.Join(dir, "good.sqlite")
	build(t, src, good)
	original := fileBytes(t, good)
	for _, tt := range []struct{ name, mutation string }{
		{"newer-schema", `PRAGMA user_version = 2000`},
		{"missing-metadata", `DELETE FROM metadata WHERE key = 'content_id'`},
		{"normalization-mismatch", `UPDATE metadata SET value = '999' WHERE key = 'normalization_version'`},
		{"malformed-content-id", `UPDATE metadata SET value = 'pretend-hash' WHERE key = 'content_id'`},
		{"invalid-build-time", `UPDATE metadata SET value = 'yesterday' WHERE key = 'built_at'`},
		{"bad-counts", `UPDATE metadata SET value = '0' WHERE key = 'document_count'`},
		{"bad-origin", `UPDATE metadata SET value = '{"synthetic":"https://not-the-offline-corpus.test"}' WHERE key = 'source_origins'`},
		{"no-documents", `DELETE FROM documents`},
		{"fts-missing", `DROP TABLE hymn_fts`},
		{"fts-empty", `INSERT INTO hymn_fts (hymn_fts) VALUES ('delete-all')`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(dir, tt.name+".sqlite")
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			updateSQLite(t, path, tt.mutation)
			if reader, err := search.Open(t.Context(), path); err == nil {
				reader.Close()
				t.Fatal("opened an incompatible or unusable snapshot")
			}
		})
	}
}

func resultByURL(t *testing.T, reader *search.Index, query, target string) search.Result {
	t.Helper()
	p := searchPage(t, reader, search.Query{Text: query})
	i := slices.IndexFunc(p.Results, func(r search.Result) bool { return r.URL == target })
	if i < 0 {
		t.Fatalf("query %q: no result for %s in %+v", query, target, p.Results)
	}
	return p.Results[i]
}

func matchedTexts(parts []search.SnippetPart) []string {
	var out []string
	for _, p := range parts {
		if p.Match {
			out = append(out, p.Text)
		}
	}
	return out
}

func TestSnippetHighlightsAccentedLyrics(t *testing.T) {
	src, _ := fixtureState(t)
	out := filepath.Join(t.TempDir(), "index.sqlite")
	build(t, src, out)
	reader := openSearch(t, out)
	meta := reader.Metadata()
	origin, err := url.Parse(meta.SourceOrigins[config.SyntheticSourceID])
	if err != nil {
		t.Fatal(err)
	}
	target := meta.SourceOrigins[config.SyntheticSourceID] + "/hymns/manh-trang"

	// Unaccented query matches accented lyrics; the snippet shows the accented display text.
	r := resultByURL(t, reader, "vuon", target)
	if got := matchedTexts(r.Snippet); !slices.Equal(got, []string{"vườn"}) || !strings.Contains(r.SnippetText(), "khu vườn bớt") {
		t.Fatalf("vuon snippet: matches %q, text %q", got, r.SnippetText())
	}
	if r.Domain != origin.Hostname() {
		t.Errorf("domain = %q, want %q", r.Domain, origin.Hostname())
	}

	// Title-only match: the snippet comes from the lyrics start without highlights.
	r = resultByURL(t, reader, "danh", target)
	if got := matchedTexts(r.Snippet); len(got) != 0 {
		t.Errorf("title-only match highlighted lyrics: %q", got)
	}
	if !strings.HasPrefix(r.SnippetText(), "Khổ 1") || !strings.HasSuffix(r.SnippetText(), "…") {
		t.Errorf("title-only snippet = %q, want lyrics start with ellipsis", r.SnippetText())
	}
	for _, q := range []string{"vuon", "danh"} {
		if n := len(strings.Fields(resultByURL(t, reader, q, target).SnippetText())); n > search.SnippetTokens+2 {
			t.Errorf("query %q: snippet has %d words, want at most %d", q, n, search.SnippetTokens+2)
		}
	}
}

func TestSnippetAlignmentWithUnusualText(t *testing.T) {
	src, _ := fixtureState(t)
	cfg, err := sources.LoadConfig(filepath.Join("..", "..", "config", "sources.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	target := cfg.Sources[0].Origin + "/hymns/unusual-text"
	store, err := state.Open(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	hymn := state.Hymn{
		SourceID: config.SyntheticSourceID, URL: target, Title: "Bản Thử Lạ", ParserVersion: "test-v1",
		Lyrics: "Khổ 2: 10-12 Me\u0323 tra\u0306ng hong ab\uE000cd x \u0301 y \x01 \u0110u\u031bc\u0301 zebra",
	}
	if err := errors.Join(store.UpsertHymn(t.Context(), hymn), store.Close()); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "index.sqlite")
	build(t, src, out)
	reader := openSearch(t, out)

	for _, tt := range []struct {
		query string
		want  []string
	}{{"zebra", []string{"zebra"}}, {"cd", []string{"cd"}}, {"duc", []string{"\u0110u\u031bc\u0301"}}} {
		r := resultByURL(t, reader, tt.query, target)
		if got := matchedTexts(r.Snippet); !slices.Equal(got, tt.want) {
			t.Errorf("query %q: matched parts %q, want %q; parts %+v", tt.query, got, tt.want, r.Snippet)
		}
		for _, p := range r.Snippet {
			if strings.ContainsAny(p.Text, "\x01\x02") {
				t.Errorf("query %q: snippet part leaked a marker: %q", tt.query, p.Text)
			}
		}
	}
}

func TestConcurrentBuildNeverReplacesOutput(t *testing.T) {
	src, _ := fixtureState(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "publish.sqlite")
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := index.Build(t.Context(), src, out)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("want exactly one successful build, got %v and %v", first, second)
	}
	before := fileBytes(t, out)
	if _, err := index.Build(t.Context(), src, out); err == nil {
		t.Fatal("builder replaced a published snapshot")
	}
	if !bytes.Equal(before, fileBytes(t, out)) {
		t.Fatal("published snapshot was modified")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("build left temporary files: %v, %v", entries, err)
	}
	openSearch(t, out)
}

func TestBuilderRechecksHandPopulatedProvenance(t *testing.T) {
	const origin = "https://local.invalid"
	for _, tt := range []struct{ name, source, sourceOrigin, page, asset string }{
		{"source-id", "other", origin, origin + "/hymn", ""},
		{"origin-domain", "synthetic", "https://local.test", "https://local.test/hymn", ""},
		{"origin-dns-case", "synthetic", "https://Local.invalid", "https://Local.invalid/hymn", ""},
		{"origin-bad-label", "synthetic", "https://-local.invalid", "https://-local.invalid/hymn", ""},
		{"origin-port", "synthetic", origin + ":443", origin + ":443/hymn", ""},
		{"origin-path", "synthetic", origin + "/", origin + "/hymn", ""},
		{"origin-http", "synthetic", "http://local.invalid", "http://local.invalid/hymn", ""},
		{"page-cross-origin", "synthetic", origin, "https://other.invalid/hymn", ""},
		{"page-escaped-control", "synthetic", origin, origin + "/hymn%0a", ""},
		{"page-user-info", "synthetic", origin, "https://username:password@local.invalid/hymn", ""},
		{"asset-cross-origin", "synthetic", origin, origin + "/hymn", "https://other.invalid/a.pdf"},
		{"asset-http", "synthetic", origin, origin + "/hymn", "http://local.invalid/a.pdf"},
		{"asset-opaque", "synthetic", origin, origin + "/hymn", "javascript:alert(1)"},
		{"asset-malformed-query", "synthetic", origin, origin + "/hymn", origin + "/a.pdf?edition=%00"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			src, out := filepath.Join(dir, "state.sqlite"), filepath.Join(dir, "index.sqlite")
			store, err := state.Open(t.Context(), src)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			assets := []state.Asset{}
			if tt.asset != "" {
				assets = append(assets, state.Asset{URL: tt.asset, Type: "score", Label: "Score"})
			}
			assetJSON, err := json.Marshal(assets)
			if err != nil {
				t.Fatal(err)
			}
			// Bypass all public write-path input checks; do not trust state just
			// because it has the expected schema and a recorded source ID.
			updateSQLite(t, src, `INSERT INTO sources (id, origin, enabled, config_hash) VALUES (?, ?, 1, 'state-only');`,
				tt.source, tt.sourceOrigin)
			updateSQLite(t, src, `INSERT INTO urls (id, source_id, url, kind, discovered_at, next_fetch_at, status)
				VALUES (10, ?, ?, 'hymn', 0, 0, 'active')`, tt.source, tt.page)
			updateSQLite(t, src, `INSERT INTO hymns (id, url_id, title, assets_json, content_hash, parser_version, extracted_at, updated_at)
				VALUES (20, 10, 'Đèn giấy', ?, 'not-trusted', 'fixture-v1', 0, 0)`, string(assetJSON))
			if _, err := index.Build(t.Context(), src, out); err == nil {
				t.Fatal("published an index with invalid provenance")
			}
			requireMissing(t, out)
		})
	}
}

func TestPaginationAndActiveOnly(t *testing.T) {
	const total = 42
	dir := t.TempDir()
	src, out := filepath.Join(dir, "state.sqlite"), filepath.Join(dir, "index.sqlite")
	store, err := state.Open(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	origin := "https://local.invalid"
	if err := store.UpsertSource(t.Context(), state.Source{
		ID: config.SyntheticSourceID, Origin: origin, Enabled: true, ConfigHash: fixtureConfigHash,
	}); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= total+1; n++ {
		h := state.Hymn{
			SourceID: config.SyntheticSourceID, URL: fmt.Sprintf("%s/hymns/%d", origin, n),
			Title: "Giấy Gấp", ParserVersion: "test-v1", Assets: []state.Asset{
				{URL: origin + "/a.pdf?edition=2#page=1", Label: "Bản nhạc", Type: "score"},
			},
		}
		if err := store.UpsertHymn(t.Context(), h); err != nil {
			t.Fatal(err)
		}
	}
	updateSQLite(t, src, `UPDATE urls SET status = 'blocked' WHERE id = ?`, total+1)
	artifact := build(t, src, out)
	if artifact.DocumentCount != total {
		t.Fatalf("expected %d active documents, got %d", total, artifact.DocumentCount)
	}
	reader := openSearch(t, out)
	for _, tt := range []struct {
		page, count int
		next        bool
	}{
		{1, 20, true}, {2, 20, true}, {3, 2, false}, {4, 0, false}, {search.MaxPage, 0, false},
	} {
		p := searchPage(t, reader, search.Query{Text: "giay gap", Page: tt.page})
		if p.Page != tt.page || len(p.Results) != tt.count || p.HasNext != tt.next {
			t.Fatalf("page %d: %+v", tt.page, p)
		}
		for n, result := range p.Results {
			want := int64((tt.page-1)*search.PageSize + n + 1)
			if result.ID != want {
				t.Fatalf("unstable tie break, got ID %d, want %d", result.ID, want)
			}
		}
	}
}

const (
	textSourceID = "text-src"
	textOrigin   = "https://text.example"
	metaSourceID = "meta-src"
	metaOrigin   = "https://meta.example"
)

// mixedSnapshot builds the synthetic fixture plus invented text-mode and
// metadata-only web sources; 14, 2 and 1 documents respectively.
func mixedSnapshot(t *testing.T) (string, index.Artifact) {
	t.Helper()
	src, _ := fixtureState(t)
	store, err := state.Open(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []state.Source{
		{ID: textSourceID, Origin: textOrigin, Enabled: true, ConfigHash: "text-config", LyricMode: config.LyricModeText},
		{ID: metaSourceID, Origin: metaOrigin, Enabled: true, ConfigHash: "meta-config", LyricMode: config.LyricModeMetadataOnly},
	} {
		if err := store.UpsertSource(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range []state.Hymn{
		{SourceID: textSourceID, URL: textOrigin + "/hymns/ban-ca-moi", Title: "Bản Ca Mới", OpeningLine: "Gió qua hiên nhỏ",
			Lyrics: "Gió qua hiên nhỏ, rừng xanh gọi về", ParserVersion: "test-v1"},
		{SourceID: textSourceID, URL: textOrigin + "/hymns/ban-ca-cu", Title: "Bản Ca Cũ", OpeningLine: "Sông dài lặng lẽ",
			Lyrics: "Sông dài lặng lẽ, rừng khuya thức giấc", ParserVersion: "test-v1"},
		{SourceID: metaSourceID, URL: metaOrigin + "/hymns/chi-tieu-de", Title: "Chỉ Tiêu Đề", OpeningLine: "Không được lưu",
			Lyrics: "Lời không được lưu", ParserVersion: "test-v1"},
	} {
		if err := store.UpsertHymn(t.Context(), h); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "mixed.sqlite")
	return out, build(t, src, out)
}

func TestMixedSourcesIndexWithPerSourceModes(t *testing.T) {
	out, artifact := mixedSnapshot(t)
	reader := openSearch(t, out)
	meta := reader.Metadata()
	if !reflect.DeepEqual(meta, artifact.Metadata) || meta.DocumentCount != 17 ||
		!reflect.DeepEqual(meta.SourceCounts, map[string]int{config.SyntheticSourceID: 14, textSourceID: 2, metaSourceID: 1}) ||
		len(meta.SourceOrigins) != 3 || meta.SourceOrigins[textSourceID] != textOrigin || meta.SourceOrigins[metaSourceID] != metaOrigin {
		t.Fatalf("unexpected mixed metadata: %+v", meta)
	}

	r := resultByURL(t, reader, "rung", textOrigin+"/hymns/ban-ca-moi")
	if got := matchedTexts(r.Snippet); !slices.Equal(got, []string{"rừng"}) || r.SourceID != textSourceID || r.Domain != "text.example" {
		t.Fatalf("text-mode result: source %q domain %q matched %q", r.SourceID, r.Domain, got)
	}

	p := searchPage(t, reader, search.Query{Text: "ban ca", Source: textSourceID})
	if len(p.Results) != 2 {
		t.Fatalf("source filter returned %d results, want 2: %+v", len(p.Results), p)
	}
	for _, res := range p.Results {
		if res.SourceID != textSourceID {
			t.Errorf("source filter leaked %s result %s", res.SourceID, res.URL)
		}
	}

	m := resultByURL(t, reader, "chi tieu de", metaOrigin+"/hymns/chi-tieu-de")
	if len(m.Snippet) != 0 || m.Domain != "meta.example" {
		t.Fatalf("metadata-only result: domain %q snippet %+v", m.Domain, m.Snippet)
	}
	for _, res := range searchPage(t, reader, search.Query{Text: "khong duoc luu"}).Results {
		if res.SourceID == metaSourceID {
			t.Errorf("metadata-only lyrics were indexed: %+v", res)
		}
	}
}

func TestTextModeSnippetAlignsWithUnusualText(t *testing.T) {
	src, _ := fixtureState(t)
	store, err := state.Open(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	target := textOrigin + "/hymns/unusual-text"
	if err := store.UpsertSource(t.Context(), state.Source{ID: textSourceID, Origin: textOrigin, Enabled: true,
		ConfigHash: "text-config", LyricMode: config.LyricModeText}); err != nil {
		t.Fatal(err)
	}
	hymn := state.Hymn{
		SourceID: textSourceID, URL: target, Title: "Bản Thử Lạ", ParserVersion: "test-v1",
		Lyrics: "Khổ 2: 10-12 Mẹ trăng hong abcd x ́ y \x01 Đưć zebra",
	}
	if err := errors.Join(store.UpsertHymn(t.Context(), hymn), store.Close()); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "index.sqlite")
	build(t, src, out)
	reader := openSearch(t, out)

	for _, tt := range []struct {
		query string
		want  []string
	}{{"zebra", []string{"zebra"}}, {"cd", []string{"cd"}}, {"duc", []string{"Đưć"}}} {
		r := resultByURL(t, reader, tt.query, target)
		if got := matchedTexts(r.Snippet); !slices.Equal(got, tt.want) {
			t.Errorf("query %q: matched parts %q, want %q; parts %+v", tt.query, got, tt.want, r.Snippet)
		}
		for _, p := range r.Snippet {
			if strings.ContainsAny(p.Text, "\x01\x02") {
				t.Errorf("query %q: snippet part leaked a marker: %q", tt.query, p.Text)
			}
		}
	}
}

type handRow struct{ source, mode, origin, page, asset string }

// handPopulatedState writes one source and one hymn per row straight to SQL,
// bypassing the public write path, so the builder must recheck everything.
func handPopulatedState(t *testing.T, rows ...handRow) (string, string) {
	t.Helper()
	dir := t.TempDir()
	src, out := filepath.Join(dir, "state.sqlite"), filepath.Join(dir, "index.sqlite")
	store, err := state.Open(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		assets := []state.Asset{}
		if r.asset != "" {
			assets = append(assets, state.Asset{URL: r.asset, Type: "score", Label: "Score"})
		}
		assetJSON, err := json.Marshal(assets)
		if err != nil {
			t.Fatal(err)
		}
		updateSQLite(t, src, `INSERT INTO sources (id, origin, enabled, config_hash, lyric_mode) VALUES (?, ?, 1, 'state-only', ?)`,
			r.source, r.origin, cmp.Or(r.mode, string(config.LyricModeSynthetic)))
		updateSQLite(t, src, `INSERT INTO urls (id, source_id, url, kind, discovered_at, next_fetch_at, status)
			VALUES (?, ?, ?, 'hymn', 0, 0, 'active')`, 10+i, r.source, r.page)
		updateSQLite(t, src, `INSERT INTO hymns (id, url_id, title, assets_json, content_hash, parser_version, extracted_at, updated_at)
			VALUES (?, ?, 'Bản Thử', ?, 'not-trusted', 'fixture-v1', 0, 0)`, 20+i, 10+i, string(assetJSON))
	}
	return src, out
}

func TestBuilderChecksWebSourceModeAndOrigin(t *testing.T) {
	const page = textOrigin + "/hymns/ban-ca"
	const local = "https://local.invalid"
	for _, tt := range []struct {
		name  string
		row   handRow
		valid bool
	}{
		{"text mode on real HTTPS origin", handRow{textSourceID, "text", textOrigin, page, textOrigin + "/score.pdf"}, true},
		{"web ID with .invalid origin", handRow{textSourceID, "text", "https://text.invalid", "https://text.invalid/hymn", ""}, false},
		{"synthetic ID with text mode", handRow{config.SyntheticSourceID, "text", local, local + "/hymn", ""}, false},
		{"web ID with synthetic mode", handRow{textSourceID, "synthetic", textOrigin, page, ""}, false},
		{"web ID with http origin", handRow{textSourceID, "text", "http://text.example", "http://text.example/hymn", ""}, false},
		{"text page on another origin", handRow{textSourceID, "text", textOrigin, "https://other.example/hymn", ""}, false},
		{"text asset on another origin", handRow{textSourceID, "text", textOrigin, page, "https://other.example/a.pdf"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src, out := handPopulatedState(t, tt.row)
			_, err := index.Build(t.Context(), src, out)
			if tt.valid {
				if err != nil {
					t.Fatalf("valid web source rejected: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("published an index with invalid source mode or origin")
			}
			requireMissing(t, out)
		})
	}
}

func TestBuilderRejectsWebSourcesSharingOrigin(t *testing.T) {
	src, out := handPopulatedState(t,
		handRow{textSourceID, "text", textOrigin, textOrigin + "/hymns/a", ""},
		handRow{metaSourceID, "metadata-only", textOrigin, textOrigin + "/hymns/b", ""})
	if _, err := index.Build(t.Context(), src, out); err == nil {
		t.Fatal("built an index where two sources share an origin")
	}
	requireMissing(t, out)
}

func TestSearchRejectsTamperedMixedSnapshot(t *testing.T) {
	good, artifact := mixedSnapshot(t)
	original := fileBytes(t, good)
	origins := artifact.Metadata.SourceOrigins
	missing, err := json.Marshal(map[string]string{config.SyntheticSourceID: origins[config.SyntheticSourceID], textSourceID: textOrigin})
	if err != nil {
		t.Fatal(err)
	}
	badOrigin, err := json.Marshal(map[string]string{
		config.SyntheticSourceID: origins[config.SyntheticSourceID], textSourceID: "https://text.invalid", metaSourceID: metaOrigin})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, stmt string
		args       []any
	}{
		{"origins-missing-source", `UPDATE metadata SET value = ? WHERE key = 'source_origins'`, []any{string(missing)}},
		{"origins-invalid-web-origin", `UPDATE metadata SET value = ? WHERE key = 'source_origins'`, []any{string(badOrigin)}},
		{"counts-sum-mismatch", `UPDATE metadata SET value = '18' WHERE key = 'document_count'`, nil},
		{"cross-source-url", `UPDATE documents SET url = ? WHERE url = ?`, []any{metaOrigin + "/hymns/stolen", textOrigin + "/hymns/ban-ca-cu"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tampered.sqlite")
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			updateSQLite(t, path, tt.stmt, tt.args...)
			reader, err := search.Open(t.Context(), path)
			if err == nil {
				defer reader.Close()
				_, err = reader.Search(t.Context(), search.Query{Text: "ban ca"})
			}
			if err == nil {
				t.Fatal("served a tampered mixed snapshot")
			}
		})
	}
}

func TestMetadataReturnsIndependentSourceOrigins(t *testing.T) {
	out, _ := mixedSnapshot(t)
	reader := openSearch(t, out)
	reader.Metadata().SourceOrigins[textSourceID] = "https://evil.example"
	if got := reader.Metadata().SourceOrigins[textSourceID]; got != textOrigin {
		t.Fatalf("Metadata allowed modification of source origins: %q", got)
	}
}

const driveHost = "https://drive.google.com"

// assetFixture builds a snapshot from a text source with Drive as its asset host, holding one
// hymn with a Drive PDF and a same-origin image. It returns the state path, index path and artifact.
func assetFixture(t *testing.T) (string, string, index.Artifact) {
	t.Helper()
	dir := t.TempDir()
	statePath, outPath := filepath.Join(dir, "state.sqlite"), filepath.Join(dir, "index.sqlite")
	store, err := state.Open(t.Context(), statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertSource(t.Context(), state.Source{ID: textSourceID, Origin: textOrigin, Enabled: true,
		ConfigHash: "assets-config", LyricMode: config.LyricModeText, AssetHosts: []string{driveHost}}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertHymn(t.Context(), state.Hymn{SourceID: textSourceID, URL: textOrigin + "/hymns/co-tep",
		Title: "Bản Có Tệp", OpeningLine: "Gió qua hiên nhỏ", Lyrics: "Gió qua hiên nhỏ, rừng xanh gọi về", ParserVersion: "test-v1",
		Assets: []state.Asset{
			{URL: driveHost + "/uc?export=download&id=AbC123", Type: "pdf", Label: "Bản PDF"},
			{URL: textOrigin + "/images/trang-1.jpg", Type: "image", Label: "Trang 1"},
		}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	return statePath, outPath, build(t, statePath, outPath)
}

func openSnapshotDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	dsn, err := snapshot.FileURI(path, "mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestAssetFixtureRoundTripsHostsAndSearchesAssets(t *testing.T) {
	_, out, artifact := assetFixture(t)
	want := map[string][]string{textSourceID: {driveHost}}
	if !reflect.DeepEqual(artifact.Metadata.SourceAssetHosts, want) {
		t.Fatalf("build metadata asset hosts = %v; want %v", artifact.Metadata.SourceAssetHosts, want)
	}
	meta, err := snapshot.ReadMetadata(t.Context(), openSnapshotDB(t, out))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(meta.SourceAssetHosts, want) {
		t.Fatalf("ReadMetadata asset hosts = %v; want %v", meta.SourceAssetHosts, want)
	}
	reader := openSearch(t, out)
	const query = "gió qua"
	got := resultByURL(t, reader, query, textOrigin+"/hymns/co-tep")
	wantAssets := []search.Asset{
		{URL: driveHost + "/uc?export=download&id=AbC123", Type: "pdf", Label: "Bản PDF"},
		{URL: textOrigin + "/images/trang-1.jpg", Type: "image", Label: "Trang 1"},
	}
	if !reflect.DeepEqual(got.Assets, wantAssets) {
		t.Fatalf("result assets = %+v; want %+v", got.Assets, wantAssets)
	}
}

func TestBuildChecksAssetHostsAndCount(t *testing.T) {
	const page = textOrigin + "/hymns/ban-ca"
	manyAssets := func(n int) string {
		assets := make([]state.Asset, n)
		for i := range assets {
			assets[i] = state.Asset{URL: fmt.Sprintf("%s/images/%d.jpg", textOrigin, i), Type: "image", Label: "Trang"}
		}
		b, err := json.Marshal(assets)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	t.Run("asset on unlisted host", func(t *testing.T) {
		src, out := handPopulatedState(t, handRow{textSourceID, "text", textOrigin, page, "https://evil.example/a.pdf"})
		if _, err := index.Build(t.Context(), src, out); err == nil {
			t.Fatal("built an index with an asset on an unlisted host")
		}
		requireMissing(t, out)
	})
	t.Run("asset on allowlisted host", func(t *testing.T) {
		src, out := handPopulatedState(t, handRow{textSourceID, "text", textOrigin, page, driveHost + "/uc?export=download&id=X"})
		updateSQLite(t, src, `UPDATE sources SET asset_hosts_json = ? WHERE id = ?`, `["`+driveHost+`"]`, textSourceID)
		if _, err := index.Build(t.Context(), src, out); err != nil {
			t.Fatalf("allowlisted asset rejected: %v", err)
		}
	})
	for _, tt := range []struct {
		name  string
		count int
		valid bool
	}{{"eight assets", snapshot.MaxAssets, true}, {"nine assets", snapshot.MaxAssets + 1, false}} {
		t.Run(tt.name, func(t *testing.T) {
			src, out := handPopulatedState(t, handRow{textSourceID, "text", textOrigin, page, ""})
			updateSQLite(t, src, `UPDATE hymns SET assets_json = ? WHERE id = 20`, manyAssets(tt.count))
			_, err := index.Build(t.Context(), src, out)
			if tt.valid != (err == nil) {
				t.Fatalf("build with %d assets: err = %v; want valid = %t", tt.count, err, tt.valid)
			}
		})
	}
}

func TestContentIDTracksAssetHosts(t *testing.T) {
	statePath, _, first := assetFixture(t)
	updateSQLite(t, statePath, `UPDATE sources SET asset_hosts_json = ? WHERE id = ?`,
		`["`+driveHost+`","https://files.example"]`, textSourceID)
	second := build(t, statePath, filepath.Join(t.TempDir(), "hosts.sqlite"))
	if first.ContentID == second.ContentID || first.DocumentCount != second.DocumentCount {
		t.Fatalf("asset host change: content IDs %s and %s, documents %d and %d; want a new ID for the same documents",
			first.ContentID, second.ContentID, first.DocumentCount, second.DocumentCount)
	}
}

func TestReadMetadataRejectsInvalidAssetHostMetadata(t *testing.T) {
	_, out, _ := assetFixture(t)
	original := fileBytes(t, out)
	hosts := func(v string) []any { return []any{v} }
	for _, tt := range []struct {
		name, stmt string
		args       []any
	}{
		{"missing key", `DELETE FROM metadata WHERE key = 'source_asset_hosts'`, nil},
		{"key set differs from sources", `UPDATE metadata SET value = ? WHERE key = 'source_asset_hosts'`,
			hosts(`{"other-src":["` + driveHost + `"]}`)},
		{"invalid host", `UPDATE metadata SET value = ? WHERE key = 'source_asset_hosts'`,
			hosts(`{"` + textSourceID + `":["http://drive.google.com"]}`)},
		{"host equals source origin", `UPDATE metadata SET value = ? WHERE key = 'source_asset_hosts'`,
			hosts(`{"` + textSourceID + `":["` + textOrigin + `"]}`)},
		{"schema version 3", `PRAGMA user_version = 3`, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tampered.sqlite")
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			updateSQLite(t, path, tt.stmt, tt.args...)
			if _, err := snapshot.ReadMetadata(t.Context(), openSnapshotDB(t, path)); err == nil {
				t.Fatal("ReadMetadata accepted tampered asset host metadata")
			}
		})
	}
}
