package arcdoc

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"msearch/internal/config"
)

const (
	htmlFixtures      = "../../testdata/archive/html/"
	markdownFixtures  = "../../testdata/archive/markdown/"
	maliciousFixtures = "../../testdata/archive/malicious/"
	selectorMain      = "main"
	indexTitle        = "Synthetic Guide Introduction"
	warnRemoteOnly    = "remote image omitted"
	fixtureIndex      = "index.html"
	fixturePage       = "page.html"
	fixtureReadme     = "README.md"
	fixtureNotitle    = "notitle.md"
	fixtureNotes      = "notes.md"
	nameIndex         = "index"
	nameNotitle       = "notitle"
	namePage          = "page"
	nameReadme        = "README"
	titleReadme       = "Synthetic Readme"
	langGo            = "language-go"
)

func readFixture(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mustSelectors(t *testing.T, names ...string) []config.Selector {
	t.Helper()
	var out []config.Selector
	for _, n := range names {
		sel, err := config.ParseSelector(n)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, sel)
	}
	return out
}

func mustPaths(t *testing.T, names ...string) []config.SelectorPath {
	t.Helper()
	var out []config.SelectorPath
	for _, n := range names {
		p, err := config.ParseSelectorPath(n)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// parseOut parses sanitized output into a tree for structural checks.
func parseOut(t *testing.T, out []byte) *html.Node {
	t.Helper()
	doc, err := html.Parse(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// findAll returns every element with the given tag, in document order.
func findAll(n *html.Node, tag string) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == tag {
			out = append(out, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return out
}

func attrVal(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

func TestFromHTMLKeepsContentAndDropsChrome(t *testing.T) {
	doc, err := FromHTML(readFixture(t, htmlFixtures+fixtureIndex), Rules{Content: mustSelectors(t, selectorMain), Fallback: nameIndex})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	if doc.Title != indexTitle {
		t.Fatalf("Title = %q, want %q", doc.Title, indexTitle)
	}
	out := string(doc.HTML)
	for _, want := range []string{
		`<h1 id="intro">Synthetic Guide Introduction</h1>`,
		`<h2 id="usage">Usage</h2>`,
		`<h3 id="limits">Limits</h3>`,
		`<code class="language-go">func Hello() string {`,
		"\tif true {",
		"<table>",
		`colspan="2"`,
		"<blockquote>",
		`href="guide/setup.html#install"`,
		`href="https://example.org/ext"`,
		`src="images/diagram.png"`,
		`width="120"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, gone := range []string{"HEADERTEXT", "NAVTEXT", "ASIDETEXT", "FOOTERTEXT", "CHROMESCRIPT", "cdn.example.net"} {
		if strings.Contains(out, gone) {
			t.Errorf("output keeps %q:\n%s", gone, out)
		}
	}
	if !doc.Partial || !slices.Equal(doc.Warnings, []string{warnRemoteOnly, warnDataImage}) {
		t.Fatalf("Partial = %v, Warnings = %q; want partial with [%q %q]", doc.Partial, doc.Warnings, warnRemoteOnly, warnDataImage)
	}
}

func TestFromHTMLWithoutSelectorsDropsPageChrome(t *testing.T) {
	doc, err := FromHTML(readFixture(t, htmlFixtures+fixtureIndex), Rules{Fallback: nameIndex})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	out := string(doc.HTML)
	for _, gone := range []string{"HEADERTEXT", "NAVTEXT", "ASIDETEXT", "FOOTERTEXT"} {
		if strings.Contains(out, gone) {
			t.Errorf("body fallback keeps %q:\n%s", gone, out)
		}
	}
	if !strings.Contains(out, "Usage") || !strings.Contains(out, "Synthetic diagram") {
		t.Fatalf("body fallback dropped main content:\n%s", out)
	}

	nomain, err := FromHTML(readFixture(t, htmlFixtures+"nomain.html"), Rules{Fallback: "nomain"})
	if err != nil {
		t.Fatalf("FromHTML nomain: %v", err)
	}
	if strings.Contains(string(nomain.HTML), "NAVONLY") || !strings.Contains(string(nomain.HTML), "Body text without a main element.") {
		t.Fatalf("nomain output = %s", nomain.HTML)
	}
	if nomain.Title != "No Main Page" {
		t.Fatalf("nomain Title = %q, want %q", nomain.Title, "No Main Page")
	}

	inline := []byte(`<html><head><title>Form Page</title></head><body><p>KEEPFORM</p><form><label>FORMLABEL</label></form></body></html>`)
	form, err := FromHTML(inline, Rules{Fallback: "form"})
	if err != nil {
		t.Fatalf("FromHTML form: %v", err)
	}
	if !strings.Contains(string(form.HTML), "KEEPFORM") || strings.Contains(string(form.HTML), "FORMLABEL") {
		t.Fatalf("form output = %s", form.HTML)
	}
}

func TestFromHTMLSelectorsWithoutMatchFail(t *testing.T) {
	_, err := FromHTML(readFixture(t, htmlFixtures+fixtureIndex), Rules{Content: mustSelectors(t, "article"), Fallback: nameIndex})
	if !errors.Is(err, ErrNoContentMatch) {
		t.Fatalf("FromHTML error = %v, want ErrNoContentMatch", err)
	}
}

func TestFromHTMLEmptyContentFails(t *testing.T) {
	_, err := FromHTML(readFixture(t, htmlFixtures+"empty.html"), Rules{Content: mustSelectors(t, selectorMain), Fallback: "empty"})
	if !errors.Is(err, ErrEmpty) {
		t.Fatalf("FromHTML error = %v, want ErrEmpty", err)
	}
}

func TestFromHTMLTitleOrder(t *testing.T) {
	cases := []struct {
		name, input, fallback string
		titleRules            []string
		want                  string
	}{
		{
			name:       "title rule beats h1 and title tag",
			input:      `<html><head><title>Tag Title</title></head><body><main><h1>Heading</h1><p class="lead">Rule Title</p></main></body></html>`,
			titleRules: []string{".lead"},
			want:       "Rule Title",
		},
		{
			name:       "unmatched title rule falls back to h1",
			input:      `<html><head><title>Tag Title</title></head><body><main><h1>Heading</h1></main></body></html>`,
			titleRules: []string{".missing"},
			want:       "Heading",
		},
		{
			name:  "title tag when no h1",
			input: `<html><head><title>Tag Title</title></head><body><main><p>Body</p></main></body></html>`,
			want:  "Tag Title",
		},
		{
			name:     "file name when nothing else",
			input:    `<html><body><main><p>Body</p></main></body></html>`,
			fallback: "file-name",
			want:     "file-name",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rules := Rules{Content: mustSelectors(t, selectorMain), Title: mustPaths(t, c.titleRules...), Fallback: c.fallback}
			doc, err := FromHTML([]byte(c.input), rules)
			if err != nil {
				t.Fatalf("FromHTML: %v", err)
			}
			if doc.Title != c.want {
				t.Fatalf("Title = %q, want %q", doc.Title, c.want)
			}
		})
	}
}

func TestFromHTMLWithoutAnyTitleFails(t *testing.T) {
	_, err := FromHTML([]byte(`<html><body><main><p>Body</p></main></body></html>`), Rules{Content: mustSelectors(t, selectorMain)})
	if !errors.Is(err, ErrNoTitle) {
		t.Fatalf("FromHTML error = %v, want ErrNoTitle", err)
	}
}

func TestFromMarkdownRendersGFMAndKeepsCode(t *testing.T) {
	doc, err := FromMarkdown(readFixture(t, markdownFixtures+fixtureReadme), Rules{Fallback: nameReadme})
	if err != nil {
		t.Fatalf("FromMarkdown: %v", err)
	}
	if doc.Title != titleReadme {
		t.Fatalf("Title = %q, want %q", doc.Title, titleReadme)
	}
	out := doc.HTML
	root := parseOut(t, out)
	if tables := findAll(root, "table"); len(tables) != 1 || len(findAll(tables[0], "td")) != 4 {
		t.Fatalf("GFM table not kept as one table with four cells:\n%s", out)
	}
	if !bytes.Contains(out, []byte("<th>Name</th>")) || !bytes.Contains(out, []byte("<td>alpha</td>")) {
		t.Fatalf("table cells lost:\n%s", out)
	}
	if !bytes.Contains(out, []byte(`class="language-go"`)) || !bytes.Contains(out, []byte("\treturn ")) {
		t.Fatalf("fenced code lost its language or indentation:\n%s", out)
	}
	if h2 := findAll(root, "h2"); len(h2) != 1 || h2[0].FirstChild == nil {
		t.Fatalf("h2 missing:\n%s", out)
	} else if id, _ := attrVal(h2[0], "id"); id != "install" {
		t.Fatalf("h2 id = %q, want install", id)
	}
	details := findAll(root, "details")
	if len(details) != 1 {
		t.Fatalf("details elements = %d, want 1:\n%s", len(details), out)
	}
	if _, open := attrVal(details[0], "open"); !open {
		t.Fatalf("details lost open attribute:\n%s", out)
	}
	if !bytes.Contains(out, []byte(`href="other.md"`)) {
		t.Fatalf("relative link to other.md lost:\n%s", out)
	}
	if !bytes.Contains(out, []byte("<del>struck</del>")) {
		t.Fatalf("strikethrough lost:\n%s", out)
	}
	if bytes.Contains(out, []byte("MDSCRIPTTEXT")) {
		t.Fatalf("raw script text kept:\n%s", out)
	}
}

func TestFromMarkdownUsesFileNameWithoutHeading(t *testing.T) {
	doc, err := FromMarkdown(readFixture(t, markdownFixtures+fixtureNotitle), Rules{Fallback: nameNotitle})
	if err != nil {
		t.Fatalf("FromMarkdown: %v", err)
	}
	if doc.Title != nameNotitle {
		t.Fatalf("Title = %q, want %q", doc.Title, nameNotitle)
	}
	if _, err := FromMarkdown(readFixture(t, markdownFixtures+fixtureNotitle), Rules{}); !errors.Is(err, ErrNoTitle) {
		t.Fatalf("FromMarkdown without fallback error = %v, want ErrNoTitle", err)
	}
}

func TestExtractionIsDeterministic(t *testing.T) {
	inputs := []struct {
		name string
		run  func() (Doc, error)
	}{
		{"html", func() (Doc, error) {
			return FromHTML(readFixture(t, htmlFixtures+fixtureIndex), Rules{Content: mustSelectors(t, selectorMain), Fallback: nameIndex})
		}},
		{"markdown", func() (Doc, error) {
			return FromMarkdown(readFixture(t, markdownFixtures+fixtureReadme), Rules{Fallback: nameReadme})
		}},
		{"malicious html", func() (Doc, error) {
			return FromHTML(readFixture(t, maliciousFixtures+fixturePage), Rules{Fallback: namePage})
		}},
	}
	for _, in := range inputs {
		t.Run(in.name, func(t *testing.T) {
			first, err := in.run()
			if err != nil {
				t.Fatal(err)
			}
			second, err := in.run()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(first.HTML, second.HTML) || first.Title != second.Title {
				t.Fatalf("two runs differ:\n%s\n---\n%s", first.HTML, second.HTML)
			}
		})
	}
}

const (
	evilHost = "evil.example"
	keepPara = "<p>text</p>"
)

func TestFromHTMLTopLevelRemoteImgIsDropped(t *testing.T) {
	raw := `<html><body><img src="https://` + evilHost + `/x.png" alt="a">` + keepPara + `</body></html>`
	doc, err := FromHTML([]byte(raw), Rules{Fallback: "page"})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	out := string(doc.HTML)
	if strings.Contains(out, evilHost) || strings.Contains(out, "<img") {
		t.Fatalf("top-level remote img kept:\n%s", out)
	}
	if !doc.Partial || !slices.Contains(doc.Warnings, warnRemoteOnly) {
		t.Fatalf("Partial = %v, Warnings = %q; want partial with %q", doc.Partial, doc.Warnings, warnRemoteOnly)
	}
}

func TestFromHTMLTopLevelProtocolRelativeLinkLosesHref(t *testing.T) {
	cases := []struct{ name, href string }{
		{"protocol relative", "//" + evilHost + "/y"},
		{"backslash", `\\` + evilHost + `/y`},
		{"leading space", " //" + evilHost + "/y"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw := `<html><body><a href="` + c.href + `">y</a>` + keepPara + `</body></html>`
			doc, err := FromHTML([]byte(raw), Rules{Fallback: "page"})
			if err != nil {
				t.Fatalf("FromHTML: %v", err)
			}
			out := string(doc.HTML)
			if strings.Contains(out, "href") || strings.Contains(out, evilHost) {
				t.Fatalf("top-level protocol-relative link kept:\n%s", out)
			}
			if want := "y\n" + keepPara; out != want {
				t.Fatalf("output = %q, want %q", out, want)
			}
		})
	}
}

func TestFromHTMLTopLevelDataImgIsDropped(t *testing.T) {
	raw := `<html><body><img src="data:image/png;base64,AAAA" alt="d">` + keepPara + `</body></html>`
	doc, err := FromHTML([]byte(raw), Rules{Fallback: "page"})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	out := string(doc.HTML)
	if strings.Contains(out, "data:") || strings.Contains(out, "<img") {
		t.Fatalf("top-level data img kept:\n%s", out)
	}
	if !doc.Partial || !slices.Contains(doc.Warnings, warnDataImage) {
		t.Fatalf("Partial = %v, Warnings = %q; want partial with %q", doc.Partial, doc.Warnings, warnDataImage)
	}
}

func TestFromHTMLTopLevelRelativeImgIsKept(t *testing.T) {
	raw := `<html><body><img src="ok.png" alt="ok">` + keepPara + `</body></html>`
	doc, err := FromHTML([]byte(raw), Rules{Fallback: "page"})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	if out := string(doc.HTML); !strings.Contains(out, `<img src="ok.png" alt="ok"/>`) {
		t.Fatalf("relative img dropped:\n%s", out)
	}
	if doc.Partial || len(doc.Warnings) != 0 {
		t.Fatalf("Partial = %v, Warnings = %q; want a complete document", doc.Partial, doc.Warnings)
	}
}

func TestFromHTMLSelectedRemoteImgLeavesNoContent(t *testing.T) {
	raw := `<html><body><img class="hero" src="https://` + evilHost + `/x.png"></body></html>`
	_, err := FromHTML([]byte(raw), Rules{Content: mustSelectors(t, ".hero"), Fallback: "page"})
	if !errors.Is(err, ErrEmpty) {
		t.Fatalf("FromHTML error = %v, want ErrEmpty", err)
	}
}

func TestFromHTMLSelectedProtocolRelativeLinkLosesHref(t *testing.T) {
	raw := `<html><body><a href="//` + evilHost + `/y">link text</a></body></html>`
	doc, err := FromHTML([]byte(raw), Rules{Content: mustSelectors(t, "a"), Fallback: "page"})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	out := string(doc.HTML)
	if strings.Contains(out, "href") || strings.Contains(out, evilHost) || !strings.Contains(out, "link text") {
		t.Fatalf("selected link output = %q; want the text without href", out)
	}
}

func TestFromMarkdownTopLevelRemoteImgIsDropped(t *testing.T) {
	raw := "# T\n\n<img src=\"https://" + evilHost + "/x.png\">\n\ntext\n"
	doc, err := FromMarkdown([]byte(raw), Rules{Fallback: "page"})
	if err != nil {
		t.Fatalf("FromMarkdown: %v", err)
	}
	if out := string(doc.HTML); strings.Contains(out, evilHost) {
		t.Fatalf("raw html remote img kept:\n%s", out)
	}
	if !doc.Partial || !slices.Contains(doc.Warnings, warnRemoteOnly) {
		t.Fatalf("Partial = %v, Warnings = %q; want partial with %q", doc.Partial, doc.Warnings, warnRemoteOnly)
	}
}

const framesetPage = `<html><head><title>t</title></head><frameset><frame src="a.html"></frameset></html>`

// extractMain wraps inner in a titled page whose only content is the main element.
func extractMain(t *testing.T, inner string) (Doc, error) {
	t.Helper()
	raw := `<html><head><title>T</title></head><body><main>` + inner + `</main></body></html>`
	return FromHTML([]byte(raw), Rules{Content: mustSelectors(t, selectorMain), Fallback: "page"})
}

func TestFromHTMLFramesetWithoutBodyIsEmpty(t *testing.T) {
	_, err := FromHTML([]byte(framesetPage), Rules{Fallback: "f"})
	if !errors.Is(err, ErrEmpty) {
		t.Fatalf("FromHTML error = %v, want ErrEmpty", err)
	}
}

func TestFromHTMLKeepsPunctuatedIDsAndNamedAnchors(t *testing.T) {
	doc, err := extractMain(t, `<h2 id="charAt(int)">x</h2><a name="old">anchor</a><p id="über">u</p>`)
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	want := `<h2 id="charAt(int)">x</h2><a name="old">anchor</a><p id="über">u</p>`
	if string(doc.HTML) != want {
		t.Fatalf("HTML = %q, want %q", doc.HTML, want)
	}
}

func TestFromHTMLKeepsIDsWithPunctuation(t *testing.T) {
	ids := []string{"foo/bar", "a,b", strings.Repeat("a", 256), strings.Repeat("ü", 256)}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			doc, err := extractMain(t, `<p id="`+id+`">x</p>`)
			if err != nil {
				t.Fatalf("FromHTML: %v", err)
			}
			if want := `<p id="` + id + `">x</p>`; string(doc.HTML) != want {
				t.Fatalf("HTML = %q, want %q", doc.HTML, want)
			}
		})
	}
}

func TestFromHTMLDropsIDsWithWhitespaceOrTooLong(t *testing.T) {
	cases := map[string]string{
		"space":          "a b",
		"tab":            "a\tb",
		"257 characters": strings.Repeat("a", 257),
	}
	for name, id := range cases {
		t.Run(name, func(t *testing.T) {
			doc, err := extractMain(t, `<p id="`+id+`">x</p>`)
			if err != nil {
				t.Fatalf("FromHTML: %v", err)
			}
			if want := `<p>x</p>`; string(doc.HTML) != want {
				t.Fatalf("HTML = %q, want %q", doc.HTML, want)
			}
		})
	}
}

func TestFromHTMLNameAttributeRules(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"whitespace dropped", `<a name="a b">t</a>`, `t`},
		{"257 characters dropped", `<a name="` + strings.Repeat("a", 257) + `">t</a>`, `t`},
		{"other elements lose name", `<p name="x">t</p>`, `<p>t</p>`},
		{"href and name kept", `<a href="#s" name="n">t</a>`, `<a href="#s" name="n">t</a>`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc, err := extractMain(t, c.in)
			if err != nil {
				t.Fatalf("FromHTML: %v", err)
			}
			if string(doc.HTML) != c.want {
				t.Fatalf("HTML = %q, want %q", doc.HTML, c.want)
			}
		})
	}
}

func TestFromHTMLEscapesQuotesAndAngleBrackets(t *testing.T) {
	doc, err := extractMain(t, `<p id="a&quot;b&lt;c">x</p><a name="a&quot;b&lt;c">y</a>`)
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	out := string(doc.HTML)
	for _, want := range []string{`id="a&#34;b&lt;c"`, `name="a&#34;b&lt;c"`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `"b<c`) {
		t.Fatalf("output has a raw quote and angle bracket in an attribute:\n%s", out)
	}
}
