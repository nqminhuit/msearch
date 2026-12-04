package crawl

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type attemptResult struct {
	Result
	header   http.Header
	location string
	began    time.Time
	finished time.Time
	jitter   time.Duration
}

func (f *Fetcher) attempt(ctx context.Context, dst destination, v Validators, limit int64, media []string, expires time.Time) (r attemptResult, err error) {
	req, err := http.NewRequest(http.MethodGet, dst.url.String(), nil)
	if err != nil {
		return r, ErrDestination
	}
	req.Header.Set("User-Agent", f.ua)
	req.Header.Set("Accept", strings.Join(media, ", "))
	req.Header.Set("Accept-Encoding", "gzip")
	if dst.url.EscapedPath() == "/robots.txt" {
		// Do not ask intermediaries to satisfy a policy check with a stale
		// response. This doesn't disable our scoped conditional request.
		req.Header.Set("Cache-Control", "no-cache")
	}
	if v.ETag != "" {
		req.Header.Set("If-None-Match", v.ETag)
	}
	if v.LastModified != "" {
		req.Header.Set("If-Modified-Since", v.LastModified)
	}
	r.jitter = max(0, min(f.opt.jitter(), f.maxJitter))
	if err := f.admit(ctx, dst, expires, r.jitter); err != nil {
		return r, err
	}
	if err := f.before(ctx, dst); err != nil {
		return r, err
	}
	// Check again after the durable debit, in case the database transaction
	// took long enough to expire the policy. The debit is not refunded.
	r.began = f.opt.now()
	if !expires.IsZero() && !r.began.Before(expires) {
		return r, errPolicyExpired
	}
	if delay := f.delays[dst.url.Hostname()]; delay > math.MaxInt64-r.jitter {
		// time.Duration cannot represent the sum, but time.Time can.
		if err := f.extendSpacing(dst, r.began.Add(delay).Add(r.jitter)); err != nil {
			return r, err
		}
	}
	reqCtx, cancel := context.WithTimeout(ctx, f.opt.request)
	// Admission accounts for the attempt before I/O. Once we have actually
	// tried it, extend the gap from completion (after body close/cancel) so
	// a slow transaction, dial, or response cannot use up the spacing.
	defer func() {
		r.finished = f.opt.now()
		delay := max(f.minSpacing, f.delays[dst.url.Hostname()])
		if gateErr := f.extendSpacing(dst, r.finished.Add(delay).Add(r.jitter)); gateErr != nil {
			r.Body = nil
			err = gateErr
		}
	}()
	defer cancel()
	f.attempted[dst.url.String()] = true
	// Direct RoundTrip: no Client redirect logic, cookie jar, or auth logic.
	resp, err := f.transport.RoundTrip(req.WithContext(reqCtx))
	if err != nil {
		return r, err
	}
	defer resp.Body.Close()
	r.URL, r.Status, r.header = dst.url.String(), resp.StatusCode, resp.Header

	if until, pause := pauseFor(resp, f.opt.now()); pause {
		// Do not read the body before persisting throttling/review headers.
		// A canceled response body must not suppress the durable gate.
		f.stopped[dst.url.Hostname()] = true
		writeCtx, stop := context.WithTimeout(context.Background(), writeTimeout)
		defer stop()
		if err := f.store.PauseHost(writeCtx, r.URL, until); err != nil {
			f.fatal = fmt.Errorf("%w: cannot persist host pause: %w", ErrRunStopped, err)
			return r, f.fatal
		}
		r.PauseUntil = until
		return r, nil
	}

	switch {
	case r.Status < 200 || r.Status > 599:
		return r, fmt.Errorf("%w: invalid or switching HTTP status", ErrResponse)
	case r.Status == http.StatusPartialContent:
		return r, fmt.Errorf("%w: unsolicited partial content", ErrResponse)
	case r.Status == http.StatusNotModified:
		if v.ETag == "" && v.LastModified == "" {
			return r, fmt.Errorf("%w: unsolicited 304", ErrResponse)
		}
		r.Validators = responseValidators(r.URL, resp.Header)
		if v.ETag != "" && len(resp.Header.Values("ETag")) > 0 &&
			strings.TrimPrefix(r.Validators.ETag, "W/") != strings.TrimPrefix(v.ETag, "W/") {
			return r, fmt.Errorf("%w: 304 ETag does not match the condition", ErrResponse)
		}
		if r.Validators.ETag == "" {
			r.Validators.ETag = v.ETag
		}
		if r.Validators.LastModified == "" {
			r.Validators.LastModified = v.LastModified
		}
	case r.Status == http.StatusOK:
		if len(resp.Header.Values("Content-Range")) != 0 {
			return r, fmt.Errorf("%w: partial content", ErrResponse)
		}
		r.Body, err = readBody(resp, limit, media)
		if err != nil {
			return r, err
		}
		r.ContentType = singleHeader(resp.Header, "Content-Type")
		r.Validators = responseValidators(r.URL, resp.Header)
	case redirectStatus(r.Status):
		r.location = singleHeader(resp.Header, "Location")
		// The redirect may authorize a later request; require complete framing.
		_, err = readBody(resp, limit, nil)
	case r.Status == http.StatusGone || r.Status == http.StatusNotFound:
		// A negative status is meaningful for robots/revisit decisions. Do
		// not accept a truncated response as a verified missing resource.
		_, err = readBody(resp, limit, nil)
	}
	return r, err
}

func (f *Fetcher) extendSpacing(dst destination, next time.Time) error {
	writeCtx, stop := context.WithTimeout(context.Background(), writeTimeout)
	defer stop()
	if err := f.store.ExtendHostSpacing(writeCtx, dst.url.String(), next); err != nil {
		if f.fatal == nil {
			f.fatal = fmt.Errorf("%w: cannot persist crawl spacing: %w", ErrRunStopped, err)
		}
		return f.fatal
	}
	return nil
}

func singleHeader(h http.Header, name string) string {
	if v := h.Values(name); len(v) == 1 {
		return v[0]
	}
	return ""
}

func responseValidators(identity string, h http.Header) Validators {
	v := Validators{URL: identity, ETag: singleHeader(h, "ETag"), LastModified: singleHeader(h, "Last-Modified")}
	if !validETag(v.ETag) {
		v.ETag = ""
	}
	if !validLastModified(v.LastModified) {
		v.LastModified = ""
	}
	return v
}

func validETag(s string) bool {
	if s == "" {
		return true
	}
	if len(s) > 8192 {
		return false
	}
	s = strings.TrimPrefix(s, "W/")
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return false
	}
	for i := 1; i < len(s)-1; i++ {
		if b := s[i]; b <= ' ' || b == '"' || b == 0x7f {
			return false
		}
	}
	return true
}

func validLastModified(s string) bool {
	if s == "" {
		return true
	}
	if len(s) > 128 {
		return false
	}
	_, err := http.ParseTime(s)
	return err == nil
}

func pauseFor(resp *http.Response, now time.Time) (time.Time, bool) {
	values := resp.Header.Values("Retry-After")
	review := resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden
	throttled := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable && len(values) != 0
	if !review && !throttled {
		return time.Time{}, false
	}
	var until time.Time
	for _, value := range values {
		t := retryAfter(strings.TrimSpace(value), now)
		if t.After(until) {
			until = t
		}
	}
	if fallback := now.Add(pauseFallback); until.IsZero() || review && until.Before(fallback) {
		until = fallback
	}
	return until, true
}

func retryAfter(value string, now time.Time) time.Time {
	if decimalDigits(value) {
		// Round-trip through seconds rather than time.Duration (which would
		// overflow on valid long delays). Beyond SQLite's supported calendar
		// range, keep the host paused through the latest representable date.
		latest := time.Date(9999, 12, 31, 23, 59, 59, 999_000_000, time.UTC)
		secs, err := strconv.ParseUint(value, 10, 64)
		if err != nil || secs >= uint64(latest.Unix()-now.Unix()) {
			return latest
		}
		return time.Unix(now.Unix()+int64(secs), int64(now.Nanosecond())).UTC()
	}
	if t, err := http.ParseTime(value); err == nil {
		if t.Before(now) {
			return now
		}
		return t
	}
	return time.Time{}
}

func decimalDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
