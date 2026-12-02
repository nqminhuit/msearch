package extract_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"unicode/utf8"

	"msearch/internal/config"
	"msearch/internal/extract"
)

const (
	dieucaFixture   = "dieuca-post.html"
	truongcaFixture = "truongca-page.html"

	para       = "\n\n"
	inputLimit = 2 << 20
	titleTag   = "<title>t</title>"
	stubTitle  = "t"

	dieucaTitle  = "Bài Ca Thử Nghiệm – Nhạc Sĩ Giả"
	dieucaSite   = "Điệu Ca Mẫu"
	dieucaShare  = "Chia sẻ lên mạng xã hội"
	dieucaLyrics = "Câu một của đoạn đầu tiên\nCâu hai vang lên khẽ khàng\n\nĐiệp khúc: hát mừng ngày mới\nLòng con xin dâng lời ca"
	dieucaBody   = dieucaTitle + para + dieucaLyrics + para + dieucaShare

	truongcaTitle = "Lời Ngợi Khen Giả Định"
	truongcaBody  = truongcaTitle + para + "Tên Giả Định" + para + "Tải về" + para + "Lời lyrics" + para +
		"Ngợi khen Chúa trong ngày mới\nMuôn tiếng hát vang lên" + para +
		"Xin cho con luôn bước theo\nĐường ngay chính bình an"
)

type extractCase struct {
	name         string
	fixture      string // testdata file name; used instead of html when set
	html         string
	content      []string
	exclude      []string
	titleOnly    bool // only Title is asserted, for pages whose body text is not the point
	wantTitle    string
	wantText     string
	wantFallback bool
	wantErr      error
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

func runCases(t *testing.T, cases []extractCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var r io.Reader = strings.NewReader(c.html)
			if c.fixture != "" {
				r = fixture(t, c.fixture)
			}
			got, err := extract.Extract(r, sels(t, c.content...), sels(t, c.exclude...))
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("Extract() error = %v; want %v", err, c.wantErr)
			}
			if c.wantErr != nil {
				return
			}
			if got.Title != c.wantTitle {
				t.Errorf("Title = %q; want %q", got.Title, c.wantTitle)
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
			wantText:  "Lời Ngợi Khen Giả Định\n\nTên Giả Định\n\nLời lyrics\n\nNgợi khen Chúa trong ngày mới\nMuôn tiếng hát vang lên\n\nXin cho con luôn bước theo\nĐường ngay chính bình an",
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
			wantText:  "Lời Ngợi Khen Giả Định\n\nTải về\n\nLời lyrics\n\nNgợi khen Chúa trong ngày mới\nMuôn tiếng hát vang lên\n\nXin cho con luôn bước theo\nĐường ngay chính bình an",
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
	got, err := extract.Extract(strings.NewReader("<title>t</title><p>a\xffb\x00c</p>"), nil, nil)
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
	_, err := extract.Extract(r, nil, nil)
	if !errors.Is(err, errBoom) {
		t.Fatalf("Extract() error = %v; want it to wrap %v", err, errBoom)
	}
}

func TestVersion(t *testing.T) {
	if extract.Version != "generic-v1" {
		t.Fatalf("Version = %q; want %q", extract.Version, "generic-v1")
	}
}
