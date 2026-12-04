package crawl

import (
	"math"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

const (
	spacingFirst  = "/approved/first"
	spacingSecond = "/approved/second"
)

// spacingGap fetches two URLs on one host and returns the fake-clock time between the first completing and the second being admitted.
func spacingGap(t *testing.T, robots string, minSpacing, jitter time.Duration) time.Duration {
	t.Helper()
	srv, cfg, clock, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			if robots == "" {
				http.NotFound(w, r)
				return
			}
			fixtureRobots(w, robots)
			return
		}
		fixtureHTML(w, "<p>fixture</p>")
	})
	cfg.MinSpacing = minSpacing
	opt.jitter = func() time.Duration { return jitter }
	f := testFetcher(t, testStore(t, filepath.Join(t.TempDir(), "state.sqlite")), "run", cfg, opt)
	if _, err := fetchHTML(t, f, srv.URL+spacingFirst); err != nil {
		t.Fatal(err)
	}
	done := clock.now()
	if _, err := fetchHTML(t, f, srv.URL+spacingSecond); err != nil {
		t.Fatal(err)
	}
	return clock.now().Sub(done)
}

func TestDefaultMinSpacingIsFiveSeconds(t *testing.T) {
	if got := spacingGap(t, "", 0, 0); got != 5*time.Second {
		t.Fatalf("gap = %v, want 5s", got)
	}
}

func TestDefaultJitterIsCappedAtThreeSeconds(t *testing.T) {
	if got := spacingGap(t, "", 0, 10*time.Second); got != 8*time.Second {
		t.Fatalf("gap = %v, want 8s (5s spacing plus 3s capped jitter)", got)
	}
}

func TestConfiguredOneSecondSpacingCapsJitterAtSixHundredMilliseconds(t *testing.T) {
	if got := spacingGap(t, "", time.Second, 0); got != time.Second {
		t.Fatalf("gap without jitter = %v, want 1s", got)
	}
	if got := spacingGap(t, "", time.Second, 2*time.Second); got != 1600*time.Millisecond {
		t.Fatalf("gap with 2s jitter = %v, want 1.6s (1s plus 600ms capped jitter)", got)
	}
}

func TestCrawlDelayWinsOverConfiguredSpacing(t *testing.T) {
	const robots = "User-agent: *\nCrawl-delay: 3\n"
	if got := spacingGap(t, robots, time.Second, 2*time.Second); got != 3600*time.Millisecond {
		t.Fatalf("gap = %v, want 3.6s (3s crawl-delay plus 600ms capped jitter)", got)
	}
	if got := spacingGap(t, "User-agent: *\nCrawl-delay: 2\n", 5*time.Second, 0); got != 5*time.Second {
		t.Fatalf("gap = %v, want 5s (configured spacing beats shorter crawl-delay)", got)
	}
}

func TestMinSpacingValidation(t *testing.T) {
	_, cfg, _, opt := offlineFixture(t, nil)
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	for _, d := range []time.Duration{999 * time.Millisecond, -time.Second} {
		cfg.MinSpacing = d
		if _, err := newFetcherWithOptions(t.Context(), s, "run", cfg, opt); err == nil {
			t.Fatalf("MinSpacing %v accepted, want error", d)
		}
	}
	for _, d := range []time.Duration{0, time.Second} {
		cfg.MinSpacing = d
		f, err := newFetcherWithOptions(t.Context(), s, "run", cfg, opt)
		if err != nil {
			t.Fatalf("MinSpacing %v rejected: %v", d, err)
		}
		f.Close()
	}
}

func TestDefaultJitterStaysWithinScaledCap(t *testing.T) {
	_, cfg, _, opt := offlineFixture(t, nil)
	opt.jitter = nil
	cfg.MinSpacing = time.Second
	f := testFetcher(t, testStore(t, filepath.Join(t.TempDir(), "state.sqlite")), "run", cfg, opt)
	for range 200 {
		if j := f.opt.jitter(); j < 0 || j > 600*time.Millisecond {
			t.Fatalf("jitter %v outside [0, 600ms]", j)
		}
	}
}

func TestDefaultJitterSurvivesHugeMinSpacing(t *testing.T) {
	_, cfg, _, opt := offlineFixture(t, nil)
	opt.jitter = nil
	// MaxInt64/2 is the value where the old minSpacing*3 overflows negative.
	for _, d := range []time.Duration{math.MaxInt64, math.MaxInt64 / 2} {
		cfg.MinSpacing = d
		f := testFetcher(t, testStore(t, filepath.Join(t.TempDir(), "state.sqlite")), "run", cfg, opt)
		if f.maxJitter < 0 {
			t.Fatalf("MinSpacing %v: maxJitter = %v, want >= 0", d, f.maxJitter)
		}
		for range 50 {
			if j := f.opt.jitter(); j < 0 {
				t.Fatalf("MinSpacing %v: jitter %v is negative", d, j)
			}
		}
	}
}
