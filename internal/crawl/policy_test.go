package crawl

import (
	"errors"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestRobotsCacheUsesExactIdentityAndRevalidatesWithoutExtendingShortTTL(t *testing.T) {
	var robotRequests atomic.Int32
	const tag = `"policy-v1"`
	srv, cfg, clock, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/robots.txt" {
			fixtureHTML(w, "<p>fixture</p>")
			return
		}
		switch n := robotRequests.Add(1); n {
		case 1:
			w.Header().Set("ETag", tag)
			w.Header().Set("Cache-Control", "max-age=120")
			w.Header().Set("Age", "10")
			fixtureRobots(w, "User-agent: FixtureCrawler\nAllow: /approved/\n")
		case 2:
			if r.Header.Get("If-None-Match") != tag || r.UserAgent() != testAgent {
				t.Errorf("wrong conditional cache identity: %+v", r.Header)
			}
			w.Header().Set("Cache-Control", "max-age=86000")
			w.WriteHeader(304)
		case 3:
			if r.Header.Get("If-None-Match") != "" || r.UserAgent() == testAgent {
				t.Errorf("shared policy validators across agents: %+v", r.Header)
			}
			fixtureRobots(w, "User-agent: *\nDisallow: /approved/\n")
		default:
			t.Errorf("unexpected extra robots fetch: %d", n)
		}
	})
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	f := testFetcher(t, s, "first", cfg, opt)
	if _, err := fetchHTML(t, f, srv.URL+"/approved/start"); err != nil {
		t.Fatal(err)
	}
	if _, err := fetchHTML(t, f, srv.URL+"/approved/next"); err != nil || robotRequests.Load() != 1 {
		t.Fatalf("did not reuse fresh policy: %v, requests=%d", err, robotRequests.Load())
	}
	entry, err := s.ReadRobots(t.Context(), srv.URL, testAgent)
	if err != nil || !entry.ExpiresAt.Equal(entry.FetchedAt.Add(120*time.Second)) {
		t.Fatalf("wrong cache TTL: %+v, %v", entry, err)
	}
	clock.time = entry.ExpiresAt
	f.Close()
	f = testFetcher(t, s, "revalidate", cfg, opt)
	if _, err := fetchHTML(t, f, srv.URL+"/approved/after"); err != nil {
		t.Fatalf("robot conditional refresh: %v", err)
	}
	updated, err := s.ReadRobots(t.Context(), srv.URL, testAgent)
	if err != nil || updated.ExpiresAt.Sub(updated.FetchedAt) > 120*time.Second || updated.ETag != tag || string(updated.Body) != string(entry.Body) {
		t.Fatalf("revalidation widened TTL or changed body: %+v, %v", updated, err)
	}
	cfg.UserAgent = "DifferentCrawler/1.0"
	f.Close()
	f = testFetcher(t, s, "different-agent", cfg, opt)
	if _, err := fetchHTML(t, f, srv.URL+"/approved/after"); !errors.Is(err, ErrRobotsDisallowed) || robotRequests.Load() != 3 {
		t.Fatalf("policy reused across agents: %v, requests=%d", err, robotRequests.Load())
	}
}

func TestRobotsAmbiguityBackoffAndNoStore(t *testing.T) {
	for _, status := range []int{200, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var robotsCalls atomic.Int32
			srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/robots.txt" {
					fixtureHTML(w, "<p>fixture</p>")
					return
				}
				robotsCalls.Add(1)
				if status == 503 {
					w.WriteHeader(status)
					return
				}
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("ETag", `"should-not-persist"`)
				fixtureRobots(w, "User-agent: *\nAllow: /\n")
			})
			s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
			f := testFetcher(t, s, "first", cfg, opt)
			_, err := fetchHTML(t, f, srv.URL+"/approved/initial")
			entry, cacheErr := s.ReadRobots(t.Context(), srv.URL, testAgent)
			if cacheErr != nil || len(entry.Body) != 0 || entry.ETag != "" || !entry.ExpiresAt.IsZero() {
				t.Fatalf("bad cache record: %+v, %v", entry, cacheErr)
			}
			if status == 200 {
				if err != nil {
					t.Fatal(err)
				}
				// No-store is never persisted, but the run reuses it in memory for an hour.
				if _, err := fetchHTML(t, f, srv.URL+"/approved/other"); err != nil || robotsCalls.Load() != 1 {
					t.Fatalf("did not reuse the no-store policy within the run: %v, requests=%d", err, robotsCalls.Load())
				}
				return
			}
			var re *RobotsError
			if !errors.As(err, &re) || re.Status != 503 || entry.FailureCount != 1 || entry.NextRetryAt.Before(opt.now().Add(time.Hour)) {
				t.Fatalf("did not persist robots ambiguity: %v cache=%+v", err, entry)
			}
			f.Close()
			f = testFetcher(t, s, "restarted", cfg, opt)
			if _, err := fetchHTML(t, f, srv.URL+"/approved/other"); !errors.As(err, &re) || !re.RetryAt.Equal(entry.NextRetryAt) || robotsCalls.Load() != 1 {
				t.Fatalf("backoff not preserved on restart: %v", err)
			}
		})
	}
}

const (
	headerAge          = "Age"
	headerCacheControl = "Cache-Control"
	headerDate         = "Date"
	headerExpires      = "Expires"
	headerVary         = "Vary"
	cdnStaleAge        = "616345"
)

func TestRobotsFreshness(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	old := now.Add(-616345 * time.Second)
	oldDate := old.Format(http.TimeFormat)
	nowDate := now.Format(http.TimeFormat)
	for _, tc := range []struct {
		name     string
		header   http.Header
		wantTTL  time.Duration
		wantStop bool
	}{
		{"large age is ignored", http.Header{headerAge: {cdnStaleAge}}, 24 * time.Hour, false},
		{"old date is ignored", http.Header{headerAge: {cdnStaleAge}, headerDate: {oldDate}}, 24 * time.Hour, false},
		{"max-age counts from receipt", http.Header{headerAge: {cdnStaleAge}, headerDate: {oldDate}, headerCacheControl: {"max-age=120"}}, 120 * time.Second, false},
		{"expires minus date counts from receipt", http.Header{headerAge: {cdnStaleAge}, headerDate: {oldDate}, headerExpires: {old.Add(2 * time.Hour).Format(http.TimeFormat)}}, 2 * time.Hour, false},
		{"max-age is capped at a day", http.Header{headerCacheControl: {"max-age=172800"}}, 24 * time.Hour, false},
		{"quoted s-maxage", http.Header{headerCacheControl: {`s-maxage="3600"`}}, time.Hour, false},
		{"invalid expires", http.Header{headerExpires: {"0"}}, 0, false},
		{"expires before date", http.Header{headerDate: {nowDate}, headerExpires: {now.Add(-time.Hour).Format(http.TimeFormat)}}, 0, false},
		{"missing date uses now", http.Header{headerExpires: {now.Add(time.Hour).Format(http.TimeFormat)}}, time.Hour, false},
		{"no-cache", http.Header{headerAge: {cdnStaleAge}, headerCacheControl: {"no-cache"}}, 0, false},
		{"no-store", http.Header{headerAge: {cdnStaleAge}, headerCacheControl: {"no-store"}}, 0, true},
		{"vary on cookie", http.Header{headerVary: {"Cookie"}}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ttl, noStore := robotsFreshness(tc.header, now)
			if ttl != tc.wantTTL || noStore != tc.wantStop {
				t.Fatalf("robotsFreshness() = (%v, %v), want (%v, %v)", ttl, noStore, tc.wantTTL, tc.wantStop)
			}
		})
	}
}

func TestRobotsLargeCDNAgeStaysFreshForADay(t *testing.T) {
	var robotRequests atomic.Int32
	var fixtureClock *fetchTestClock
	srv, cfg, fixtureClock, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/robots.txt" {
			fixtureHTML(w, "<p>fixture</p>")
			return
		}
		robotRequests.Add(1)
		w.Header().Set(headerAge, cdnStaleAge)
		w.Header().Set(headerCacheControl, "max-age=86400")
		w.Header().Set(headerDate, fixtureClock.time.Add(-616345*time.Second).Format(http.TimeFormat))
		fixtureRobots(w, "User-agent: *\nAllow: /\n")
	})
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	f := testFetcher(t, s, "cdn", cfg, opt)
	for _, path := range []string{"/approved/one", "/approved/two"} {
		if _, err := fetchHTML(t, f, srv.URL+path); err != nil {
			t.Fatalf("fetch %s: %v", path, err)
		}
	}
	if n := robotRequests.Load(); n != 1 {
		t.Fatalf("stale-on-arrival policy refetched: requests=%d", n)
	}
	entry, err := s.ReadRobots(t.Context(), srv.URL, testAgent)
	if err != nil || !entry.ExpiresAt.Equal(entry.FetchedAt.Add(24*time.Hour)) {
		t.Fatalf("wrong cache TTL: %+v, %v", entry, err)
	}
}
