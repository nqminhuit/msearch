package robots_test

import (
	"fmt"
	"math"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"msearch/internal/robots"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func parse(t *testing.T, body []byte, product string) *robots.Policy {
	t.Helper()
	p, err := robots.Parse(body, product)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func checkTargets(t *testing.T, p *robots.Policy, paths []string, want bool) {
	t.Helper()
	for _, path := range paths {
		u, err := url.Parse("https://origin.example.invalid" + path)
		if err != nil {
			t.Fatal(err)
		}
		if p.Allowed(u) != want {
			t.Errorf("Allowed(%q) = %t, want %t", path, !want, want)
		}
	}
}

func TestApplicableGroups(t *testing.T) {
	body := fixture(t, "groups.txt")
	p := parse(t, body, "MSearch")
	checkTargets(t, p, []string{
		"/private", "/private/letters", "/private/share/secret",
		"/from-exact-first", "/from-exact-second",
	}, false)
	checkTargets(t, p, []string{
		"/", "/private/share", "/private/ties", "/outside", "/other-agent",
		"/wildcard", "/from-star-first", "/from-star-second",
	}, true)
	if got := p.CrawlDelay(); got != time.Second+time.Nanosecond {
		t.Errorf("merged delay = %v", got)
	}

	// A co-listed agent is in the same group even across blank or other lines.
	p = parse(t, body, "COAgent")
	checkTargets(t, p, []string{"/from-exact-first"}, false)
	checkTargets(t, p, []string{"/from-exact-second"}, true)

	// There is no substring or version-prefix selection.
	p = parse(t, body, "MSearch-Other")
	checkTargets(t, p, []string{"/wildcard", "/from-star-first", "/from-star-second"}, false)
	checkTargets(t, p, []string{"/private", "/other-agent"}, true)
	if got := p.CrawlDelay(); got != 20*time.Second {
		t.Errorf("wildcard delay = %v", got)
	}
	p = parse(t, body, "MSearch-Bot")
	checkTargets(t, p, []string{"/other-agent"}, false)
	checkTargets(t, p, []string{"/private", "/wildcard"}, true)

	// An empty exact group replaces wildcard. A never-matching group is ignored.
	p = parse(t, body, "Empty")
	checkTargets(t, p, []string{"/", "/wildcard", "/private"}, true)
	p = parse(t, []byte("User-agent: *\nDisallow: /\nUser-agent: Test\n"), "Test")
	checkTargets(t, p, []string{"/"}, true)
	p = parse(t, []byte("User-agent: Other\nDisallow: /\n"), "Test")
	checkTargets(t, p, []string{"/"}, true)
}

func TestRulePriorityAndEmptyRules(t *testing.T) {
	for _, order := range []string{
		"Allow: /tie\nDisallow: /tie\n", "Disallow: /tie\nAllow: /tie\n",
	} {
		p := parse(t, []byte("User-agent: MSearch\nAllow: /a*\nDisallow: /abc\n"+order), "MSearch")
		checkTargets(t, p, []string{"/abc"}, false)
		checkTargets(t, p, []string{"/tie", "/ab"}, true)
	}
	p := parse(t, []byte("User-agent: *\nAllow:\nUser-agent: Other\nDisallow: /\n"), "MSearch")
	checkTargets(t, p, []string{"/"}, true)
	p = parse(t, []byte("User-agent: *\nDisallow: /\nAllow:\n"), "MSearch")
	checkTargets(t, p, []string{"/"}, false)
}

func TestTargetMatching(t *testing.T) {
	p := parse(t, fixture(t, "targets.txt"), "MSearch")
	checkTargets(t, p, []string{
		"/reports/.pdf", "/reports/a/b.pdf", "/reports/foo.pdf#fragment", "/tag//ab", "/tag/x/abb",
		"/mid$dle", "/Case", "/viet/Việt", "/viet/Vi%e1%bb%87t", "/en/café", "/en/caf%c3%a9",
		"/sep%2fpart", "/question%3Fvalue", "/mark/%2a", "/mark/%24", "/hash%23code",
		"/signed?key=a&verify=on", "/signed?key=%61&verify=%6fn", "/plus?value=%2b",
		"/empty-query?", "/end", "/end#ignored", "/double/abab", "/double/abABab",
		"/robots.txt?variant",
	}, false)
	checkTargets(t, p, []string{
		"/reports/a.pdf?download=1", "/reports/a.pdfX", "/prefix/reports/a.pdf", "/tag/aab", "/tag/x/b",
		"/case", "/normalized/b", "/normalized/%62", "/sep/part", "/sep%252Fpart", "/question?value",
		"/mark/*", "/mark/$", "/hash#code", "/signed?verify=on&key=a", "/signed?key=a&verify=on&more=1",
		"/plus?value=+", "/plus?value=%20", "/empty-query", "/end/more", "/end?", "/escape-unit/%2A",
		"/double/ab", "/robots.txt", "/%72obots.txt",
	}, true)
}

func TestLineBreaksAndExtensions(t *testing.T) {
	p := parse(t, []byte("\uFEFF # BOM\rUser-agent:\tMSearch\r\nUnknown_thing: /ignored\nDisallow: /path\r"), "MSearch")
	checkTargets(t, p, []string{"/path"}, false)
	checkTargets(t, p, []string{"/ignored"}, true)
	p = parse(t, nil, "MSearch")
	checkTargets(t, p, []string{""}, true)
}

func TestUnterminatedFinalLineIsParsed(t *testing.T) {
	p := parse(t, []byte("User-agent: *\nAllow: /\nDisallow: /secret"), "MSearch")
	checkTargets(t, p, []string{"/secret"}, false)
	checkTargets(t, p, []string{"/", "/public"}, true)

	p = parse(t, []byte("User-agent: *\r\nDisallow: /a\r\nCrawl-delay: 7"), "MSearch")
	checkTargets(t, p, []string{"/a"}, false)
	checkTargets(t, p, []string{"/b"}, true)
	if got := p.CrawlDelay(); got != 7*time.Second {
		t.Errorf("delay = %v, want 7s", got)
	}

	p = parse(t, []byte("User-agent: *\nDisallow: /x\nSitemap: https://example.invalid/s.xml"), "MSearch")
	if got, want := p.Sitemaps(), []string{"https://example.invalid/s.xml"}; !slices.Equal(got, want) {
		t.Errorf("sitemaps = %v, want %v", got, want)
	}

	p = parse(t, []byte("User-agent: *\nDisallow: /x\r"), "MSearch")
	checkTargets(t, p, []string{"/x"}, false)
}

func TestCrawlDelay(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"0": 0, "0.000000000000000001": 1, "0.000000001000000000": 1,
		"0.000000001000000001": 2, "0.9": 900 * time.Millisecond,
		"0000012.9999999991": 13 * time.Second, "9223372036.854775807": math.MaxInt64,
	} {
		t.Run(value, func(t *testing.T) {
			p := parse(t, []byte("User-agent: *\nCrawl-delay: "+value+"\n"), "MSearch")
			if got := p.CrawlDelay(); got != want {
				t.Errorf("delay = %v, want %v", got, want)
			}
		})
	}
	for _, value := range []string{"-1", "+1", "NaN", "1e3", "", "1.", ".5", "9223372037", "9223372036.8547758071"} {
		t.Run("invalid/"+value, func(t *testing.T) {
			p, err := robots.Parse([]byte("User-agent: *\nCrawl-delay: "+value+"\n"), "MSearch")
			if p != nil || err == nil {
				t.Fatalf("ambiguous delay yielded a policy (err = %v)", err)
			}
		})
	}
}

func TestGlobalSitemapHints(t *testing.T) {
	p := parse(t, fixture(t, "groups.txt"), "Empty")
	want := []string{
		"https://global.example.invalid/one.xml", "https://unrelated.example.invalid/two.xml",
		"https://other.example.invalid/three.xml",
	}
	if got := p.Sitemaps(); !slices.Equal(got, want) {
		t.Fatalf("sitemaps = %v, want %v", got, want)
	}
	p.Sitemaps()[0] = "mutated"
	if got := p.Sitemaps()[0]; got != want[0] {
		t.Errorf("returned list aliased policy: %q", got)
	}

	var body strings.Builder
	body.WriteString("Sitemap: \nSitemap: " + strings.Repeat("a", 8192) + "\n")
	for i := 0; i < robots.MaxSitemaps+2; i++ {
		for range 2 {
			fmt.Fprintf(&body, "Sitemap: https://maps.example.invalid/%d.xml\n", i)
		}
	}
	p = parse(t, []byte(body.String()), "MSearch")
	if got := p.Sitemaps(); len(got) != robots.MaxSitemaps || got[1] != "https://maps.example.invalid/1.xml" {
		t.Fatalf("sitemaps not capped and deduplicated (got %d)", len(got))
	}
}

func TestMalformedOrIncompletePolicy(t *testing.T) {
	for _, tc := range []struct{ name, body, product string }{
		{"too large", "#" + strings.Repeat("x", robots.MaxBodyBytes-1) + "\n", "MSearch"},
		{"bad UTF-8", "#\xff\n", "MSearch"},
		{"binary", "#\x00\n", "MSearch"},
		{"HTML error fallback", "<!doctype html>\n<html>Something went wrong</html>\n", "MSearch"},
		{"missing colon", "User-agent: *\nDisallow /admin\n", "MSearch"},
		{"group ambiguity", "User-agent: *\nDisallow: /\nUser-agent:\nAllow: /\n", "MSearch"},
		{"non-path", "User-agent: *\nDisallow: a/b\n", "MSearch"},
		{"broken escape", "User-agent: *\nDisallow: /%2g\n", "MSearch"},
		{"incomplete escape", "User-agent: *\nDisallow: /%2\n", "MSearch"},
		{"bad token", "", "*"},
		{"full header as token", "", "MSearch/1.0 (contact)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := robots.Parse([]byte(tc.body), tc.product)
			if p != nil || err == nil {
				t.Fatalf("accepted ambiguous policy (err = %v)", err)
			}
		})
	}
	p := parse(t, []byte("#"+strings.Repeat("x", robots.MaxBodyBytes-2)+"\n"), "MSearch")
	checkTargets(t, p, []string{"/"}, true)
	p = parse(t, []byte("User-agent: *\nDisallow: bad-relative-path\nUser-agent: MSearch\nDisallow: /path\n"), "MSearch")
	checkTargets(t, p, []string{"/path"}, false)
}

func TestBoundedAndMalformedTargets(t *testing.T) {
	p := parse(t, nil, "MSearch")
	for _, u := range []*url.URL{
		nil, {Path: "/", Opaque: "raw"}, {Path: "relative"}, {Path: "/other", RawPath: "/%72oot"},
		{Path: "/", RawPath: "/%"}, {Path: "/", RawQuery: "q=%"}, {Path: "/", RawQuery: "q=\n"},
		{Path: "/" + strings.Repeat("x", robots.MaxRequestTargetBytes)},
		{Path: "/" + strings.Repeat("é", robots.MaxRequestTargetBytes/4)}, // escaped target exceeds cap
		{Path: "/", RawQuery: strings.Repeat("x", robots.MaxRequestTargetBytes-1)},
	} {
		if p.Allowed(u) {
			t.Error("permitted malformed or over-limit target")
		}
	}
	if !p.Allowed(&url.URL{Path: "/" + strings.Repeat("x", robots.MaxRequestTargetBytes-1)}) {
		t.Error("denied the target exactly at the cap")
	}
	var zero robots.Policy
	var missing *robots.Policy
	checkTargets(t, &zero, []string{"/"}, false)
	checkTargets(t, missing, []string{"/"}, false)
}

func TestWildcardWorkExhaustionDenies(t *testing.T) {
	var body strings.Builder
	body.WriteString("User-agent: MSearch\nAllow: /\n")
	for i := range 200 {
		fmt.Fprintf(&body, "Disallow: /*never-%d-found*\n", i)
	}
	p := parse(t, []byte(body.String()), "MSearch")
	checkTargets(t, p, []string{"/" + strings.Repeat("n", 50)}, true)
	// Individually none of the disallows match, but together they exceed
	// the scan budget. Do not use the shorter Allow as a fallback.
	if p.Allowed(&url.URL{Path: "/" + strings.Repeat("n", robots.MaxRequestTargetBytes-1)}) {
		t.Error("allowed after exhausting wildcard scan budget")
	}
}

func TestNonIdentifierUserAgentTokens(t *testing.T) {
	for _, tc := range []struct {
		name, body, product string
		allowed, disallowed []string
	}{
		{"unmatched token opens its own group",
			"User-agent: MJ12bot\nDisallow: /\nUser-agent: *\nAllow: /\n", "MSearch",
			[]string{"/x"}, nil},
		{"rules do not leak into the previous group",
			"User-agent: *\nDisallow: /a\nUser-agent: MJ12bot\nDisallow: /\n", "MSearch",
			[]string{"/b"}, []string{"/a"}},
		{"leading identifier with version suffix matches",
			"User-agent: msearch/0.1\nDisallow: /private\nUser-agent: *\nDisallow: /\n", "MSearch",
			[]string{"/other"}, []string{"/private/x"}},
		{"case-insensitive leading identifier matches",
			"User-agent: MSearch/2\nDisallow: /x\n", "MSearch",
			nil, []string{"/x"}},
		{"digit directly after the identifier does not match",
			"User-agent: msearch2\nDisallow: /\n", "MSearch",
			[]string{"/x"}, nil},
		{"digit in version-like suffix does not match",
			"User-agent: msearch1.0\nDisallow: /\n", "MSearch",
			[]string{"/x"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := parse(t, []byte(tc.body), tc.product)
			checkTargets(t, p, tc.allowed, true)
			checkTargets(t, p, tc.disallowed, false)
		})
	}
}

func TestNonIdentifierUserAgentStillRejectsInvalidDirectives(t *testing.T) {
	// Rule paths are validated only for groups that apply to us, as on master.
	for name, body := range map[string]string{
		"missing colon": "User-agent: MJ12bot\nDisallow /x\n",
		"non-path":      "User-agent: MJ12bot\nUser-agent: *\nDisallow: a/b\n",
		"broken escape": "User-agent: MJ12bot\nUser-agent: *\nDisallow: /%2g\n",
	} {
		t.Run(name, func(t *testing.T) {
			p, err := robots.Parse([]byte(body), "MSearch")
			if p != nil || err == nil {
				t.Fatalf("accepted invalid directive (err = %v)", err)
			}
		})
	}
}
