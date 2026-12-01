package crawl

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"msearch/internal/state"
)

func TestThrottlePersistsEvenWhenCanceledAfterResponseHeaders(t *testing.T) {
	var headersWritten atomic.Bool
	var hits atomic.Int32
	srv, cfg, clock, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
		headersWritten.Store(true)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	path := filepath.Join(t.TempDir(), "state.sqlite")
	s := testStore(t, path)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opt.now = func() time.Time {
		if headersWritten.Load() {
			cancel()
		}
		return clock.now()
	}
	f := testFetcher(t, s, "initial", cfg, opt)
	r, err := f.Fetch(ctx, Request{URL: srv.URL + "/approved/hymn", Kind: HTML})
	if err != nil || r.Status != 429 || !r.PauseUntil.Equal(clock.now().Add(2*time.Minute)) || ctx.Err() != context.Canceled {
		t.Fatalf("result=%+v, fetch error=%v, context error=%v", r, err, ctx.Err())
	}
	if _, err := fetchHTML(t, f, srv.URL+"/approved/other"); !errors.Is(err, ErrHostStopped) {
		t.Fatalf("host not stopped in same run: %v", err)
	}
	f.Close()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, path)
	f = testFetcher(t, s, "after-restart", cfg, opt)
	_, err = fetchHTML(t, f, srv.URL+"/approved/other")
	var denied *AdmissionError
	if !errors.As(err, &denied) || denied.Reason != state.DenialHostPaused || !denied.RetryAt.Equal(r.PauseUntil) {
		t.Fatalf("pause lost across restart: %v (%+v)", err, denied)
	}
	if hits.Load() != 2 || len(clock.waits) != 1 {
		t.Fatalf("continued contacting or waiting on a paused host: hits=%d, waits=%v", hits.Load(), clock.waits)
	}
}

func TestSafetyWriteFailureStopsEntireRun(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var hits atomic.Int32
			var store atomic.Pointer[state.Store]
			srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.URL.Path == "/robots.txt" {
					http.NotFound(w, r)
					return
				}
				if err := store.Load().Close(); err != nil {
					t.Error(err)
				}
				if status == http.StatusOK {
					fixtureHTML(w, "<p>fixture</p>")
				} else {
					w.WriteHeader(status)
				}
			})
			s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
			store.Store(s)
			f := testFetcher(t, s, "run", cfg, opt)
			r, err := fetchHTML(t, f, srv.URL+"/approved/watch")
			if !errors.Is(err, ErrRunStopped) || r.Status != status || !r.PauseUntil.IsZero() || r.Body != nil {
				t.Fatalf("unsafe result was accepted: %+v, %v", r, err)
			}
			if _, err2 := fetchHTML(t, f, srv.URL+"/approved/other"); err2 != err || hits.Load() != 2 {
				t.Fatalf("did not fail run closed: %v, hits=%d", err2, hits.Load())
			}
		})
	}
}

func TestCompletionSpacingSurvivesRestartAfterSlowFailedRequest(t *testing.T) {
	var elapsedOnWire atomic.Int64
	srv, cfg, clock, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/approved/partial":
			elapsedOnWire.Add(int64(3 * time.Minute))
			w.Header().Set("Content-Length", "256")
			fixtureHTML(w, "<p>incomplete</p>")
		case "/approved/next":
			fixtureHTML(w, "<p>fixture</p>")
		default:
			t.Errorf("unexpected I/O: %s", r.URL)
		}
	})
	opt.now = func() time.Time { return clock.now().Add(time.Duration(elapsedOnWire.Load())) }
	path := filepath.Join(t.TempDir(), "state.sqlite")
	s := testStore(t, path)
	now := opt.now()
	if err := s.SaveRobots(t.Context(), state.RobotsCache{
		Origin: srv.URL, UserAgent: testAgent, FetchedAt: now, ExpiresAt: now.Add(time.Hour),
		HTTPStatus: 200, Body: []byte("User-agent: *\nCrawl-delay: 30\n"),
	}); err != nil {
		t.Fatal(err)
	}
	f := testFetcher(t, s, "before-restart", cfg, opt)
	if _, err := fetchHTML(t, f, srv.URL+"/approved/partial"); !errors.Is(err, ErrResponse) {
		t.Fatalf("expected truncated response, got %v", err)
	}
	f.Close()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, path)
	f = testFetcher(t, s, "after-restart", cfg, opt)
	if r, err := fetchHTML(t, f, srv.URL+"/approved/next"); err != nil || r.Status != 200 {
		t.Fatalf("resume: %+v, %v", r, err)
	}
	if len(clock.waits) != 1 || clock.waits[0] != 32*time.Second {
		t.Fatalf("failed slow request did not enforce completion-based spacing after restart: %v", clock.waits)
	}
}

func TestRetryAfterDeltaDateAndFallback(t *testing.T) {
	now := time.Date(2026, 8, 10, 12, 1, 0, 0, time.UTC)
	for _, tc := range []struct {
		status int
		value  []string
		until  time.Time
	}{
		{429, nil, now.Add(24 * time.Hour)},
		{429, []string{"a second"}, now.Add(24 * time.Hour)},
		{429, []string{"0"}, now},
		{429, []string{"30", "60"}, now.Add(time.Minute)},
		{429, []string{"9999999999"}, time.Unix(now.Unix()+9999999999, 0).UTC()},
		{503, []string{now.Add(48 * time.Hour).Format(http.TimeFormat)}, now.Add(48 * time.Hour)},
		{503, []string{"invalid"}, now.Add(24 * time.Hour)},
		{503, nil, time.Time{}},
		{403, nil, now.Add(24 * time.Hour)},
		{403, []string{"172800"}, now.Add(48 * time.Hour)},
	} {
		h := make(http.Header)
		for _, value := range tc.value {
			h.Add("Retry-After", value)
		}
		until, pause := pauseFor(&http.Response{StatusCode: tc.status, Header: h}, now)
		if !until.Equal(tc.until) || pause != !tc.until.IsZero() {
			t.Errorf("HTTP %d Retry-After=%q: %v, %v; want %v", tc.status, tc.value, until, pause, tc.until)
		}
	}
	if want := time.Date(9999, 12, 31, 23, 59, 59, 999_000_000, time.UTC); retryAfter("184467440737095516167895", now) != want {
		t.Error("unrepresentable delta did not saturate to the durable maximum")
	}
}

func TestLearnedLongDelayIsDurableAndCanExceedDurationWithJitter(t *testing.T) {
	var hits atomic.Int32
	srv, cfg, clock, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/robots.txt" {
			t.Errorf("unexpected content during extreme robots delay: %s", r.URL)
		}
		w.Header().Set("Cache-Control", "no-store")
		fixtureRobots(w, "User-agent: *\nCrawl-delay: 9223372036.854775807\n")
	})
	path := filepath.Join(t.TempDir(), "state.sqlite")
	s := testStore(t, path)
	want := clock.now().Add(time.Duration(1<<63 - 1)).Add(2 * time.Second).Truncate(time.Millisecond).Add(time.Millisecond)
	f := testFetcher(t, s, "run1", cfg, opt)
	_, err := fetchHTML(t, f, srv.URL+"/approved/start")
	var denied *AdmissionError
	if !errors.As(err, &denied) || denied.Reason != state.DenialHostSpacing || !denied.RetryAt.Equal(want) {
		t.Fatalf("delay shortened/overflowed: %v (%+v), want %v", err, denied, want)
	}
	f.Close()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, path)
	f = testFetcher(t, s, "run2", cfg, opt)
	_, err = fetchHTML(t, f, srv.URL+"/approved/start")
	if !errors.As(err, &denied) || !denied.RetryAt.Equal(want) || hits.Load() != 1 || len(clock.waits) != 0 {
		t.Fatalf("durable delay lost, or waited past deadline: %v, hits=%d waits=%v", err, hits.Load(), clock.waits)
	}
}

func TestRequestAndRunDeadlineLeaveUsableState(t *testing.T) {
	for _, scope := range []string{"request", "run"} {
		t.Run(scope, func(t *testing.T) {
			var gets atomic.Int32
			srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/robots.txt" {
					http.NotFound(w, r)
					return
				}
				if gets.Add(1) == 1 {
					<-r.Context().Done()
					return
				}
				fixtureHTML(w, "<p>resumed</p>")
			})
			path := filepath.Join(t.TempDir(), "state.sqlite")
			s := testStore(t, path)
			// The gap has to fit the (fake) pacing and real deadline check.
			// Preload a still-valid entry to exercise the deadline on I/O.
			now := opt.now()
			if err := s.SaveRobots(t.Context(), state.RobotsCache{Origin: srv.URL, UserAgent: testAgent, FetchedAt: now, ExpiresAt: now.Add(time.Hour), HTTPStatus: 404}); err != nil {
				t.Fatal(err)
			}
			switch scope {
			case "request":
				opt.request = 150 * time.Millisecond
			case "run":
				opt.run = 150 * time.Millisecond
			}
			f := testFetcher(t, s, "deadline", cfg, opt)
			if _, err := fetchHTML(t, f, srv.URL+"/approved/watch"); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("no deadline: %v", err)
			}
			f.Close()
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = testStore(t, path)
			opt.run, opt.request = 0, 0
			f = testFetcher(t, s, "resumed", cfg, opt)
			r, err := fetchHTML(t, f, srv.URL+"/approved/watch")
			if err != nil || r.Status != 200 || gets.Load() != 2 {
				t.Fatalf("did not resume safely: %+v %v hits=%d", r, err, gets.Load())
			}
		})
	}
}

func TestConcurrentFetchWaitCanCancelWithoutStartingSecondRequest(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			http.NotFound(w, r)
		case "/approved/first":
			close(started)
			<-release
			fixtureHTML(w, "<p>fixture</p>")
		default:
			t.Errorf("second request was started: %s", r.URL)
		}
	})
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	f := testFetcher(t, s, "run", cfg, opt)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = f.Fetch(t.Context(), Request{URL: srv.URL + "/approved/first", Kind: HTML})
	}()
	t.Cleanup(func() { <-done })
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first request did not start")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := f.Fetch(ctx, Request{URL: srv.URL + "/approved/concurrent", Kind: HTML}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued fetch did not honor deadline: %v", err)
	}
}
