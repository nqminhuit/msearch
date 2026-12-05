package sources

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Discovery caps match the fetcher's body caps (internal/crawl/transport.go).
const (
	MaxDiscoveryHTMLBytes = 2 << 20
	MaxDiscoveryXMLBytes  = 50 << 20 // sitemap protocol limit; fits full-content Blogger feeds
	MaxDiscoveryEntries   = 50000    // sitemap protocol limit; applies to every parser

	maxDiscoveryTextBytes = 4096
	maxDiscoveryURLBytes  = 4096
	asciiSpace            = " \t\n\r\f"
)

type Link struct {
	URL     string    // canonical absolute URL, same origin as base, no fragment
	Updated time.Time // UTC; zero when absent or unparseable
}

type XMLKind string

const (
	XMLURLSet       XMLKind = "urlset"
	XMLSitemapIndex XMLKind = "sitemapindex"
	XMLAtom         XMLKind = "atom"
	XMLRSS          XMLKind = "rss"
)

type XMLDiscovery struct {
	Kind     XMLKind
	Pages    []Link // urlset <url>, Atom <entry>, RSS <item>
	Sitemaps []Link // sitemapindex <sitemap> only
	Skipped  int    // entries dropped: unsafe, off-origin, empty, or duplicate
}

type LinkRules struct {
	Follow *regexp.Regexp // listing/navigation pages to crawl for more links; nil follows nothing
	Pages  *regexp.Regexp // content pages to extract; nil matches nothing
	Skip   *regexp.Regexp // links that are neither pages nor listings; checked first
}

type LinkClass int

const (
	LinkNone LinkClass = iota
	LinkFollow
	LinkPage
)

// Classify matches the regexps (MatchString, unanchored) against the link's
// RequestURI: escaped path plus "?query" when present, e.g. "/theloai/x?p=2".
// Callers pass only same-origin links. Skip wins over Pages, Pages over Follow;
// nil matches nothing. An unparseable link is LinkNone.
func (r LinkRules) Classify(link string) LinkClass {
	u, err := url.Parse(link)
	if err != nil {
		return LinkNone
	}
	target := u.RequestURI()
	switch {
	case r.Skip != nil && r.Skip.MatchString(target):
		return LinkNone
	case r.Pages != nil && r.Pages.MatchString(target):
		return LinkPage
	case r.Follow != nil && r.Follow.MatchString(target):
		return LinkFollow
	}
	return LinkNone
}

type HTMLLinks struct {
	Follow  []string
	Pages   []string
	Skipped int // <a href> values dropped: unsafe, off-origin, or unmatched (each occurrence); repeats of kept links are not counted
}

func checkDiscoveryBase(base *url.URL) error {
	if base == nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return errors.New("discovery base must be an absolute http(s) URL")
	}
	return nil
}

// discoverLink wraps resolveLink with the extra rules discovery needs. base must be
// the final (post-redirect) document URL.
func discoverLink(base *url.URL, raw string) (string, bool) {
	s := strings.Trim(raw, asciiSpace)
	if strings.HasPrefix(s, "?") {
		// resolveLink rejects empty-path refs, which would drop "?p=2" pagination.
		path := base.EscapedPath()
		if path == "" {
			path = "/"
		}
		s = path + s
	}
	out, err := resolveLink(base, s)
	if err != nil || len(out) > maxDiscoveryURLBytes {
		return "", false
	}
	for i := 0; i < len(out); i++ {
		if out[i] < 0x21 || out[i] > 0x7e {
			return "", false
		}
	}
	return out, true
}

// ParseHTMLLinks collects every <a href> in the document, ignoring <base>.
func ParseHTMLLinks(base *url.URL, r io.Reader, rules LinkRules) (HTMLLinks, error) {
	if err := checkDiscoveryBase(base); err != nil {
		return HTMLLinks{}, err
	}
	data, err := readBounded(r, MaxDiscoveryHTMLBytes)
	if err != nil {
		return HTMLLinks{}, err
	}
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return HTMLLinks{}, err
	}
	var out HTMLLinks
	seenFollow := map[string]bool{}
	seenPages := map[string]bool{}
	seen := 0
	var walkErr error
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if walkErr != nil {
			return
		}
		if n.Type == html.ElementNode && n.Namespace == "" && n.Data == "a" {
			if href, ok := attr(n, "href"); ok {
				seen++
				if seen > MaxDiscoveryEntries {
					walkErr = fmt.Errorf("more than %d links", MaxDiscoveryEntries)
					return
				}
				out.add(base, href, rules, seenFollow, seenPages)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if walkErr != nil {
		return HTMLLinks{}, walkErr
	}
	return out, nil
}

func (h *HTMLLinks) add(base *url.URL, href string, rules LinkRules, seenFollow, seenPages map[string]bool) {
	link, ok := discoverLink(base, href)
	if !ok {
		h.Skipped++
		return
	}
	switch rules.Classify(link) {
	case LinkPage:
		if !seenPages[link] {
			seenPages[link] = true
			h.Pages = append(h.Pages, link)
		}
	case LinkFollow:
		if !seenFollow[link] {
			seenFollow[link] = true
			h.Follow = append(h.Follow, link)
		}
	default:
		h.Skipped++
	}
}

var (
	xmlDateLayouts = []string{time.RFC3339, "2006-01-02T15:04Z07:00", "2006-01-02", "2006-01", "2006"}
	rssDateLayouts = []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST"}
)

func parseDiscoveryTime(s string, layouts []string) time.Time {
	s = strings.Trim(s, asciiSpace)
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

type limitedCounter struct {
	r io.Reader
	n int64
}

func (c *limitedCounter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// xmlCollector accumulates deduplicated links for one output slice.
type xmlCollector struct {
	base    *url.URL
	links   []Link
	seen    map[string]bool
	skipped *int
	total   *int
}

func (c *xmlCollector) add(raw string, ok bool, updated time.Time) error {
	*c.total++
	if *c.total > MaxDiscoveryEntries {
		return fmt.Errorf("more than %d entries", MaxDiscoveryEntries)
	}
	if !ok {
		*c.skipped++
		return nil
	}
	link, ok := discoverLink(c.base, raw)
	if !ok || c.seen[link] {
		*c.skipped++
		return nil
	}
	c.seen[link] = true
	c.links = append(c.links, Link{URL: link, Updated: updated})
	return nil
}

// ParseDiscoveryXML dispatches on the root element, not the URL kind: dieuca's
// robots.txt "sitemaps" are Atom feeds.
func ParseDiscoveryXML(base *url.URL, r io.Reader) (XMLDiscovery, error) {
	if err := checkDiscoveryBase(base); err != nil {
		return XMLDiscovery{}, err
	}
	counter := &limitedCounter{r: io.LimitReader(r, MaxDiscoveryXMLBytes+1)}
	d := xml.NewDecoder(counter)
	d.Strict = true
	d.CharsetReader = utf8OnlyCharset
	res, err := parseDiscoveryTokens(base, d)
	if counter.n > MaxDiscoveryXMLBytes {
		return XMLDiscovery{}, fmt.Errorf("input exceeds %d bytes", MaxDiscoveryXMLBytes)
	}
	if err != nil {
		return XMLDiscovery{}, err
	}
	return res, nil
}

func utf8OnlyCharset(label string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(label) {
	case "utf-8", "utf8", "us-ascii":
		return input, nil
	}
	return nil, fmt.Errorf("unsupported XML charset %q", label)
}

func parseDiscoveryTokens(base *url.URL, d *xml.Decoder) (XMLDiscovery, error) {
	var root xml.StartElement
	for {
		tok, err := d.Token()
		if err != nil {
			if err == io.EOF {
				return XMLDiscovery{}, errors.New("no XML root element")
			}
			return XMLDiscovery{}, err
		}
		if se, ok := tok.(xml.StartElement); ok {
			root = se
			break
		}
	}
	var kind XMLKind
	switch root.Name.Local {
	case "urlset":
		kind = XMLURLSet
	case "sitemapindex":
		kind = XMLSitemapIndex
	case "feed":
		kind = XMLAtom
	case "rss":
		kind = XMLRSS
	default:
		return XMLDiscovery{}, fmt.Errorf("unsupported XML root %q", root.Name.Local)
	}

	res := XMLDiscovery{Kind: kind}
	total := 0
	pages := &xmlCollector{base: base, seen: map[string]bool{}, skipped: &res.Skipped, total: &total}
	sitemaps := &xmlCollector{base: base, seen: map[string]bool{}, skipped: &res.Skipped, total: &total}

	var err error
	switch kind {
	case XMLURLSet:
		err = eachChild(d, func(se xml.StartElement) error {
			if se.Name.Local != "url" {
				return d.Skip()
			}
			return readSitemapEntry(d, pages)
		})
	case XMLSitemapIndex:
		err = eachChild(d, func(se xml.StartElement) error {
			if se.Name.Local != "sitemap" {
				return d.Skip()
			}
			return readSitemapEntry(d, sitemaps)
		})
	case XMLAtom:
		err = eachChild(d, func(se xml.StartElement) error {
			if se.Name.Local != "entry" {
				return d.Skip()
			}
			return readAtomEntry(d, pages)
		})
	case XMLRSS:
		err = eachChild(d, func(se xml.StartElement) error {
			if se.Name.Local != "channel" {
				return d.Skip()
			}
			return eachChild(d, func(se xml.StartElement) error {
				if se.Name.Local != "item" {
					return d.Skip()
				}
				return readRSSItem(d, pages)
			})
		})
	}
	if err != nil {
		return XMLDiscovery{}, err
	}
	// Drain to EOF so malformed trailing content is still fatal.
	for {
		if _, err := d.Token(); err != nil {
			if err == io.EOF {
				break
			}
			return XMLDiscovery{}, err
		}
	}
	res.Pages = pages.links
	res.Sitemaps = sitemaps.links
	return res, nil
}

// eachChild calls fn for each child start element of the element just opened and
// consumes through its end. fn must consume the child it is given.
func eachChild(d *xml.Decoder, fn func(xml.StartElement) error) error {
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if err := fn(t); err != nil {
				return err
			}
		case xml.EndElement:
			return nil
		}
	}
}

// readText consumes the element just opened and returns its trimmed character
// data; ok is false when it exceeds maxDiscoveryTextBytes. Nested elements are skipped.
func readText(d *xml.Decoder) (text string, ok bool, err error) {
	var sb strings.Builder
	ok = true
	for {
		tok, err := d.Token()
		if err != nil {
			return "", false, err
		}
		switch t := tok.(type) {
		case xml.CharData:
			if sb.Len()+len(t) > maxDiscoveryTextBytes {
				ok = false
			} else if ok {
				sb.Write(t)
			}
		case xml.StartElement:
			if err := d.Skip(); err != nil {
				return "", false, err
			}
		case xml.EndElement:
			return strings.Trim(sb.String(), asciiSpace), ok, nil
		}
	}
}

func readSitemapEntry(d *xml.Decoder, c *xmlCollector) error {
	var loc, mod string
	locOK, haveLoc := true, false
	err := eachChild(d, func(se xml.StartElement) error {
		switch se.Name.Local {
		case "loc":
			if haveLoc {
				return d.Skip()
			}
			haveLoc = true
			var err error
			loc, locOK, err = readText(d)
			return err
		case "lastmod":
			var err error
			mod, _, err = readText(d)
			return err
		}
		return d.Skip()
	})
	if err != nil {
		return err
	}
	return c.add(loc, locOK && loc != "", parseDiscoveryTime(mod, xmlDateLayouts))
}

func readAtomEntry(d *xml.Decoder, c *xmlCollector) error {
	var href, updated, published string
	haveLink := false
	err := eachChild(d, func(se xml.StartElement) error {
		switch se.Name.Local {
		case "link":
			if !haveLink {
				rel, hasRel := "", false
				h := ""
				for _, a := range se.Attr {
					switch a.Name.Local {
					case "rel":
						rel, hasRel = a.Value, true
					case "href":
						h = a.Value
					}
				}
				if (!hasRel || rel == "alternate") && len(h) <= maxDiscoveryTextBytes {
					href, haveLink = h, true
				}
			}
			return d.Skip()
		case "updated":
			var err error
			updated, _, err = readText(d)
			return err
		case "published":
			var err error
			published, _, err = readText(d)
			return err
		}
		return d.Skip()
	})
	if err != nil {
		return err
	}
	t := parseDiscoveryTime(updated, xmlDateLayouts)
	if t.IsZero() {
		t = parseDiscoveryTime(published, xmlDateLayouts)
	}
	return c.add(href, haveLink && strings.Trim(href, asciiSpace) != "", t)
}

func readRSSItem(d *xml.Decoder, c *xmlCollector) error {
	var link, date string
	linkOK, haveLink := true, false
	err := eachChild(d, func(se xml.StartElement) error {
		switch se.Name.Local {
		case "link":
			if haveLink {
				return d.Skip()
			}
			haveLink = true
			var err error
			link, linkOK, err = readText(d)
			return err
		case "pubDate":
			var err error
			date, _, err = readText(d)
			return err
		}
		return d.Skip()
	})
	if err != nil {
		return err
	}
	return c.add(link, linkOK && link != "", parseDiscoveryTime(date, rssDateLayouts))
}
