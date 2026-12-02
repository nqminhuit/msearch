package crawl

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"testing"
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

// A freshness code identifies only the first failed check, never a header
// value or parse error. The empty code means no freshness check failed.
type diagnosticFreshnessCode string

const (
	diagnosticDateMissing      diagnosticFreshnessCode = "date-missing"
	diagnosticDateDuplicate    diagnosticFreshnessCode = "date-duplicate"
	diagnosticDateInvalid      diagnosticFreshnessCode = "date-invalid"
	diagnosticClockReversed    diagnosticFreshnessCode = "clock-reversed"
	diagnosticDateFuture       diagnosticFreshnessCode = "date-future"
	diagnosticDateStale        diagnosticFreshnessCode = "date-stale"
	diagnosticPragmaPresent    diagnosticFreshnessCode = "pragma-present"
	diagnosticWarningPresent   diagnosticFreshnessCode = "warning-present"
	diagnosticAgeNotZero       diagnosticFreshnessCode = "age-not-single-zero"
	diagnosticVaryUnsupported  diagnosticFreshnessCode = "vary-unsupported"
	diagnosticExpiresDuplicate diagnosticFreshnessCode = "expires-duplicate"
	diagnosticExpiresInvalid   diagnosticFreshnessCode = "expires-invalid"
	diagnosticExpiresOrder     diagnosticFreshnessCode = "expires-not-after-date"
	diagnosticCacheDuplicate   diagnosticFreshnessCode = "cache-control-duplicate"
	diagnosticCacheInvalid     diagnosticFreshnessCode = "cache-control-invalid"
	diagnosticCacheNoCache     diagnosticFreshnessCode = "cache-control-no-cache"
	diagnosticCacheNoStore     diagnosticFreshnessCode = "cache-control-no-store"
	diagnosticCacheUnsupported diagnosticFreshnessCode = "cache-control-unsupported"
	diagnosticCacheConflict    diagnosticFreshnessCode = "cache-control-conflict"
	diagnosticMetadataExpired  diagnosticFreshnessCode = "metadata-expired"
	diagnosticExpiryZero       diagnosticFreshnessCode = "expiry-zero"
)

// Accept only unambiguous freshness metadata. A positive Age would also
// indicate a reused intermediary response; this run requires a fresh check.
// No freshness information can extend the five-minute local limit. As before,
// a zero expiry is the rejection sentinel.
func diagnosticFreshness(h http.Header, began, received time.Time) (time.Time, diagnosticFreshnessCode) {
	dates := h.Values("Date")
	switch len(dates) {
	case 0:
		return time.Time{}, diagnosticDateMissing
	case 1:
	default:
		return time.Time{}, diagnosticDateDuplicate
	}
	date, err := http.ParseTime(dates[0])
	switch {
	case err != nil:
		return time.Time{}, diagnosticDateInvalid
	case received.Sub(began) < 0:
		return time.Time{}, diagnosticClockReversed
	case date.After(received):
		return time.Time{}, diagnosticDateFuture
	case !date.Add(diagnosticMaxAge).After(received):
		return time.Time{}, diagnosticDateStale
	case len(h.Values("Pragma")) != 0:
		return time.Time{}, diagnosticPragmaPresent
	case len(h.Values("Warning")) != 0:
		return time.Time{}, diagnosticWarningPresent
	}
	if v := h.Values("Age"); len(v) != 0 && (len(v) != 1 || strings.TrimSpace(v[0]) != "0") {
		return time.Time{}, diagnosticAgeNotZero
	}
	for _, field := range h.Values("Vary") {
		for part := range strings.SplitSeq(field, ",") {
			switch strings.ToLower(strings.TrimSpace(part)) {
			case "user-agent", "accept", "accept-encoding":
			default:
				return time.Time{}, diagnosticVaryUnsupported
			}
		}
	}

	expiry := diagnosticEarlier(received.Add(diagnosticMaxAge), date.Add(diagnosticMaxAge))
	if v := h.Values("Expires"); len(v) != 0 {
		if len(v) != 1 {
			return time.Time{}, diagnosticExpiresDuplicate
		}
		abs, err := http.ParseTime(v[0])
		if err != nil {
			return time.Time{}, diagnosticExpiresInvalid
		}
		if !abs.After(date) {
			return time.Time{}, diagnosticExpiresOrder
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
				return time.Time{}, diagnosticCacheDuplicate
			}
			seen[key] = true
			switch key {
			case "max-age", "s-maxage", "stale-while-revalidate", "stale-if-error":
				value = strings.TrimSpace(value)
				if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
					value = value[1 : len(value)-1]
				}
				if !hasValue || !decimalDigits(value) {
					return time.Time{}, diagnosticCacheInvalid
				}
				if key == "max-age" || key == "s-maxage" {
					lifetime := cacheDelta(value, 0)
					expiry = diagnosticEarlier(expiry, diagnosticEarlier(date, began).Add(lifetime))
				}
			case "public", "private", "must-revalidate", "proxy-revalidate", "immutable", "no-transform":
				if hasValue {
					return time.Time{}, diagnosticCacheInvalid
				}
			case "no-cache":
				return time.Time{}, diagnosticCacheNoCache
			case "no-store":
				return time.Time{}, diagnosticCacheNoStore
			default:
				return time.Time{}, diagnosticCacheUnsupported
			}
		}
	}
	if seen["public"] && seen["private"] {
		return time.Time{}, diagnosticCacheConflict
	}
	if !expiry.After(received) {
		return time.Time{}, diagnosticMetadataExpired
	}
	// Project a server wall-clock bound onto the local monotonic clock.
	expires := received.Add(expiry.Sub(received))
	if expires.IsZero() { // the guard already rejected the zero sentinel
		return expires, diagnosticExpiryZero
	}
	return expires, ""
}

const diagnosticRawHeaderSentinel = "private-header-sentinel"

type diagnosticFreshnessRejection struct {
	name, want      string
	headers         http.Header
	began, received time.Time
}

// Shared with the guard tests so every evaluator code must also survive the
// one-attempt gate and appear (alone) in the sanitized summary.
func diagnosticFreshnessRejections() []diagnosticFreshnessRejection {
	now := newDiagnosticClock().now
	date := func(offset time.Duration) string { return now.Add(offset).Format(http.TimeFormat) }
	zero := time.Time{}
	cases := []diagnosticFreshnessRejection{
		{name: "no Date", headers: http.Header{"Date": nil}, want: "date-missing"},
		{name: "duplicate Date", headers: http.Header{"Date": {date(0), date(0)}}, want: "date-duplicate"},
		{name: "bad Date first", headers: http.Header{"Date": {diagnosticRawHeaderSentinel}}, received: now.Add(-time.Second), want: "date-invalid"},
		{name: "clock before future Date", received: now.Add(-time.Nanosecond), want: "clock-reversed"},
		{name: "future Date", headers: http.Header{"Date": {date(time.Second)}}, received: now.Add(time.Second - time.Nanosecond), want: "date-future"},
		{name: "Date at five-minute cutoff before legacy signals", headers: http.Header{"Date": {date(-5 * time.Minute)}, "Pragma": {""}}, want: "date-stale"},
		{name: "Pragma before Warning", headers: http.Header{"Pragma": {""}, "Warning": {diagnosticRawHeaderSentinel}}, want: "pragma-present"},
		{name: "Warning before Age", headers: http.Header{"Warning": {""}, "Age": {"1"}}, want: "warning-present"},
		{name: "Age before Vary", headers: http.Header{"Age": {"1"}, "Vary": {"*"}}, want: "age-not-single-zero"},
		{name: "repeated zero Age", headers: http.Header{"Age": {"0", "0"}}, want: "age-not-single-zero"},
		{name: "ambiguous zero Age", headers: http.Header{"Age": {"00"}}, want: "age-not-single-zero"},
		{name: "Vary before Expires", headers: http.Header{"Vary": {"Accept, *"}, "Expires": {""}}, want: "vary-unsupported"},
		{name: "empty Vary member", headers: http.Header{"Vary": {"Accept,"}}, want: "vary-unsupported"},
		{name: "duplicate Expires", headers: http.Header{"Expires": {date(time.Minute), date(time.Minute)}}, want: "expires-duplicate"},
		{name: "bad Expires before Cache-Control", headers: http.Header{"Expires": {diagnosticRawHeaderSentinel}, "Cache-Control": {"no-cache"}}, want: "expires-invalid"},
		{name: "Expires equals Date", headers: http.Header{"Expires": {date(0)}}, want: "expires-not-after-date"},
		{name: "duplicate directive before bad value or expiry", headers: http.Header{"Cache-Control": {"max-age=0", " MAX-AGE=" + diagnosticRawHeaderSentinel}}, want: "cache-control-duplicate"},
		{name: "invalid numeric directive", headers: http.Header{"Cache-Control": {`max-age=" 120 "`}}, want: "cache-control-invalid"},
		{name: "invalid flag value", headers: http.Header{"Cache-Control": {"private="}}, want: "cache-control-invalid"},
		{name: "forbidden no-cache with value", headers: http.Header{"Cache-Control": {`No-Cache="anything"`}}, want: "cache-control-no-cache"},
		{name: "forbidden no-store", headers: http.Header{"Cache-Control": {"public, no-store"}}, want: "cache-control-no-store"},
		{name: "unknown directive before conflict", headers: http.Header{"Cache-Control": {"public, private, " + diagnosticRawHeaderSentinel}}, want: "cache-control-unsupported"},
		{name: "empty Cache-Control member", headers: http.Header{"Cache-Control": {"public,"}}, want: "cache-control-unsupported"},
		{name: "conflicting flags before expiry", headers: http.Header{"Cache-Control": {"public, private, max-age=0"}}, want: "cache-control-conflict"},
		{name: "zero lifetime", headers: http.Header{"Cache-Control": {"max-age=0"}}, want: "metadata-expired"},
		{name: "transit-adjusted Expires at receipt", received: now.Add(10 * time.Second),
			headers: http.Header{"Date": {date(5 * time.Second)}, "Expires": {date(15 * time.Second)}}, want: "metadata-expired"},
		{name: "projected expiry equals zero sentinel", began: zero.Add(-3 * time.Minute), received: zero.Add(-time.Minute),
			headers: http.Header{"Cache-Control": {"max-age=180"}}, want: "expiry-zero"},
	}
	for i := range cases {
		tc := &cases[i]
		if tc.began.IsZero() {
			tc.began = now
		}
		if tc.received.IsZero() {
			tc.received = tc.began
		}
		if _, ok := tc.headers["Date"]; !ok {
			if tc.headers == nil {
				tc.headers = make(http.Header)
			}
			tc.headers.Set("Date", tc.began.Format(http.TimeFormat))
		}
	}
	return cases
}

func TestDiagnosticFreshnessRejections(t *testing.T) {
	for _, tc := range diagnosticFreshnessRejections() {
		t.Run(tc.name, func(t *testing.T) {
			expiry, code := diagnosticFreshness(tc.headers, tc.began, tc.received)
			if !expiry.IsZero() || string(code) != tc.want {
				t.Fatalf("expiry=%s code=%q, want zero expiry and %q", expiry, code, tc.want)
			}
		})
	}
}

func TestDiagnosticFreshnessAcceptedExpiry(t *testing.T) {
	now := newDiagnosticClock().now
	date := func(offset time.Duration) string { return now.Add(offset).Format(http.TimeFormat) }
	for _, tc := range []struct {
		name          string
		headers       http.Header
		transit, want time.Duration // expiry is relative to start
	}{
		{name: "Date only", headers: http.Header{"Date": {date(0)}}, want: 5 * time.Minute},
		{name: "one nanosecond before Date cutoff", headers: http.Header{"Date": {date(-5*time.Minute + time.Second)}},
			transit: time.Second - time.Nanosecond, want: time.Second},
		{name: "legacy date format, zero Age and permitted Vary", headers: http.Header{
			"Date": {"Wednesday, 02-Dec-26 01:00:00 GMT"}, "Age": {"\t0 "},
			"Vary": {"Accept, user-Agent", " ACCEPT-ENCODING, Accept "},
		}, want: 5 * time.Minute},
		{name: "quoted leading zeros and minimum shared age", headers: http.Header{
			"Date": {date(-15 * time.Second)}, "Cache-Control": {`private, max-age="0090"`, `s-maxage=80, no-transform`},
		}, transit: time.Second, want: 65 * time.Second},
		{name: "large numeric deltas cannot extend local limit", headers: http.Header{
			"Date": {date(0)}, "Cache-Control": {"max-age=18446744073709551616, stale-if-error=18446744073709551616, stale-while-revalidate=0"},
		}, want: 5 * time.Minute},
		{name: "late Date uses start for relative age", headers: http.Header{
			"Date": {date(4 * time.Second)}, "Cache-Control": {"max-age=60"}, "Expires": {date(90 * time.Second)},
		}, transit: 5 * time.Second, want: time.Minute},
		{name: "late Date accounts for transit in absolute expiry", headers: http.Header{
			"Date": {date(4 * time.Second)}, "Expires": {date(time.Minute)},
		}, transit: 5 * time.Second, want: 56 * time.Second},
		{name: "early Date keeps absolute expiry", headers: http.Header{
			"Date": {date(-4 * time.Second)}, "Expires": {date(time.Minute)},
		}, transit: 5 * time.Second, want: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expiry, code := diagnosticFreshness(tc.headers, now, now.Add(tc.transit))
			if want := now.Add(tc.want); !expiry.Equal(want) || code != "" {
				t.Fatalf("expiry=%s code=%q, want expiry %s and no code", expiry, code, want)
			}
		})
	}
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
