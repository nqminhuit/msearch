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
	if err != nil || !entry.ExpiresAt.Equal(entry.FetchedAt.Add(110*time.Second)) {
		t.Fatalf("wrong cache TTL: %+v, %v", entry, err)
	}
	clock.time = entry.ExpiresAt
	f.Close()
	f = testFetcher(t, s, "revalidate", cfg, opt)
	if _, err := fetchHTML(t, f, srv.URL+"/approved/after"); err != nil {
		t.Fatalf("robot conditional refresh: %v", err)
	}
	updated, err := s.ReadRobots(t.Context(), srv.URL, testAgent)
	if err != nil || updated.ExpiresAt.Sub(updated.FetchedAt) > 110*time.Second || updated.ETag != tag || string(updated.Body) != string(entry.Body) {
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
				if _, err := fetchHTML(t, f, srv.URL+"/approved/other"); !errors.Is(err, ErrAlreadyAttempted) || robotsCalls.Load() != 1 {
					t.Fatalf("reused a no-store policy: %v", err)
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
