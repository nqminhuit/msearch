package sources

import (
	"fmt"
	"io"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	hymnsOrigin = "https://hymns.invalid"
	feedsOrigin = "https://feeds.invalid"
	mapsOrigin  = "https://maps.invalid"
	htmlBase    = hymnsOrigin + "/theloai/thanh-ca?p=1"
	atomBase    = feedsOrigin + "/atom.xml?redirect=false&start-index=1&max-results=500"
	sitemapBase = mapsOrigin + "/sitemap.xml"
	sitemapNS   = "http://www.sitemaps.org/schemas/sitemap/0.9"
)

var (
	atomEscapedBody = strings.Repeat("&lt;p&gt;Nội dung giả lập&lt;/p&gt;", 200)
	atomFeed        = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom" xmlns:openSearch="http://a9.com/-/spec/opensearch/1.1/">
<title>Invented feed</title>
<link rel="next" href="` + feedsOrigin + `/atom.xml?start-index=501"/>
<link rel="self" href="` + feedsOrigin + `/atom.xml?redirect=false&amp;start-index=1"/>
<openSearch:totalResults>5</openSearch:totalResults>
<entry>
<id>tag:feeds.invalid,2020:1</id>
<link rel="replies" type="application/atom+xml" href="` + feedsOrigin + `/feeds/1/comments/default"/>
<link rel="edit" href="` + feedsOrigin + `/feeds/posts/default/1"/>
<link rel="self" href="` + feedsOrigin + `/feeds/posts/default/1"/>
<link rel="alternate" type="text/html" href="` + feedsOrigin + `/2020/01/bai-mot.html"/>
<published>2019-12-31T09:00:00Z</published>
<updated>2020-01-02T03:04:05.000+07:00</updated>
<content type="html">` + atomEscapedBody + `</content>
<category term="x"/>
</entry>
<entry>
<id>tag:feeds.invalid,2021:2</id>
<link href="` + feedsOrigin + `/2021/02/bai-hai.html"/>
<published>2021-02-03T00:00:00Z</published>
</entry>
<entry>
<id>tag:feeds.invalid,2021:3</id>
<link rel="alternate" href="https://other.invalid/p.html"/>
<updated>2021-03-04T00:00:00Z</updated>
</entry>
<entry>
<id>tag:feeds.invalid,2020:4</id>
<link rel="alternate" href="` + feedsOrigin + `/2020/01/bai-mot.html"/>
<updated>2020-02-02T00:00:00Z</updated>
</entry>
<entry>
<id>tag:feeds.invalid,2022:5</id>
<link rel="alternate" href="` + feedsOrigin + `/2022/03/bai-nam.html"/>
<updated>not a date</updated>
</entry>
</feed>`

	urlsetDoc = `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="` + sitemapNS + `">
<url>
<loc>
` + mapsOrigin + `/a-date-only
</loc>
<lastmod>2024-05-06</lastmod>
</url>
<url><loc>` + mapsOrigin + `/b-offset</loc><lastmod>2024-05-06T07:08+02:00</lastmod></url>
<url><loc>` + mapsOrigin + `/c-utc</loc><lastmod>2024-05-06T07:08:09Z</lastmod></url>
<url><loc>` + mapsOrigin + `/d-no-lastmod</loc></url>
<url><loc>https://other.invalid/e-off-origin</loc></url>
<url><loc></loc></url>
</urlset>`

	sitemapIndexDoc = `<?xml version="1.0" encoding="UTF-8"?>
<sitemapindex xmlns="` + sitemapNS + `">
<sitemap><loc>` + mapsOrigin + `/part-1.xml</loc><lastmod>2024-01-01</lastmod></sitemap>
<sitemap><loc>` + mapsOrigin + `/part-2.xml</loc></sitemap>
</sitemapindex>`

	rssDoc = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
<channel>
<title>Invented</title>
<link>` + feedsOrigin + `/</link>
<item>
<title>One</title>
<link>` + feedsOrigin + `/posts/one.html</link>
<pubDate>Mon, 02 Jan 2006 15:04:05 -0700</pubDate>
</item>
<item>
<title>Two</title>
<link>` + feedsOrigin + `/posts/two.html</link>
<pubDate>Tue, 3 Jan 2006 10:00:00 GMT</pubDate>
</item>
</channel>
</rss>`

	// htmlListing mirrors a listing page: a header nav, a <base> that must be ignored,
	// links in aside and bottom nav, and several links that must be dropped.
	htmlListing = `<!DOCTYPE html>
<html>
<head>
<base href="https://evil.invalid/">
<title>Invented listing</title>
</head>
<body>
<header>
<nav>
<a href="/theloai/cat-a">Category A</a>
<a href="/theloai/cat-b">Category B</a>
</nav>
</header>
<main>
<a href="/nhac/1-alpha">Alpha</a>
<a href="/nhac/2-beta">Beta</a>
<a href="/nhac/1-alpha#frag">Alpha again</a>
<a href="/download/1.pdf">Sheet</a>
<a href="https://other.invalid/nhac/3-gamma">Elsewhere</a>
<a href="javascript:void(0)">Script</a>
<a href="mailto:a@hymns.invalid">Mail</a>
<a>No href</a>
<aside>
<a href="/nhac/4-delta">Delta</a>
</aside>
</main>
<nav>
<a href="?p=2">2</a>
<a href="/theloai/thanh-ca?p=3">3</a>
<a href="/theloai/cat-a">Category A</a>
</nav>
</body>
</html>`
)

func hymnRules() LinkRules {
	return LinkRules{Follow: regexp.MustCompile(`^/theloai/`), Pages: regexp.MustCompile(`^/nhac/\d+-`)}
}

// spaceReader is an endless reader of spaces.
type spaceReader struct{}

func (spaceReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func parseTestURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// assertLinks compares URL and Updated by instant, and requires UTC for every Updated.
func assertLinks(t *testing.T, got, want []Link) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d links %+v, want %d %+v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i].URL != want[i].URL || !got[i].Updated.Equal(want[i].Updated) || got[i].Updated.Location() != time.UTC {
			t.Fatalf("link %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestDiscoverLink(t *testing.T) {
	base := parseTestURL(t, htmlBase)
	accepted := []struct{ name, raw, want string }{
		{"trims whitespace", "  /nhac/12-loi-ca \n", hymnsOrigin + "/nhac/12-loi-ca"},
		{"query-only ref keeps listing path", "?p=2", hymnsOrigin + "/theloai/thanh-ca?p=2"},
		{"drops tracking keys and fragment", "/nhac/12-x?utm_source=a&id=3#top", hymnsOrigin + "/nhac/12-x?id=3"},
		{"lowercases host", "https://HYMNS.invalid/nhac/5-y", hymnsOrigin + "/nhac/5-y"},
		{"escapes non-ASCII path", "/nhac/7-thánh-ca", hymnsOrigin + "/nhac/7-th%C3%A1nh-ca"},
	}
	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := discoverLink(base, tc.raw)
			if !ok || got != tc.want {
				t.Fatalf("discoverLink(%q) = %q, %v; want %q, true", tc.raw, got, ok, tc.want)
			}
		})
	}

	rejected := []string{
		"",
		"   ",
		"#top",
		"//hymns.invalid/x",
		"http://hymns.invalid/x",
		"https://other.invalid/x",
		"https://u@hymns.invalid/x",
		"javascript:void(0)",
		"mailto:a@hymns.invalid",
		`/a\b`,
		"/x?q=thánh",
		"/" + strings.Repeat("a", 4100),
	}
	for i, raw := range rejected {
		t.Run(fmt.Sprintf("rejects_%d", i), func(t *testing.T) {
			if got, ok := discoverLink(base, raw); ok {
				t.Fatalf("discoverLink(%.60q) = %.60q, true; want rejected", raw, got)
			}
		})
	}
}

func TestClassify(t *testing.T) {
	tests := []struct {
		name  string
		rules LinkRules
		link  string
		want  LinkClass
	}{
		{"follow rule matches listing", hymnRules(), hymnsOrigin + "/theloai/x?p=2", LinkFollow},
		{"page rule matches content", hymnRules(), hymnsOrigin + "/nhac/12-y", LinkPage},
		{"unmatched is none", hymnRules(), hymnsOrigin + "/about", LinkNone},
		{"pages win over follow", LinkRules{Follow: regexp.MustCompile(`^/`), Pages: regexp.MustCompile(`^/nhac/\d+-`)}, hymnsOrigin + "/nhac/12-y", LinkPage},
		{"query is part of the match", LinkRules{Follow: regexp.MustCompile(`\?p=\d+$`)}, hymnsOrigin + "/theloai/x?p=3", LinkFollow},
		{"scheme and host are not matched", LinkRules{Pages: regexp.MustCompile(`^https://`)}, hymnsOrigin + "/nhac/1-a", LinkNone},
		{"nil rules match nothing", LinkRules{}, hymnsOrigin + "/nhac/12-y", LinkNone},
		{"unparseable is none", LinkRules{Follow: regexp.MustCompile(`.`)}, "%zz", LinkNone},
		{"skip wins over pages", LinkRules{Pages: regexp.MustCompile(`^/nhac/`), Skip: regexp.MustCompile(`^/nhac/12-`)}, hymnsOrigin + "/nhac/12-y", LinkNone},
		{"skip wins over follow", LinkRules{Follow: regexp.MustCompile(`^/theloai/`), Skip: regexp.MustCompile(`^/theloai/`)}, hymnsOrigin + "/theloai/x?p=2", LinkNone},
		{"skip only drops matching links", LinkRules{Pages: regexp.MustCompile(`^/nhac/`), Skip: regexp.MustCompile(`^/nhac/13-`)}, hymnsOrigin + "/nhac/12-y", LinkPage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rules.Classify(tc.link); got != tc.want {
				t.Fatalf("Classify(%q) = %v, want %v", tc.link, got, tc.want)
			}
		})
	}
}

func TestParseHTMLLinks(t *testing.T) {
	base := parseTestURL(t, htmlBase)

	t.Run("classifies links in document order", func(t *testing.T) {
		got, err := ParseHTMLLinks(base, strings.NewReader(htmlListing), hymnRules())
		if err != nil {
			t.Fatal(err)
		}
		want := HTMLLinks{
			Pages: []string{
				hymnsOrigin + "/nhac/1-alpha",
				hymnsOrigin + "/nhac/2-beta",
				hymnsOrigin + "/nhac/4-delta",
			},
			Follow: []string{
				hymnsOrigin + "/theloai/cat-a",
				hymnsOrigin + "/theloai/cat-b",
				hymnsOrigin + "/theloai/thanh-ca?p=2",
				hymnsOrigin + "/theloai/thanh-ca?p=3",
			},
			// /download/1.pdf (unmatched), off-origin, javascript: and mailto: hrefs.
			Skipped: 4,
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ParseHTMLLinks:\n got %+v\nwant %+v", got, want)
		}
	})

	t.Run("zero rules keep nothing and count every dropped href", func(t *testing.T) {
		doc := `<a href="/nhac/1-a">A</a><a href="/theloai/x">B</a><a href="/download/1.pdf">C</a><a href="https://other.invalid/x">D</a>`
		got, err := ParseHTMLLinks(base, strings.NewReader(doc), LinkRules{})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Pages) != 0 || len(got.Follow) != 0 || got.Skipped != 4 {
			t.Fatalf("ParseHTMLLinks with zero rules = %+v, want only Skipped 4", got)
		}
	})

	t.Run("skip drops matching links from pages and follow", func(t *testing.T) {
		rules := LinkRules{
			Follow: regexp.MustCompile(`^/theloai/`),
			Pages:  regexp.MustCompile(`^/nhac/\d+-`),
			Skip:   regexp.MustCompile(`^/(theloai/skip|nhac/9-)`),
		}
		doc := `<a href="/nhac/1-a">A</a><a href="/nhac/9-x">B</a><a href="/theloai/cat">C</a><a href="/theloai/skip-me">D</a>`
		got, err := ParseHTMLLinks(base, strings.NewReader(doc), rules)
		if err != nil {
			t.Fatal(err)
		}
		want := HTMLLinks{
			Pages:   []string{hymnsOrigin + "/nhac/1-a"},
			Follow:  []string{hymnsOrigin + "/theloai/cat"},
			Skipped: 2,
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ParseHTMLLinks:\n got %+v\nwant %+v", got, want)
		}
	})

	t.Run("nil base is an error", func(t *testing.T) {
		if _, err := ParseHTMLLinks(nil, strings.NewReader(htmlListing), hymnRules()); err == nil {
			t.Fatal("expected error for nil base")
		}
	})

	t.Run("non-http base is an error", func(t *testing.T) {
		if _, err := ParseHTMLLinks(parseTestURL(t, "ftp://hymns.invalid/"), strings.NewReader(htmlListing), hymnRules()); err == nil {
			t.Fatal("expected error for ftp base")
		}
	})

	t.Run("input over the byte cap is an error", func(t *testing.T) {
		if _, err := ParseHTMLLinks(base, strings.NewReader(strings.Repeat("a", MaxDiscoveryHTMLBytes+1)), hymnRules()); err == nil {
			t.Fatal("expected error for oversized input")
		}
	})

	t.Run("more anchors than the entry cap is an error", func(t *testing.T) {
		var doc strings.Builder
		for range MaxDiscoveryEntries + 1 {
			doc.WriteString(`<a href="/nhac/1-a"></a>`)
		}
		if _, err := ParseHTMLLinks(base, strings.NewReader(doc.String()), hymnRules()); err == nil {
			t.Fatal("expected error past MaxDiscoveryEntries anchors")
		}
	})
}

func TestParseDiscoveryXMLAtom(t *testing.T) {
	got, err := ParseDiscoveryXML(parseTestURL(t, atomBase), strings.NewReader(atomFeed))
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != XMLAtom {
		t.Fatalf("Kind = %q, want %q", got.Kind, XMLAtom)
	}
	assertLinks(t, got.Pages, []Link{
		{URL: feedsOrigin + "/2020/01/bai-mot.html", Updated: time.Date(2020, 1, 1, 20, 4, 5, 0, time.UTC)},
		{URL: feedsOrigin + "/2021/02/bai-hai.html", Updated: time.Date(2021, 2, 3, 0, 0, 0, 0, time.UTC)},
		{URL: feedsOrigin + "/2022/03/bai-nam.html"},
	})
	assertLinks(t, got.Sitemaps, nil)
	if got.Skipped != 2 {
		t.Fatalf("Skipped = %d, want 2 (off-origin and duplicate entries)", got.Skipped)
	}
}

func TestParseDiscoveryXMLSitemaps(t *testing.T) {
	t.Run("urlset", func(t *testing.T) {
		got, err := ParseDiscoveryXML(parseTestURL(t, sitemapBase), strings.NewReader(urlsetDoc))
		if err != nil {
			t.Fatal(err)
		}
		if got.Kind != XMLURLSet {
			t.Fatalf("Kind = %q, want %q", got.Kind, XMLURLSet)
		}
		assertLinks(t, got.Pages, []Link{
			{URL: mapsOrigin + "/a-date-only", Updated: time.Date(2024, 5, 6, 0, 0, 0, 0, time.UTC)},
			{URL: mapsOrigin + "/b-offset", Updated: time.Date(2024, 5, 6, 5, 8, 0, 0, time.UTC)},
			{URL: mapsOrigin + "/c-utc", Updated: time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)},
			{URL: mapsOrigin + "/d-no-lastmod"},
		})
		assertLinks(t, got.Sitemaps, nil)
		if got.Skipped != 2 {
			t.Fatalf("Skipped = %d, want 2 (off-origin and empty loc)", got.Skipped)
		}
	})

	t.Run("sitemapindex", func(t *testing.T) {
		got, err := ParseDiscoveryXML(parseTestURL(t, sitemapBase), strings.NewReader(sitemapIndexDoc))
		if err != nil {
			t.Fatal(err)
		}
		if got.Kind != XMLSitemapIndex {
			t.Fatalf("Kind = %q, want %q", got.Kind, XMLSitemapIndex)
		}
		assertLinks(t, got.Sitemaps, []Link{
			{URL: mapsOrigin + "/part-1.xml", Updated: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)},
			{URL: mapsOrigin + "/part-2.xml"},
		})
		assertLinks(t, got.Pages, nil)
	})
}

func TestParseDiscoveryXMLRSS(t *testing.T) {
	got, err := ParseDiscoveryXML(parseTestURL(t, atomBase), strings.NewReader(rssDoc))
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != XMLRSS {
		t.Fatalf("Kind = %q, want %q", got.Kind, XMLRSS)
	}
	assertLinks(t, got.Pages, []Link{
		{URL: feedsOrigin + "/posts/one.html", Updated: time.Date(2006, 1, 2, 22, 4, 5, 0, time.UTC)},
		{URL: feedsOrigin + "/posts/two.html", Updated: time.Date(2006, 1, 3, 10, 0, 0, 0, time.UTC)},
	})
}

func TestParseDiscoveryXMLErrors(t *testing.T) {
	base := parseTestURL(t, sitemapBase)
	var tooMany strings.Builder
	tooMany.WriteString(`<urlset xmlns="` + sitemapNS + `">`)
	for i := range MaxDiscoveryEntries + 1 {
		fmt.Fprintf(&tooMany, "<url><loc>%s/p-%d</loc></url>", mapsOrigin, i)
	}
	tooMany.WriteString("</urlset>")

	tests := []struct{ name, doc string }{
		{"malformed unclosed root", `<urlset><url><loc>https://maps.invalid/a</loc></url>`},
		{"unknown root", `<html><body/></html>`},
		{"empty input", ``},
		{"non-UTF-8 charset", `<?xml version="1.0" encoding="ISO-8859-1"?><urlset/>`},
		{"over the entry cap", tooMany.String()},
		{"external entity", `<!DOCTYPE urlset [<!ENTITY x SYSTEM "file:///etc/passwd">]><urlset><url><loc>&x;</loc></url></urlset>`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDiscoveryXML(base, strings.NewReader(tc.doc))
			if err == nil {
				t.Fatalf("expected error, got %+v", got)
			}
			if !reflect.DeepEqual(got, XMLDiscovery{}) {
				t.Fatalf("result on error = %+v, want zero", got)
			}
		})
	}

	t.Run("over the byte cap", func(t *testing.T) {
		// Stream past the cap instead of building a 50 MiB string.
		doc := io.MultiReader(strings.NewReader("<urlset>"), io.LimitReader(spaceReader{}, MaxDiscoveryXMLBytes), strings.NewReader("</urlset>"))
		got, err := ParseDiscoveryXML(base, doc)
		if err == nil || !reflect.DeepEqual(got, XMLDiscovery{}) {
			t.Fatalf("expected error and zero result, got %+v, %v", got, err)
		}
	})

	t.Run("nil base is an error", func(t *testing.T) {
		if _, err := ParseDiscoveryXML(nil, strings.NewReader(urlsetDoc)); err == nil {
			t.Fatal("expected error for nil base")
		}
	})
}

func TestParseDiscoveryXMLAcceptsUTF8Prolog(t *testing.T) {
	doc := `<?xml version="1.0" encoding="UTF-8"?><urlset><url><loc>` + mapsOrigin + `/p</loc></url></urlset>`
	got, err := ParseDiscoveryXML(parseTestURL(t, sitemapBase), strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	assertLinks(t, got.Pages, []Link{{URL: mapsOrigin + "/p"}})
}
