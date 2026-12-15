// Package arcdoc turns local HTML or Markdown files into sanitized archive content and derived plain text.
package arcdoc

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	goldhtml "github.com/yuin/goldmark/renderer/html"
	"golang.org/x/net/html"

	"msearch/internal/config"
)

var (
	ErrNoContentMatch = errors.New("arcdoc: no content selector matched")
	ErrEmpty          = errors.New("arcdoc: content has no text")
	ErrNoTitle        = errors.New("arcdoc: no title found and no fallback title")
)

// Rules configures extraction. Fallback is the title used when the document has none.
type Rules struct {
	Content, Exclude []config.Selector
	Title            []config.SelectorPath
	Fallback         string
	// Images resolves kept images after the document passes validation; nil keeps the sources as written.
	Images ImageFunc
}

// Doc is a sanitized document. Partial is set when content was dropped, with Warnings saying what.
type Doc struct {
	Title    string
	HTML     []byte
	Warnings []string
	Partial  bool
}

var markdown = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	goldmark.WithRendererOptions(goldhtml.WithUnsafe()),
)

// FromHTML extracts the title and sanitized content from an HTML document.
func FromHTML(raw []byte, rules Rules) (Doc, error) {
	return build(cleanUTF8(raw), rules)
}

// FromMarkdown renders GFM Markdown, then extracts it like FromHTML. Raw HTML passes through the sanitizer.
func FromMarkdown(raw []byte, rules Rules) (Doc, error) {
	var buf bytes.Buffer
	buf.WriteString("<html><body>")
	if err := markdown.Convert(cleanUTF8(raw), &buf); err != nil {
		return Doc{}, fmt.Errorf("arcdoc: render markdown: %w", err)
	}
	buf.WriteString("</body></html>")
	return build(buf.Bytes(), rules)
}

func cleanUTF8(raw []byte) []byte {
	s := strings.ToValidUTF8(string(raw), "�")
	return []byte(strings.ReplaceAll(s, "\x00", ""))
}

func build(raw []byte, rules Rules) (Doc, error) {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return Doc{}, fmt.Errorf("arcdoc: parse html: %w", err)
	}
	skipped := func(n *html.Node) bool { return alwaysSkipped(n) || matchesAny(rules.Exclude, n) }
	title := findTitle(doc, rules.Title, skipped)

	var roots []*html.Node
	removable := func(n *html.Node) bool { return skipped(n) || removedTag(n) }
	if len(rules.Content) > 0 {
		roots = selectContent(doc, rules.Content, skipped)
		if len(roots) == 0 {
			return Doc{}, ErrNoContentMatch
		}
	} else {
		body := findElement(doc, "body")
		if body == nil { // frameset pages have no body
			return Doc{}, ErrEmpty
		}
		for c := body.FirstChild; c != nil; c = c.NextSibling {
			roots = append(roots, c)
		}
		removable = func(n *html.Node) bool { return skipped(n) || removedTag(n) || boilerplate(n) }
	}

	st := &cleaner{removable: removable, resolve: rules.Images != nil}
	var kept []*html.Node
	for _, r := range roots {
		if r.Type == html.ElementNode && removable(r) {
			st.noteRemoved(r)
			continue
		}
		if !st.keep(r) {
			continue
		}
		st.clean(r)
		kept = append(kept, r)
	}
	rendered, err := renderNodes(kept)
	if err != nil {
		return Doc{}, err
	}

	out := policy.SanitizeBytes(rendered)
	text, err := PlainText(out)
	if err != nil {
		return Doc{}, err
	}
	if strings.TrimSpace(text.Body) == "" {
		return Doc{}, ErrEmpty
	}
	if title == "" {
		title = strings.Join(strings.Fields(rules.Fallback), " ")
	}
	if title == "" {
		return Doc{}, ErrNoTitle
	}
	if len(st.imgs) > 0 {
		if err := st.resolveImages(rules.Images); err != nil {
			return Doc{}, err
		}
		if rendered, err = renderNodes(kept); err != nil {
			return Doc{}, err
		}
		out = policy.SanitizeBytes(rendered)
	}
	return Doc{Title: title, HTML: out, Warnings: st.warnings, Partial: len(st.warnings) > 0}, nil
}

// renderNodes renders the roots in order, skipping roots detached since they were collected.
func renderNodes(roots []*html.Node) ([]byte, error) {
	var buf bytes.Buffer
	for _, r := range roots {
		if r.Parent == nil {
			continue
		}
		if buf.Len() > 0 {
			buf.WriteByte('\n')
		}
		if err := html.Render(&buf, r); err != nil {
			return nil, fmt.Errorf("arcdoc: render html: %w", err)
		}
	}
	return buf.Bytes(), nil
}

// selectContent returns the outermost visible matches in document order.
func selectContent(doc *html.Node, content []config.Selector, skipped func(*html.Node) bool) []*html.Node {
	var found []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if skipped(n) {
				return
			}
			if matchesAny(content, n) {
				found = append(found, n)
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return found
}

func matchesAny(sels []config.Selector, n *html.Node) bool {
	for _, s := range sels {
		if s.Matches(n) {
			return true
		}
	}
	return false
}

func attr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

func alwaysSkipped(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	if n.Namespace != "" {
		return true
	}
	switch n.Data {
	case "head", "script", "style", "template", "noscript":
		return true
	}
	_, hidden := attr(n, "hidden")
	aria, _ := attr(n, "aria-hidden")
	return hidden || strings.EqualFold(strings.TrimSpace(aria), "true")
}

// boilerplate lists page chrome dropped only when no content selector applies.
func boilerplate(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch n.Data {
	case "nav", "header", "footer", "aside", "form":
		return true
	}
	return false
}

func findElement(n *html.Node, tag string) *html.Node {
	if n.Type == html.ElementNode && n.Namespace == "" && n.Data == tag {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findElement(c, tag); found != nil {
			return found
		}
	}
	return nil
}

// findTitle tries the title rules, then the first visible h1, then <title>.
func findTitle(doc *html.Node, rules []config.SelectorPath, skipped func(*html.Node) bool) string {
	for _, rule := range rules {
		if t := firstText(doc, skipped, rule.Matches); t != "" {
			return t
		}
	}
	isH1 := func(n *html.Node) bool { return n.Namespace == "" && n.Data == "h1" }
	if t := firstText(doc, skipped, isH1); t != "" {
		return t
	}
	isTitle := func(n *html.Node) bool { return n.Namespace == "" && n.Data == "title" }
	return firstText(doc, func(*html.Node) bool { return false }, isTitle)
}

// firstText returns the collapsed text of the first visible element accepted by match that has any.
func firstText(n *html.Node, skipped func(*html.Node) bool, match func(*html.Node) bool) string {
	if n.Type == html.ElementNode {
		if skipped(n) {
			return ""
		}
		if match(n) {
			if t := collapsedText(n, skipped); t != "" {
				return t
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if t := firstText(c, skipped, match); t != "" {
			return t
		}
	}
	return ""
}

// collapsedText joins all text under n with single spaces; br counts as whitespace.
func collapsedText(n *html.Node, skipped func(*html.Node) bool) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			sb.WriteString(n.Data)
		case n.Type == html.ElementNode && n.Data == "br":
			sb.WriteByte(' ')
		case n.Type == html.ElementNode && skipped(n):
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.FieldsFunc(sb.String(), unicode.IsSpace), " ")
}
