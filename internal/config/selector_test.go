package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"msearch/internal/config"
)

func TestParseSelector(t *testing.T) {
	valid := map[string]config.Selector{
		"#post-body":                  {Kind: config.SelectID, Name: "post-body"},
		".entry-title":                {Kind: config.SelectClass, Name: "entry-title"},
		"h1":                          {Kind: config.SelectTag, Name: "h1"},
		"article":                     {Kind: config.SelectTag, Name: "article"},
		".a_b-1":                      {Kind: config.SelectClass, Name: "a_b-1"},
		"#9x":                         {Kind: config.SelectID, Name: "9x"},
		"#" + strings.Repeat("a", 64): {Kind: config.SelectID, Name: strings.Repeat("a", 64)},
	}
	for in, want := range valid {
		t.Run(in, func(t *testing.T) {
			got, err := config.ParseSelector(in)
			if err != nil || got != want {
				t.Fatalf("ParseSelector(%q) = %+v, %v; want %+v", in, got, err, want)
			}
			if got.String() != in {
				t.Fatalf("String() = %q; want %q", got.String(), in)
			}
		})
	}

	invalid := []string{
		"", "#", ".", "*", "h1.entry-title", "div p", "#a.b", "[x]", "a:hover", " h1",
		"H1", "1h", "#ä", ".a b", "#a#b", "div>p", strings.Repeat("a", 33),
		"#" + strings.Repeat("a", 65),
	}
	for _, in := range invalid {
		t.Run("invalid "+in, func(t *testing.T) {
			got, err := config.ParseSelector(in)
			if err == nil || got != (config.Selector{}) {
				t.Fatalf("ParseSelector(%q) = %+v, %v; want zero selector and error", in, got, err)
			}
		})
	}
}

func TestSelectorText(t *testing.T) {
	text, err := config.Selector{Kind: config.SelectClass, Name: "x"}.MarshalText()
	if err != nil || string(text) != ".x" {
		t.Fatalf("MarshalText = %q, %v; want \".x\"", text, err)
	}
	if _, err := (config.Selector{}).MarshalText(); err == nil {
		t.Fatal("MarshalText of zero selector succeeded")
	}
	var sel config.Selector
	if err := sel.UnmarshalText([]byte("nav")); err != nil || sel != (config.Selector{Kind: config.SelectTag, Name: "nav"}) {
		t.Fatalf("UnmarshalText(nav) = %+v, %v", sel, err)
	}
	if err := sel.UnmarshalText([]byte("H1")); err == nil {
		t.Fatal("UnmarshalText(H1) succeeded")
	}
}

func collectNodes(n *html.Node, out *[]*html.Node) {
	*out = append(*out, n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		collectNodes(c, out)
	}
}

func TestSelectorMatches(t *testing.T) {
	const doc = `<html><body><div id="post-body" class="a  entry-content	b
c">x</div><DIV ID="Other">y</DIV><svg><title id="t">s</title></svg><!-- c --></body></html>`
	root, err := html.Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	var all []*html.Node
	collectNodes(root, &all)

	var divs []*html.Node
	var svgTitle, text, comment *html.Node
	for _, n := range all {
		switch {
		case n.Type == html.ElementNode && n.Data == "div":
			divs = append(divs, n)
		case n.Type == html.ElementNode && n.Data == "title" && n.Namespace == "svg":
			svgTitle = n
		case n.Type == html.TextNode && n.Data == "x":
			text = n
		case n.Type == html.CommentNode:
			comment = n
		}
	}
	if len(divs) != 2 || svgTitle == nil || text == nil || comment == nil {
		t.Fatalf("parsed fixture: %d divs, svg title %v, text %v, comment %v", len(divs), svgTitle, text, comment)
	}
	sel := func(s string) config.Selector {
		t.Helper()
		parsed, err := config.ParseSelector(s)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	for _, tc := range []struct {
		selector string
		node     *html.Node
		want     bool
	}{
		{"#post-body", divs[0], true},
		{"#Post-body", divs[0], false},
		{".entry-content", divs[0], true},
		{".a", divs[0], true},
		{".b", divs[0], true},
		{".c", divs[0], true},
		{".entry", divs[0], false},
		{"div", divs[0], true},
		{"div", divs[1], true},
		{"#Other", divs[1], true},
		{"title", svgTitle, false},
		{"#t", svgTitle, true},
	} {
		if got := sel(tc.selector).Matches(tc.node); got != tc.want {
			t.Errorf("%s.Matches(%v) = %t; want %t", tc.selector, tc.node.Data, got, tc.want)
		}
	}
	for _, s := range []string{"#post-body", ".a", "div", "title", "#t"} {
		for _, n := range []*html.Node{nil, text, comment} {
			if sel(s).Matches(n) {
				t.Errorf("%s matched a nil, text or comment node", s)
			}
		}
	}
	for _, n := range all {
		if (config.Selector{}).Matches(n) {
			t.Errorf("zero selector matched %q", n.Data)
		}
	}
}

const titleRule = "h1 strong"

func mustPath(t *testing.T, s string) config.SelectorPath {
	t.Helper()
	p, err := config.ParseSelectorPath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseSelectorPath(t *testing.T) {
	for _, in := range []string{titleRule, ".downloadtitle strong", "#main h1", "div div div span"} {
		t.Run(in, func(t *testing.T) {
			got, err := config.ParseSelectorPath(in)
			if err != nil || !got.Valid() || got.String() != in {
				t.Fatalf("ParseSelectorPath(%q) = %v, %v; want a valid path that round-trips", in, got, err)
			}
		})
	}
	if got := mustPath(t, titleRule); len(got) != 2 {
		t.Fatalf("steps of %q = %d; want 2", titleRule, len(got))
	}

	invalid := []string{"", " h1", "h1 ", "h1  strong", "h1\tstrong", "h1 > strong", "a b c d e", "H1 strong", "h1 .bad!"}
	for _, in := range invalid {
		t.Run("invalid "+in, func(t *testing.T) {
			got, err := config.ParseSelectorPath(in)
			if err == nil || got != nil {
				t.Fatalf("ParseSelectorPath(%q) = %v, %v; want nil and error", in, got, err)
			}
		})
	}
}

func elementByID(t *testing.T, nodes []*html.Node, id string) *html.Node {
	t.Helper()
	for _, n := range nodes {
		for _, a := range n.Attr {
			if n.Type == html.ElementNode && a.Key == "id" && a.Val == id {
				return n
			}
		}
	}
	t.Fatalf("no element with id %q", id)
	return nil
}

func TestSelectorPathMatches(t *testing.T) {
	root, err := html.Parse(strings.NewReader(`<div class="x"><p><b id="t">a</b></p></div><b id="u">b</b>`))
	if err != nil {
		t.Fatal(err)
	}
	var all []*html.Node
	collectNodes(root, &all)
	for _, tc := range []struct {
		path, id string
		want     bool
	}{
		{".x b", "t", true},
		{".x b", "u", false},
		{"p b", "t", true},
		{"p b", "u", false},
		{"b", "t", true},
		{"b", "u", true},
		{".x p b", "t", true},
		{"p .x b", "t", false},
		{"p .x b", "u", false},
	} {
		if got := mustPath(t, tc.path).Matches(elementByID(t, all, tc.id)); got != tc.want {
			t.Errorf("%s.Matches(#%s) = %t; want %t", tc.path, tc.id, got, tc.want)
		}
	}
	if mustPath(t, "b").Matches(nil) {
		t.Error("path matched a nil node")
	}
}

func TestSelectorPathJSON(t *testing.T) {
	data, err := json.Marshal(mustPath(t, titleRule))
	if err != nil || string(data) != `"`+titleRule+`"` {
		t.Fatalf("Marshal = %s, %v; want %q", data, err, titleRule)
	}
	var got config.SelectorPath
	if err := json.Unmarshal([]byte(`"`+titleRule+`"`), &got); err != nil || got.String() != titleRule {
		t.Fatalf("Unmarshal = %v, %v; want %q", got, err, titleRule)
	}
	if err := json.Unmarshal([]byte(`"h1  strong"`), &got); err == nil {
		t.Fatal("Unmarshal of a double-space path succeeded")
	}
}
