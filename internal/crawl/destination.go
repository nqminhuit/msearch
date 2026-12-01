package crawl

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"msearch/internal/robots"
)

var ErrDestination = errors.New("crawl: destination is invalid or outside the approved scope")

// Origin is an explicitly reviewed HTTP(S) origin and content-path allowlist.
// Paths are escaped absolute paths; a trailing slash permits descendants.
// Queries are preserved for robots and transport, but are not matched here.
// Do not approve a path whose query parameters select unreviewed content.
type Origin struct {
	URL   string
	Paths []string
}

type destination struct {
	url    *url.URL
	origin string
}

func parseTarget(raw string, base *url.URL) (destination, error) {
	if len(raw) > 2*robots.MaxRequestTargetBytes || !visibleASCII(raw) || strings.ContainsAny(raw, "\\#") {
		return destination{}, ErrDestination
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.Fragment != "" ||
		!validPath(u, base != nil) || !validQuery(u.RawQuery) {
		return destination{}, ErrDestination
	}
	if base != nil {
		// Check the reference *before* resolution can elide dot segments.
		u = base.ResolveReference(u)
	}
	if u.Path == "" {
		u.Path = "/"
	}
	if (u.Scheme != "https" && u.Scheme != "http") || !validPath(u, false) ||
		len(u.RequestURI()) > robots.MaxRequestTargetBytes {
		return destination{}, ErrDestination
	}
	host, port, ok := canonicalAuthority(u)
	if !ok {
		return destination{}, ErrDestination
	}
	if port == defaultPort(u.Scheme) {
		u.Host = host
		if strings.ContainsRune(host, ':') {
			u.Host = "[" + host + "]"
		}
	} else {
		u.Host = net.JoinHostPort(host, port)
	}
	return destination{url: u, origin: u.Scheme + "://" + u.Host}, nil
}

func defaultPort(scheme string) string {
	if scheme == "https" {
		return "443"
	}
	return "80"
}

func canonicalAuthority(u *url.URL) (host, port string, ok bool) {
	host, port = u.Hostname(), u.Port()
	if host == "" || strings.HasSuffix(u.Host, ":") {
		return "", "", false
	}
	if port == "" {
		port = defaultPort(u.Scheme)
	} else if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 || strconv.FormatUint(n, 10) != port {
		return "", "", false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || strings.HasPrefix(u.Host, "[") != ip.Is6() || ip.Is4In6() {
			return "", "", false
		}
		return ip.String(), port, true
	}
	if strings.ContainsAny(u.Host, "[]") {
		return "", "", false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if !validDNSName(host) {
		return "", "", false
	}
	return host, port, true
}

func validDNSName(host string) bool {
	// Only explicit ASCII DNS names (IDNs must be supplied as A-labels).
	// Reject single-label names and numeric pseudo-IP spellings.
	last := strings.LastIndexByte(host, '.')
	if last < 0 || len(host) > 253 || last == len(host)-1 ||
		strings.Trim(host[last+1:], "0123456789") == "" {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func visibleASCII(s string) bool {
	for i := range len(s) {
		if s[i] <= ' ' || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

func validPath(u *url.URL, relative bool) bool {
	p := u.EscapedPath()
	if u.RawPath != "" && p != u.RawPath || !utf8.ValidString(u.Path) ||
		strings.IndexFunc(u.Path, unicode.IsControl) >= 0 || len(p) > robots.MaxRequestTargetBytes ||
		strings.Contains(p, "//") || p != "" && !relative && p[0] != '/' {
		return false
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '%':
			// No encoded ASCII delimiters, aliases, controls or double
			// escaping. Permit UTF-8 and conventional escaped space.
			if i+2 >= len(p) {
				return false
			}
			n, err := strconv.ParseUint(p[i+1:i+3], 16, 8)
			if err != nil || (n < 0x80 && n != ' ') {
				return false
			}
			i += 2
		case unreserved(c) || strings.ContainsRune("/!$&'()+,=:@", rune(c)):
		default:
			return false
		}
	}
	return true
}

func validQuery(q string) bool {
	for i := 0; i < len(q); i++ {
		c := q[i]
		if c == '%' {
			if i+2 >= len(q) {
				return false
			}
			n, err := strconv.ParseUint(q[i+1:i+3], 16, 8)
			if err != nil || n < ' ' || n == 0x7f || n == '\\' {
				return false
			}
			i += 2
		} else if !unreserved(c) && !strings.ContainsRune("!$&'()*+,;=:@/?", rune(c)) {
			return false
		}
	}
	return true
}

func unreserved(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", rune(c))
}

func (f *Fetcher) contentTarget(raw string, base *url.URL) (destination, error) {
	d, err := parseTarget(raw, base)
	if err != nil {
		return destination{}, err
	}
	if !f.dial.hostPermitted(d) || d.url.EscapedPath() == "/robots.txt" {
		return destination{}, ErrDestination
	}
	p := d.url.EscapedPath()
	for _, allowed := range f.origins[d.origin] {
		if p == allowed || strings.HasSuffix(allowed, "/") && strings.HasPrefix(p, allowed) {
			return d, nil
		}
	}
	return destination{}, ErrDestination
}
