package crawl

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"msearch/internal/state"
)

const testAgent = "FixtureCrawler/0.1 (+offline local fixture)"

type fetchTestClock struct {
	mu    sync.Mutex // guards time and waits; parallel source workers call now and wait
	time  time.Time
	waits []time.Duration
}

func (c *fetchTestClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.time
}

func (c *fetchTestClock) wait(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waits = append(c.waits, d)
	c.time = c.time.Add(d)
	return nil
}

func offlineFixture(t *testing.T, handler http.HandlerFunc) (*httptest.Server, Config, *fetchTestClock, fetchOptions) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	cfg := Config{UserAgent: testAgent, Origins: []Origin{{URL: srv.URL, Paths: []string{"/approved/"}}}}
	clock := &fetchTestClock{time: time.Now().UTC().Truncate(time.Second)}
	opt := fetchOptions{
		loopback: netip.MustParseAddrPort(srv.Listener.Addr().String()),
		now:      clock.now, wait: clock.wait, jitter: func() time.Duration { return 2 * time.Second },
	}
	return srv, cfg, clock, opt
}

func testStore(t *testing.T, path string) *state.Store {
	t.Helper()
	s, err := state.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func testFetcher(t *testing.T, s *state.Store, runID string, cfg Config, opt fetchOptions) *Fetcher {
	t.Helper()
	if err := s.StartRun(t.Context(), state.Run{ID: runID, StartedAt: opt.now(), CodeVersion: "offline-test", ConfigHash: "fixture"}); err != nil {
		t.Fatal(err)
	}
	f, err := newFetcherWithOptions(t.Context(), s, runID, cfg, opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

func fetchHTML(t *testing.T, f *Fetcher, target string) (Result, error) {
	t.Helper()
	return f.Fetch(t.Context(), Request{URL: target, Kind: HTML})
}

func fixtureHTML(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, body)
}

func fixtureRobots(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, body)
}

func TestRobotsDispositionBeforeContent(t *testing.T) {
	for _, tc := range []struct {
		name   string
		robots http.HandlerFunc
		want   error
		review bool
	}{
		{"disallowed", func(w http.ResponseWriter, _ *http.Request) {
			fixtureRobots(w, "User-agent: FixtureCrawler\nDisallow: /approved/\nSitemap: http://other.invalid/sitemap.xml\n")
		}, ErrRobotsDisallowed, false},
		{"missing", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }, nil, false},
		{"gone", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(410) }, nil, false},
		{"review", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }, ErrRobotsUnavailable, true},
		{"malformed", func(w http.ResponseWriter, _ *http.Request) {
			fixtureRobots(w, "User-agent: *\nDisallow /admin\n")
		}, ErrRobotsUnavailable, false},
		{"unsolicited 304", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(304) }, ErrRobotsUnavailable, false},
		{"redirect prohibited", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/approved/policy", http.StatusFound)
		}, ErrRobotsUnavailable, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var content, robotCalls atomic.Int32
			srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.UserAgent() != testAgent || r.Header.Get("Cookie") != "" {
					t.Errorf("unexpected request: %s %+v", r.Method, r.Header)
				}
				if r.URL.Path == "/robots.txt" {
					robotCalls.Add(1)
					w.Header().Set("Set-Cookie", "fixture=never-reuse; Path=/")
					tc.robots(w, r)
					return
				}
				content.Add(1)
				fixtureHTML(w, "<p>fixture</p>")
			})
			s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
			f := testFetcher(t, s, "run", cfg, opt)
			result, err := fetchHTML(t, f, srv.URL+"/approved/hymn")
			if !errors.Is(err, tc.want) {
				t.Fatalf("%+v, %v; want %v", result, err, tc.want)
			}
			if tc.want == nil {
				if result.Status != 200 || string(result.Body) != "<p>fixture</p>" || content.Load() != 1 {
					t.Fatalf("result=%+v content requests=%d", result, content.Load())
				}
				if _, err := fetchHTML(t, f, result.URL); !errors.Is(err, ErrAlreadyAttempted) {
					t.Fatalf("duplicate returned %v", err)
				}
			} else if content.Load() != 0 {
				t.Fatalf("unauthorized content calls: %d", content.Load())
			}
			if tc.review {
				var re *RobotsError
				if !errors.As(err, &re) || !re.Review || re.Status != 401 || re.RetryAt.IsZero() {
					t.Fatalf("missing robots review: %v", err)
				}
			}
			if robotCalls.Load() != 1 {
				t.Fatalf("robots calls = %d", robotCalls.Load())
			}
		})
	}
}

func TestRobotsWithoutFinalLineBreakGatesContent(t *testing.T) {
	var content atomic.Int32
	srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			fixtureRobots(w, "User-agent: *\nDisallow: /approved/secret")
			return
		}
		content.Add(1)
		fixtureHTML(w, "<p>fixture</p>")
	})
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	f := testFetcher(t, s, "run", cfg, opt)
	result, err := fetchHTML(t, f, srv.URL+"/approved/hymn")
	if err != nil || result.Status != 200 || string(result.Body) != "<p>fixture</p>" {
		t.Fatalf("allowed fetch: %+v, %v", result, err)
	}
	if _, err := fetchHTML(t, f, srv.URL+"/approved/secret/page"); !errors.Is(err, ErrRobotsDisallowed) {
		t.Fatalf("disallowed fetch returned %v, want %v", err, ErrRobotsDisallowed)
	}
	if got := content.Load(); got != 1 {
		t.Fatalf("content requests = %d, want 1", got)
	}
}

func TestRedirectPacingAndDebits(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	var elapsedOnWire atomic.Int64
	srv, cfg, clock, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.RequestURI())
		mu.Unlock()
		switch r.URL.Path {
		case "/robots.txt":
			elapsedOnWire.Add(int64(2 * time.Minute))
			fixtureRobots(w, "User-agent: *\nCrawl-delay: 25.25\n")
		case "/approved/a":
			elapsedOnWire.Add(int64(time.Minute))
			http.Redirect(w, r, "/approved/b?key=1", http.StatusMovedPermanently)
		case "/approved/b":
			http.Redirect(w, r, "c", http.StatusTemporaryRedirect)
		default:
			t.Errorf("unexpected I/O: %s", r.URL)
			fixtureHTML(w, "unexpected")
		}
	})
	opt.now = func() time.Time { return clock.now().Add(time.Duration(elapsedOnWire.Load())) }
	opt.limits = &state.RequestLimits{PerRun: 3, PerHostPerRun: 20, PerHostPerDay: 100}
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	f := testFetcher(t, s, "run", cfg, opt)
	result, err := fetchHTML(t, f, srv.URL+"/approved/a")
	var denied *AdmissionError
	if !errors.As(err, &denied) || denied.Reason != state.DenialRunLimit || result.URL != srv.URL+"/approved/b?key=1" {
		t.Fatalf("%+v, %v", result, err)
	}
	// Time on the wire exceeds the spacing for the first two attempts.
	// Wait the full delay + jitter from completion, including when robots
	// newly teaches the longer delay.
	want := 27250 * time.Millisecond
	if len(clock.waits) != 2 || clock.waits[0] != want || clock.waits[1] != want {
		t.Fatalf("pacing (must not wait after cap reached): %v", clock.waits)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(paths, " "); got != "/robots.txt /approved/a /approved/b?key=1" {
		t.Fatalf("wire paths: %s", got)
	}
}

func TestRedirectLimitAndRejectedTargets(t *testing.T) {
	for _, where := range []string{"", "http://169.254.169.254/approved/steal", "http://unapproved.invalid/approved/a", "/unapproved/a", "/approved/%2e%2e/secret", "//user:pass@other.invalid/approved/a", "/approved/blocked"} {
		t.Run(where, func(t *testing.T) {
			var calls atomic.Int32
			srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/robots.txt" {
					fixtureRobots(w, "User-agent: *\nDisallow: /approved/blocked\n")
					return
				}
				i := calls.Add(1)
				where := where
				if where == "" {
					where = fmt.Sprintf("/approved/loop-%d", i)
				}
				w.Header().Set("Location", where)
				w.WriteHeader(http.StatusFound)
			})
			s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
			f := testFetcher(t, s, "run", cfg, opt)
			_, err := fetchHTML(t, f, srv.URL+"/approved/start")
			wantErr, wantCalls := ErrRedirect, int32(1)
			if where == "" {
				wantCalls = 4 // initial content request and up to three redirects
			} else if where == "/approved/blocked" {
				wantErr = ErrRobotsDisallowed
			}
			if !errors.Is(err, wantErr) || calls.Load() != wantCalls {
				t.Fatalf("%v, calls=%d, want %v, %d", err, calls.Load(), wantErr, wantCalls)
			}
		})
	}
}

func TestRejectedRedirectErrorOmitsLocationQuery(t *testing.T) {
	srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			fixtureRobots(w, "User-agent: *\n")
			return
		}
		w.Header().Set("Location", "https://www.google.com/sorry/index?continue=a&q=b")
		w.WriteHeader(http.StatusFound)
	})
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	f := testFetcher(t, s, "run", cfg, opt)
	_, err := fetchHTML(t, f, srv.URL+"/approved/start")
	if !errors.Is(err, ErrRedirect) || !errors.Is(err, ErrDestination) {
		t.Fatalf("error %v, want ErrRedirect and ErrDestination", err)
	}
	if !strings.Contains(err.Error(), "(location https://www.google.com/sorry/index)") || strings.Contains(err.Error(), "continue=") {
		t.Fatalf("error %q does not carry the redacted location", err)
	}
}

func TestBotChallenge(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"https://www.google.com/sorry/index?continue=x&q=y", true},
		{"https://WWW.Google.com/sorry/index", true},
		{"https://www.google.com/search?q=x", false},
		{"https://example.com/sorry/index", false},
		{"http://[::1", false},
	} {
		if got := botChallenge(tc.in); got != tc.want {
			t.Errorf("botChallenge(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestRedirectToBotChallengeIsWrapped(t *testing.T) {
	for _, tc := range []struct {
		name, location string
		challenge      bool
	}{
		{"challenge", botChallengeURL, true},
		{"off-scope", "https://example.org/elsewhere", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/robots.txt" {
					fixtureRobots(w, "User-agent: *\n")
					return
				}
				w.Header().Set("Location", tc.location)
				w.WriteHeader(http.StatusFound)
			})
			s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
			f := testFetcher(t, s, "run", cfg, opt)
			_, err := fetchHTML(t, f, srv.URL+"/approved/start")
			if !errors.Is(err, ErrRedirect) || errors.Is(err, ErrBotChallenge) != tc.challenge {
				t.Fatalf("error %v, want ErrRedirect and ErrBotChallenge=%v", err, tc.challenge)
			}
			if tc.challenge && !errors.Is(err, ErrDestination) {
				t.Fatalf("error %v, want ErrDestination for a bot challenge", err)
			}
		})
	}
}

func TestRedactLocation(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"https://www.google.com/sorry/index?continue=a&q=b", "https://www.google.com/sorry/index"},
		{"https://example.invalid/a#frag", "https://example.invalid/a"},
		{"http://[::1", "unparsable"},
	} {
		if got := redactLocation(tc.in); got != tc.want {
			t.Errorf("redactLocation(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestConditionalValidatorUsesOnlyExplicitURLOnRedirect(t *testing.T) {
	const etag = `W/"offline"`
	const modified = "Wed, 21 Oct 2015 07:28:00 GMT"
	var finalCalls atomic.Int32
	srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			http.NotFound(w, r)
		case "/approved/start":
			if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
				t.Error("redirector received another resource's validator")
			}
			http.Redirect(w, r, "/approved/final?q=1", http.StatusFound)
		case "/approved/final":
			if finalCalls.Add(1) == 1 {
				w.Header().Set("ETag", etag)
				w.Header().Set("Last-Modified", modified)
				fixtureHTML(w, "<main>version</main>")
				return
			}
			if r.Header.Get("If-None-Match") != etag || r.Header.Get("If-Modified-Since") != modified {
				t.Error("final hop did not receive its own validators")
			}
			w.WriteHeader(http.StatusNotModified)
		default:
			t.Errorf("unexpected request: %s", r.URL)
		}
	})
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	f := testFetcher(t, s, "run1", cfg, opt)
	first, err := fetchHTML(t, f, srv.URL+"/approved/start")
	if err != nil || first.Status != 200 || first.Validators != (Validators{srv.URL + "/approved/final?q=1", etag, modified}) {
		t.Fatalf("%+v %v", first, err)
	}
	f.Close()
	f = testFetcher(t, s, "run2", cfg, opt)
	result, err := f.Fetch(t.Context(), Request{URL: srv.URL + "/approved/start", Kind: HTML, Validators: first.Validators})
	if err != nil || result.Status != 304 || result.Body != nil || result.Validators != first.Validators {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestDecodedBodyLimitsAndIntegrity(t *testing.T) {
	for _, tc := range []struct {
		name   string
		robots bool
		write  func(http.ResponseWriter)
		want   string
	}{
		{"gzip", false, gzipped(bytes.Repeat([]byte("a"), 1000), false), strings.Repeat("a", 1000)},
		{"gzip expansion", false, gzipped(bytes.Repeat([]byte("a"), maxHTML+1), false), ""},
		{"corrupt gzip", false, gzipped([]byte("<html>wrong checksum</html>"), true), ""},
		{"truncated content length", false, func(w http.ResponseWriter) {
			w.Header().Set("Content-Length", "256")
			fixtureHTML(w, "<p>partial</p>")
		}, ""},
		{"wrong type", false, func(w http.ResponseWriter) { fixtureRobots(w, "not HTML\n") }, ""},
		{"oversized robots", true, func(w http.ResponseWriter) { fixtureRobots(w, strings.Repeat("#\n", (512<<9)+1)) }, ""},
		{"truncated robots at valid line", true, func(w http.ResponseWriter) {
			w.Header().Set("Content-Length", "256")
			fixtureRobots(w, "User-agent: *\nAllow: /\n")
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var contentRequests atomic.Int32
			srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/robots.txt" {
					if tc.robots {
						tc.write(w)
					} else {
						http.NotFound(w, r)
					}
					return
				}
				contentRequests.Add(1)
				tc.write(w)
			})
			s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
			f := testFetcher(t, s, "run", cfg, opt)
			r, err := fetchHTML(t, f, srv.URL+"/approved/hymn")
			if tc.want != "" {
				if err != nil || string(r.Body) != tc.want {
					t.Fatalf("decoded bytes=%d, error=%v", len(r.Body), err)
				}
			} else if !errors.Is(err, ErrResponse) || len(r.Body) != 0 {
				t.Fatalf("not rejected: status=%d bytes=%d error=%v", r.Status, len(r.Body), err)
			}
			if tc.robots && contentRequests.Load() != 0 {
				t.Fatalf("bad robots authorized content, calls=%d", contentRequests.Load())
			}
		})
	}
}

func gzipped(body []byte, corrupt bool) func(http.ResponseWriter) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(body)
	_ = zw.Close()
	data := buf.Bytes()
	if corrupt {
		data[len(data)-8] ^= 1 // gzip CRC32 field
	}
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(data)
	}
}

// spaces is an endless reader of spaces, so large bodies stream instead of being built in memory.
type spaces struct{}

func (spaces) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestXMLBodyCapFitsSitemapLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
		ok   bool
	}{
		{"6 MiB accepted", 6 << 20, true},
		{"over 50 MiB rejected", maxXML + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, cfg, _, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/robots.txt" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/atom+xml")
				_, _ = io.CopyN(w, spaces{}, tc.size)
			})
			s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
			f := testFetcher(t, s, "run", cfg, opt)
			r, err := f.Fetch(t.Context(), Request{URL: srv.URL + "/approved/feed.xml", Kind: XML})
			if tc.ok {
				if err != nil || int64(len(r.Body)) != tc.size {
					t.Fatalf("body=%d, error=%v", len(r.Body), err)
				}
				return
			}
			if !errors.Is(err, ErrResponse) || len(r.Body) != 0 {
				t.Fatalf("not rejected: body=%d error=%v", len(r.Body), err)
			}
		})
	}
}
