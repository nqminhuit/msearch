// Package sources parses invented hymn fixtures. It does not fetch URLs.
package sources

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"

	"msearch/internal/config"
	"msearch/internal/state"
)

const (
	ParserVersion = "synthetic-v1"
	maxPageBytes  = 256 << 10
)

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// ParseHymn extracts a single invented page from r. slug is the local fixture's
// stable key; no HTML URL hints can change its page URL. An error means the
// result is unusable (including when an expected part has drifted).
func ParseHymn(src config.Source, slug string, r io.Reader) (state.Hymn, error) {
	if err := src.Validate(); err != nil {
		return state.Hymn{}, err
	}
	if src.ID != config.SyntheticSourceID {
		return state.Hymn{}, errors.New("fixture import needs the synthetic source")
	}
	page, err := url.Parse(src.Origin)
	if err != nil {
		return state.Hymn{}, err
	}
	if len(slug) > 100 || !slugPattern.MatchString(slug) {
		return state.Hymn{}, errors.New("invalid synthetic fixture slug")
	}
	page.Path = "/hymns/" + slug
	data, err := readBounded(r, maxPageBytes)
	if err != nil {
		return state.Hymn{}, err
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return state.Hymn{}, errors.New("fixture must be UTF-8 without NUL bytes")
	}
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return state.Hymn{}, fmt.Errorf("parse fixture HTML: %w", err)
	}

	var roots []*html.Node
	visitVisible(doc, func(n *html.Node) bool {
		if _, ok := attr(n, "data-synthetic-hymn"); ok {
			roots = append(roots, n)
		}
		return true
	})
	if len(roots) != 1 {
		return state.Hymn{}, errors.New("expected exactly one synthetic hymn container")
	}
	root := roots[0]
	layout, _ := attr(root, "data-synthetic-hymn")
	if !(layout == "folio-v1" && root.Data == "article" || layout == "card-v1" && root.Data == "main") {
		return state.Hymn{}, errors.New("unsupported synthetic hymn layout")
	}
	skip := func(n *html.Node) bool {
		return src.LyricMode == config.LyricModeMetadataOnly && excludedPart(n)
	}
	lyricsMode, _ := attr(root, "data-lyrics")
	if src.LyricMode == config.LyricModeSynthetic && lyricsMode != "present" && lyricsMode != "none" {
		return state.Hymn{}, errors.New("missing or invalid lyric declaration")
	}

	parts := map[string][]*html.Node{}
	visitVisible(root, func(n *html.Node) bool {
		if skip(n) {
			return false
		}
		if field := part(layout, n); n != root && field != "" {
			parts[field] = append(parts[field], n)
			return false
		}
		return true
	})
	if len(parts["title"]) != 1 || parts["title"][0].Data != "h1" || len(parts["opening"]) > 1 {
		return state.Hymn{}, errors.New("missing or repeated title, invalid title element, or repeated opening line")
	}
	if src.LyricMode == config.LyricModeSynthetic {
		if count := len(parts["lyrics"]); lyricsMode == "present" && count != 1 || lyricsMode == "none" && count != 0 {
			return state.Hymn{}, errors.New("lyric block does not match lyric declaration")
		}
	}

	h := state.Hymn{SourceID: src.ID, URL: page.String(), ParserVersion: ParserVersion}
	for _, field := range []string{"title", "alt", "composer", "lyricist", "opening", "lyrics", "category"} {
		var values []string
		for _, n := range parts[field] {
			value := displayText(n, skip)
			if value == "" {
				return state.Hymn{}, fmt.Errorf("empty %s field", field)
			}
			if field != "lyrics" {
				value = strings.Join(strings.Fields(value), " ")
			}
			values = append(values, value)
		}
		value := strings.Join(values, "; ")
		switch field {
		case "title":
			h.Title = value
		case "alt":
			h.AlternateTitles = value
		case "composer":
			h.Composer = value
		case "lyricist":
			h.Lyricist = value
		case "opening":
			h.OpeningLine = value
		case "lyrics":
			h.Lyrics = value
		case "category":
			h.Categories = values
		}
	}
	for i, n := range parts["asset"] {
		kind, _ := attr(n, "data-type")
		if n.Data != "a" || (kind != "score" && kind != "audio") {
			return state.Hymn{}, fmt.Errorf("asset %d: expected a score or audio link", i+1)
		}
		href, _ := attr(n, "href")
		link, err := resolveLink(page, href)
		if err != nil {
			return state.Hymn{}, fmt.Errorf("asset %d: %w", i+1, err)
		}
		h.Assets = append(h.Assets, state.Asset{URL: link, Label: displayText(n, skip), Type: kind})
	}
	return h, nil
}

// Skip excluded subtrees even when a marker is nested inside an allowed
// field or shares a class attribute with an allowed marker.
func excludedPart(n *html.Node) bool {
	field, _ := attr(n, "data-part")
	switch field {
	case "opening", "lyrics", "asset":
		return true
	}
	class, _ := attr(n, "class")
	for token := range strings.FieldsSeq(class) {
		switch token {
		case "folio-opening", "folio-lyrics", "folio-asset":
			return true
		}
	}
	return false
}

func part(layout string, n *html.Node) string {
	if layout == "card-v1" {
		field, _ := attr(n, "data-part")
		switch field {
		case "title", "alt", "composer", "lyricist", "opening", "lyrics", "category", "asset":
			return field
		}
	} else {
		class, _ := attr(n, "class")
		for _, token := range strings.Fields(class) {
			switch token {
			case "folio-title", "folio-alt", "folio-composer", "folio-lyricist", "folio-opening", "folio-lyrics", "folio-category", "folio-asset":
				return strings.TrimPrefix(token, "folio-")
			}
		}
	}
	return ""
}

func attr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

func ignored(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch n.Data {
	case "head", "nav", "aside", "script", "style", "template", "noscript":
		return true
	}
	_, hidden := attr(n, "hidden")
	aria, _ := attr(n, "aria-hidden")
	role, _ := attr(n, "role")
	return n.Namespace != "" || hidden || strings.EqualFold(strings.TrimSpace(aria), "true") || role == "navigation"
}

func visitVisible(n *html.Node, visit func(*html.Node) bool) {
	if ignored(n) || !visit(n) {
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		visitVisible(c, visit)
	}
}

// displayText retains authored br line breaks and block/stanza boundaries but
// not the incidental whitespace used to indent the HTML. No code or CSS runs.
func displayText(n *html.Node, skip func(*html.Node) bool) string {
	var text strings.Builder
	var space bool
	var endlines int
	var collect func(*html.Node)
	collect = func(n *html.Node) {
		if ignored(n) || skip(n) {
			return
		}
		if n.Type == html.TextNode {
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
		}
		if n.Type != html.ElementNode {
			return
		}
		var boundary int
		switch n.Data {
		case "br":
			endlines = min(endlines+1, 2)
			return
		case "p", "div", "section", "blockquote":
			boundary = 2
		case "li", "h2", "h3":
			boundary = 1
		}
		endlines = max(endlines, boundary)
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			collect(c)
		}
		endlines = max(endlines, boundary)
	}
	collect(n)
	return text.String()
}
