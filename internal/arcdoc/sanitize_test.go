package arcdoc

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

const (
	warnInlineSVG = "inline svg omitted"
	warnDataImage = "data image omitted"
	attrClass     = "class"
	attrStyle     = "style"
	attrReversed  = "reversed"
)

var (
	allowedElements = map[string]bool{
		"html": true, "head": true, "body": true,
		"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "p": true, "br": true, "hr": true,
		"ul": true, "ol": true, "li": true, "dl": true, "dt": true, "dd": true, "blockquote": true, "pre": true,
		"code": true, "kbd": true, "samp": true, "var": true, "em": true, "strong": true, "b": true, "i": true,
		"u": true, "s": true, "del": true, "ins": true, "sub": true, "sup": true, "mark": true, "small": true,
		"abbr": true, "cite": true, "q": true, "dfn": true, "table": true, "caption": true, "thead": true,
		"tbody": true, "tfoot": true, "tr": true, "th": true, "td": true, "colgroup": true, "col": true,
		"figure": true, "figcaption": true, "img": true, "a": true, "span": true, "div": true, "section": true,
		"article": true, "details": true, "summary": true,
	}
	allowedAttrs = map[string]bool{
		"id": true, "href": true, "title": true, "src": true, "alt": true, "width": true, "height": true,
		"colspan": true, "rowspan": true, "scope": true, "start": true, "reversed": true, "type": true,
		"open": true, "class": true,
	}
	langClass = regexp.MustCompile(`^language-[A-Za-z0-9_+-]{1,32}$`)
)

// hostileMarkers are text fragments from the malicious fixtures that must never reach the output.
var hostileMarkers = []string{
	"FORMTEXT", "IFRAMETEXT", "OBJECTTEXT", "SVGTEXT", "SVGSCRIPT", "MATHTEXT", "TPLTEXT", "NOSCRIPTTEXT",
	"SCRIPTTEXT", "STYLEMARK", "JSLINK", "ENTJS", "WSJS", "DATAURL", "alert(", "steal(", "evil.example.net",
	"file:///", "MDSCRIPTTEXT", "MDIFRAMETEXT", "MDJS", "MDONERROR", "MXSSNOSCRIPT", "MXSSTPL",
}

// badURL reports whether raw is protocol-relative or uses a scheme outside allowed.
func badURL(raw string, allowed ...string) bool {
	s := strings.ToLower(strings.Map(func(r rune) rune {
		if r <= ' ' || r == 0x7f {
			return -1
		}
		return r
	}, raw))
	if strings.HasPrefix(s, "//") {
		return true
	}
	if i := strings.IndexAny(s, ":/?#"); i >= 0 && s[i] == ':' {
		return !slices.Contains(allowed, s[:i])
	}
	return false
}

// assertSanitized checks sanitized output against the allowlist and the hostile markers.
func assertSanitized(t *testing.T, out []byte) {
	t.Helper()
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if n.Namespace != "" || !allowedElements[n.Data] {
				t.Errorf("disallowed element <%s> (namespace %q)", n.Data, n.Namespace)
			}
			for _, a := range n.Attr {
				switch {
				case a.Namespace != "" || !allowedAttrs[a.Key]:
					t.Errorf("<%s> keeps disallowed attribute %s=%q", n.Data, a.Key, a.Val)
				case a.Key == attrClass && !langClass.MatchString(a.Val):
					t.Errorf("<%s> keeps class %q", n.Data, a.Val)
				case a.Key == "href" && badURL(a.Val, "http", "https", "mailto"):
					t.Errorf("<%s> keeps href %q", n.Data, a.Val)
				case a.Key == "src" && badURL(a.Val):
					t.Errorf("<%s> keeps src %q", n.Data, a.Val)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(parseOut(t, out))
	for _, m := range hostileMarkers {
		if strings.Contains(string(out), m) {
			t.Errorf("output contains hostile marker %q:\n%s", m, out)
		}
	}
}

func TestFromHTMLStripsHostileMarkup(t *testing.T) {
	doc, err := FromHTML(readFixture(t, maliciousFixtures+fixturePage), Rules{Fallback: namePage})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	if doc.Title != "Synthetic Hostile Heading" {
		t.Fatalf("Title = %q, want the h1 text", doc.Title)
	}
	assertSanitized(t, doc.HTML)

	out := string(doc.HTML)
	for _, want := range []string{
		"Normal synthetic text with", "a js link", "entity link", "padded link", "protocol relative",
		"data link", "file link", "mail link", "Styled synthetic text.", "SAFEDETAILS",
		`href="https://example.org/ok"`, `href="guide/setup.html"`, `href="mailto:someone@example.org"`,
		`src="pic.png"`, `alt="Local picture"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	root := parseOut(t, doc.HTML)
	if ps := findAll(root, "p"); len(ps) == 0 {
		t.Fatal("no p elements kept")
	} else {
		for _, p := range ps {
			if _, ok := attrVal(p, attrClass); ok {
				t.Fatalf("p kept a class attribute:\n%s", out)
			}
		}
	}
	if code := findAll(root, "code"); len(code) != 1 {
		t.Fatalf("code elements = %d, want 1", len(code))
	} else if cl, _ := attrVal(code[0], attrClass); cl != langGo {
		t.Fatalf("code class = %q, want language-go", cl)
	}
	if ol := findAll(root, "ol"); len(ol) != 1 {
		t.Fatalf("ol elements = %d, want 1", len(ol))
	} else {
		if start, _ := attrVal(ol[0], "start"); start != "3" {
			t.Fatalf("ol start = %q, want 3", start)
		}
		if _, ok := attrVal(ol[0], attrReversed); !ok {
			t.Fatalf("ol lost reversed:\n%s", out)
		}
	}
	if d := findAll(root, "details"); len(d) != 1 {
		t.Fatalf("details elements = %d, want 1", len(d))
	} else if _, ok := attrVal(d[0], "open"); !ok {
		t.Fatalf("details lost open:\n%s", out)
	}

	if !doc.Partial || !slices.Equal(doc.Warnings, []string{warnInlineSVG, warnDataImage}) {
		t.Fatalf("Partial = %v, Warnings = %q; want partial with [%q %q]", doc.Partial, doc.Warnings, warnInlineSVG, warnDataImage)
	}
}

func TestFromMarkdownStripsHostileMarkup(t *testing.T) {
	doc, err := FromMarkdown(readFixture(t, maliciousFixtures+fixtureNotes), Rules{Fallback: "notes"})
	if err != nil {
		t.Fatalf("FromMarkdown: %v", err)
	}
	if doc.Title != "Synthetic Hostile Notes" {
		t.Fatalf("Title = %q", doc.Title)
	}
	assertSanitized(t, doc.HTML)
	if !strings.Contains(string(doc.HTML), `href="https://example.org/ok"`) {
		t.Fatalf("safe link lost:\n%s", doc.HTML)
	}
}
