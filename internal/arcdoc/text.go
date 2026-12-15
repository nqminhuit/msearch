package arcdoc

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Text is the plain text derived from content HTML. Body also contains the headings and code.
type Text struct {
	Body     string
	Headings []string
	Code     []string
}

// PlainText derives deterministic plain text from sanitized content HTML.
func PlainText(contentHTML []byte) (Text, error) {
	doc, err := html.Parse(bytes.NewReader(contentHTML))
	if err != nil {
		return Text{}, fmt.Errorf("arcdoc: parse content: %w", err)
	}
	w := &textWriter{}
	if body := findElement(doc, "body"); body != nil {
		w.walk(body)
	}
	w.res.Body = strings.TrimRight(strings.Trim(string(w.out), "\n"), " \t\n")
	return w.res, nil
}

type textWriter struct {
	out   []byte
	res   Text
	space bool // a whitespace run is pending before the next word
}

func (w *textWriter) last() byte {
	if len(w.out) == 0 {
		return 0
	}
	return w.out[len(w.out)-1]
}

// trimSpaces removes trailing spaces so a tab or newline does not follow padding.
func (w *textWriter) trimSpaces() {
	w.out = bytes.TrimRight(w.out, " ")
}

// breakTo ends the current line, and with blank also leaves an empty line.
func (w *textWriter) breakTo(blank bool) {
	w.space = false
	if len(w.out) == 0 {
		return
	}
	w.trimSpaces()
	nl := 0
	for i := len(w.out) - 1; i >= 0 && w.out[i] == '\n'; i-- {
		nl++
	}
	want := 1
	if blank {
		want = 2
	}
	for ; nl < want; nl++ {
		w.out = append(w.out, '\n')
	}
}

func (w *textWriter) text(s string) {
	for _, r := range s {
		if unicode.IsSpace(r) {
			w.space = true
			continue
		}
		if l := w.last(); w.space && l != 0 && l != '\n' && l != '\t' {
			w.out = append(w.out, ' ')
		}
		w.space = false
		w.out = utf8.AppendRune(w.out, r)
	}
}

func (w *textWriter) walk(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		w.text(n.Data)
		return
	case html.ElementNode:
	default:
		w.children(n)
		return
	}
	switch n.Data {
	case "br":
		w.breakTo(false)
	case "pre":
		w.breakTo(true)
		code := verbatim(n)
		w.res.Code = append(w.res.Code, code)
		w.out = append(w.out, strings.TrimRight(code, "\n")...)
		w.breakTo(true)
	case "h1", "h2", "h3", "h4", "h5", "h6":
		w.breakTo(true)
		w.res.Headings = append(w.res.Headings, collapsedText(n, func(*html.Node) bool { return false }))
		w.children(n)
		w.breakTo(true)
	case "code":
		w.res.Code = append(w.res.Code, collapsedText(n, func(*html.Node) bool { return false }))
		w.children(n)
	case "li", "tr", "dt", "dd":
		w.breakTo(false)
		w.children(n)
		w.breakTo(false)
	case "td", "th":
		if prevElement(n) != nil {
			w.trimSpaces()
			w.out = append(w.out, '\t')
			w.space = false
		}
		w.children(n)
	case "p", "div", "section", "article", "blockquote", "figure", "figcaption", "details",
		"summary", "dl", "ul", "ol", elemTable, "caption", "hr":
		w.breakTo(true)
		w.children(n)
		w.breakTo(true)
	default:
		w.children(n)
	}
}

func (w *textWriter) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.walk(c)
	}
}

// verbatim returns the text under n with whitespace untouched; br is a newline.
func verbatim(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			sb.WriteString(n.Data)
		case n.Type == html.ElementNode && n.Data == "br":
			sb.WriteByte('\n')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return sb.String()
}

func prevElement(n *html.Node) *html.Node {
	for p := n.PrevSibling; p != nil; p = p.PrevSibling {
		if p.Type == html.ElementNode {
			return p
		}
	}
	return nil
}
