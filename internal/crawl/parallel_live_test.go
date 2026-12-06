package crawl

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"msearch/internal/config"
	"msearch/internal/state"
)

const (
	hostA, hostB    = "127.0.0.2", "127.0.0.3" // distinct literal IPs are distinct gate and spacing keys
	srcA, srcB      = "a", "b"
	parallelTimeout = 10 * time.Second // a serialized regression fails by timeout instead of hanging
	otherHostWait   = 5 * time.Second  // host B's waits never exceed its default spacing
	invalidPinMsg   = "crawl: invalid test listener pin"
	fallbackPage    = `<html><head><title>Bài</title></head><body><p>Lời ca dự phòng</p></body></html>`
	selectedPage    = `<!doctype html><html><head><title>Bài</title></head><body><h1>Bài</h1><div id="lyrics">Lời ca</div></body></html>`
)

// loopbackFixture serves build's handler on ip:0 and returns its base URL and exact pin.
func loopbackFixture(t *testing.T, ip string, build func(base string) http.HandlerFunc) (string, netip.AddrPort) {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	srv.Listener.Close()
	srv.Listener = l
	base := "http://" + l.Addr().String()
	srv.Config.Handler = build(base)
	srv.Start()
	t.Cleanup(srv.Close)
	return base, netip.MustParseAddrPort(l.Addr().String())
}

func newClock() *fetchTestClock {
	return &fetchTestClock{time: time.Now().UTC().Truncate(time.Second)}
}

// parallelOpt pins every listener; the first pin is the primary loopback.
func parallelOpt(clock *fetchTestClock, pins ...netip.AddrPort) fetchOptions {
	return fetchOptions{
		loopback: pins[0], extraLoopbacks: pins[1:], now: clock.now, wait: clock.wait,
		jitter: func() time.Duration { return 2 * time.Second },
	}
}

// hostSource is a LiveSource named id that crawls the given paths on base.
func hostSource(id, base string, paths ...string) LiveSource {
	src := fixtureSource(base, paths...)
	src.ID = id
	return src
}

// hymnPages serves hymns 1 to n with a normal body.
func hymnPages(n int) map[string]http.HandlerFunc {
	pages := make(map[string]http.HandlerFunc, n)
	for _, p := range hymnPaths(n) {
		pages[p] = respond(200, textHTML, hymnHTML("Bài", "Lời ca"))
	}
	return pages
}

// overlapGuard records whether two requests were ever in flight at once across the servers it wraps.
type overlapGuard struct {
	inflight atomic.Int32
	overlap  atomic.Bool
}

func (g *overlapGuard) wrap(h http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		if g.inflight.Add(1) > 1 {
			g.overlap.Store(true)
		}
		defer g.inflight.Add(-1)
		time.Sleep(20 * time.Millisecond) // widen the in-flight window so an overlap would show
		h(rw, r)
	}
}

// stamps records fake-clock arrival times, safe for concurrent handlers.
type stamps struct {
	mu sync.Mutex
	at []time.Time
}

func (s *stamps) add(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.at = append(s.at, t)
}

func (s *stamps) gaps() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []time.Duration
	for i := 1; i < len(s.at); i++ {
		out = append(out, s.at[i].Sub(s.at[i-1]))
	}
	return out
}

// waitUntil polls cond and fails the test if it does not hold within parallelTimeout.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(parallelTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type liveResult struct {
	sum LiveSummary
	err error
}

// runLiveAsync starts a crawl so the test can observe it while it runs.
func runLiveAsync(t *testing.T, s *state.Store, cfg LiveConfig, opt fetchOptions) <-chan liveResult {
	t.Helper()
	ch := make(chan liveResult, 1)
	go func() {
		sum, err := runLive(t.Context(), s, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
		ch <- liveResult{sum, err}
	}()
	return ch
}

func awaitRun(t *testing.T, ch <-chan liveResult) liveResult {
	t.Helper()
	select {
	case res := <-ch:
		return res
	case <-time.After(parallelTimeout):
		t.Fatal("crawl did not finish")
		return liveResult{}
	}
}

func dueCountFor(t *testing.T, s *state.Store, id string, now time.Time) int {
	t.Helper()
	due, err := s.DueURLs(t.Context(), state.DueQuery{Now: now, SourceID: id, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return len(due)
}

// requestCounts reads crawl_runs.request_count in start order.
func requestCounts(t *testing.T, path string) []int64 {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT request_count FROM crawl_runs ORDER BY started_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// hymnCount sums requests for path across the given sites.
func hymnCount(path string, ws ...*wire) int {
	n := 0
	for _, w := range ws {
		n += w.count(path)
	}
	return n
}

func TestParallelDifferentHostsOverlap(t *testing.T) {
	bServed := make(chan struct{})
	var served sync.Once
	wa, wb := &wire{}, &wire{}
	baseA, pinA := loopbackFixture(t, hostA, func(string) http.HandlerFunc {
		pages := hymnPages(3)
		first := pages[hymnPrefix+"1"]
		pages[hymnPrefix+"1"] = func(rw http.ResponseWriter, r *http.Request) {
			select {
			case <-bServed:
			case <-time.After(parallelTimeout):
				t.Errorf("host A waited %v for host B; the hosts did not overlap", parallelTimeout)
			}
			first(rw, r)
		}
		return liveSite(t, wa, pages)
	})
	baseB, pinB := loopbackFixture(t, hostB, func(string) http.HandlerFunc {
		h := liveSite(t, wb, hymnPages(3))
		return func(rw http.ResponseWriter, r *http.Request) {
			served.Do(func() { close(bServed) })
			h(rw, r)
		}
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(hostSource(srcA, baseA, hymnPaths(3)...), hostSource(srcB, baseB, hymnPaths(3)...))
	res := awaitRun(t, runLiveAsync(t, s, cfg, parallelOpt(newClock(), pinA, pinB)))
	if res.err != nil || res.sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", res.sum, res.err)
	}
	for _, p := range hymnPaths(3) {
		if hymnCount(p, wa) != 1 || hymnCount(p, wb) != 1 {
			t.Fatalf("%s fetched A=%d B=%d times", p, wa.count(p), wb.count(p))
		}
	}
	if n := len(activeHymns(t, s)); n != 6 {
		t.Fatalf("active hymns = %d, want 6", n)
	}
}

func TestParallelSpacingWaitDoesNotStallOtherHost(t *testing.T) {
	wa, wb := &wire{}, &wire{}
	pagesA := hymnPages(3)
	pagesA[robotsPath] = respond(200, textPlain, "User-agent: *\nCrawl-delay: 30\n")
	baseA, pinA := loopbackFixture(t, hostA, func(string) http.HandlerFunc { return liveSite(t, wa, pagesA) })
	baseB, pinB := loopbackFixture(t, hostB, func(string) http.HandlerFunc { return liveSite(t, wb, hymnPages(3)) })

	clock := newClock()
	aWaiting := make(chan struct{})
	release := make(chan struct{})
	var waiting, releasing sync.Once
	t.Cleanup(func() { releasing.Do(func() { close(release) }) })
	opt := parallelOpt(clock, pinA, pinB)
	opt.jitter = func() time.Duration { return 0 }
	opt.wait = func(ctx context.Context, d time.Duration) error {
		// The shared fake clock is advanced by B's waits, so A's remaining wait is below its 30s crawl-delay.
		if d > otherHostWait {
			waiting.Do(func() { close(aWaiting) })
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return clock.wait(ctx, d)
	}
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(hostSource(srcA, baseA, hymnPaths(3)...), hostSource(srcB, baseB, hymnPaths(3)...))
	ch := runLiveAsync(t, s, cfg, opt)

	waitUntil(t, "host A's spacing wait", func() bool {
		select {
		case <-aWaiting:
			return true
		default:
			return false
		}
	})
	waitUntil(t, "host B to finish while A waits", func() bool { return wb.hymnHits() == 3 })
	if wa.hymnHits() == 3 {
		t.Fatal("host A finished while its spacing wait was held")
	}
	releasing.Do(func() { close(release) })
	res := awaitRun(t, ch)
	if res.err != nil || res.sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", res.sum, res.err)
	}
	if wa.hymnHits() != 3 {
		t.Fatalf("host A hymn requests = %d, want 3", wa.hymnHits())
	}
}

func TestParallelFetchesToOneHostNeverOverlap(t *testing.T) {
	var guard overlapGuard
	srv, cfg, _, opt := offlineFixture(t, guard.wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == robotsPath {
			http.NotFound(w, r)
			return
		}
		fixtureHTML(w, "<p>fixture</p>")
	}))
	f := testFetcher(t, testStore(t, filepath.Join(t.TempDir(), stateFile)), "run", cfg, opt)
	errs := make(chan error, 4)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			_, err := fetchHTML(t, f, fmt.Sprintf("%s/approved/page-%d", srv.URL, i))
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("fetch: %v", err)
		}
	}
	if guard.overlap.Load() {
		t.Fatal("two requests to one host were in flight at once")
	}
}

func TestParallelSourcesSharingHostnameNeverOverlap(t *testing.T) {
	var guard overlapGuard
	wx, wy := &wire{}, &wire{}
	// Same hostname, different ports: the gate is keyed by hostname, so these share one slot.
	baseX, pinX := loopbackFixture(t, hostA, func(string) http.HandlerFunc {
		return guard.wrap(liveSite(t, wx, hymnPages(3)))
	})
	baseY, pinY := loopbackFixture(t, hostA, func(string) http.HandlerFunc {
		return guard.wrap(liveSite(t, wy, hymnPages(3)))
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(hostSource(srcA, baseX, hymnPaths(3)...), hostSource(srcB, baseY, hymnPaths(3)...))
	res := awaitRun(t, runLiveAsync(t, s, cfg, parallelOpt(newClock(), pinX, pinY)))
	if res.err != nil || res.sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", res.sum, res.err)
	}
	if guard.overlap.Load() {
		t.Fatal("two sources on one hostname had requests in flight at once")
	}
	if wx.hymnHits() != 3 || wy.hymnHits() != 3 {
		t.Fatalf("hymn requests X=%d Y=%d, want 3 each", wx.hymnHits(), wy.hymnHits())
	}
}

func TestParallelPerHostSpacingHolds(t *testing.T) {
	clock := newClock()
	const spacing = 2 * time.Second
	var sa, sb stamps
	site := func(w *wire, st *stamps) func(string) http.HandlerFunc {
		return func(string) http.HandlerFunc {
			h := liveSite(t, w, hymnPages(3))
			return func(rw http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, hymnPrefix) {
					st.add(clock.now())
				}
				h(rw, r)
			}
		}
	}
	baseA, pinA := loopbackFixture(t, hostA, site(&wire{}, &sa))
	baseB, pinB := loopbackFixture(t, hostB, site(&wire{}, &sb))
	opt := parallelOpt(clock, pinA, pinB)
	opt.jitter = func() time.Duration { return 0 }
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(hostSource(srcA, baseA, hymnPaths(3)...), hostSource(srcB, baseB, hymnPaths(3)...))
	cfg.MinSpacing = spacing
	res := awaitRun(t, runLiveAsync(t, s, cfg, opt))
	if res.err != nil || res.sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", res.sum, res.err)
	}
	for name, st := range map[string]*stamps{"A": &sa, "B": &sb} {
		gaps := st.gaps()
		if len(gaps) != 2 {
			t.Fatalf("host %s hymn arrivals = %d, want 3", name, len(gaps)+1)
		}
		for _, g := range gaps {
			if g < spacing {
				t.Fatalf("host %s gap %v, want at least %v", name, g, spacing)
			}
		}
	}
}

// countersSite lists three hymns and one off-rule link, plus a fallback hymn, a failing hymn and page 2.
func countersSite() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		listPath:          respond(200, textHTML, `<a href="/list?p=2">next</a><a href="/hymn/1">one</a><a href="/hymn/2">two</a><a href="/hymn/3">three</a><a href="/about">about</a>`),
		listPath + "?p=2": respond(200, textHTML, `<a href="/hymn/4">four</a>`),
		hymnPrefix + "1":  respond(200, textHTML, selectedPage),
		hymnPrefix + "2":  respond(200, textHTML, fallbackPage),
		hymnPrefix + "3":  respond(500, textHTML, "error"),
		hymnPrefix + "4":  respond(200, textHTML, selectedPage),
	}
}

func TestParallelCountersSumAcrossSources(t *testing.T) {
	wa, wb, wc := &wire{}, &wire{}, &wire{}
	baseA, pinA := loopbackFixture(t, hostA, func(string) http.HandlerFunc { return liveSite(t, wa, countersSite()) })
	baseB, pinB := loopbackFixture(t, hostB, func(string) http.HandlerFunc { return liveSite(t, wb, countersSite()) })
	baseC, pinC := loopbackFixture(t, "127.0.0.1", func(string) http.HandlerFunc { return liveSite(t, wc, countersSite()) })
	var srcs []LiveSource
	for i, base := range []string{baseA, baseB, baseC} {
		src := hostSource(fmt.Sprintf("s%d", i), base, listPath)
		src.Content = []config.Selector{{Kind: config.SelectID, Name: "lyrics"}}
		srcs = append(srcs, src)
	}
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	res := awaitRun(t, runLiveAsync(t, s, liveConfig(srcs...), parallelOpt(newClock(), pinA, pinB, pinC)))
	if res.err != nil || res.sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", res.sum, res.err)
	}
	// Per source: Fetched 6 (list, list?p=2, hymns 1-4), Queued 6 (seed, hymns 1-4, page 2),
	// Saved 3 (hymns 1, 2 fallback, 4), Fallbacks 1, Skipped 1 (/about).
	want := LiveSummary{Outcome: OutcomeDone, Fetched: 18, Queued: 18, Saved: 9, Fallbacks: 3, Skipped: 3}
	got := res.sum
	if got.Fetched != want.Fetched || got.Queued != want.Queued || got.Saved != want.Saved ||
		got.Fallbacks != want.Fallbacks || got.Skipped != want.Skipped || got.ParserFailures != 0 {
		t.Fatalf("summary %+v, want totals %+v", got, want)
	}
}

func TestParallelRequestCapIsRunWide(t *testing.T) {
	wa, wb := &wire{}, &wire{}
	baseA, pinA := loopbackFixture(t, hostA, func(string) http.HandlerFunc { return liveSite(t, wa, hymnPages(4)) })
	baseB, pinB := loopbackFixture(t, hostB, func(string) http.HandlerFunc { return liveSite(t, wb, hymnPages(4)) })
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	cfg := liveConfig(hostSource(srcA, baseA, hymnPaths(4)...), hostSource(srcB, baseB, hymnPaths(4)...))
	cfg.MaxRequests = 6
	clock := newClock()
	opt := parallelOpt(clock, pinA, pinB)

	res := awaitRun(t, runLiveAsync(t, s, cfg, opt))
	if res.err != nil || res.sum.Outcome != OutcomeMaxRequests {
		t.Fatalf("first run %+v, %v", res.sum, res.err)
	}
	if counts := requestCounts(t, path); len(counts) != 1 || counts[0] != 6 {
		t.Fatalf("admitted requests per run = %v, want [6]", counts)
	}
	if total := wa.total() + wb.total(); total > 6 {
		t.Fatalf("servers saw %d requests, cap is 6", total)
	}
	// No worker may send after RunLive returned.
	before := wa.total() + wb.total()
	time.Sleep(100 * time.Millisecond)
	if after := wa.total() + wb.total(); after != before {
		t.Fatalf("requests grew from %d to %d after the run returned", before, after)
	}
	// Each host serves the same paths, so counts are per host. A request cut off by the cap may be sent again on resume.
	for _, p := range hymnPaths(4) {
		if wa.count(p) > 1 || wb.count(p) > 1 {
			t.Fatalf("%s fetched more than once in the first run", p)
		}
	}
	markA, markB := wa.total(), wb.total()
	res = awaitRun(t, runLiveAsync(t, s, cfg, opt))
	if res.err != nil || res.sum.Outcome != OutcomeDone {
		t.Fatalf("resumed run %+v, %v", res.sum, res.err)
	}
	if n := len(activeHymns(t, s)); n != 8 {
		t.Fatalf("active hymns = %d, want 8", n)
	}
	for _, p := range hymnPaths(4) {
		if countIn(wa.since(markA), p) > 1 || countIn(wb.since(markB), p) > 1 {
			t.Fatalf("%s fetched more than once within the resumed run", p)
		}
	}
	wantOutcome(t, path, OutcomeMaxRequests, OutcomeDone)
}

func countIn(uris []string, uri string) int {
	n := 0
	for _, u := range uris {
		if u == uri {
			n++
		}
	}
	return n
}

func TestParallelMaxDurationJoinsWorkers(t *testing.T) {
	robots := respond(200, textPlain, "User-agent: *\nCrawl-delay: 3600\n")
	wa, wb := &wire{}, &wire{}
	pagesA, pagesB := hymnPages(2), hymnPages(2)
	pagesA[robotsPath], pagesB[robotsPath] = robots, robots
	baseA, pinA := loopbackFixture(t, hostA, func(string) http.HandlerFunc { return liveSite(t, wa, pagesA) })
	baseB, pinB := loopbackFixture(t, hostB, func(string) http.HandlerFunc { return liveSite(t, wb, pagesB) })
	clock := newClock()
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	cfg := liveConfig(hostSource(srcA, baseA, hymnPaths(2)...), hostSource(srcB, baseB, hymnPaths(2)...))
	cfg.MaxDuration = 30 * time.Second
	res := awaitRun(t, runLiveAsync(t, s, cfg, parallelOpt(clock, pinA, pinB)))
	if res.err != nil || res.sum.Outcome != OutcomeMaxDuration {
		t.Fatalf("summary %+v, %v", res.sum, res.err)
	}
	if hymnCount(hymnPrefix+"1", wa, wb) != 0 || dueCountFor(t, s, srcA, clock.now()) != 2 || dueCountFor(t, s, srcB, clock.now()) != 2 {
		t.Fatalf("hymn requests A=%d B=%d, want none; due URLs must remain", wa.hymnHits(), wb.hymnHits())
	}
	before := wa.total() + wb.total()
	time.Sleep(100 * time.Millisecond)
	if after := wa.total() + wb.total(); after != before {
		t.Fatalf("requests grew from %d to %d after the run returned", before, after)
	}
	wantOutcome(t, path, OutcomeMaxDuration)
}

func TestParallelHostStopLeavesOtherHostRunning(t *testing.T) {
	pagesA := map[string]http.HandlerFunc{
		hymnPrefix + "429": respond(http.StatusTooManyRequests, textHTML, "", "Retry-After", "7200"),
		hymnPrefix + "a2":  respond(200, textHTML, selectedPage),
		hymnPrefix + "a3":  respond(200, textHTML, selectedPage),
	}
	wa, wb := &wire{}, &wire{}
	baseA, pinA := loopbackFixture(t, hostA, func(string) http.HandlerFunc { return liveSite(t, wa, pagesA) })
	baseB, pinB := loopbackFixture(t, hostB, func(string) http.HandlerFunc { return liveSite(t, wb, hymnPages(3)) })
	clock := newClock()
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	cfg := liveConfig(
		hostSource(srcA, baseA, hymnPrefix+"429", hymnPrefix+"a2", hymnPrefix+"a3"),
		hostSource(srcB, baseB, hymnPaths(3)...))
	res := awaitRun(t, runLiveAsync(t, s, cfg, parallelOpt(clock, pinA, pinB)))
	if res.err != nil || res.sum.Outcome != OutcomeSourcesStopped {
		t.Fatalf("summary %+v, %v", res.sum, res.err)
	}
	for _, p := range hymnPaths(3) {
		if wb.count(p) != 1 {
			t.Fatalf("host B fetched %s %d times, want 1", p, wb.count(p))
		}
	}
	if n := len(activeHymns(t, s)); n != 3 {
		t.Fatalf("active hymns = %d, want host B's 3", n)
	}
	if wa.count(hymnPrefix+"a2") != 0 || wa.count(hymnPrefix+"a3") != 0 {
		t.Fatalf("host A requested URLs after its Retry-After: A=%d", wa.total())
	}
	if dueCountFor(t, s, srcA, clock.now()) != 2 {
		t.Fatal("host A's remaining URLs are no longer pending")
	}
	got := urlAt(t, s, baseA+hymnPrefix+"429")
	if got.HTTPStatus != http.StatusTooManyRequests || got.NextFetchAt.Sub(got.LastFetchAt) < 2*time.Hour {
		t.Fatalf("429 outcome = %+v", got)
	}
	wantOutcome(t, path, OutcomeSourcesStopped)
}

func TestFetchOptionsExtraLoopbackValidation(t *testing.T) {
	_, cfg, _, opt := offlineFixture(t, nil)
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	for _, tc := range []struct {
		name string
		pins []netip.AddrPort
	}{
		{"port zero", []netip.AddrPort{netip.MustParseAddrPort(hostA + ":0")}},
		{"not loopback", []netip.AddrPort{netip.MustParseAddrPort("10.0.0.1:8080")}},
		{"invalid zero value", []netip.AddrPort{{}}},
		{"equal to primary loopback", []netip.AddrPort{opt.loopback}},
		{"duplicate", []netip.AddrPort{netip.MustParseAddrPort(hostA + ":9000"), netip.MustParseAddrPort(hostA + ":9000")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opt.extraLoopbacks = tc.pins
			f, err := newFetcherWithOptions(t.Context(), s, "run", cfg, opt)
			if err == nil {
				f.Close()
				t.Fatal("invalid extra pin accepted")
			}
			if err.Error() != invalidPinMsg {
				t.Fatalf("error = %q, want %q", err, invalidPinMsg)
			}
		})
	}
	opt.extraLoopbacks = []netip.AddrPort{}
	f, err := newFetcherWithOptions(t.Context(), s, "run", cfg, opt)
	if err != nil {
		t.Fatalf("empty extra pins rejected: %v", err)
	}
	f.Close()
}

func TestFetchExtraLoopbackPinsOnlyItsExactAddressAndPort(t *testing.T) {
	var pinnedHits, otherHits atomic.Int32
	page := func(counter *atomic.Int32) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			counter.Add(1)
			if r.URL.Path == robotsPath {
				http.NotFound(w, r)
				return
			}
			fixtureHTML(w, "<p>fixture</p>")
		}
	}
	// Unpinned origins are refused at construction, so the other port is reached by redirect.
	baseOther, _ := loopbackFixture(t, hostA, func(string) http.HandlerFunc { return page(&otherHits) })
	baseA, pin := loopbackFixture(t, hostA, func(string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/approved/redirect" {
				http.Redirect(w, r, baseOther+"/approved/ok", http.StatusFound)
				return
			}
			page(&pinnedHits)(w, r)
		}
	})
	cfg := Config{UserAgent: testAgent, Origins: []Origin{{URL: baseA, Paths: []string{"/approved/"}}}}
	f := testFetcher(t, testStore(t, filepath.Join(t.TempDir(), stateFile)), "run", cfg, parallelOpt(newClock(), pin))
	if _, err := fetchHTML(t, f, baseA+"/approved/ok"); err != nil {
		t.Fatalf("pinned address:port rejected: %v", err)
	}
	if _, err := fetchHTML(t, f, baseA+"/approved/redirect"); !errors.Is(err, ErrDestination) {
		t.Fatalf("redirect to same IP, other port: err = %v, want ErrDestination", err)
	}
	if otherHits.Load() != 0 {
		t.Fatalf("unpinned port received %d requests", otherHits.Load())
	}
}
