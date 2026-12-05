package robots

import (
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxBodyBytes is the maximum complete, decoded robots.txt body. Readers
	// must detect errors and overflow (e.g. read up to MaxBodyBytes+1).
	MaxBodyBytes = 512 << 10
	// MaxRequestTargetBytes bounds the escaped path plus optional query.
	MaxRequestTargetBytes = 16 << 10
	// MaxSitemaps caps untrusted sitemap hints retained from a file.
	MaxSitemaps = 64

	maxSitemapBytes = 4096
)

// Policy is immutable after parsing. A nil or zero Policy denies access.
// Use only with URLs on the origin for which the policy was obtained.
type Policy struct {
	parsed   bool
	rules    []rule
	delay    time.Duration
	sitemaps []string
}

// CrawlDelay returns the greatest valid delay from the applicable groups, or
// zero if none is specified. Callers must still enforce their own pacing floor.
func (p *Policy) CrawlDelay() time.Duration {
	if p == nil {
		return 0
	}
	return p.delay
}

// Sitemaps returns a copy of the retained hints across all groups. They have
// not been validated as URLs or authorized for fetching.
func (p *Policy) Sitemaps() []string {
	if p == nil {
		return nil
	}
	return slices.Clone(p.sitemaps)
}

func (p *Policy) Allowed(u *url.URL) bool {
	if p == nil || !p.parsed || u == nil || u.Opaque != "" ||
		len(u.Path) > MaxRequestTargetBytes || len(u.RawPath) > MaxRequestTargetBytes ||
		len(u.RawQuery) > MaxRequestTargetBytes {
		return false
	}
	path := u.EscapedPath()
	if u.RawPath != "" && path != u.RawPath {
		return false // net/url discarded an invalid or inconsistent RawPath.
	}
	if path == "" {
		path = "/"
	}
	if path[0] != '/' {
		return false
	}
	if u.ForceQuery || u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	if len(path) > MaxRequestTargetBytes {
		return false
	}
	target, _, ok := normalize(path)
	if !ok {
		return false
	}
	if slices.Equal(target, robotsTarget) {
		return true // RFC 9309: /robots.txt itself is implicitly allowed.
	}
	budget := maxMatchScan
	for _, r := range p.rules {
		matched, complete := r.matches(target, &budget)
		if !complete {
			return false
		}
		if matched {
			return r.allow
		}
	}
	return true
}

var robotsTarget = []uint16{'/', 'r', 'o', 'b', 'o', 't', 's', '.', 't', 'x', 't'}

// Parse compiles a complete, decoded robots.txt for a bare RFC 9309 product
// token (not the HTTP User-Agent header). A missing final line break is
// accepted; Parse cannot detect truncation, so callers must pass only complete
// bodies whose transport framing was verified.
// Ambiguous input returns an error, not a permissive partial policy.
func Parse(body []byte, productToken string) (*Policy, error) {
	if !identifier(productToken) {
		return nil, fmt.Errorf("robots: invalid product token")
	}
	if len(body) > MaxBodyBytes {
		return nil, fmt.Errorf("robots: body exceeds %d bytes", MaxBodyBytes)
	}
	if !utf8.Valid(body) {
		return nil, fmt.Errorf("robots: body is not UTF-8")
	}
	for _, b := range body {
		if (b < ' ' && b != '\t' && b != '\r' && b != '\n') || b == 0x7f {
			return nil, fmt.Errorf("robots: body contains control bytes")
		}
	}

	const (
		unmatched = iota
		wildcard
		exact
	)
	type record struct {
		key, value string
		line       int
	}
	var groups [3][]record
	var group []record
	var started, hasRule, foundExact bool
	kind := unmatched
	finishGroup := func() {
		if kind != unmatched {
			foundExact = foundExact || kind == exact
			groups[kind] = append(groups[kind], group...)
		}
		group = group[:0]
		started, hasRule, kind = false, false, unmatched
	}

	p := &Policy{}
	seenSitemap := make(map[string]struct{})
	rest := strings.TrimPrefix(string(body), "\uFEFF")
	for lineNumber := 1; rest != ""; lineNumber++ {
		lineEnd := strings.IndexAny(rest, "\r\n")
		if lineEnd < 0 { // the end of the body ends the last line
			lineEnd = len(rest)
		}
		line := rest[:lineEnd]
		if lineEnd < len(rest) && rest[lineEnd] == '\r' && lineEnd+1 < len(rest) && rest[lineEnd+1] == '\n' {
			lineEnd++
		}
		rest = rest[min(lineEnd+1, len(rest)):]
		line, _, _ = strings.Cut(line, "#")
		line = trim(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		key, value = trim(key), trim(value)
		if !ok || !directiveName(key) {
			return nil, fmt.Errorf("robots: invalid directive at line %d", lineNumber)
		}
		key = strings.ToLower(key)
		switch key {
		case "user-agent":
			if value == "" {
				return nil, fmt.Errorf("robots: invalid user-agent at line %d", lineNumber)
			}
			if hasRule {
				finishGroup()
			}
			started = true
			// Real files carry tokens like "MJ12bot" or "Foo/1.0": they open a group
			// but only match us by their leading identifier run ("msearch/0.1").
			if strings.EqualFold(leadingIdentifier(value), productToken) {
				kind = exact
			} else if value == "*" && kind == unmatched {
				kind = wildcard
			}
		case "allow", "disallow", "crawl-delay":
			if started {
				// Even empty rules end the user-agent header. Extension
				// records, comments and blank lines do not end it.
				hasRule = hasRule || key != "crawl-delay"
				group = append(group, record{key, value, lineNumber})
			}
		case "sitemap":
			if len(p.sitemaps) < MaxSitemaps && len(value) > 0 && len(value) <= maxSitemapBytes {
				if _, seen := seenSitemap[value]; !seen {
					seenSitemap[value] = struct{}{}
					p.sitemaps = append(p.sitemaps, strings.Clone(value))
				}
			}
		}
	}
	finishGroup()

	kind = wildcard
	if foundExact {
		kind = exact
	}
	for _, rec := range groups[kind] {
		if rec.key == "crawl-delay" {
			delay, ok := parseDelay(rec.value)
			if !ok {
				return nil, fmt.Errorf("robots: invalid crawl-delay at line %d", rec.line)
			}
			p.delay = max(p.delay, delay)
			continue
		}
		if rec.value == "" {
			continue
		}
		r, ok := compileRule(rec.value, rec.key == "allow")
		if !ok {
			return nil, fmt.Errorf("robots: invalid %s path at line %d", rec.key, rec.line)
		}
		p.rules = append(p.rules, r)
	}
	sortRules(p.rules)
	p.parsed = true
	return p, nil
}

func trim(s string) string { return strings.Trim(s, " \t") }

func letter(c byte) bool { return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }
func digit(c byte) bool  { return c >= '0' && c <= '9' }

func identifier(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; !letter(c) && c != '-' && c != '_' {
			return false
		}
	}
	return s != ""
}

// leadingIdentifier returns the identifier run before a non-identifier suffix
// such as "/0.1"; a digit right after the run ("msearch2") is a different token.
func leadingIdentifier(s string) string {
	i := 0
	for i < len(s) && (letter(s[i]) || s[i] == '-' || s[i] == '_') {
		i++
	}
	if i < len(s) && digit(s[i]) {
		return ""
	}
	return s[:i]
}

func directiveName(s string) bool {
	if s == "" || !letter(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if c := s[i]; !letter(c) && !digit(c) && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// parseDelay parses decimal seconds without floating-point conversion.
func parseDelay(value string) (time.Duration, bool) {
	seconds, fraction, dot := strings.Cut(value, ".")
	if seconds == "" || dot && fraction == "" {
		return 0, false
	}
	const maxSeconds = math.MaxInt64 / int64(time.Second)
	var whole, nanos int64
	for i := 0; i < len(seconds); i++ {
		c := seconds[i]
		if !digit(c) || whole > (maxSeconds-int64(c-'0'))/10 {
			return 0, false
		}
		whole = whole*10 + int64(c-'0')
	}
	place, roundUp := int64(100_000_000), false
	for i := 0; i < len(fraction); i++ {
		c := fraction[i]
		if !digit(c) {
			return 0, false
		}
		nanos += place * int64(c-'0')
		roundUp = roundUp || place == 0 && c != '0'
		place /= 10
	}
	if roundUp {
		nanos++
	}
	base := whole * int64(time.Second)
	if nanos > math.MaxInt64-base {
		return 0, false
	}
	return time.Duration(base + nanos), true
}
