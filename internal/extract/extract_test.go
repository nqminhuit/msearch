package extract_test

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/iotest"
	"unicode/utf8"

	"msearch/internal/config"
	"msearch/internal/extract"
	"msearch/internal/state"
)

const (
	dieucaFixture   = "dieuca-post.html"
	truongcaFixture = "truongca-page.html"

	para       = "\n\n"
	inputLimit = 2 << 20
	titleTag   = "<title>t</title>"
	stubTitle  = "t"
	titleRule  = "h1 strong"

	dieucaTitle  = "Bài Ca Thử Nghiệm – Nhạc Sĩ Giả"
	dieucaSite   = "Điệu Ca Mẫu"
	dieucaShare  = "Chia sẻ lên mạng xã hội"
	dieucaLyrics = "Câu một của đoạn đầu tiên\nCâu hai vang lên khẽ khàng\n\nĐiệp khúc: hát mừng ngày mới\nLòng con xin dâng lời ca"
	dieucaBody   = dieucaTitle + para + dieucaLyrics + para + dieucaShare

	truongcaTitle    = "Sheet Lời Ngợi Khen Giả Định PDF (Tên Giả Định), hợp âm"
	truongcaRuleName = "Lời Ngợi Khen Giả Định"
	truongcaBody     = truongcaTitle + para + "Tên Giả Định" + para + "Tải về" + para + "Lời lyrics" + para +
		"Ngợi khen Chúa trong ngày mới\nMuôn tiếng hát vang lên" + para +
		"Xin cho con luôn bước theo\nĐường ngay chính bình an"
)

type extractCase struct {
	name         string
	fixture      string // testdata file name; used instead of html when set
	html         string
	content      []string
	exclude      []string
	titleOnly    bool     // only Title is asserted, for pages whose body text is not the point
	title        []string // per-source title rules, e.g. "h1 strong"
	wantTitle    string
	wantText     string
	wantFallback bool
	// wantTitleFallback: title rules were given but none matched, so Title is the default h1 or <title>.
	wantTitleFallback bool
	wantErr           error
}

func sel(t *testing.T, s string) config.Selector {
	t.Helper()
	got, err := config.ParseSelector(s)
	if err != nil {
		t.Fatalf("ParseSelector(%q): %v", s, err)
	}
	return got
}

func sels(t *testing.T, ss ...string) []config.Selector {
	t.Helper()
	out := make([]config.Selector, 0, len(ss))
	for _, s := range ss {
		out = append(out, sel(t, s))
	}
	return out
}

func fixture(t *testing.T, name string) io.Reader {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return strings.NewReader(string(b))
}

func paths(t *testing.T, ss ...string) []config.SelectorPath {
	t.Helper()
	out := make([]config.SelectorPath, 0, len(ss))
	for _, s := range ss {
		p, err := config.ParseSelectorPath(s)
		if err != nil {
			t.Fatalf("ParseSelectorPath(%q): %v", s, err)
		}
		out = append(out, p)
	}
	return out
}

func runCases(t *testing.T, cases []extractCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var r io.Reader = strings.NewReader(c.html)
			if c.fixture != "" {
				r = fixture(t, c.fixture)
			}
			got, err := extract.Extract(r, sels(t, c.content...), sels(t, c.exclude...), paths(t, c.title...))
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("Extract() error = %v; want %v", err, c.wantErr)
			}
			if c.wantErr != nil {
				return
			}
			if got.Title != c.wantTitle {
				t.Errorf("Title = %q; want %q", got.Title, c.wantTitle)
			}
			if got.TitleFallback != c.wantTitleFallback {
				t.Errorf("TitleFallback = %v; want %v", got.TitleFallback, c.wantTitleFallback)
			}
			if c.titleOnly {
				return
			}
			if got.Text != c.wantText {
				t.Errorf("Text = %q; want %q", got.Text, c.wantText)
			}
			if got.Fallback != c.wantFallback {
				t.Errorf("Fallback = %v; want %v", got.Fallback, c.wantFallback)
			}
		})
	}
}

func TestExtractDieucaPost(t *testing.T) {
	runCases(t, []extractCase{
		{
			name:      "content and exclude",
			fixture:   dieucaFixture,
			content:   []string{"#post-body"},
			exclude:   []string{"header", ".share-buttons"},
			wantTitle: dieucaTitle,
			wantText:  dieucaLyrics,
		},
		{
			name:      "no selectors uses body and first h1",
			fixture:   dieucaFixture,
			wantTitle: dieucaSite,
			wantText:  dieucaBody,
		},
		{
			name:      "exclude header moves title to post h1",
			fixture:   dieucaFixture,
			exclude:   []string{"header"},
			wantTitle: dieucaTitle,
			wantText:  dieucaBody,
		},
		{
			name:      "content keeps share text when not excluded",
			fixture:   dieucaFixture,
			content:   []string{"#post-body"},
			wantTitle: dieucaSite,
			wantText:  dieucaLyrics + para + dieucaShare,
		},
	})
}

func TestExtractTruongcaPage(t *testing.T) {
	runCases(t, []extractCase{
		{
			name:      "no selectors",
			fixture:   truongcaFixture,
			wantTitle: truongcaTitle,
			wantText:  truongcaBody,
		},
		{
			name:      "exclude by class",
			fixture:   truongcaFixture,
			exclude:   []string{".links"},
			wantTitle: truongcaTitle,
			wantText:  "Sheet Lời Ngợi Khen Giả Định PDF (Tên Giả Định), hợp âm\n\nTên Giả Định\n\nLời lyrics\n\nNgợi khen Chúa trong ngày mới\nMuôn tiếng hát vang lên\n\nXin cho con luôn bước theo\nĐường ngay chính bình an",
		},
		{
			name:         "missing content selector falls back to body",
			fixture:      truongcaFixture,
			content:      []string{"#missing"},
			wantTitle:    truongcaTitle,
			wantText:     truongcaBody,
			wantFallback: true,
		},
		{
			name:      "exclude by tag and unmatched id",
			fixture:   truongcaFixture,
			exclude:   []string{"#x", "i"},
			wantTitle: truongcaTitle,
			wantText:  "Sheet Lời Ngợi Khen Giả Định PDF (Tên Giả Định), hợp âm\n\nTải về\n\nLời lyrics\n\nNgợi khen Chúa trong ngày mới\nMuôn tiếng hát vang lên\n\nXin cho con luôn bước theo\nĐường ngay chính bình an",
		},
	})
}

func TestExtractTitleRules(t *testing.T) {
	runCases(t, []extractCase{
		{
			name:      "strong inside the h1 is the title",
			fixture:   truongcaFixture,
			title:     []string{titleRule},
			wantTitle: truongcaRuleName,
			wantText:  truongcaBody,
		},
		{
			name:      "no composer and piano suffix",
			html:      `<h1 class="downloadtitle">Sheet <strong>Bài A</strong> PDF, hợp âm Piano</h1>`,
			title:     []string{titleRule},
			wantTitle: "Bài A",
			titleOnly: true,
		},
		{
			name:      "first rule without a match uses the next rule",
			fixture:   truongcaFixture,
			title:     []string{".missing b", titleRule},
			wantTitle: truongcaRuleName,
			wantText:  truongcaBody,
		},
		{
			name:              "rules miss and the h1 is the fallback",
			fixture:           truongcaFixture,
			title:             []string{"h2 strong"},
			wantTitle:         truongcaTitle,
			wantTitleFallback: true,
			wantText:          truongcaBody,
		},
		{
			name:      "blank first match does not stop the search",
			html:      "<h1><strong> </strong></h1><h1><strong>Thật</strong></h1>",
			title:     []string{titleRule},
			wantTitle: "Thật",
			titleOnly: true,
		},
		{
			name:      "match inside an excluded ancestor is ignored",
			html:      `<div class="ads"><h1><strong>Quảng cáo</strong></h1></div><h1><strong>Bài</strong></h1>`,
			exclude:   []string{".ads"},
			title:     []string{titleRule},
			wantTitle: "Bài",
			titleOnly: true,
		},
		{
			name:              "rules miss and <title> is the fallback",
			html:              "<title>Tựa</title><p>x</p>",
			title:             []string{titleRule},
			wantTitle:         "Tựa",
			wantTitleFallback: true,
			titleOnly:         true,
		},
		{
			name:    "rules miss and no title anywhere",
			html:    "<p>only text</p>",
			title:   []string{titleRule},
			wantErr: extract.ErrNoTitle,
		},
	})
}

func TestExtractTitles(t *testing.T) {
	runCases(t, []extractCase{
		{
			name:      "title collapses whitespace and nbsp",
			html:      "<html><head><title>  A &nbsp;\n B </title></head><body><p>x</p></body></html>",
			wantTitle: "A B",
			wantText:  "x",
		},
		{
			name:      "skips blank and excluded h1",
			html:      "<title>t</title><h1> </h1><h1 class=\"x\">Skip</h1><h1>Real<br>Title</h1>",
			exclude:   []string{".x"},
			wantTitle: "Real Title",
			titleOnly: true,
		},
		{
			name:    "no h1 and no title",
			html:    "<p>only text</p>",
			wantErr: extract.ErrNoTitle,
		},
		{
			name:    "blank title and empty h1",
			html:    "<title> </title><h1></h1><p>x</p>",
			wantErr: extract.ErrNoTitle,
		},
		{
			name:    "svg title is not the page title",
			html:    "<body><svg><title>Icon</title></svg><p>x</p></body>",
			wantErr: extract.ErrNoTitle,
		},
	})
}

func TestExtractText(t *testing.T) {
	runCases(t, []extractCase{
		{
			name:      "top-most matches only in document order",
			html:      titleTag + "<div id=\"a\"><p>one</p><div class=\"b\"><p>two</p></div></div><div class=\"b\"><p>three</p></div>",
			content:   []string{".b", "#a"},
			wantTitle: stubTitle,
			wantText:  "one\n\ntwo\n\nthree",
		},
		{
			name:      "svg, script, style, hidden and aria-hidden are dropped",
			html:      titleTag + "<div id=\"c\">keep<script>s</script><style>st</style><noscript>n</noscript><template>t2</template><span hidden>h</span><span aria-hidden=\" TRUE \">ah</span><svg><text>sv</text></svg> end</div>",
			content:   []string{"#c"},
			wantTitle: stubTitle,
			wantText:  "keep end",
		},
		{
			name:      "body path line and paragraph breaks",
			html:      titleTag + "<p>a  b</p><p>c<br>d</p><ul><li>x</li><li>y</li></ul><p>e<br><br><br>f</p><p>g&nbsp;&nbsp;h</p><table><tr><td>i</td><td>j</td></tr><tr><td>k</td></tr></table>",
			wantTitle: stubTitle,
			wantText:  "a b\n\nc\nd\n\nx\ny\n\ne\n\nf\n\ng h\n\ni j\nk",
		},
		{
			name:      "nav inside a content match is kept",
			html:      titleTag + "<div id=\"c\"><nav>menu</nav> body</div>",
			content:   []string{"#c"},
			wantTitle: stubTitle,
			wantText:  "menu body",
		},
		{
			name:      "blank content match gives empty text without fallback",
			html:      titleTag + "<div id=\"c\"> </div>",
			content:   []string{"#c"},
			wantTitle: stubTitle,
			wantText:  "",
		},
		{
			name:         "excluded element cannot be a content match",
			html:         titleTag + "<div class=\"x\" id=\"c\">hidden</div><p>body</p>",
			content:      []string{"#c"},
			exclude:      []string{".x"},
			wantTitle:    stubTitle,
			wantText:     "body",
			wantFallback: true,
		},
	})
}

func TestExtractInvalidUTF8AndNUL(t *testing.T) {
	got, err := extract.Extract(strings.NewReader("<title>t</title><p>a\xffb\x00c</p>"), nil, nil, nil)
	if err != nil {
		t.Fatalf("Extract() error = %v; want nil", err)
	}
	if !utf8.ValidString(got.Text) {
		t.Errorf("Text %q is not valid UTF-8", got.Text)
	}
	if strings.Contains(got.Text, "\x00") {
		t.Errorf("Text %q contains a NUL byte", got.Text)
	}
	if !strings.Contains(got.Text, "a") || !strings.Contains(got.Text, "c") {
		t.Errorf("Text %q; want it to keep the text around the bad bytes", got.Text)
	}
}

// paddedPage returns a page of exactly total bytes whose tail is an HTML comment.
func paddedPage(total int) string {
	const prefix = titleTag + "<p>x</p><!--"
	const suffix = "-->"
	return prefix + strings.Repeat(" ", total-len(prefix)-len(suffix)) + suffix
}

func TestExtractInputLimit(t *testing.T) {
	runCases(t, []extractCase{
		{
			name:      "exactly 2 MiB is accepted",
			html:      paddedPage(inputLimit),
			wantTitle: stubTitle,
			titleOnly: true,
		},
		{
			name:    "one byte over 2 MiB is rejected",
			html:    paddedPage(inputLimit + 1),
			wantErr: extract.ErrTooLarge,
		},
	})
}

func TestExtractReadError(t *testing.T) {
	errBoom := errors.New("boom")
	r := io.MultiReader(strings.NewReader("<p>"), iotest.ErrReader(errBoom))
	_, err := extract.Extract(r, nil, nil, nil)
	if !errors.Is(err, errBoom) {
		t.Fatalf("Extract() error = %v; want it to wrap %v", err, errBoom)
	}
}

func TestVersion(t *testing.T) {
	if extract.Version != "generic-v1" {
		t.Fatalf("Version = %q; want %q", extract.Version, "generic-v1")
	}
}

const (
	truongcaBase = "https://truongca.com/nhac/123-bai-mau"
	dieucaBase   = "https://www.dieuca.net/2026/01/bai-mau.html"
	driveHost    = "https://drive.google.com"
)

type wantAsset struct{ URL, Type, Label string }

// truongcaPage places reserve links, sheet images and sidebar images in the markup of the truongca source.
func truongcaPage(reserve, sheet, side string) string {
	return `<html><head><title>t</title><link rel="image_src" href="/images/sheet/thumb/123-bai-mau/123-bai-mau-0.jpg"></head>` +
		`<body><div class="mb-3"><h1><strong>Bài Mẫu</strong></h1><p class="reserve-description">` + reserve + `</p>` +
		`<div id="sheet">` + sheet + `</div><p>Lời ca</p></div><div class="col-md-4">` + side + `</div></body></html>`
}

// dieucaPage wraps body in the post content and aside outside it.
func dieucaPage(body, aside string) string {
	return `<html><head><title>t</title></head><body><aside>` + aside + `</aside><div class="post-body">` + body + `</div></body></html>`
}

// sourceRules loads the real config and returns the extract rules of the source with id.
func sourceRules(t *testing.T, id, base string) extract.Rules {
	t.Helper()
	file, err := os.Open("../../config/sources.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	cfg, err := config.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range cfg.Sources {
		if src.ID == id {
			u, err := url.Parse(base)
			if err != nil {
				t.Fatal(err)
			}
			return extract.Rules{Content: src.Content, Exclude: src.Exclude, Title: src.Title,
				Assets: src.Assets, AssetHosts: src.AssetHosts, Base: u, StreamedSegments: src.StreamedSegments}
		}
	}
	t.Fatalf("source %q not in config", id)
	return extract.Rules{}
}

func extractAssets(t *testing.T, html string, rules extract.Rules) []state.Asset {
	t.Helper()
	page, err := extract.ExtractAll(strings.NewReader(html), rules)
	if err != nil {
		t.Fatalf("ExtractAll() error = %v", err)
	}
	return page.Assets
}

func checkAssets(t *testing.T, got []state.Asset, want []wantAsset) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("assets = %d %+v; want %d %+v", len(got), got, len(want), want)
	}
	for i, a := range got {
		if w := want[i]; a.URL != w.URL || a.Type != w.Type || a.Label != w.Label {
			t.Errorf("asset %d = {%q %q %q}; want %+v", i, a.URL, a.Type, a.Label, w)
		}
	}
}

func TestExtractTruongcaAssets(t *testing.T) {
	page := truongcaPage(
		`<a href="https://truongca.com/images/sheet/pdf/b/bai-mau-tac-gia-truongca.com.pdf">Tải PDF</a>`,
		`<img src="/images/sheet/nhac/123-bai-mau/123-bai-mau-0.jpg" alt="Trang 1">`+
			`<img src="/images/sheet/nhac/123-bai-mau/123-bai-mau-1.jpg" alt="Trang 2">`+
			`<img src="/images/sheet/art/123-bai-mau/123-bai-mau-0.jpg" alt="Art">`+
			`<a href="https://pdf.mirror.example/download/123.pdf">Mirror</a>`,
		`<img src="/images/sheet/thumb-small/123-bai-mau/123-bai-mau-0.jpg" alt="Small">`)
	checkAssets(t, extractAssets(t, page, sourceRules(t, "truongca", truongcaBase)), []wantAsset{
		{"https://truongca.com/images/sheet/pdf/b/bai-mau-tac-gia-truongca.com.pdf", "pdf", "Tải PDF"},
		{"https://truongca.com/images/sheet/nhac/123-bai-mau/123-bai-mau-0.jpg", "image", "Trang 1"},
		{"https://truongca.com/images/sheet/nhac/123-bai-mau/123-bai-mau-1.jpg", "image", "Trang 2"},
	})
}

func TestExtractDriveLinkAndIframeCollapseToOneAsset(t *testing.T) {
	page := dieucaPage(
		`<p><a href="https://drive.google.com/file/d/AbC_123-xyz/view?usp=drive_link">Bài Mẫu</a></p>`+
			`<div class="plugin-box"><iframe src="https://drive.google.com/file/d/Midi999/preview"></iframe></div>`+
			`<div class="pdf-container"><iframe src="https://drive.google.com/file/d/AbC_123-xyz/preview"></iframe></div>`,
		`<a href="https://drive.google.com/file/d/Side777/view">Bên</a>`)
	checkAssets(t, extractAssets(t, page, sourceRules(t, "dieuca", dieucaBase)), []wantAsset{
		{"https://drive.google.com/uc?export=download&id=AbC_123-xyz", "pdf", "Bài Mẫu"},
	})
}

func TestExtractDriveLegacyIframeAddsNothing(t *testing.T) {
	page := dieucaPage(
		`<a href="https://drive.google.com/file/d/Old2020/view">Tải về</a>`+
			`<iframe src="https://drive.google.com/file/d/Old2020/preview" width="960" height="2000"></iframe>`, "")
	checkAssets(t, extractAssets(t, page, sourceRules(t, "dieuca", dieucaBase)), []wantAsset{
		{"https://drive.google.com/uc?export=download&id=Old2020", "pdf", "Tải về"},
	})
}

func TestExtractAssetsCappedAtEight(t *testing.T) {
	var sheet strings.Builder
	for i := range 10 {
		fmt.Fprintf(&sheet, `<img src="/images/sheet/nhac/123-bai-mau/123-bai-mau-%d.jpg" alt="Trang %d">`, i, i)
	}
	got := extractAssets(t, truongcaPage("", sheet.String(), ""), sourceRules(t, "truongca", truongcaBase))
	want := make([]wantAsset, 8)
	for i := range want {
		want[i] = wantAsset{fmt.Sprintf("https://truongca.com/images/sheet/nhac/123-bai-mau/123-bai-mau-%d.jpg", i), "image", fmt.Sprintf("Trang %d", i)}
	}
	checkAssets(t, got, want)
}

func TestExtractAssetsDedupeAndNormalize(t *testing.T) {
	truongca := sourceRules(t, "truongca", truongcaBase)
	mirror := extract.Rules{Content: truongca.Content, Exclude: truongca.Exclude, Base: truongca.Base,
		Assets: []config.AssetRule{{Type: "pdf", Tag: "a", Within: paths(t, "#sheet"), URL: regexp.MustCompile(`\.pdf$`)}}}
	mirrorHosts := mirror
	mirrorHosts.AssetHosts = []string{"https://pdf.mirror.example"}
	const img0 = `/images/sheet/nhac/123-bai-mau/123-bai-mau-0.jpg`
	cases := []struct {
		name  string
		sheet string
		rules extract.Rules
		want  []wantAsset
	}{
		{"same image twice", `<img src="` + img0 + `" alt="Trang 1"><img src="` + img0 + `" alt="Trang 1">`, truongca,
			[]wantAsset{{"https://truongca.com" + img0, "image", "Trang 1"}}},
		{"fragment dropped", `<img src="` + img0 + `#p2" alt="Trang 1">`, truongca,
			[]wantAsset{{"https://truongca.com" + img0, "image", "Trang 1"}}},
		{"http link dropped", `<img src="http://truongca.com` + img0 + `" alt="Trang 1">`, truongca, nil},
		{"host not allowlisted dropped", `<a href="https://pdf.mirror.example/download/123.pdf">Mirror</a>`, mirror, nil},
		{"allowlisted host kept", `<a href="https://pdf.mirror.example/download/123.pdf">Mirror</a>`, mirrorHosts,
			[]wantAsset{{"https://pdf.mirror.example/download/123.pdf", "pdf", "Mirror"}}},
		{"empty src and href ignored", `<img src="" alt="Trang 1"><img alt="Trang 2"><a href="  ">Blank</a>`, truongca, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkAssets(t, extractAssets(t, truongcaPage("", tc.sheet, ""), tc.rules), tc.want)
		})
	}
}

func TestExtractDriveRuleSkipsUnparseableID(t *testing.T) {
	rules := extract.Rules{Content: nil, Base: mustURL(t, dieucaBase), AssetHosts: []string{config.DriveOrigin},
		Assets: []config.AssetRule{{Type: "pdf", Tag: "a", URL: regexp.MustCompile(`^https://drive\.google\.com/`), Drive: true}}}
	page := dieucaPage(
		`<a href="https://drive.google.com/file/d/!!!/view">Hỏng</a>`+
			`<a href="https://drive.google.com/open?id=Abc">Mở</a>`+
			`<a href="https://drive.google.com/file/d/Good123/view">Tốt</a>`, "")
	checkAssets(t, extractAssets(t, page, rules), []wantAsset{
		{"https://drive.google.com/uc?export=download&id=Good123", "pdf", "Tốt"},
	})
}

func TestExtractFirstMatchingRuleWins(t *testing.T) {
	image := config.AssetRule{Type: "image", Tag: "img", URL: regexp.MustCompile(`\.jpg$`)}
	pdf := config.AssetRule{Type: "pdf", Tag: "img", URL: regexp.MustCompile(`\.jpg$`)}
	const src = `/images/sheet/nhac/123-bai-mau/123-bai-mau-0.jpg`
	page := truongcaPage("", `<img src="`+src+`" alt="Trang 1">`, "")
	want := "https://truongca.com" + src
	for _, tc := range []struct {
		name  string
		rules []config.AssetRule
		typ   string
	}{
		{"image first", []config.AssetRule{image, pdf}, "image"},
		{"pdf first", []config.AssetRule{pdf, image}, "pdf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := extract.Rules{Base: mustURL(t, truongcaBase), Assets: tc.rules}
			checkAssets(t, extractAssets(t, page, rules), []wantAsset{{want, tc.typ, "Trang 1"}})
		})
	}
}

func TestExtractAssetLabelTruncatedToRunes(t *testing.T) {
	label := strings.Repeat("Bài ca mẫu ", 40)
	label = strings.TrimSpace(label)
	page := truongcaPage(`<a href="https://truongca.com/images/sheet/pdf/b/long.pdf">`+label+`</a>`, "", "")
	got := extractAssets(t, page, sourceRules(t, "truongca", truongcaBase))
	if len(got) != 1 {
		t.Fatalf("assets = %d; want 1", len(got))
	}
	want := string([]rune(label)[:200])
	if got[0].Label != want || utf8.RuneCountInString(got[0].Label) != 200 || !utf8.ValidString(got[0].Label) {
		t.Fatalf("label = %q (%d runes); want first 200 runes", got[0].Label, utf8.RuneCountInString(got[0].Label))
	}
}

func TestExtractWrapperReturnsNoAssets(t *testing.T) {
	page := truongcaPage(`<a href="https://truongca.com/images/sheet/pdf/b/x.pdf">Tải PDF</a>`,
		`<img src="/images/sheet/nhac/123-bai-mau/123-bai-mau-0.jpg" alt="Trang 1">`, "")
	got, err := extract.Extract(strings.NewReader(page), sels(t, ".mb-3"), sels(t, ".col-md-4"), paths(t, titleRule))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Assets) != 0 {
		t.Fatalf("Extract assets = %+v; want none", got.Assets)
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

const (
	thanhcavietBase       = "https://thanhcaviet.com/den-voi-me-3/"
	thanhcavietTitle      = "Đến Với Mẹ"
	thanhcavietOpening    = "“Mẹ ơi, con đến với Mẹ”"
	thanhcavietAuthor     = "Lm. Kim Long"
	thanhcavietGenre      = "Đức Mẹ"
	thanhcavietAuthorTag  = "Tác giả"
	thanhcavietGenreTag   = "Thể loại"
	thanhcavietScore1     = "https://thanhcaviet.com/wp-content/uploads/2026/10/den-voi-me-3-1.jpg"
	thanhcavietScore2     = "https://thanhcaviet.com/wp-content/uploads/2026/10/den-voi-me-3-2.jpg"
	thanhcavietRelatedAlt = "Bài hát liên quan"
)

// thanhcavietPage is a song post: the opening line is optional, and the header, related cards and ads sit outside the post.
func thanhcavietPage(opening string) string {
	facts := `<p><small>` + thanhcavietAuthorTag + `</small> ` + thanhcavietAuthor + `</p>` +
		`<p><small>` + thanhcavietGenreTag + `</small> ` + thanhcavietGenre + `</p>`
	if opening != "" {
		opening = `<p class="tcv-song-opening">` + opening + `</p>`
	}
	return `<html><head><title>site</title></head><body>` +
		`<header><nav><a href="/lien-he/">Liên hệ</a></nav></header>` +
		`<article class="tcv-song-post"><div class="tcv-song-heading"><h1>` + thanhcavietTitle + `</h1></div>` +
		opening + `<div class="tcv-song-facts">` + facts + `</div>` +
		`<div class="tcv-score-pages">` +
		`<figure class="tcv-score-page"><img src="` + thanhcavietScore1 + `" alt="` + thanhcavietTitle + ` - trang 1"></figure>` +
		`<figure class="tcv-score-page"><img src="` + thanhcavietScore2 + `" alt="` + thanhcavietTitle + ` - trang 2"></figure>` +
		`</div>` +
		`<a href="/tai-sheet/?post_id=1&amp;type=pdf">Tải PDF</a></article>` +
		`<div class="tcv-sheet-thumb"><img src="https://thanhcaviet.com/wp-content/uploads/2026/09/related.jpg" alt="related"></div>` +
		`<p>` + thanhcavietRelatedAlt + `</p><img src="https://shopee.vn/ad.jpg" alt="ad">` +
		`</body></html>`
}

func TestExtractThanhcavietPost(t *testing.T) {
	rules := sourceRules(t, "thanhcaviet", thanhcavietBase)
	page, err := extract.ExtractAll(strings.NewReader(thanhcavietPage(thanhcavietOpening)), rules)
	if err != nil {
		t.Fatal(err)
	}
	if page.Title != thanhcavietTitle || page.Fallback || page.TitleFallback {
		t.Fatalf("Title = %q, Fallback = %v, TitleFallback = %v; want %q and no fallbacks", page.Title, page.Fallback, page.TitleFallback, thanhcavietTitle)
	}
	for _, want := range []string{thanhcavietOpening, thanhcavietAuthor, thanhcavietGenre} {
		if !strings.Contains(page.Text, want) {
			t.Errorf("Text = %q; want it to contain %q", page.Text, want)
		}
	}
	for _, dropped := range []string{thanhcavietAuthorTag, thanhcavietGenreTag, "Liên hệ", thanhcavietRelatedAlt, "Tải PDF"} {
		if strings.Contains(page.Text, dropped) {
			t.Errorf("Text = %q; want it without %q", page.Text, dropped)
		}
	}
	checkAssets(t, page.Assets, []wantAsset{
		{thanhcavietScore1, "image", thanhcavietTitle + " - trang 1"},
		{thanhcavietScore2, "image", thanhcavietTitle + " - trang 2"},
	})
}

func TestExtractThanhcavietWithoutOpeningKeepsFacts(t *testing.T) {
	rules := sourceRules(t, "thanhcaviet", thanhcavietBase)
	page, err := extract.ExtractAll(strings.NewReader(thanhcavietPage("")), rules)
	if err != nil {
		t.Fatal(err)
	}
	if page.Fallback || page.Title != thanhcavietTitle {
		t.Fatalf("Title = %q, Fallback = %v; want %q without fallback", page.Title, page.Fallback, thanhcavietTitle)
	}
	if !strings.Contains(page.Text, thanhcavietAuthor) || !strings.Contains(page.Text, thanhcavietGenre) {
		t.Fatalf("Text = %q; want the author and genre facts", page.Text)
	}
}

const (
	mthienFixture  = "mthien-song.html"
	mthienBase     = "https://www.mthien.com/thanhca/bai/yesu-yesu.html"
	mthienTitle    = "Yêsu! Yêsu!"
	mthienPDF      = "https://www.mthien.com/music_sheets/church/pdf/Yesu_Yesu.pdf"
	mthienPDFLabel = "Tải bản nhạc PDF"
)

func TestExtractMthienSong(t *testing.T) {
	rules := sourceRules(t, "mthien", mthienBase)
	page, err := extract.ExtractAll(fixture(t, mthienFixture), rules)
	if err != nil {
		t.Fatal(err)
	}
	if page.Title != mthienTitle || page.Fallback || page.TitleFallback {
		t.Fatalf("Title = %q, Fallback = %v, TitleFallback = %v; want %q and no fallbacks", page.Title, page.Fallback, page.TitleFallback, mthienTitle)
	}
	for _, want := range []string{"Lm. Thành Tâm", "Fa trưởng", "Thánh Lễ"} {
		if !strings.Contains(page.Text, want) {
			t.Errorf("Text = %q; want it to contain %q", page.Text, want)
		}
	}
	for _, dropped := range []string{"Tác giả", "Tông", "Thể loại", "Bài khác", "Ave Maria", "Thư Viện Thánh Ca"} {
		if strings.Contains(page.Text, dropped) {
			t.Errorf("Text = %q; want it without %q", page.Text, dropped)
		}
	}
	checkAssets(t, page.Assets, []wantAsset{{mthienPDF, "pdf", mthienPDFLabel}})
}

const (
	thanhnhachnFixture = "thanhnhachn-song.html"
	thanhnhachnBase    = "https://thanhnhactgphanoi.org/thu-vien/thanhca/vui-vao-nha-chua"
	thanhnhachnTitle   = "Vui vào nhà Chúa"
	thanhnhachnDrive   = "https://drive.google.com/uc?export=download&id=1McTkmfoWRVMmGb6KXc3JIKuw5lOUtivE"
)

func TestExtractThanhnhachnSong(t *testing.T) {
	rules := sourceRules(t, "thanhnhachn", thanhnhachnBase)
	page, err := extract.ExtractAll(fixture(t, thanhnhachnFixture), rules)
	if err != nil {
		t.Fatal(err)
	}
	if page.Title != thanhnhachnTitle || page.Fallback || page.TitleFallback {
		t.Fatalf("Title = %q, Fallback = %v, TitleFallback = %v; want %q and no fallbacks", page.Title, page.Fallback, page.TitleFallback, thanhnhachnTitle)
	}
	for _, want := range []string{"Thế Thông", "GP. Xuân Lộc - 18.08.2018", "Vui là vui dường nào khi thiên hạ bảo tôi", "ĐK: Mừng vui thay nào ta tiến vào"} {
		if !strings.Contains(page.Text, want) {
			t.Errorf("Text = %q; want it to contain %q", page.Text, want)
		}
	}
	for _, dropped := range []string{"Lời bài hát", "Bài tương tự", "Niềm vui Giáng Sinh", "Tệp và liên kết", "Đang tải", "Bỏ qua điều hướng", "Nhập Lễ", "Thư viện Ủy ban"} {
		if strings.Contains(page.Text, dropped) {
			t.Errorf("Text = %q; want it without %q", page.Text, dropped)
		}
	}
	checkAssets(t, page.Assets, []wantAsset{{thanhnhachnDrive, "pdf", ""}})
}

func TestExtractThanhnhachnSongNeedsStreamedSegments(t *testing.T) {
	rules := sourceRules(t, "thanhnhachn", thanhnhachnBase)
	rules.StreamedSegments = false
	page, err := extract.ExtractAll(fixture(t, thanhnhachnFixture), rules)
	if err != nil {
		t.Fatal(err)
	}
	if !page.Fallback || !page.TitleFallback {
		t.Fatalf("Fallback = %v, TitleFallback = %v; want both true without streamed_segments", page.Fallback, page.TitleFallback)
	}
}

type segmentCase struct {
	name     string
	html     string
	streamed bool
	title    string   // expected Title when set
	fallback bool     // expected Fallback
	wantText []string // Text must contain each
	noText   []string // Text must not contain each
}

func TestExtractStreamedSegments(t *testing.T) {
	const (
		head    = `<html><head><title>p</title></head><body>`
		tail    = `</body></html>`
		segment = `<div hidden id="S:2"><h1>T</h1><div class="c">lyric</div></div>`
	)
	cases := []segmentCase{
		{name: "segment read as visible", html: head + segment + tail, streamed: true, title: "T", wantText: []string{"lyric"}},
		{name: "segment skipped without flag", html: head + segment + tail, streamed: false, fallback: true, noText: []string{"lyric"}},
		{name: "other hidden id stays hidden", html: head + `<div hidden id="other"><h1>T</h1><div class="c">lyric</div></div>` + tail, streamed: true, fallback: true, noText: []string{"lyric"}},
		{name: "S:x id stays hidden", html: head + `<div hidden id="S:x"><h1>T</h1><div class="c">lyric</div></div>` + tail, streamed: true, fallback: true, noText: []string{"lyric"}},
		{name: "id must start at S", html: head + `<div hidden id="xS:2"><h1>T</h1><div class="c">lyric</div></div>` + tail, streamed: true, fallback: true, noText: []string{"lyric"}},
		{name: "section is not a segment", html: head + `<section hidden id="S:2"><h1>T</h1><div class="c">lyric</div></section>` + tail, streamed: true, fallback: true, noText: []string{"lyric"}},
		{name: "aria-hidden segment stays hidden", html: head + `<div hidden id="S:2" aria-hidden="true"><h1>T</h1><div class="c">lyric</div></div>` + tail, streamed: true, fallback: true, noText: []string{"lyric"}},
		{name: "hidden element inside segment stays hidden", html: head + `<div hidden id="S:2"><h1>T</h1><div class="c">keep<p hidden>drop</p></div></div>` + tail, streamed: true, title: "T", wantText: []string{"keep"}, noText: []string{"drop"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rules := extract.Rules{Content: sels(t, ".c"), Title: paths(t, "h1"), Base: mustURL(t, thanhnhachnBase), StreamedSegments: c.streamed}
			page, err := extract.ExtractAll(strings.NewReader(c.html), rules)
			if err != nil {
				t.Fatal(err)
			}
			if page.Fallback != c.fallback {
				t.Errorf("Fallback = %v; want %v", page.Fallback, c.fallback)
			}
			if c.title != "" && (page.Title != c.title || page.TitleFallback) {
				t.Errorf("Title = %q, TitleFallback = %v; want %q", page.Title, page.TitleFallback, c.title)
			}
			for _, want := range c.wantText {
				if !strings.Contains(page.Text, want) {
					t.Errorf("Text = %q; want it to contain %q", page.Text, want)
				}
			}
			for _, dropped := range c.noText {
				if strings.Contains(page.Text, dropped) {
					t.Errorf("Text = %q; want it without %q", page.Text, dropped)
				}
			}
		})
	}
}

func TestExtractStreamedSegmentAsset(t *testing.T) {
	const page = `<html><head><title>p</title></head><body><div hidden id="S:0"><h1>T</h1>` +
		`<div class="s"><iframe src="https://drive.google.com/file/d/ABC_123/preview"></iframe></div></div></body></html>`
	rules := extract.Rules{Content: sels(t, ".s"), Title: paths(t, "h1"), AssetHosts: []string{config.DriveOrigin},
		Base: mustURL(t, thanhnhachnBase), StreamedSegments: true,
		Assets: []config.AssetRule{{Type: config.AssetTypePDF, Tag: "iframe", Within: paths(t, ".s"),
			URL: regexp.MustCompile(`^https://drive\.google\.com/file/d/[A-Za-z0-9_-]+/preview`), Drive: true}}}
	checkAssets(t, extractAssets(t, page, rules), []wantAsset{{"https://drive.google.com/uc?export=download&id=ABC_123", "pdf", ""}})

	rules.StreamedSegments = false
	if got := extractAssets(t, page, rules); len(got) != 0 {
		t.Fatalf("assets without streamed_segments = %+v; want none", got)
	}
}
