// Package extract turns a fetched HTML page into a title and display text.
package extract

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	"golang.org/x/net/html"

	"msearch/internal/config"
)

// Version is the parser version for state.Hymn.ParserVersion; bump it when output for the same input can change.
const Version = "generic-v1"

const maxInputBytes = 2 << 20 // same cap as the fetcher's HTML limit

var (
	ErrNoTitle  = errors.New("extract: page has no h1 or title text")
	ErrTooLarge = errors.New("extract: page exceeds 2 MiB")
)

type Page struct {
	Title string // whitespace-collapsed single line
	Text  string // display text with line and paragraph breaks
	// TitleFallback: title rules were given but none matched non-blank text, so Title came from h1 or <title>.
	TitleFallback bool
	Fallback      bool // content selectors were given but none matched, so Text is the body fallback (template drift signal for T5a)
}

// Extract returns the page title and text. The input must already be UTF-8.
func Extract(r io.Reader, content, exclude []config.Selector, titleRules []config.SelectorPath) (Page, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxInputBytes+1))
	if err != nil {
		return Page{}, fmt.Errorf("extract: read page: %w", err)
	}
	if len(raw) > maxInputBytes {
		return Page{}, ErrTooLarge
	}
	raw = bytes.ReplaceAll([]byte(strings.ToValidUTF8(string(raw), "�")), []byte{0}, nil)
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return Page{}, fmt.Errorf("extract: parse page: %w", err)
	}

	skipped := func(n *html.Node) bool { return alwaysSkipped(n) || matchesAny(exclude, n) }
	title := ruleTitle(doc, titleRules, skipped)
	titleFallback := false
	if title == "" {
		title = findTitle(doc, skipped)
		titleFallback = len(titleRules) > 0
	}
	if title == "" {
		return Page{}, ErrNoTitle
	}

	if len(content) > 0 {
		var parts []string
		var find func(*html.Node)
		find = func(n *html.Node) {
			if n.Type == html.ElementNode {
				if skipped(n) {
					return
				}
				if matchesAny(content, n) {
					if text := displayText(n, skipped); text != "" {
						parts = append(parts, text)
					}
					return
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				find(c)
			}
		}
		find(doc)
		if len(parts) > 0 {
			return Page{Title: title, Text: strings.Join(parts, "\n\n"), TitleFallback: titleFallback}, nil
		}
		if anyMatch(doc, content, skipped) {
			return Page{Title: title, TitleFallback: titleFallback}, nil
		}
	}

	var text string
	if body := findElement(doc, "body"); body != nil {
		text = displayText(body, func(n *html.Node) bool { return skipped(n) || boilerplate(n) })
	}
	return Page{Title: title, Text: text, Fallback: len(content) > 0, TitleFallback: titleFallback}, nil
}

func matchesAny(sels []config.Selector, n *html.Node) bool {
	for _, s := range sels {
		if s.Matches(n) {
			return true
		}
	}
	return false
}

// anyMatch reports whether a content selector matches a visible element, even one with blank text.
func anyMatch(n *html.Node, content []config.Selector, skipped func(*html.Node) bool) bool {
	if n.Type == html.ElementNode {
		if skipped(n) {
			return false
		}
		if matchesAny(content, n) {
			return true
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if anyMatch(c, content, skipped) {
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

// ruleTitle returns the text of the first non-blank match of the first rule that has one.
func ruleTitle(doc *html.Node, rules []config.SelectorPath, skipped func(*html.Node) bool) string {
	for _, rule := range rules {
		var find func(*html.Node) string
		find = func(n *html.Node) string {
			if n.Type == html.ElementNode {
				if skipped(n) {
					return ""
				}
				if rule.Matches(n) {
					if t := collapsedText(n, skipped); t != "" {
						return t
					}
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if t := find(c); t != "" {
					return t
				}
			}
			return ""
		}
		if t := find(doc); t != "" {
			return t
		}
	}
	return ""
}

func findTitle(doc *html.Node, skipped func(*html.Node) bool) string {
	var h1 func(*html.Node) string
	h1 = func(n *html.Node) string {
		if n.Type == html.ElementNode {
			if skipped(n) {
				return ""
			}
			if n.Data == "h1" {
				if t := collapsedText(n, skipped); t != "" {
					return t
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if t := h1(c); t != "" {
				return t
			}
		}
		return ""
	}
	if t := h1(doc); t != "" {
		return t
	}
	var title func(*html.Node) string
	title = func(n *html.Node) string {
		if n.Type == html.ElementNode && n.Namespace == "" && n.Data == "title" {
			if t := collapsedText(n, func(*html.Node) bool { return false }); t != "" {
				return t
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if t := title(c); t != "" {
				return t
			}
		}
		return ""
	}
	return title(doc)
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

// displayText keeps authored br and block boundaries but drops indentation whitespace.
func displayText(root *html.Node, skipped func(*html.Node) bool) string {
	var text strings.Builder
	var space bool
	var endlines int
	var collect func(*html.Node)
	collect = func(n *html.Node) {
		if n.Type == html.ElementNode && skipped(n) {
			return
		}
		switch n.Type {
		case html.TextNode:
			for _, r := range n.Data {
				if unicode.IsSpace(r) {
					space = true
					continue
				}
				if text.Len() != 0 {
					if endlines > 0 {
						text.WriteString("\n\n"[:endlines])
					} else if space {
						text.WriteByte(' ')
					}
				}
				endlines, space = 0, false
				text.WriteRune(r)
			}
			return
		case html.ElementNode:
		default:
			if n.Type != html.DocumentNode {
				return
			}
		}
		var boundary int
		switch n.Data {
		case "br":
			endlines = min(endlines+1, 2)
			return
		case "p", "div", "section", "article", "main", "blockquote", "pre", "table", "ul", "ol", "dl", "h1", "h2", "h3", "h4", "h5", "h6":
			boundary = 2
		case "li", "tr", "dt", "dd":
			boundary = 1
		case "td", "th":
			space = true
		}
		endlines = max(endlines, boundary)
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			collect(c)
		}
		endlines = max(endlines, boundary)
		if n.Data == "td" || n.Data == "th" {
			space = true
		}
	}
	collect(root)
	return text.String()
}
