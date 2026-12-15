package arcdoc

import (
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
)

const (
	warnSVG        = "inline svg omitted"
	warnRemoteImg  = "remote image omitted"
	warnDataImg    = "data image omitted"
	attrHref       = "href"
	attrSrc        = "src"
	schemeData     = "data"
	elemTable      = "table"
	elemImg        = "img"
	elemLinkAnchor = "a"
)

// removedTags are dropped with their whole subtree; bluemonday would keep the inner text of some of them.
var removedTags = map[string]bool{
	"script": true, "style": true, "template": true, "noscript": true, "form": true,
	"iframe": true, "frame": true, "frameset": true, "object": true, "embed": true,
	"applet": true, "svg": true, "math": true, "link": true, "meta": true, "base": true,
	"input": true, "button": true, "select": true, "textarea": true, "option": true,
	"video": true, "audio": true, "source": true, "track": true, "canvas": true,
}

var lazyImgAttrs = map[string]bool{"srcset": true, "sizes": true, "loading": true, "data-src": true, "data-srcset": true}

var linkSchemes = map[string]bool{"http": true, "https": true, "mailto": true}

func removedTag(n *html.Node) bool {
	return n.Type == html.ElementNode && removedTags[n.Data]
}

type cleaner struct {
	removable func(*html.Node) bool
	warnings  []string
}

func (c *cleaner) warn(msg string) {
	for _, w := range c.warnings {
		if w == msg {
			return
		}
	}
	c.warnings = append(c.warnings, msg)
}

func (c *cleaner) noteRemoved(n *html.Node) {
	if n.Namespace == "svg" && n.Data == "svg" {
		c.warn(warnSVG)
	}
}

// clean strips unsafe descendants of n in place, recording what was lost.
func (c *cleaner) clean(n *html.Node) {
	for ch := n.FirstChild; ch != nil; {
		next := ch.NextSibling
		switch {
		case ch.Type == html.CommentNode || ch.Type == html.DoctypeNode:
			n.RemoveChild(ch)
		case ch.Type != html.ElementNode:
		case c.removable(ch):
			c.noteRemoved(ch)
			n.RemoveChild(ch)
		case !c.keep(ch):
			n.RemoveChild(ch)
		default:
			c.clean(ch)
		}
		ch = next
	}
}

// keep applies the img/link handling to one element and reports whether it stays.
func (c *cleaner) keep(n *html.Node) bool {
	switch {
	case n.Type != html.ElementNode:
		return true
	case n.Data == elemImg:
		return c.cleanImg(n)
	case n.Data == elemLinkAnchor:
		cleanLink(n)
	}
	return true
}

// cleanImg reports whether the img stays; images that are not relative to the file are dropped.
func (c *cleaner) cleanImg(n *html.Node) bool {
	kept := n.Attr[:0]
	for _, a := range n.Attr {
		if !lazyImgAttrs[a.Key] {
			kept = append(kept, a)
		}
	}
	n.Attr = kept
	src, ok := attr(n, attrSrc)
	if !ok {
		return false
	}
	switch scheme, remote := urlKind(src); {
	case scheme == schemeData:
		c.warn(warnDataImg)
		return false
	case remote:
		c.warn(warnRemoteImg)
		return false
	case strings.TrimSpace(src) == "":
		return false
	}
	return true
}

func cleanLink(n *html.Node) {
	href, ok := attr(n, attrHref)
	if !ok {
		return
	}
	scheme, remote := urlKind(href)
	if remote && !linkSchemes[scheme] || scheme == "" && strings.HasPrefix(normalizeURL(href), "//") {
		kept := n.Attr[:0]
		for _, a := range n.Attr {
			if a.Namespace != "" || a.Key != attrHref {
				kept = append(kept, a)
			}
		}
		n.Attr = kept
	}
}

// normalizeURL drops control chars and spaces (browsers ignore them inside URLs) and maps backslashes to slashes.
func normalizeURL(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r <= ' ' || r == 0x7f:
			return -1
		case r == '\\':
			return '/'
		}
		return r
	}, s)
}

// urlKind returns the lowercase scheme and whether the URL leaves the local tree (a scheme or a "//" prefix).
// A protocol-relative URL reports an empty scheme with remote true.
func urlKind(raw string) (scheme string, remote bool) {
	s := normalizeURL(raw)
	if strings.HasPrefix(s, "//") {
		return "", true
	}
	if i := strings.IndexByte(s, ':'); i >= 0 && !strings.ContainsAny(s[:i], "/?#") {
		return strings.ToLower(s[:i]), true
	}
	return "", false
}

var (
	idPattern    = regexp.MustCompile(`^[^\x00-\x20\x7f]{1,256}$`)
	langPattern  = regexp.MustCompile(`^language-[A-Za-z0-9_+-]{1,32}$`)
	sizePattern  = regexp.MustCompile(`^[0-9]{1,5}$`)
	startPattern = regexp.MustCompile(`^-?[0-9]{1,9}$`)
	scopePattern = regexp.MustCompile(`^(row|col|rowgroup|colgroup)$`)
	olTypePat    = regexp.MustCompile(`^[1aAiI]$`)
	boolPattern  = regexp.MustCompile(`^(reversed|open)?$`)
	// relativeSrcPattern accepts only scheme-less, non-protocol-relative paths (no ':' before the first '/', '?' or '#').
	relativeSrcPattern = regexp.MustCompile(`^(?:[^:/?#\\\x00-\x20\x7f][^:/?#\\\x00-\x1f\x7f]*(?:[/?#][^\\\x00-\x1f\x7f]*)?|/(?:[^/\\\x00-\x1f\x7f][^\\\x00-\x1f\x7f]*)?|[?#][^\\\x00-\x1f\x7f]*)$`)
	// hrefPattern rejects protocol-relative ("//", "\\") links; bluemonday's scheme check still applies.
	hrefPattern = regexp.MustCompile(`^(?:[^/\\\x00-\x20\x7f][^\x00-\x1f\x7f]*|/(?:[^/\\\x00-\x1f\x7f][^\x00-\x1f\x7f]*)?)?$`)
)

// policy is built once; bluemonday policies are safe for concurrent use.
var policy = newPolicy()

func newPolicy() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements(
		"h1", "h2", "h3", "h4", "h5", "h6", "p", "br", "hr", "ul", "ol", "li", "dl", "dt", "dd",
		"blockquote", "pre", "code", "kbd", "samp", "var", "em", "strong", "b", "i", "u", "s", "del",
		"ins", "sub", "sup", "mark", "small", "abbr", "cite", "q", "dfn", elemTable, "caption", "thead",
		"tbody", "tfoot", "tr", "th", "td", "colgroup", "col", "figure", "figcaption", elemImg,
		elemLinkAnchor, "span", "div", "section", "article", "details", "summary",
	)
	p.AllowAttrs("id").Matching(idPattern).Globally()
	p.AllowAttrs("name").Matching(idPattern).OnElements(elemLinkAnchor)
	p.AllowAttrs(attrHref).Matching(hrefPattern).OnElements(elemLinkAnchor)
	p.AllowAttrs("title").OnElements(elemLinkAnchor, elemImg)
	p.AllowAttrs(attrSrc).Matching(relativeSrcPattern).OnElements(elemImg)
	p.AllowAttrs("alt").OnElements(elemImg)
	p.AllowAttrs("width", "height").Matching(sizePattern).OnElements(elemImg)
	p.AllowAttrs("colspan", "rowspan").Matching(sizePattern).OnElements("td", "th")
	p.AllowAttrs("scope").Matching(scopePattern).OnElements("td", "th")
	p.AllowAttrs("start").Matching(startPattern).OnElements("ol")
	p.AllowAttrs("reversed").Matching(boolPattern).OnElements("ol")
	p.AllowAttrs("type").Matching(olTypePat).OnElements("ol")
	p.AllowAttrs("open").Matching(boolPattern).OnElements("details")
	p.AllowAttrs("class").Matching(langPattern).OnElements("code", "pre")
	p.AllowRelativeURLs(true)
	p.AllowURLSchemes("http", "https", "mailto")
	return p
}
