package crawl

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

func diagnosticBlocked(h http.Header) bool {
	for _, name := range []string{"Retry-After", "WWW-Authenticate", "Proxy-Authenticate", "Cf-Mitigated", "X-Sucuri-Block"} {
		if len(h.Values(name)) != 0 {
			return true
		}
	}
	return false
}

func diagnosticBody(resp *http.Response, limit int64, media string) ([]byte, error) {
	bad := errors.New("unexpected diagnostic entity")
	if resp.Uncompressed || len(resp.Header.Values("Content-Range")) != 0 ||
		len(resp.Header.Values("Location")) != 0 || len(resp.Header.Values("Refresh")) != 0 ||
		len(resp.Header.Values("Trailer")) != 0 || len(resp.Trailer) != 0 {
		return nil, bad
	}
	if v := resp.Header.Values("Content-Encoding"); len(v) > 1 ||
		len(v) == 1 && !strings.EqualFold(strings.TrimSpace(v[0]), "identity") {
		return nil, bad
	}
	switch {
	case len(resp.TransferEncoding) == 0 && resp.ContentLength >= 0:
	case len(resp.TransferEncoding) == 1 && resp.TransferEncoding[0] == "chunked" && resp.ContentLength == -1:
	default:
		return nil, bad
	}
	v := resp.Header.Values("Content-Type")
	if len(v) != 1 {
		return nil, bad
	}
	got, params, err := mime.ParseMediaType(v[0])
	charset := strings.ToLower(params["charset"])
	if err != nil || got != media || len(params) > 1 || len(params) == 1 && charset != "utf-8" && charset != "us-ascii" {
		return nil, bad
	}
	body, err := readBody(resp, limit, nil)
	if err != nil || len(resp.Trailer) != 0 || len(body) == 0 ||
		resp.ContentLength >= 0 && int64(len(body)) != resp.ContentLength || !utf8.Valid(body) {
		return nil, bad
	}
	for _, b := range body {
		if b < ' ' && b != '\r' && b != '\n' && b != '\t' && b != '\f' || b == 0x7f || charset == "us-ascii" && b >= 0x80 {
			return nil, bad
		}
	}
	return body, nil
}

// Accept only unambiguous freshness metadata. A positive Age would also
// indicate a reused intermediary response; this run requires a fresh check.
// No freshness information can extend the five-minute local limit.
func diagnosticFreshness(h http.Header, began, received time.Time) time.Time {
	date, err := http.ParseTime(singleHeader(h, "Date"))
	elapsed := received.Sub(began)
	if err != nil || elapsed < 0 || date.After(received) || !date.Add(diagnosticMaxAge).After(received) ||
		len(h.Values("Pragma")) != 0 || len(h.Values("Warning")) != 0 {
		return time.Time{}
	}
	if v := h.Values("Age"); len(v) != 0 && (len(v) != 1 || strings.TrimSpace(v[0]) != "0") {
		return time.Time{}
	}
	for _, field := range h.Values("Vary") {
		for part := range strings.SplitSeq(field, ",") {
			switch strings.ToLower(strings.TrimSpace(part)) {
			case "user-agent", "accept", "accept-encoding":
			default:
				return time.Time{}
			}
		}
	}

	expiry := diagnosticEarlier(received.Add(diagnosticMaxAge), date.Add(diagnosticMaxAge))
	if len(h.Values("Expires")) != 0 {
		abs, err := http.ParseTime(singleHeader(h, "Expires"))
		if err != nil || !abs.After(date) {
			return time.Time{}
		}
		// Account also for transit time if the server generated a late Date.
		expiry = diagnosticEarlier(expiry, diagnosticEarlier(abs, began.Add(abs.Sub(date))))
	}
	seen := make(map[string]bool)
	for _, field := range h.Values("Cache-Control") {
		for part := range strings.SplitSeq(field, ",") {
			key, value, hasValue := strings.Cut(strings.TrimSpace(part), "=")
			key = strings.ToLower(strings.TrimSpace(key))
			if seen[key] {
				return time.Time{}
			}
			seen[key] = true
			switch key {
			case "max-age", "s-maxage", "stale-while-revalidate", "stale-if-error":
				value = strings.TrimSpace(value)
				if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
					value = value[1 : len(value)-1]
				}
				if !hasValue || !decimalDigits(value) {
					return time.Time{}
				}
				if key == "max-age" || key == "s-maxage" {
					lifetime := cacheDelta(value, 0)
					expiry = diagnosticEarlier(expiry, diagnosticEarlier(date, began).Add(lifetime))
				}
			case "public", "private", "must-revalidate", "proxy-revalidate", "immutable", "no-transform":
				if hasValue {
					return time.Time{}
				}
			default: // no-cache, no-store, and unsupported/ambiguous directives
				return time.Time{}
			}
		}
	}
	if seen["public"] && seen["private"] || !expiry.After(received) {
		return time.Time{}
	}
	// Project a server wall-clock bound onto the local monotonic clock.
	return received.Add(expiry.Sub(received))
}

func diagnosticEarlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// These signatures are rejection-only: their absence isn't enough to accept
// a response. We don't collect any matched text, titles, or other fields.
func diagnosticChallenge(body []byte) bool {
	lower := bytes.ToLower(body)
	for _, marker := range [...]string{
		"/cdn-cgi/challenge", "cf-chl-", "cf_chl_", "cf-turnstile", "cloudflare ray id",
		"captcha", "checking your browser", "verify you are human", "verify that you are human", "are you a robot",
		"attention required", "just a moment", "enable javascript and cookies", "security check", "robot check",
		"access denied", "request blocked", "temporarily blocked", "unusual traffic", "automated requests",
		"too many requests", "service unavailable", "incapsula", "sucuri website firewall", "akamai bot manager",
		"please log in to continue", "please sign in to continue", "xác minh bạn là người", "truy cập bị từ chối",
	} {
		if bytes.Contains(lower, []byte(marker)) {
			return true
		}
	}
	return false
}

// A permissive parser default on an empty or unrelated text response is not
// sufficient evidence for this diagnostic. Require an identifiable applicable
// group as well as the strict parser's permission decisions.
func diagnosticRobotsText(body []byte) bool {
	if diagnosticChallenge(body) {
		return false
	}
	s := strings.TrimPrefix(string(body), "\uFEFF")
	var applicable, rules bool
	for s != "" {
		end := strings.IndexAny(s, "\r\n")
		if end < 0 {
			end = len(s)
		}
		line, _, _ := strings.Cut(s[:end], "#")
		if key, value, ok := strings.Cut(line, ":"); ok {
			switch strings.ToLower(strings.Trim(key, " \t")) {
			case "user-agent":
				if rules {
					applicable, rules = false, false
				}
				value = strings.Trim(value, " \t")
				applicable = applicable || value == "*" || strings.EqualFold(value, diagnosticProduct)
			case "allow", "disallow":
				rules = true
				if applicable {
					return true
				}
			}
		}
		s = strings.TrimLeft(s[end:], "\r\n")
	}
	return false
}

func diagnosticHTML(body []byte) bool {
	if diagnosticChallenge(body) {
		return false
	}
	// Require a complete, ordinary document, not a script-only, empty, or
	// damaged interstitial. Tokenize only to validate structure and detect
	// refresh redirects. Never build a DOM or extract content/metadata.
	z := html.NewTokenizer(bytes.NewReader(bytes.TrimPrefix(body, []byte("\uFEFF"))))
	z.SetMaxBuf(maxHTML)
	var stage, hidden int
	visible := false
	for {
		switch tt := z.Next(); tt {
		case html.ErrorToken:
			return z.Err() == io.EOF && stage == 6 && visible && len(z.Raw()) == 0
		case html.DoctypeToken:
			if stage != 0 {
				return false
			}
		case html.TextToken:
			escaped := bytes.ContainsRune(z.Raw(), '&')
			text := bytes.TrimSpace(z.Text())
			if len(text) != 0 {
				if escaped && diagnosticChallenge(text) {
					return false
				}
				if stage != 2 && stage != 4 {
					return false
				}
				visible = visible || stage == 4 && hidden == 0
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, attr := z.TagName()
			switch string(name) {
			case "html", "head", "body":
				if hidden != 0 || tt == html.SelfClosingTagToken {
					return false
				}
				transition := [...]string{"html", "head", "/head", "body", "/body", "/html"}
				tag := string(name)
				if tt == html.EndTagToken {
					tag = "/" + tag
				}
				if stage >= len(transition) || tag != transition[stage] {
					return false
				}
				stage++
			default:
				if stage != 2 && stage != 4 {
					return false
				}
				if bytes.Equal(name, []byte("meta")) && tt != html.EndTagToken {
					for attr {
						var k, v []byte
						k, v, attr = z.TagAttr()
						if bytes.Equal(k, []byte("http-equiv")) && bytes.EqualFold(bytes.TrimSpace(v), []byte("refresh")) {
							return false
						}
					}
				}
				if stage == 4 {
					switch string(name) {
					case "script", "style", "template", "noscript":
						if tt == html.StartTagToken {
							hidden++
						} else if tt == html.EndTagToken {
							hidden--
							if hidden < 0 {
								return false
							}
						}
					}
				}
			}
		}
	}
}
