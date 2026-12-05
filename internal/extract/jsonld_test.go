package extract_test

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"

	"msearch/internal/config"
	"msearch/internal/extract"
)

const (
	thanhcaSongFixture = "thanhcaidvn-song.html"
	thanhcaSource      = "thanhcaidvn"
	thanhcaBase        = "https://thanhca.id.vn/bai-hat/ban-mau-mot"
	thanhcaTitle       = "Bài Hát Mẫu Giả Định"
	thanhcaComposers   = "Nhạc Sĩ Giả Một, Nhạc Sĩ Giả Hai"
	thanhcaLyrics      = "Câu một giả định của đoạn đầu\nCâu hai giả định của đoạn đầu\n\n" +
		"Điệp khúc mẫu vang lên\nLòng con xin dâng lời ca\n\nĐoạn kết mẫu không có thật"
	thanhcaOpening  = "Bài Hát Mẫu Giả Định – Nhạc Sĩ Giả Một, Nhạc Sĩ Giả Hai. Câu một giả định của đoạn đầu, câu hai giả định của đoạn đầu."
	thanhcaMainText = thanhcaTitle + para + thanhcaComposers + para + thanhcaOpening
	thanhcaLyricKey = `"lyrics":`
)

var thanhcaSongAssets = []wantAsset{
	{"https://thanhca.id.vn/pdf/ban-mau-mot.pdf", "pdf", "Bản PDF Một"},
	{"https://thanhca.id.vn/pdf/ban-mau-hai.pdf", "pdf", "Bản PDF Hai"},
	{"https://thanhca.id.vn/img/bai-hat/ban-mau-mot.webp", "image", "Trang 1 mẫu"},
}

// jsonLDPage wraps one JSON-LD block in a page with a main h1 that matches the thanhcaidvn title rule.
func jsonLDPage(scripts ...string) string {
	var sb strings.Builder
	sb.WriteString(`<html><head><title>t</title>`)
	for _, s := range scripts {
		sb.WriteString(`<script type="application/ld+json">` + s + `</script>`)
	}
	sb.WriteString(`</head><body><main><h1>Bài Mẫu</h1><p>Mở đầu giả định</p></main></body></html>`)
	return sb.String()
}

// thanhcaRules returns the thanhcaidvn extract rules with JSON-LD reading enabled.
func thanhcaRules(t *testing.T) extract.Rules {
	t.Helper()
	rules := sourceRules(t, thanhcaSource, thanhcaBase)
	rules.JSONLD = true
	return rules
}

func extractPage(t *testing.T, html string, rules extract.Rules) extract.Page {
	t.Helper()
	page, err := extract.ExtractAll(strings.NewReader(html), rules)
	if err != nil {
		t.Fatalf("ExtractAll() error = %v", err)
	}
	return page
}

// thanhcaSongHTML returns the song fixture, without its lyrics member when withoutLyrics is set.
func thanhcaSongHTML(t *testing.T, withoutLyrics bool) string {
	t.Helper()
	raw, err := io.ReadAll(fixture(t, thanhcaSongFixture))
	if err != nil {
		t.Fatal(err)
	}
	if !withoutLyrics {
		return string(raw)
	}
	var kept []string
	removed := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, thanhcaLyricKey) {
			removed++
			continue
		}
		kept = append(kept, line)
	}
	if removed != 1 {
		t.Fatalf("removed %d lyrics lines from fixture, want 1", removed)
	}
	return strings.Join(kept, "\n")
}

func TestJSONLDSongTextAndAssets(t *testing.T) {
	page := extractPage(t, thanhcaSongHTML(t, false), thanhcaRules(t))
	if page.Title != thanhcaTitle || page.TitleFallback {
		t.Errorf("Title = %q, fallback %v; want %q, false", page.Title, page.TitleFallback, thanhcaTitle)
	}
	if want := thanhcaComposers + para + thanhcaLyrics; page.Text != want {
		t.Errorf("Text = %q; want %q", page.Text, want)
	}
	if page.Fallback {
		t.Error("Fallback = true; want false when lyrics are read from JSON-LD")
	}
	checkAssets(t, page.Assets, thanhcaSongAssets)
}

func TestJSONLDSongWithoutLyricsKeepsContentPath(t *testing.T) {
	page := extractPage(t, thanhcaSongHTML(t, true), thanhcaRules(t))
	if page.Title != thanhcaTitle || page.TitleFallback {
		t.Errorf("Title = %q, fallback %v; want %q, false", page.Title, page.TitleFallback, thanhcaTitle)
	}
	if page.Text != thanhcaMainText {
		t.Errorf("Text = %q; want %q", page.Text, thanhcaMainText)
	}
	if page.Fallback {
		t.Error("Fallback = true; want false")
	}
	checkAssets(t, page.Assets, thanhcaSongAssets)
}

func TestJSONLDDisabledIgnoresComposition(t *testing.T) {
	rules := thanhcaRules(t)
	rules.JSONLD = false
	page := extractPage(t, thanhcaSongHTML(t, false), rules)
	if page.Text != thanhcaMainText {
		t.Errorf("Text = %q; want the main content %q", page.Text, thanhcaMainText)
	}
	if page.Title != thanhcaTitle || page.TitleFallback || page.Fallback {
		t.Errorf("Title = %q, title fallback %v, fallback %v; want %q, false, false",
			page.Title, page.TitleFallback, page.Fallback, thanhcaTitle)
	}
	checkAssets(t, page.Assets, nil)
}

func TestJSONLDFirstUsableBlockIsUsed(t *testing.T) {
	const malformed = `{"@type": "MusicComposition", `
	const website = `{"@context":"https://schema.org","@type":"WebSite","name":"Thánh Ca Mẫu"}`
	const composition = `{"@type":"MusicComposition","composer":{"@type":"Person","name":"Nhạc Sĩ Giả Ba"},` +
		`"lyrics":{"text":"Dòng một giả định\n---\nDòng hai giả định"},` +
		`"image":"https://thanhca.id.vn/img/bai-hat/ban-mau-ba.webp"}`
	html := `<html><head><title>t</title>` +
		`<script type="application/ld+json">` + malformed + `</script>` +
		`<script type="application/ld+json">` + website + `</script>` +
		`<script type=" Application/LD+JSON ">` + composition + `</script>` +
		`</head><body><main><h1>Bài Mẫu Ba</h1><p>Mở đầu giả định</p></main></body></html>`
	page := extractPage(t, html, thanhcaRules(t))
	const wantText = "Nhạc Sĩ Giả Ba" + para + "Dòng một giả định" + para + "Dòng hai giả định"
	if page.Text != wantText || page.Fallback {
		t.Errorf("Text = %q, fallback %v; want %q, false", page.Text, page.Fallback, wantText)
	}
	checkAssets(t, page.Assets, []wantAsset{{"https://thanhca.id.vn/img/bai-hat/ban-mau-ba.webp", "image", ""}})
}

func TestJSONLDNoCompositionKeepsContentPath(t *testing.T) {
	html := jsonLDPage(`{"@context":"https://schema.org","@type":"WebSite","name":"Thánh Ca Mẫu"}`)
	on := extractPage(t, html, thanhcaRules(t))
	off := thanhcaRules(t)
	off.JSONLD = false
	want := extractPage(t, html, off)
	if on.Text != want.Text || on.Fallback != want.Fallback || on.Title != want.Title {
		t.Errorf("with JSON-LD without a composition: Text %q, fallback %v; want %q, fallback %v",
			on.Text, on.Fallback, want.Text, want.Fallback)
	}
	checkAssets(t, on.Assets, nil)
}

func TestJSONLDAssetURLChecksDropCandidates(t *testing.T) {
	rules := extract.Rules{JSONLD: true, Base: mustURL(t, thanhcaBase), Assets: []config.AssetRule{{
		Type: "pdf", Tag: config.AssetTagJSONLD, URL: regexp.MustCompile(`^https?://[^?#]+$`),
	}}}
	html := jsonLDPage(`{"@type":"MusicComposition","hasPart":[` +
		`{"name":"Http","url":"http://thanhca.id.vn/pdf/a.pdf"},` +
		`{"name":"Userinfo","url":"https://u:p@thanhca.id.vn/pdf/b.pdf"},` +
		`{"name":"Off origin","url":"https://other.example/pdf/c.pdf"},` +
		`{"name":"Fragment","url":"https://thanhca.id.vn/pdf/d.pdf#top"}]}`)
	checkAssets(t, extractAssets(t, html, rules), []wantAsset{{"https://thanhca.id.vn/pdf/d.pdf", "pdf", "Fragment"}})
}

func TestJSONLDAssetFailingRuleRegexpDropped(t *testing.T) {
	html := jsonLDPage(`{"@type":"MusicComposition","hasPart":[` +
		`{"name":"Zip","url":"https://thanhca.id.vn/pdf/f.zip"},` +
		`{"name":"Nested","url":"https://thanhca.id.vn/pdf/sub/g.pdf"}],` +
		`"image":{"url":"https://thanhca.id.vn/img/bai-mau/x.webp"}}`)
	checkAssets(t, extractAssets(t, html, thanhcaRules(t)), nil)
}

func TestJSONLDAssetDedupesHTMLAsset(t *testing.T) {
	rules := extract.Rules{JSONLD: true, Base: mustURL(t, thanhcaBase), Assets: []config.AssetRule{
		{Type: "pdf", Tag: "a", Within: paths(t, "main"), URL: regexp.MustCompile(`\.pdf$`)},
		{Type: "pdf", Tag: config.AssetTagJSONLD, URL: regexp.MustCompile(`\.pdf$`)},
	}}
	html := `<html><head><title>t</title><script type="application/ld+json">` +
		`{"@type":"MusicComposition","hasPart":[` +
		`{"name":"Bản PDF Một","url":"https://thanhca.id.vn/pdf/ban-mau-mot.pdf"},` +
		`{"name":"Bản PDF Hai","url":"https://thanhca.id.vn/pdf/ban-mau-hai.pdf"}]}` +
		`</script></head><body><main><h1>Bài Mẫu</h1>` +
		`<a href="https://thanhca.id.vn/pdf/ban-mau-mot.pdf">Tải bản PDF</a></main></body></html>`
	checkAssets(t, extractAssets(t, html, rules), []wantAsset{
		{"https://thanhca.id.vn/pdf/ban-mau-mot.pdf", "pdf", "Tải bản PDF"},
		{"https://thanhca.id.vn/pdf/ban-mau-hai.pdf", "pdf", "Bản PDF Hai"},
	})
}

func TestJSONLDAssetsCappedAtEight(t *testing.T) {
	var parts []string
	var want []wantAsset
	for i := range 10 {
		parts = append(parts, fmt.Sprintf(`{"name":"Mục %d","url":"https://thanhca.id.vn/pdf/ban-mau-%d.pdf"}`, i, i))
		if i < 8 {
			want = append(want, wantAsset{fmt.Sprintf("https://thanhca.id.vn/pdf/ban-mau-%d.pdf", i), "pdf", fmt.Sprintf("Mục %d", i)})
		}
	}
	html := jsonLDPage(`{"@type":"MusicComposition","hasPart":[` + strings.Join(parts, ",") + `]}`)
	checkAssets(t, extractAssets(t, html, thanhcaRules(t)), want)
}

func TestJSONLDAssetLabelsAreWhitespaceCollapsed(t *testing.T) {
	html := jsonLDPage(`{"@type":"MusicComposition","hasPart":[` +
		`{"name":"Bản\n  PDF\tMột   hai","url":"https://thanhca.id.vn/pdf/ban-mau-tab.pdf"}],` +
		`"image":{"name":"Trang\r\n1\t\tmẫu","url":"https://thanhca.id.vn/img/bai-hat/ban-mau-tab.webp"}}`)
	checkAssets(t, extractAssets(t, html, thanhcaRules(t)), []wantAsset{
		{"https://thanhca.id.vn/pdf/ban-mau-tab.pdf", "pdf", "Bản PDF Một hai"},
		{"https://thanhca.id.vn/img/bai-hat/ban-mau-tab.webp", "image", "Trang 1 mẫu"},
	})
}
