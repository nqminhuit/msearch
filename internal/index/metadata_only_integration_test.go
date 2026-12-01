package index_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"msearch/internal/config"
	"msearch/internal/normalize"
	"msearch/internal/search"
	"msearch/internal/sources"
	"msearch/internal/state"
)

func TestMetadataOnlyFixtureStateAndSearch(t *testing.T) {
	const origin = "https://paper.invalid"
	const configJSON = `{"sources":[{"id":"synthetic","origin":"` + origin + `","lyric_mode":"metadata-only"}]}`
	const opening, lyrics = "Vệt Tím Vô Thanh", "Chấm Sóng Hư Cấu"
	const score, audio = "/score/papercelesta.pdf", "/audio/paperserenade.ogg"
	const nested, credit = "Tuyết Lạc Dòng Kẻ", "Bút Mực Đỏ"
	const page = `<main data-synthetic-hymn="card-v1" data-lyrics="present">
		<h1 data-part="title">Đèn Sao <span data-part="opening">` + nested + `</span></h1>
		<div data-part="alt">Kính Giấy</div>
		<div data-part="composer">` + credit + `</div>
		<div data-part="lyricist">Mơ Sương</div>
		<div data-part="category">Mùa Vọng</div>
		<div data-part="opening">` + opening + `</div>
		<div data-part="lyrics">` + lyrics + `</div>
		<a data-part="asset" data-type="score" href="` + score + `">Bản nhạc giả</a>
		<a data-part="asset" data-type="audio" href="` + audio + `">Âm thanh giả</a>
	</main>`

	dir := t.TempDir()
	fixtureDir := filepath.Join(dir, "fixtures")
	if err := os.Mkdir(fixtureDir, 0700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "sources.json")
	for path, text := range map[string]string{configPath: configJSON, filepath.Join(fixtureDir, "star.html"): page} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := sources.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	source := cfg.Sources[0]
	hymns, err := sources.LoadFixtures(t.Context(), source, fixtureDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(hymns) != 1 || hymns[0].Title != "Đèn Sao" || hymns[0].OpeningLine != "" || hymns[0].Lyrics != "" || len(hymns[0].Assets) != 0 {
		t.Fatalf("unexpected metadata-only extraction: %+v", hymns)
	}
	src := filepath.Join(dir, "metadata.sqlite")
	func() {
		store, err := state.Open(t.Context(), src)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		if err := store.UpsertSource(t.Context(), state.Source{
			ID: source.ID, Origin: source.Origin, LyricMode: source.LyricMode, Enabled: true, ConfigHash: fixtureConfigHash,
		}); err != nil {
			t.Fatal(err)
		}
		// Simulate a caller accidentally passing extraction fields it should
		// have excluded. Only allowed metadata must reach the state file.
		h := hymns[0]
		h.OpeningLine, h.Lyrics = opening, lyrics
		h.Assets = []state.Asset{{URL: origin + score, Type: "score"}, {URL: origin + audio, Type: "audio"}}
		if err := store.UpsertHymn(t.Context(), h); err != nil {
			t.Fatal(err)
		}
	}()

	dropped := []string{opening, lyrics, nested, score, audio, "Bản nhạc giả", "Âm thanh giả"}
	assertCleanBytes := func(path string) {
		t.Helper()
		data := fileBytes(t, path)
		for _, field := range dropped {
			for _, text := range []string{field, normalize.Text(field)} {
				if bytes.Contains(data, []byte(text)) {
					t.Errorf("%s contains excluded text %q", path, text)
				}
			}
		}
	}
	assertCleanBytes(src)

	assertSearch := func(path string) {
		t.Helper()
		assertCleanBytes(path)
		reader := openSearch(t, path)
		for _, query := range []string{"Đèn Sao", "den sao", "kinh giay", "but muc do", "mơ sương"} {
			p := searchPage(t, reader, search.Query{Text: query, Category: "Mùa Vọng"})
			if len(p.Results) != 1 {
				t.Fatalf("metadata search %q returned %+v", query, p.Results)
			}
			r := p.Results[0]
			if r.Title != "Đèn Sao" || r.AlternateTitles != "Kính Giấy" || r.Composer != credit || r.Lyricist != "Mơ Sương" ||
				r.SourceID != config.SyntheticSourceID || r.URL != origin+"/hymns/star" || r.Language != "vi" ||
				!slices.Equal(r.Categories, []string{"Mùa Vọng"}) || r.OpeningLine != "" || len(r.Assets) != 0 {
				t.Errorf("unexpected metadata search result: %+v", r)
			}
		}
		for _, field := range dropped {
			for _, query := range []string{field, normalize.Text(field)} {
				if p := searchPage(t, reader, search.Query{Text: query}); len(p.Results) != 0 {
					t.Errorf("excluded field %q matched: %+v", query, p.Results)
				}
			}
		}
	}
	out := filepath.Join(dir, "index.sqlite")
	first := build(t, src, out)
	assertSearch(out)

	// Bypass the API to simulate an accidentally non-redacted database row.
	// State reads must not expose it; snapshot contents and ContentID remain
	// identical even if the underlying excluded fields are contaminated.
	updateSQLite(t, src, `UPDATE hymns SET opening_line = ?, lyrics = ?, assets_json = ?`, opening, lyrics,
		`[{"url":"`+origin+score+`","label":"Bản nhạc giả","type":"score"}]`)
	store, err := state.OpenReadOnly(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	active, err := store.ReadActiveHymns(t.Context())
	if err != nil || len(active) != 1 || active[0].LyricMode != config.LyricModeMetadataOnly ||
		active[0].OpeningLine != "" || active[0].Lyrics != "" || len(active[0].Assets) != 0 {
		t.Fatalf("state read exposed excluded content or lost persisted mode: %+v, %v", active, err)
	}
	out = filepath.Join(dir, "index-after-corruption.sqlite")
	if second := build(t, src, out); second.ContentID != first.ContentID {
		t.Fatal("excluded content changed searchable content ID")
	}
	assertSearch(out)
}
