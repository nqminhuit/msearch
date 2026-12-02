package sources

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"msearch/internal/config"
	"msearch/internal/state"
)

var synthetic = config.Source{ID: config.SyntheticSourceID, Origin: "https://synthetic.invalid", LyricMode: config.LyricModeSynthetic}

const validDir = "../../testdata/sources/synthetic"

func TestLoadFixturesDeterministic(t *testing.T) {
	got, err := LoadFixtures(t.Context(), synthetic, validDir)
	if err != nil {
		t.Fatal(err)
	}
	again, err := LoadFixtures(t.Context(), synthetic, validDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 14 || !reflect.DeepEqual(got, again) {
		t.Fatalf("fixture corpus size or extraction not stable: %d, %d", len(got), len(again))
	}
	bySlug := make(map[string]state.Hymn)
	for i, h := range got {
		if i > 0 && h.URL <= got[i-1].URL {
			t.Fatalf("not in sorted, unique URL order at %s", h.URL)
		}
		slug, ok := strings.CutPrefix(h.URL, synthetic.Origin+"/hymns/")
		if !ok || h.SourceID != synthetic.ID || h.Title == "" || h.ParserVersion != ParserVersion {
			t.Fatalf("invalid fixture identity: %+v", h)
		}
		bySlug[slug] = h
		for _, asset := range h.Assets {
			if !strings.HasPrefix(asset.URL, synthetic.Origin+"/") {
				t.Fatalf("asset left configured origin: %+v", asset)
			}
		}
	}
	want := state.Hymn{
		SourceID: "synthetic", URL: "https://synthetic.invalid/hymns/manh-trang", ParserVersion: ParserVersion,
		Title: "Mảnh Trăng Dành Đức Mẹ", AlternateTitles: "Trăng Cất Trong Túi", Composer: "Bút Lam Mơ", Lyricist: "Mực Khói",
		OpeningLine: "Con treo mảnh trăng nhỏ",
		Lyrics:      "Khổ 1\nCon treo mảnh trăng nhỏ\nTrên nhánh lá vừa mưa\n\nĐiệp khúc\nXin Mẹ hong giùm ánh bạc\nCho khu vườn bớt thưa",
		Categories:  []string{"Đức Mẹ", "Thánh Ca"},
		Assets: []state.Asset{
			{URL: "https://synthetic.invalid/assets/manh-trang.pdf?b=2&a=x+y", Label: "Bản nhạc giả lập", Type: "score"},
			{URL: "https://synthetic.invalid/assets/manh-trang.ogg?mix=quiet", Label: "Âm thanh giả lập", Type: "audio"},
		},
	}
	if !reflect.DeepEqual(bySlug["manh-trang"], want) {
		t.Fatalf("folio-v1 extraction:\n got %+v\nwant %+v", bySlug["manh-trang"], want)
	}
	card := bySlug["hat-suong"]
	if card.Title != "Thánh Ca Hạt Sương" || card.Composer != "Phím Rêu; Dây Lá Non" || card.Lyricist != "Trang Cỏ" ||
		card.AlternateTitles != "Sương Cất Lời; Nốt Nhạc Trên Cỏ" || !strings.Contains(card.Lyrics, "đường chỉ bạc\n\nĐiệp khúc\n") {
		t.Fatalf("card-v1 extraction: %+v", card)
	}
	if plain := bySlug["dai-may"]; plain.Lyrics != "" || plain.OpeningLine == "" || plain.Lyricist != "Sợi Vải Biếc" {
		t.Fatalf("lyric-optional extraction: %+v", plain)
	}
	if recovered := bySlug["chuong-giay"]; recovered.Lyrics != "Chuông giấy rung bên hiên\nGiấu nếp gấp thứ bảy\n\nEm vẽ một đường ngân\nLên rìa trời vừa tạnh" ||
		!reflect.DeepEqual(recovered.Categories, []string{"Chiều", "Thánh Ca"}) {
		t.Fatalf("malformed HTML recovery: %+v", recovered)
	}
}

func TestParseRejectsInvalidSamples(t *testing.T) {
	for file, reason := range map[string]string{
		"drift.html":       "lyric block does not match lyric declaration",
		"not-a-hymn.html":  "expected exactly one synthetic hymn container",
		"unsafe-link.html": "asset URL must use the configured .invalid origin",
	} {
		t.Run(file, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("../../testdata/sources/invalid", file))
			if err != nil {
				t.Fatal(err)
			}
			got, err := ParseHymn(synthetic, strings.TrimSuffix(file, ".html"), bytes.NewReader(data))
			if err == nil || !strings.Contains(err.Error(), reason) || !reflect.DeepEqual(got, state.Hymn{}) {
				t.Fatalf("got %+v, %v; want no hymn and %q", got, err, reason)
			}
		})
	}
}

func TestParseChecksSourceAndLayout(t *testing.T) {
	const page = `<main data-synthetic-hymn="card-v1" data-lyrics="none"><h1 data-part="title">Nụ Giấy</h1></main>`
	cases := []struct {
		name, origin, slug, input string
	}{
		{"non synthetic origin", "https://other.example", "slug", page},
		{"literal port", "https://demo.invalid:443", "slug", page},
		{"unsupported scheme", "http://demo.invalid", "slug", page},
		{"path injection", synthetic.Origin, "../slug", page},
		{"unsupported layout", synthetic.Origin, "slug", strings.Replace(page, "card-v1", "card-v2", 1)},
		{"missing title", synthetic.Origin, "slug", strings.Replace(page, `data-part="title"`, "", 1)},
		{"empty title", synthetic.Origin, "slug", strings.Replace(page, "Nụ Giấy", "<nav>Not lyrics</nav>", 1)},
		{"duplicate record", synthetic.Origin, "slug", page + page},
		{"invalid UTF-8", synthetic.Origin, "slug", page + "\xff"},
		{"oversized reader", synthetic.Origin, "slug", page + strings.Repeat(" ", maxPageBytes)},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			src := synthetic
			src.Origin = tt.origin
			if got, err := ParseHymn(src, tt.slug, strings.NewReader(tt.input)); err == nil {
				t.Fatalf("unexpectedly parsed %+v", got)
			}
		})
	}
	for _, src := range []config.Source{
		{ID: "other", Origin: synthetic.Origin, LyricMode: config.LyricModeSynthetic},
		{ID: config.SyntheticSourceID, Origin: synthetic.Origin, LyricMode: "unknown"},
	} {
		if got, err := ParseHymn(src, "slug", strings.NewReader(page)); err == nil {
			t.Fatalf("unexpectedly parsed %+v", got)
		}
	}
}

func TestResolveLink(t *testing.T) {
	page, err := url.Parse("https://demo.invalid/hymns/slug")
	if err != nil {
		t.Fatal(err)
	}
	for href, want := range map[string]string{
		"../assets/score%20test.pdf?x=one+two&x=three&%75tm_source=test&z=%2B#part": "https://demo.invalid/assets/score%20test.pdf?x=one+two&x=three&z=%2B",
		"https://DEMO.invalid/files/a.ogg?FBCLID=test":                              "https://demo.invalid/files/a.ogg",
		"sheet.svg?utm_custom=kept&view=1":                                          "https://demo.invalid/hymns/sheet.svg?utm_custom=kept&view=1",
	} {
		if got, err := resolveLink(page, href); err != nil || got != want {
			t.Errorf("%q => %q, %v; want %q", href, got, err, want)
		}
	}
	for _, href := range []string{
		"", "#frag", "//demo.invalid/file", "https://other.invalid/file", "http://demo.invalid/file",
		"https://demo.invalid:443/file", "https://demo.invalid@other.invalid/file", "https://user@demo.invalid/file",
		"https:/missing-host", "https:opaque", "javascript:void(0)", "data:application/pdf;base64,AA", "file:///file",
		"/a\\b", "/a%5Cb", "/a?x=%00", "/a?x=%G0", "/a#%0d", "/a\tb", "/a b", "/a?x=line\n",
	} {
		if got, err := resolveLink(page, href); err == nil {
			t.Errorf("%q was accepted as %q", href, got)
		}
	}
}

func TestLoadFixturesLocalBounds(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		if got, err := LoadFixtures(t.Context(), synthetic, t.TempDir()); err == nil || got != nil {
			t.Fatalf("accepted empty fixtures: %v, %v", got, err)
		}
	})
	t.Run("oversized file", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "too-big.html"), make([]byte, maxPageBytes+1), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := LoadFixtures(t.Context(), synthetic, dir); err == nil || !strings.Contains(err.Error(), "exceeds") || got != nil {
			t.Fatalf("accepted oversized fixtures: %v, %v", got, err)
		}
	})
	t.Run("symlink", func(t *testing.T) {
		dir := t.TempDir()
		target, err := filepath.Abs(filepath.Join(validDir, "manh-trang.html"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "symlink.html")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if got, err := LoadFixtures(t.Context(), synthetic, dir); err == nil || got != nil {
			t.Fatalf("accepted symlink: %v, %v", got, err)
		}
	})
}

const webSourceJSON = `{"id":"dieuca","origin":"https://dieuca.net","lyric_mode":"metadata-only","user_agent":"msearch/0.1 (+local)","seeds":["https://dieuca.net/","https://dieuca.net/search/label/x?max-results=20"],"sitemaps":"robots","follow":"^/theloai/","pages":"^/nhac/\\d+-","content":["#post-body",".entry-content","article"],"exclude":[".share","nav"]}`

func TestRejectsWebSource(t *testing.T) {
	cfg, err := config.Load(strings.NewReader(`{"sources":[` + webSourceJSON + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	web := cfg.Sources[0]
	if _, err := ParseHymn(web, "x", strings.NewReader("<html></html>")); err == nil {
		t.Fatal("ParseHymn accepted a web source")
	}
	hymns, err := LoadFixtures(t.Context(), web, validDir)
	if err == nil || hymns != nil {
		t.Fatalf("LoadFixtures(web) = %d hymns, %v; want nil and error", len(hymns), err)
	}
}
