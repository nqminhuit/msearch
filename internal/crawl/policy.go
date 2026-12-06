package crawl

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"msearch/internal/robots"
	"msearch/internal/state"
)

const (
	maxRobotsAge = 24 * time.Hour
	// RFC 9309 allows caching up to 24 h. Without this floor a zero-lifetime
	// policy authorizes one page per run and any expiry stops the host.
	minRunRobotsAge = time.Hour
)

type runPolicy struct {
	policy     robotsPolicy
	receivedAt time.Time
}

type robotsPolicy struct {
	rules   *robots.Policy
	missing bool
	expires time.Time // nonzero only when using a cached check
}

func (p robotsPolicy) usable() bool { return p.missing || p.rules != nil }
func (p robotsPolicy) allowed(u *url.URL) bool {
	return p.missing || p.rules.Allowed(u)
}

func (f *Fetcher) cachedPolicy(entry state.RobotsCache) robotsPolicy {
	if entry.FetchedAt.IsZero() {
		return robotsPolicy{}
	}
	switch entry.HTTPStatus {
	case http.StatusOK:
		p, _ := robots.Parse(entry.Body, f.product)
		return robotsPolicy{rules: p, expires: entry.ExpiresAt}
	case http.StatusNotFound, http.StatusGone:
		return robotsPolicy{missing: len(entry.Body) == 0, expires: entry.ExpiresAt}
	default:
		return robotsPolicy{}
	}
}

func (f *Fetcher) policy(ctx context.Context, target destination) (robotsPolicy, error) {
	f.mu.Lock()
	rp, ok := f.runPolicies[target.origin]
	f.mu.Unlock()
	if ok && f.opt.now().Before(rp.receivedAt.Add(minRunRobotsAge)) {
		p := rp.policy
		p.expires = rp.receivedAt.Add(minRunRobotsAge)
		return p, nil
	}
	entry, err := f.store.ReadRobots(ctx, target.origin, f.ua)
	if errors.Is(err, sql.ErrNoRows) {
		entry = state.RobotsCache{Origin: target.origin, UserAgent: f.ua}
	} else if err != nil {
		return robotsPolicy{}, fmt.Errorf("crawl: read robots cache: %w", err)
	}
	now := f.opt.now()
	if now.Before(entry.NextRetryAt) {
		return robotsPolicy{}, &RobotsError{RetryAt: entry.NextRetryAt}
	}
	old := f.cachedPolicy(entry)
	host := target.url.Hostname()
	f.raiseDelay(host, old.rules.CrawlDelay())
	if old.usable() && old.expires.After(now) && !entry.FetchedAt.After(now) &&
		old.expires.Sub(entry.FetchedAt) <= maxRobotsAge {
		return old, nil
	}
	robotsURL := *target.url
	robotsURL.Path, robotsURL.RawPath, robotsURL.RawQuery, robotsURL.ForceQuery = "/robots.txt", "", "", false
	dst := destination{url: &robotsURL, origin: target.origin}
	v := Validators{URL: robotsURL.String()}
	if old.rules != nil && !entry.FetchedAt.After(now) && validETag(entry.ETag) && validLastModified(entry.LastModified) {
		v.ETag, v.LastModified = entry.ETag, entry.LastModified
	}
	// The previous robots fetch of this run is expired; a refetch must be allowed.
	f.markAttempted(robotsURL.String(), false)
	r, fetchErr := f.attempt(ctx, dst, v, robots.MaxBodyBytes, []string{"text/plain"}, time.Time{})
	if r.finished.IsZero() || f.fatalErr() != nil {
		// No I/O attempted (budget, spacing, same-run stop, etc.), or a
		// failed durable safety write. Do not replace the cache outcome.
		return robotsPolicy{}, &RobotsError{Status: r.Status, Cause: fetchErr}
	}
	conditional := old.rules != nil && (v.ETag != "" || v.LastModified != "")
	verdict := robots.ClassifyFetch(r.Status, fetchErr, conditional)
	var p robotsPolicy
	switch verdict {
	case robots.FetchParsePolicy:
		p.rules, fetchErr = robots.Parse(r.Body, f.product)
		if fetchErr == nil {
			entry.HTTPStatus, entry.Body = r.Status, r.Body
		}
	case robots.FetchMissing:
		p.missing = true
		entry.HTTPStatus, entry.Body = r.Status, nil
	case robots.FetchRetainCached:
		p.rules = old.rules
	}
	if !p.usable() {
		// Save failures even if the individual request was canceled. Keep
		// any previous body for conditional revalidation, not authorization.
		entry.FailureCount = min(entry.FailureCount, 3) + 1
		delay := [...]time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour}[entry.FailureCount-1]
		next := f.opt.now().Add(delay)
		if r.PauseUntil.After(next) {
			next = r.PauseUntil
		}
		entry.NextRetryAt = roundUpSecond(next)
		if err := f.saveRobots(entry); err != nil {
			return robotsPolicy{}, err
		}
		return robotsPolicy{}, &RobotsError{Status: r.Status, RetryAt: entry.NextRetryAt,
			Review: verdict == robots.FetchPauseReview, Cause: fetchErr}
	}
	if delay := p.rules.CrawlDelay(); delay > max(f.delay(host), f.minSpacing) {
		// The completed attempt was paced with the previously known delay.
		// Extend from completion even if this new policy isn't cached.
		if err := f.extendSpacing(dst, r.finished.Add(delay).Add(r.jitter)); err != nil {
			return robotsPolicy{}, err
		}
	}
	f.raiseDelay(host, p.rules.CrawlDelay())
	now = f.opt.now()
	ttl, noStore := robotsFreshness(r.header, now)
	if verdict == robots.FetchRetainCached {
		// Header metadata from the prior 200 is not retained. Never widen
		// a prior lifetime on revalidation, even when headers are omitted.
		ttl = min(ttl, max(0, entry.ExpiresAt.Sub(entry.FetchedAt)))
	}
	if noStore {
		entry = state.RobotsCache{Origin: target.origin, UserAgent: f.ua}
	} else {
		entry.FetchedAt, entry.ExpiresAt = now, now.Add(ttl)
		entry.ETag, entry.LastModified = r.Validators.ETag, r.Validators.LastModified
		entry.FailureCount, entry.NextRetryAt = 0, time.Time{}
	}
	if err := f.saveRobots(entry); err != nil {
		return robotsPolicy{}, err
	}
	// A short-lived or no-store policy is reused in memory for minRunRobotsAge
	// but never persisted. Otherwise don't pace past the advertised expiry.
	if ttl < minRunRobotsAge {
		f.mu.Lock()
		f.runPolicies[target.origin] = runPolicy{policy: p, receivedAt: now}
		f.mu.Unlock()
		p.expires = now.Add(minRunRobotsAge)
	} else {
		p.expires = now.Add(ttl)
	}
	return p, nil
}

func (f *Fetcher) saveRobots(entry state.RobotsCache) error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	if err := f.store.SaveRobots(ctx, entry); err != nil {
		return f.setFatal(fmt.Errorf("%w: cannot persist robots check: %w", ErrRunStopped, err))
	}
	return nil
}

func roundUpSecond(t time.Time) time.Time {
	if t.Nanosecond() == 0 || t.Year() == 9999 && t.Unix() == 253402300799 {
		return t
	}
	return t.Truncate(time.Second).Add(time.Second)
}

// Freshness counts from our receipt; Age and Date-derived age are ignored because CDN copies carry old values.
func robotsFreshness(h http.Header, now time.Time) (ttl time.Duration, noStore bool) {
	ttl = maxRobotsAge
	for _, field := range h.Values("Cache-Control") {
		for directive := range strings.SplitSeq(field, ",") {
			key, value, _ := strings.Cut(strings.TrimSpace(directive), "=")
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "no-cache", "must-understand":
				ttl = 0
			case "no-store":
				noStore = true
			case "max-age", "s-maxage":
				value = strings.TrimSpace(value)
				if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
					value = value[1 : len(value)-1]
				}
				ttl = min(ttl, cacheDelta(value))
			}
		}
	}
	for _, field := range h.Values("Vary") {
		for key := range strings.SplitSeq(field, ",") {
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "", "user-agent", "accept", "accept-encoding":
			default:
				noStore = true
			}
		}
	}
	if len(h.Values("Expires")) != 0 {
		expires, err := http.ParseTime(singleHeader(h, "Expires"))
		if err != nil {
			ttl = 0
		} else {
			date, dateErr := http.ParseTime(singleHeader(h, "Date"))
			if dateErr != nil {
				date = now
			}
			ttl = min(ttl, expires.Sub(date))
		}
	}
	if noStore {
		return 0, true
	}
	return max(0, ttl), false
}

func cacheDelta(s string) time.Duration {
	if !decimalDigits(s) {
		return 0
	}
	seconds, err := strconv.ParseUint(s, 10, 64)
	if err != nil || seconds >= uint64(maxRobotsAge/time.Second) {
		return maxRobotsAge
	}
	return time.Duration(seconds) * time.Second
}
