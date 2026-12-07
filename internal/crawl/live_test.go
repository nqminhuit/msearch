package crawl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"

	"msearch/internal/config"
	"msearch/internal/extract"
	"msearch/internal/sources"
	"msearch/internal/state"
)

const (
	liveSourceID = "fixture"
	liveHash     = "source-v1"
	runHash      = "config-v1"
	hymnPrefix   = "/hymn/"
	listPath     = "/list"
	feedPath     = "/feed.xml"
	robotsPath   = "/robots.txt"
	textHTML     = "text/html; charset=utf-8"
	textPlain    = "text/plain; charset=utf-8"
	atomType     = "application/atom+xml"
	longSpan     = 10 * time.Hour
	shortRun     = 30 * time.Minute // under the 1 h backoff, so the run-end clamp does not apply
	stateFile    = "state.sqlite"
)

// wire records every request the fake site receives, in order.
type wire struct {
	mu   sync.Mutex
	uris []string
}

func (w *wire) record(r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.uris = append(w.uris, r.URL.RequestURI())
}

func (w *wire) count(uri string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, u := range w.uris {
		if u == uri {
			n++
		}
	}
	return n
}

func (w *wire) total() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.uris)
}

func (w *wire) hymnHits() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, u := range w.uris {
		if strings.HasPrefix(u, hymnPrefix) {
			n++
		}
	}
	return n
}

// liveFixture starts a loopback server whose handler may embed its own base URL.
func liveFixture(t *testing.T, build func(base string) http.HandlerFunc) (string, *fetchTestClock, fetchOptions) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	t.Cleanup(srv.Close)
	base := "http://" + srv.Listener.Addr().String()
	srv.Config.Handler = build(base)
	srv.Start()
	clock := &fetchTestClock{time: time.Now().UTC().Truncate(time.Second)}
	opt := fetchOptions{
		loopback: netip.MustParseAddrPort(srv.Listener.Addr().String()),
		now:      clock.now, wait: clock.wait, jitter: func() time.Duration { return 2 * time.Second },
	}
	return base, clock, opt
}

// liveSite serves the named paths and records every request. Unknown paths fail the test,
// except robots.txt, which is missing unless provided.
func liveSite(t *testing.T, w *wire, pages map[string]http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		w.record(r)
		if h, ok := pages[r.URL.RequestURI()]; ok {
			h(rw, r)
			return
		}
		if r.URL.Path != robotsPath {
			t.Errorf("unexpected request: %s", r.URL.RequestURI())
		}
		http.NotFound(rw, r)
	}
}

func respond(status int, contentType, body string, extra ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		for i := 0; i+1 < len(extra); i += 2 {
			w.Header().Set(extra[i], extra[i+1])
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func hymnHTML(title, lyrics string) string {
	return "<!doctype html><html><head><title>" + title + "</title></head><body><h1>" + title +
		"</h1><div>" + lyrics + "</div></body></html>"
}

func atomFeed(base string, paths ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom">`)
	for _, p := range paths {
		fmt.Fprintf(&b, `<entry><title>entry</title><link href="%s%s"/></entry>`, base, p)
	}
	b.WriteString(`</feed>`)
	return b.String()
}

func fixtureSource(base string, seeds ...string) LiveSource {
	return LiveSource{
		ID: liveSourceID, Origin: base, LyricMode: config.LyricModeText, ConfigHash: liveHash,
		Seeds: prefixed(base, seeds...),
		Rules: sources.LinkRules{
			Follow: regexp.MustCompile(`^/list(\?p=\d+)?$`),
			Pages:  regexp.MustCompile("^" + regexp.QuoteMeta(hymnPrefix)),
		},
	}
}

func prefixed(base string, paths ...string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, base+p)
	}
	return out
}

func liveConfig(srcs ...LiveSource) LiveConfig {
	return LiveConfig{UserAgent: testAgent, MaxDuration: longSpan, ConfigHash: runHash, Sources: srcs}
}

func urlAt(t *testing.T, s *state.Store, u string) state.URLState {
	t.Helper()
	got, err := s.ReadURL(t.Context(), u)
	if err != nil {
		t.Fatalf("read %s: %v", u, err)
	}
	return got
}

// wantInterval checks the next fetch is d after the last one, rounded up to a second.
func wantInterval(t *testing.T, u state.URLState, d time.Duration) {
	t.Helper()
	if got := u.NextFetchAt.Sub(u.LastFetchAt); got < d || got > d+time.Second {
		t.Fatalf("%s next fetch %v after last, want %v", u.URL, got, d)
	}
}

func activeHymns(t *testing.T, s *state.Store) map[string]state.ActiveHymn {
	t.Helper()
	hymns, err := s.ReadActiveHymns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]state.ActiveHymn, len(hymns))
	for _, h := range hymns {
		out[h.URL] = h
	}
	return out
}

type runRow struct {
	outcome  string
	failures int64
}

// crawlRuns reads crawl_runs in start order; the state API has no reader for it.
func crawlRuns(t *testing.T, path string) []runRow {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT COALESCE(outcome, ''), extraction_failures FROM crawl_runs ORDER BY started_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []runRow
	for rows.Next() {
		var r runRow
		if err := rows.Scan(&r.outcome, &r.failures); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantOutcome(t *testing.T, path string, want ...string) {
	t.Helper()
	runs := crawlRuns(t, path)
	if len(runs) != len(want) {
		t.Fatalf("crawl_runs = %+v, want outcomes %v", runs, want)
	}
	for i, r := range runs {
		if r.outcome != want[i] {
			t.Fatalf("run %d outcome %q, want %q", i, r.outcome, want[i])
		}
	}
}

func dueCount(t *testing.T, s *state.Store, now time.Time) int {
	t.Helper()
	due, err := s.DueURLs(t.Context(), state.DueQuery{Now: now, SourceID: liveSourceID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return len(due)
}

func TestLiveRobotsSitemapFeedFetchesHymns(t *testing.T) {
	w := &wire{}
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			robotsPath:       respond(200, textPlain, "User-agent: *\nSitemap: "+base+feedPath+"\n"),
			feedPath:         respond(200, atomType, atomFeed(base, hymnPrefix+"1", hymnPrefix+"2", "/about/3")),
			hymnPrefix + "1": respond(200, textHTML, hymnHTML("Bài một", "Lời ca một")),
			hymnPrefix + "2": respond(200, textHTML, hymnHTML("Bài hai", "Lời ca hai")),
		})
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	src := fixtureSource(base)
	src.RobotsSitemaps = true
	sum, err := runLive(t.Context(), s, liveConfig(src), slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if w.count(feedPath) != 1 || w.count(hymnPrefix+"1") != 1 || w.count(hymnPrefix+"2") != 1 || w.count("/about/3") != 0 {
		t.Fatalf("wire: %+v", w.uris)
	}
	hymns := activeHymns(t, s)
	if len(hymns) != 2 {
		t.Fatalf("active hymns = %d, want 2", len(hymns))
	}
	for _, p := range []string{hymnPrefix + "1", hymnPrefix + "2"} {
		h := hymns[base+p]
		if h.Title == "" || !strings.Contains(h.Lyrics, "Lời ca") || h.ParserVersion != extractionVersion(src.Content, src.Exclude, src.Title) {
			t.Fatalf("hymn %s = %+v", p, h)
		}
		wantInterval(t, urlAt(t, s, base+p), 30*24*time.Hour)
	}
	feed := urlAt(t, s, base+feedPath)
	if feed.Status != "active" {
		t.Fatalf("feed status %q", feed.Status)
	}
	wantInterval(t, feed, 24*time.Hour)
	wantOutcome(t, path, OutcomeDone)
}

func TestLiveListingFollowsPagesAndSkipsUnmatched(t *testing.T) {
	w := &wire{}
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			listPath:          respond(200, textHTML, `<a href="/list?p=2">next</a><a href="/hymn/1">one</a><a href="/about">about</a>`),
			listPath + "?p=2": respond(200, textHTML, `<a href="/hymn/2">two</a>`),
			hymnPrefix + "1":  respond(200, textHTML, hymnHTML("Một", "Lời một")),
			hymnPrefix + "2":  respond(200, textHTML, hymnHTML("Hai", "Lời hai")),
		})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	sum, err := runLive(t.Context(), s, liveConfig(fixtureSource(base, listPath)), slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	for _, p := range []string{listPath, listPath + "?p=2", hymnPrefix + "1", hymnPrefix + "2"} {
		if w.count(p) != 1 {
			t.Fatalf("%s requested %d times", p, w.count(p))
		}
	}
	if w.count("/about") != 0 || sum.Skipped != 1 || len(activeHymns(t, s)) != 2 {
		t.Fatalf("skipped=%d wire=%+v", sum.Skipped, w.uris)
	}
}

func TestLiveResumesAfterInterruption(t *testing.T) {
	w := &wire{}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "1": respond(200, textHTML, hymnHTML("Một", "Lời một")),
			hymnPrefix + "2": respond(200, textHTML, hymnHTML("Hai", "Lời hai")),
			hymnPrefix + "3": respond(200, textHTML, hymnHTML("Ba", "Lời ba")),
		})
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	cfg := liveConfig(fixtureSource(base, hymnPrefix+"1", hymnPrefix+"2", hymnPrefix+"3"))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Cancel from the pacing wait after two hymns, so the third is never sent.
	stopping := opt
	stopping.wait = func(c context.Context, d time.Duration) error {
		if w.hymnHits() >= 2 {
			cancel()
		}
		return clock.wait(c, d)
	}
	sum, err := runLive(ctx, s, cfg, logger, stopping)
	if err != nil || sum.Outcome != OutcomeInterrupted {
		t.Fatalf("first run %+v, %v", sum, err)
	}
	sum, err = runLive(t.Context(), s, cfg, logger, opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("second run %+v, %v", sum, err)
	}
	for _, p := range []string{hymnPrefix + "1", hymnPrefix + "2", hymnPrefix + "3"} {
		if w.count(p) != 1 {
			t.Fatalf("%s requested %d times across runs", p, w.count(p))
		}
	}
	if len(activeHymns(t, s)) != 3 {
		t.Fatal("resumed run did not store every hymn")
	}
	wantOutcome(t, path, OutcomeInterrupted, OutcomeDone)
}

func TestLiveRequestCapStopsRun(t *testing.T) {
	w := &wire{}
	pages := map[string]http.HandlerFunc{}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		for i := 1; i <= 5; i++ {
			pages[fmt.Sprintf("%s%d", hymnPrefix, i)] = respond(200, textHTML, hymnHTML("Bài", "Lời"))
		}
		return liveSite(t, w, pages)
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	var seeds []string
	for i := 1; i <= 5; i++ {
		seeds = append(seeds, fmt.Sprintf("%s%d", hymnPrefix, i))
	}
	cfg := liveConfig(fixtureSource(base, seeds...))
	cfg.MaxRequests = 3
	sum, err := runLive(t.Context(), s, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeMaxRequests {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if w.total() != 3 || w.count(robotsPath) != 1 || w.count(hymnPrefix+"2") != 1 || w.count(hymnPrefix+"3") != 0 {
		t.Fatalf("wire: %+v", w.uris)
	}
	if got := dueCount(t, s, clock.now()); got != 3 {
		t.Fatalf("due after cap = %d, want 3", got)
	}
}

func TestLiveNoCacheRobotsIsReusedWithinRun(t *testing.T) {
	w := &wire{}
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			robotsPath:       respond(200, textPlain, "User-agent: *\nAllow: /\n", "Cache-Control", "no-cache"),
			hymnPrefix + "1": respond(200, textHTML, hymnHTML("Một", "Lời một")),
			hymnPrefix + "2": respond(200, textHTML, hymnHTML("Hai", "Lời hai")),
			hymnPrefix + "3": respond(200, textHTML, hymnHTML("Ba", "Lời ba")),
		})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(fixtureSource(base, hymnPrefix+"1", hymnPrefix+"2", hymnPrefix+"3"))
	sum, err := runLive(t.Context(), s, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone || len(activeHymns(t, s)) != 3 {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if w.count(robotsPath) != 1 {
		t.Fatalf("robots requested %d times", w.count(robotsPath))
	}
}

func TestLiveRobotsExpiryRefetchesDuringLongRun(t *testing.T) {
	for _, maxAge := range []string{"60", "3600"} {
		t.Run("max-age="+maxAge, func(t *testing.T) {
			w := &wire{}
			base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
				pages := map[string]http.HandlerFunc{
					robotsPath: respond(200, textPlain, "User-agent: *\nCrawl-delay: 1000\n", "Cache-Control", "max-age="+maxAge),
				}
				for i := 1; i <= 6; i++ {
					pages[fmt.Sprintf("%s%d", hymnPrefix, i)] = respond(200, textHTML, hymnHTML("Bài", "Lời"))
				}
				return liveSite(t, w, pages)
			})
			path := filepath.Join(t.TempDir(), stateFile)
			s := testStore(t, path)
			var seeds []string
			for i := 1; i <= 6; i++ {
				seeds = append(seeds, fmt.Sprintf("%s%d", hymnPrefix, i))
			}
			sum, err := runLive(t.Context(), s, liveConfig(fixtureSource(base, seeds...)), slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
			if err != nil || sum.Outcome != OutcomeDone || len(activeHymns(t, s)) != 6 {
				t.Fatalf("summary %+v, %v", sum, err)
			}
			if w.count(robotsPath) != 2 {
				t.Fatalf("robots requested %d times, want 2", w.count(robotsPath))
			}
		})
	}
}

func TestLiveSpacingDenialHitsRunDeadline(t *testing.T) {
	w := &wire{}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			robotsPath:       respond(200, textPlain, "User-agent: *\nCrawl-delay: 3600\n"),
			hymnPrefix + "1": respond(200, textHTML, hymnHTML("Một", "Lời một")),
		})
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	cfg := liveConfig(fixtureSource(base, hymnPrefix+"1"))
	cfg.MaxDuration = 30 * time.Second
	sum, err := runLive(t.Context(), s, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeMaxDuration {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if w.count(robotsPath) != 1 || w.count(hymnPrefix+"1") != 0 || dueCount(t, s, clock.now()) != 1 {
		t.Fatalf("wire: %+v", w.uris)
	}
	wantOutcome(t, path, OutcomeMaxDuration)
}

func TestLiveMinSpacingFromConfigPacesHymns(t *testing.T) {
	w := &wire{}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "1": respond(200, textHTML, hymnHTML("Một", "Lời một")),
			hymnPrefix + "2": respond(200, textHTML, hymnHTML("Hai", "Lời hai")),
		})
	})
	opt.jitter = func() time.Duration { return 0 }
	cfg := liveConfig(fixtureSource(base, hymnPrefix+"1", hymnPrefix+"2"))
	cfg.MinSpacing = time.Second
	mustRun(t, testStore(t, filepath.Join(t.TempDir(), stateFile)), cfg, opt)
	if w.count(hymnPrefix+"1") != 1 || w.count(hymnPrefix+"2") != 1 {
		t.Fatalf("wire: %+v", w.uris)
	}
	if len(clock.waits) == 0 {
		t.Fatal("no pacing waits recorded")
	}
	for _, d := range clock.waits {
		if d != time.Second {
			t.Fatalf("waits = %v, want every wait 1s", clock.waits)
		}
	}
}

func TestLiveOversizedFeedIsAccepted(t *testing.T) {
	w := &wire{}
	const pad = 3 << 20
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		feed := func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("Content-Type", atomType)
			_, _ = io.WriteString(rw, `<feed xmlns="http://www.w3.org/2005/Atom">`)
			for _, p := range []string{hymnPrefix + "1", hymnPrefix + "2"} {
				fmt.Fprintf(rw, `<entry><link href="%s%s"/><content type="html">`, base, p)
				_, _ = io.CopyN(rw, spaces{}, pad)
				_, _ = io.WriteString(rw, `</content></entry>`)
			}
			_, _ = io.WriteString(rw, `</feed>`)
		}
		return liveSite(t, w, map[string]http.HandlerFunc{
			robotsPath:       respond(200, textPlain, "User-agent: *\nAllow: /\nSitemap: "+base+feedPath+"\n"),
			feedPath:         feed,
			hymnPrefix + "1": respond(200, textHTML, hymnHTML("Một", "Lời một")),
			hymnPrefix + "2": respond(200, textHTML, hymnHTML("Hai", "Lời hai")),
		})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	src := fixtureSource(base)
	src.RobotsSitemaps = true
	sum, err := runLive(t.Context(), s, liveConfig(src), slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone || len(activeHymns(t, s)) != 2 {
		t.Fatalf("summary %+v, %v", sum, err)
	}
}

func TestLiveFeedWithOnlyOffOriginEntriesWarns(t *testing.T) {
	w := &wire{}
	var logs bytes.Buffer
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		host := strings.TrimPrefix(base, "http://")
		feed := atomFeed("", "https://"+host+hymnPrefix+"1", "https://other.invalid"+hymnPrefix+"2")
		return liveSite(t, w, map[string]http.HandlerFunc{
			robotsPath: respond(200, textPlain, "User-agent: *\nAllow: /\nSitemap: "+base+feedPath+"\n"),
			feedPath:   respond(200, atomType, feed),
		})
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	src := fixtureSource(base)
	src.RobotsSitemaps = true
	sum, err := runLive(t.Context(), s, liveConfig(src), slog.New(slog.NewTextHandler(&logs, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if !strings.Contains(logs.String(), "off-origin") || len(activeHymns(t, s)) != 0 {
		t.Fatalf("logs=%s", logs.String())
	}
	feed := urlAt(t, s, base+feedPath)
	if feed.Status != "active" || feed.LastFetchKind != state.FetchSuccess {
		t.Fatalf("feed = %+v", feed)
	}
}

func TestLiveRobotsSitemapOnOtherHostWarns(t *testing.T) {
	w := &wire{}
	var logs bytes.Buffer
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			robotsPath: respond(200, textPlain, "User-agent: *\nAllow: /\nSitemap: https://other.invalid/sitemap.xml\n"),
		})
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	src := fixtureSource(base)
	src.RobotsSitemaps = true
	sum, err := runLive(t.Context(), s, liveConfig(src), slog.New(slog.NewTextHandler(&logs, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if !strings.Contains(logs.String(), "off-origin") || w.total() != 1 {
		t.Fatalf("logs=%s wire=%+v", logs.String(), w.uris)
	}
	if _, err := s.ReadURL(t.Context(), "https://other.invalid/sitemap.xml"); err == nil {
		t.Fatal("off-origin sitemap was queued")
	}
}

func TestLiveSitemapURLsFetchedWithoutRobotsSitemaps(t *testing.T) {
	const (
		sitemapPath = "/sitemap.xml"
		sitemapPage = "/sitemap.xml?page=1"
		xmlType     = "application/xml"
		sitemapNS   = `xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"`
	)
	w := &wire{}
	updated := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			robotsPath: respond(200, textPlain, "User-agent: *\nAllow: /\n"),
			sitemapPath: respond(200, xmlType, `<?xml version="1.0" encoding="UTF-8"?><sitemapindex `+sitemapNS+
				`><sitemap><loc>`+base+sitemapPage+`</loc></sitemap></sitemapindex>`),
			sitemapPage: respond(200, xmlType, `<?xml version="1.0" encoding="UTF-8"?><urlset `+sitemapNS+
				`><url><loc>`+base+hymnPrefix+`1</loc><lastmod>`+updated.Format(time.RFC3339)+`</lastmod></url></urlset>`),
			hymnPrefix + "1": respond(200, textHTML, hymnHTML("Bài một", "Lời ca một")),
		})
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	src := fixtureSource(base)
	src.SitemapURLs = prefixed(base, sitemapPath)
	sum := mustRun(t, s, liveConfig(src), opt)
	if sum.Saved != 1 {
		t.Fatalf("saved = %d, want 1", sum.Saved)
	}
	var got []string
	for _, uri := range w.since(0) {
		if uri != robotsPath {
			got = append(got, uri)
		}
	}
	if want := []string{sitemapPath, sitemapPage, hymnPrefix + "1"}; !slices.Equal(got, want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	if h := urlAt(t, s, base+hymnPrefix+"1"); !h.ListedUpdatedAt.Equal(updated) {
		t.Fatalf("listed updated = %v, want %v", h.ListedUpdatedAt, updated)
	}
	wantOutcome(t, path, OutcomeDone)
}

func TestLiveSitemapURLOutsideScopeIsSkipped(t *testing.T) {
	const outside = "https://other.invalid/sitemap.xml"
	w := &wire{}
	var logs bytes.Buffer
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "1": respond(200, textHTML, hymnHTML("Một", "Lời một")),
		})
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	src := fixtureSource(base, hymnPrefix+"1")
	src.SitemapURLs = []string{outside}
	sum, err := runLive(t.Context(), s, liveConfig(src), slog.New(slog.NewTextHandler(&logs, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if !strings.Contains(logs.String(), "sitemap URL is outside the source scope") {
		t.Fatalf("logs = %s; want out-of-scope warning", logs.String())
	}
	if _, err := s.ReadURL(t.Context(), outside); err == nil {
		t.Fatal("out-of-scope sitemap URL was queued")
	}
	if w.count(hymnPrefix+"1") != 1 || w.hymnHits() != 1 {
		t.Fatalf("wire: %+v", w.uris)
	}
	wantOutcome(t, path, OutcomeDone)
}

func TestLiveRedirectedHymnIsStoredAtFinalURL(t *testing.T) {
	w := &wire{}
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "1":     respond(http.StatusMovedPermanently, textHTML, "", "Location", hymnPrefix+"1-new"),
			hymnPrefix + "1-new": respond(200, textHTML, hymnHTML("Mới", "Lời mới")),
		})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	sum, err := runLive(t.Context(), s, liveConfig(fixtureSource(base, hymnPrefix+"1")), slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	hymns := activeHymns(t, s)
	if _, ok := hymns[base+hymnPrefix+"1-new"]; !ok || len(hymns) != 1 {
		t.Fatalf("hymns = %+v", hymns)
	}
	orig := urlAt(t, s, base+hymnPrefix+"1")
	if orig.LastFetchKind != state.FetchFailure || orig.HTTPStatus != 0 {
		t.Fatalf("original = %+v", orig)
	}
	wantInterval(t, orig, 30*24*time.Hour)
}

func TestLiveRejectedRedirectBacksOffInsteadOfDenial(t *testing.T) {
	w := &wire{}
	const sorry = "https://www.google.com/sorry/index?continue=x&q=y"
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "1": respond(http.StatusFound, textHTML, "", "Location", sorry),
		})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(fixtureSource(base, hymnPrefix+"1"))
	cfg.MaxDuration = shortRun
	mustRun(t, s, cfg, opt)
	if n := len(activeHymns(t, s)); n != 0 {
		t.Fatalf("rejected redirect stored %d hymns", n)
	}
	got := urlAt(t, s, base+hymnPrefix+"1")
	if got.Status != "pending" || got.LastFetchKind != state.FetchFailure || got.HTTPStatus != http.StatusFound || got.FailureCount != 1 {
		t.Fatalf("rejected redirect outcome = %+v", got)
	}
	wantInterval(t, got, time.Hour)
}

const botChallengeURL = "https://www.google.com/sorry/index?continue=x&q=y"

// botChallengeSite answers the k-th hymn request (1-based, in arrival order) with a bot challenge when challenged(k) holds.
func botChallengeSite(t *testing.T, w *wire, paths []string, challenged func(k int) bool) http.HandlerFunc {
	var calls atomic.Int32
	pages := make(map[string]http.HandlerFunc, len(paths))
	for _, p := range paths {
		pages[p] = func(rw http.ResponseWriter, r *http.Request) {
			if challenged(int(calls.Add(1))) {
				respond(http.StatusFound, textHTML, "", "Location", botChallengeURL)(rw, r)
				return
			}
			respond(http.StatusOK, textHTML, hymnHTML("Bài", "Lời ca"))(rw, r)
		}
	}
	return liveSite(t, w, pages)
}

// botChallengeConfig lifts the default 20 requests per host per run, which robots.txt also counts against,
// so the challenge threshold is reachable.
func botChallengeConfig(src LiveSource) LiveConfig {
	cfg := liveConfig(src)
	cfg.MaxRequests = 100
	return cfg
}

// challengedCount counts paths whose last fetch was a rejected redirect, as a bot challenge is recorded.
func challengedCount(t *testing.T, s *state.Store, base string, paths []string) int {
	t.Helper()
	n := 0
	for _, p := range paths {
		if got := urlAt(t, s, base+p); got.LastFetchKind == state.FetchFailure && got.HTTPStatus == http.StatusFound {
			n++
		}
	}
	return n
}

func TestLiveBotChallengesStopSourceForRun(t *testing.T) {
	w := &wire{}
	paths := hymnPaths(30)
	challenged := func(int) bool { return true }
	base, _, opt := liveFixture(t, func(string) http.HandlerFunc {
		return botChallengeSite(t, w, paths, challenged)
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	cfg := botChallengeConfig(fixtureSource(base, paths...))
	cfg.MaxDuration = shortRun
	sum, err := runLive(t.Context(), s, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeSourcesStopped {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	fetched := 0
	for _, p := range paths {
		if !urlAt(t, s, base+p).LastFetchAt.IsZero() {
			fetched++
		}
	}
	if fetched != 20 || w.hymnHits() != 20 || challengedCount(t, s, base, paths) != 20 {
		t.Fatalf("fetched %d, wire hits %d, challenged %d; want 20 each", fetched, w.hymnHits(), challengedCount(t, s, base, paths))
	}
	wantOutcome(t, path, OutcomeSourcesStopped)
}

func TestLiveMinorityBotChallengesKeepCrawling(t *testing.T) {
	w := &wire{}
	paths := hymnPaths(50)
	challenged := func(k int) bool { return k%5 == 1 || k%5 == 2 }
	base, _, opt := liveFixture(t, func(string) http.HandlerFunc {
		return botChallengeSite(t, w, paths, challenged)
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := botChallengeConfig(fixtureSource(base, paths...))
	mustRun(t, s, cfg, opt)
	if w.hymnHits() != 50 || challengedCount(t, s, base, paths) != 20 || len(activeHymns(t, s)) != 30 {
		t.Fatalf("hymn hits %d, challenged %d, active %d; want 50, 20, 30",
			w.hymnHits(), challengedCount(t, s, base, paths), len(activeHymns(t, s)))
	}
}

func TestLiveBotChallengesBelowThresholdKeepCrawling(t *testing.T) {
	w := &wire{}
	paths := hymnPaths(25)
	challenged := func(k int) bool { return k <= 19 }
	base, _, opt := liveFixture(t, func(string) http.HandlerFunc {
		return botChallengeSite(t, w, paths, challenged)
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := botChallengeConfig(fixtureSource(base, paths...))
	mustRun(t, s, cfg, opt)
	if w.hymnHits() != 25 || challengedCount(t, s, base, paths) != 19 || len(activeHymns(t, s)) != 6 {
		t.Fatalf("hymn hits %d, challenged %d, active %d; want 25, 19, 6",
			w.hymnHits(), challengedCount(t, s, base, paths), len(activeHymns(t, s)))
	}
}

func TestLiveMissingContentSelectorFallsBackWithWarning(t *testing.T) {
	w := &wire{}
	var logs bytes.Buffer
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "1": respond(200, textHTML, "<html><head><title>Bai</title></head><body><p>Lời ca dự phòng</p></body></html>"),
		})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	src := fixtureSource(base, hymnPrefix+"1")
	src.Content = []config.Selector{{Kind: config.SelectID, Name: "lyrics"}}
	sum, err := runLive(t.Context(), s, liveConfig(src), slog.New(slog.NewTextHandler(&logs, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone || sum.Fallbacks != 1 {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if !strings.Contains(logs.String(), "template drift") {
		t.Fatalf("no drift warning: %s", logs.String())
	}
	if h := activeHymns(t, s)[base+hymnPrefix+"1"]; !strings.Contains(h.Lyrics, "Lời ca dự phòng") {
		t.Fatalf("fallback text = %q", h.Lyrics)
	}
}

func TestLiveDecodesCharsetWithoutMojibake(t *testing.T) {
	const title = "Đê áô ùư ơ"
	enc, err := charmap.Windows1258.NewEncoder().Bytes([]byte(title))
	if err != nil {
		t.Fatal(err)
	}
	ascii := strings.Repeat("a ", 600)
	w := &wire{}
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		legacy := []byte("<html><head><title>")
		legacy = append(legacy, enc...)
		legacy = append(legacy, []byte("</title></head><body><h1>")...)
		legacy = append(legacy, enc...)
		legacy = append(legacy, []byte("</h1><div>x</div></body></html>")...)
		utf8Body := "<html><head><title>Bai</title></head><body><h1>Bai</h1><div>" + ascii + "Đê ô</div></body></html>"
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "1": respond(200, "text/html; charset=windows-1258", string(legacy)),
			hymnPrefix + "2": respond(200, "text/html", utf8Body),
		})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	sum, err := runLive(t.Context(), s, liveConfig(fixtureSource(base, hymnPrefix+"1", hymnPrefix+"2")), slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	hymns := activeHymns(t, s)
	if got := hymns[base+hymnPrefix+"1"].Title; got != title {
		t.Fatalf("windows-1258 title = %q, want %q", got, title)
	}
	if got := hymns[base+hymnPrefix+"2"].Lyrics; !strings.Contains(got, "Đê ô") {
		t.Fatalf("UTF-8 page lost text: %q", got)
	}
}

func TestLiveUnparseablePageRecordsFailureAndContinues(t *testing.T) {
	w := &wire{}
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "1": respond(200, textHTML, "<html><body><p>không có tiêu đề</p></body></html>"),
			hymnPrefix + "2": respond(200, textHTML, hymnHTML("Hai", "Lời hai")),
		})
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	sum, err := runLive(t.Context(), s, liveConfig(fixtureSource(base, hymnPrefix+"1", hymnPrefix+"2")), slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone || sum.ParserFailures != 1 {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if got := urlAt(t, s, base+hymnPrefix+"1"); got.LastFetchKind != state.FetchParserFailure {
		t.Fatalf("parser failure not recorded: %+v", got)
	}
	if _, ok := activeHymns(t, s)[base+hymnPrefix+"2"]; !ok {
		t.Fatal("run did not continue to the next URL")
	}
	runs := crawlRuns(t, path)
	if len(runs) != 1 || runs[0].failures != 1 {
		t.Fatalf("crawl_runs = %+v", runs)
	}
}

func TestLiveHTTPErrorStatusesAreRecorded(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		kind     state.FetchKind
		interval time.Duration
	}{
		{"not found", http.StatusNotFound, state.FetchMissing, 7 * 24 * time.Hour},
		{"server error", http.StatusInternalServerError, state.FetchFailure, time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &wire{}
			base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
				return liveSite(t, w, map[string]http.HandlerFunc{
					hymnPrefix + "1": respond(tc.status, textHTML, "error"),
				})
			})
			s := testStore(t, filepath.Join(t.TempDir(), stateFile))
			cfg := liveConfig(fixtureSource(base, hymnPrefix+"1"))
			cfg.MaxDuration = shortRun
			sum, err := runLive(t.Context(), s, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
			if err != nil || sum.Outcome != OutcomeDone {
				t.Fatalf("summary %+v, %v", sum, err)
			}
			got := urlAt(t, s, base+hymnPrefix+"1")
			if got.LastFetchKind != tc.kind || got.HTTPStatus != tc.status {
				t.Fatalf("outcome = %+v", got)
			}
			wantInterval(t, got, tc.interval)
		})
	}
}

func TestLiveRateLimitPausesHostAndStops(t *testing.T) {
	w := &wire{}
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "429":   respond(http.StatusTooManyRequests, textHTML, "", "Retry-After", "7200"),
			hymnPrefix + "after": respond(200, textHTML, hymnHTML("Sau", "Lời sau")),
		})
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	sum, err := runLive(t.Context(), s, liveConfig(fixtureSource(base, hymnPrefix+"429", hymnPrefix+"after")), slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeSourcesStopped {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if w.count(hymnPrefix+"after") != 0 {
		t.Fatal("host was requested after Retry-After")
	}
	got := urlAt(t, s, base+hymnPrefix+"429")
	if got.HTTPStatus != http.StatusTooManyRequests || got.NextFetchAt.Sub(got.LastFetchAt) < 2*time.Hour {
		t.Fatalf("429 outcome = %+v", got)
	}
	wantOutcome(t, path, OutcomeSourcesStopped)
}

func TestLiveRobotsDisallowedURLIsNotRequested(t *testing.T) {
	w := &wire{}
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			robotsPath:             respond(200, textPlain, "User-agent: *\nDisallow: /hymn/blocked\n"),
			hymnPrefix + "blocked": respond(200, textHTML, hymnHTML("Chặn", "Lời chặn")),
		})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	sum, err := runLive(t.Context(), s, liveConfig(fixtureSource(base, hymnPrefix+"blocked")), slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if w.count(hymnPrefix+"blocked") != 0 {
		t.Fatal("disallowed page was requested")
	}
	got := urlAt(t, s, base+hymnPrefix+"blocked")
	if got.LastFetchKind != state.FetchFailure || got.HTTPStatus != 0 {
		t.Fatalf("denied outcome = %+v", got)
	}
	wantInterval(t, got, 30*24*time.Hour)
}

// hijackClose drops the connection without a response.
func hijackClose(w http.ResponseWriter, _ *http.Request) {
	if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
		_ = conn.Close()
	}
}

func TestLiveUnreachableSourceStopsAfterThreeFailures(t *testing.T) {
	w := &wire{}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "1": hijackClose,
			hymnPrefix + "2": hijackClose,
			hymnPrefix + "3": hijackClose,
			hymnPrefix + "4": hijackClose,
		})
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	seeds := []string{hymnPrefix + "1", hymnPrefix + "2", hymnPrefix + "3", hymnPrefix + "4"}
	cfg := liveConfig(fixtureSource(base, seeds...))
	cfg.MaxDuration = shortRun
	sum, err := runLive(t.Context(), s, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeSourcesStopped {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	for _, p := range seeds[:3] {
		got := urlAt(t, s, base+p)
		if got.LastFetchKind != state.FetchFailure || got.HTTPStatus != 0 {
			t.Fatalf("%s outcome = %+v", p, got)
		}
		wantInterval(t, got, time.Hour)
	}
	if !urlAt(t, s, base+seeds[3]).LastFetchAt.IsZero() || dueCount(t, s, clock.now()) != 1 {
		t.Fatal("fourth page should remain due after the source stopped")
	}
	wantOutcome(t, path, OutcomeSourcesStopped)
}

func TestLiveProvenanceMismatchStopsBeforeRequests(t *testing.T) {
	w := &wire{}
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, nil)
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	ctx := t.Context()
	if err := s.UpsertSource(ctx, state.Source{ID: liveSourceID, Origin: "https://old.invalid", LyricMode: config.LyricModeText, Enabled: true, ConfigHash: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertHymn(ctx, state.Hymn{SourceID: liveSourceID, URL: "https://old.invalid" + hymnPrefix + "1",
		Title: "Cũ", Lyrics: "Lời cũ", Language: "vi", ParserVersion: "fixture-v0"}); err != nil {
		t.Fatal(err)
	}
	_, err := runLive(ctx, s, liveConfig(fixtureSource(base, hymnPrefix+"1")), slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err == nil || !strings.Contains(err.Error(), "new -state") {
		t.Fatalf("error = %v", err)
	}
	if w.total() != 0 {
		t.Fatalf("requests made despite provenance mismatch: %+v", w.uris)
	}
}

func TestLiveDiscoveredPageAlreadyQueuedAsListingIsSkipped(t *testing.T) {
	w := &wire{}
	var logs bytes.Buffer
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			robotsPath:       respond(200, textPlain, "User-agent: *\nAllow: /\nSitemap: "+base+feedPath+"\n"),
			feedPath:         respond(200, atomType, atomFeed(base, hymnPrefix+"1", hymnPrefix+"2")),
			hymnPrefix + "1": respond(200, textHTML, hymnHTML("Một", "Lời một")),
			hymnPrefix + "2": respond(200, textHTML, hymnHTML("Hai", "Lời hai")),
		})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	if err := s.UpsertSource(t.Context(), state.Source{ID: liveSourceID, Origin: base, LyricMode: config.LyricModeText, Enabled: true, ConfigHash: liveHash}); err != nil {
		t.Fatal(err)
	}
	// Not due, so the pre-queued listing is never fetched; only the feed's discovery is under test.
	if _, err := s.QueueURL(t.Context(), state.URLSeed{SourceID: liveSourceID, URL: base + hymnPrefix + "1",
		Kind: state.URLKindListing, DiscoveredAt: clock.now(), NextFetchAt: clock.now().Add(30 * 24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	src := fixtureSource(base)
	src.RobotsSitemaps = true
	sum, err := runLive(t.Context(), s, liveConfig(src), slog.New(slog.NewTextHandler(&logs, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone || sum.Skipped != 1 {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	if w.count(hymnPrefix+"1") != 0 || urlAt(t, s, base+hymnPrefix+"1").Kind != state.URLKindListing {
		t.Fatalf("conflicting URL changed: wire=%+v", w.uris)
	}
	if _, ok := activeHymns(t, s)[base+hymnPrefix+"2"]; !ok {
		t.Fatal("run did not continue after the conflict")
	}
}

func TestFetcherCapsFromConfig(t *testing.T) {
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	scope := []Origin{{URL: "https://fixture.invalid", Paths: []string{"/"}}}
	for _, tc := range []struct {
		name                       string
		maxRequests                int64
		perRun, perHost, perHostDy int64
	}{
		{"explicit", 500, 500, 500, 500},
		{"defaults", 0, 60, 20, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := NewFetcher(t.Context(), s, "caps", Config{UserAgent: testAgent, Origins: scope, MaxRequests: tc.maxRequests})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(f.Close)
			// Admission limits are the private view of these caps; the public effect is the admitted count.
			if got := *f.opt.limits; got.PerRun != tc.perRun || got.PerHostPerRun != tc.perHost || got.PerHostPerDay != tc.perHostDy {
				t.Fatalf("limits = %+v", got)
			}
		})
	}
	for _, cfg := range []Config{
		{UserAgent: testAgent, Origins: scope, MaxRequests: -1},
		{UserAgent: testAgent, Origins: scope, MaxDuration: -time.Second},
	} {
		if _, err := NewFetcher(t.Context(), s, "caps", cfg); err == nil {
			t.Fatalf("negative cap accepted: %+v", cfg)
		}
	}
}

// A transient 500 in a long run must not be denied for 30 d, nor retried inside the run.
func TestLiveTransientFailureInLongRunRecovers(t *testing.T) {
	w := &wire{}
	var hits atomic.Int32
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		pages := map[string]http.HandlerFunc{
			robotsPath: respond(200, textPlain, "User-agent: *\nCrawl-delay: 1000\n"),
			hymnPrefix + "a": func(rw http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					respond(http.StatusInternalServerError, textHTML, "try later")(rw, r)
					return
				}
				respond(200, textHTML, hymnHTML("Lại", "Lời lại"))(rw, r)
			},
		}
		for i := 1; i <= 6; i++ {
			pages[fmt.Sprintf("%s%d", hymnPrefix, i)] = respond(200, textHTML, hymnHTML("Bài", "Lời"))
		}
		return liveSite(t, w, pages)
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	seeds := []string{hymnPrefix + "a"}
	for i := 1; i <= 6; i++ {
		seeds = append(seeds, fmt.Sprintf("%s%d", hymnPrefix, i))
	}
	cfg := liveConfig(fixtureSource(base, seeds...))
	cfg.MaxDuration = 24 * time.Hour
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	start := clock.now()
	sum, err := runLive(t.Context(), s, cfg, logger, opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("first run %+v, %v", sum, err)
	}
	if w.count(hymnPrefix+"a") != 1 {
		t.Fatalf("A requested %d times in run 1, want 1", w.count(hymnPrefix+"a"))
	}
	a := urlAt(t, s, base+hymnPrefix+"a")
	if a.NextFetchAt.Before(start.Add(24*time.Hour)) || !a.NextFetchAt.Before(start.Add(48*time.Hour)) {
		t.Fatalf("A next fetch %v, want about start+24h (%v), not the 30 d denial", a.NextFetchAt, start.Add(24*time.Hour))
	}

	clock.time = a.NextFetchAt.Add(time.Second)
	sum, err = runLive(t.Context(), s, cfg, logger, opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("second run %+v, %v", sum, err)
	}
	if w.count(hymnPrefix+"a") != 2 {
		t.Fatalf("A requested %d times across runs, want 2", w.count(hymnPrefix+"a"))
	}
	if _, ok := activeHymns(t, s)[base+hymnPrefix+"a"]; !ok {
		t.Fatal("A was not stored on recovery")
	}
}

const (
	lastModHeader = "Mon, 01 Jan 2024 00:00:00 GMT"
	etagV1        = `"v1"`
	revisitGap    = 31 * 24 * time.Hour // past the 30 d hymn revisit
)

// hymnPage serves one hymn with optional validators. It answers 304 to a matching
// If-None-Match unless changed is set, and records the headers of every request.
type hymnPage struct {
	title, etag, lastMod string
	changed, missing     atomic.Bool
	mu                   sync.Mutex
	hdrs                 []http.Header
}

func (p *hymnPage) serve(rw http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.hdrs = append(p.hdrs, r.Header.Clone())
	p.mu.Unlock()
	if p.missing.Load() {
		http.NotFound(rw, r)
		return
	}
	if p.etag != "" {
		rw.Header().Set("ETag", p.etag)
	}
	if p.lastMod != "" {
		rw.Header().Set("Last-Modified", p.lastMod)
	}
	if !p.changed.Load() && p.etag != "" && r.Header.Get("If-None-Match") == p.etag {
		rw.WriteHeader(http.StatusNotModified)
		return
	}
	respond(http.StatusOK, textHTML, hymnHTML(p.title, "Lời ca"))(rw, r)
}

func (p *hymnPage) requests() []http.Header {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]http.Header(nil), p.hdrs...)
}

// feedSwitch serves a feed whose status and body the test changes between runs.
type feedSwitch struct {
	mu     sync.Mutex
	status int
	body   string
}

func (f *feedSwitch) set(status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.body = status, body
}

func (f *feedSwitch) serve(rw http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	status, body := f.status, f.body
	f.mu.Unlock()
	respond(status, atomType, body)(rw, r)
}

// updatedAtomFeed is an Atom feed whose entries all carry the given updated time.
func updatedAtomFeed(base string, updated time.Time, paths ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom">`)
	for _, p := range paths {
		fmt.Fprintf(&b, `<entry><title>entry</title><link href="%s%s"/><updated>%s</updated></entry>`,
			base, p, updated.UTC().Format(time.RFC3339))
	}
	b.WriteString(`</feed>`)
	return b.String()
}

// feedHymnPages serves robots.txt listing the feed, the feed, and one hymn page.
func feedHymnPages(base string, feed *feedSwitch, page *hymnPage) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		robotsPath:       respond(200, textPlain, "User-agent: *\nSitemap: "+base+feedPath+"\n"),
		feedPath:         feed.serve,
		hymnPrefix + "1": page.serve,
	}
}

func feedSource(base string) LiveSource {
	src := fixtureSource(base)
	src.RobotsSitemaps = true
	return src
}

// mustRun runs the crawl and fails unless it finishes its queue.
func mustRun(t *testing.T, s *state.Store, cfg LiveConfig, opt fetchOptions) LiveSummary {
	t.Helper()
	sum, err := runLive(t.Context(), s, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeDone {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	return sum
}

// wantNextFrom checks the next fetch is d after base, allowing for pacing drift.
func wantNextFrom(t *testing.T, u state.URLState, base time.Time, d time.Duration) {
	t.Helper()
	if got := u.NextFetchAt.Sub(base); got < d || got > d+time.Minute {
		t.Fatalf("%s next fetch %v after base, want %v", u.URL, got, d)
	}
}

// since returns the requests received after the first n.
func (w *wire) since(n int) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.uris[n:]...)
}

func TestLiveHymnRevalidatesWith304(t *testing.T) {
	w := &wire{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{hymnPrefix + "1": page.serve})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(fixtureSource(base, hymnPrefix+"1"))
	mustRun(t, s, cfg, opt)

	clock.time = clock.now().Add(revisitGap)
	sum := mustRun(t, s, cfg, opt)
	if sum.NotModified != 1 || sum.Saved != 0 || w.count(hymnPrefix+"1") != 2 {
		t.Fatalf("summary %+v, wire %+v", sum, w.uris)
	}
	reqs := page.requests()
	if len(reqs) != 2 {
		t.Fatalf("hymn requests = %d, want 2", len(reqs))
	}
	if got := reqs[1].Get("If-None-Match"); got != etagV1 {
		t.Fatalf("If-None-Match = %q, want %q", got, etagV1)
	}
	if got := reqs[1].Get("If-Modified-Since"); got != lastModHeader {
		t.Fatalf("If-Modified-Since = %q, want %q", got, lastModHeader)
	}
	if h, ok := activeHymns(t, s)[base+hymnPrefix+"1"]; !ok || h.Title != "Bài một" {
		t.Fatalf("hymn after 304 = %+v, active %v", h, ok)
	}
	u := urlAt(t, s, base+hymnPrefix+"1")
	if u.LastFetchKind != state.FetchNotModified {
		t.Fatalf("last fetch kind %q, want not-modified", u.LastFetchKind)
	}
	wantInterval(t, u, hymnRevisit)
}

func TestLiveHymnWithoutValidatorsSendsNoConditionalHeaders(t *testing.T) {
	w := &wire{}
	page := &hymnPage{title: "Bài một"}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{hymnPrefix + "1": page.serve})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(fixtureSource(base, hymnPrefix+"1"))
	mustRun(t, s, cfg, opt)

	clock.time = clock.now().Add(revisitGap)
	sum := mustRun(t, s, cfg, opt)
	reqs := page.requests()
	if sum.Saved != 1 || len(reqs) != 2 {
		t.Fatalf("summary %+v, hymn requests %d", sum, len(reqs))
	}
	for _, h := range []string{"If-None-Match", "If-Modified-Since"} {
		if got := reqs[1].Get(h); got != "" {
			t.Fatalf("%s = %q on re-fetch without stored validators", h, got)
		}
	}
}

func TestLiveChangedSelectorsForceReextraction(t *testing.T) {
	w := &wire{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{hymnPrefix + "1": page.serve})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	mustRun(t, s, liveConfig(fixtureSource(base, hymnPrefix+"1")), opt)

	src := fixtureSource(base, hymnPrefix+"1")
	src.Content = []config.Selector{{Kind: config.SelectTag, Name: "div"}}
	clock.time = clock.now().Add(revisitGap)
	sum := mustRun(t, s, liveConfig(src), opt)
	reqs := page.requests()
	if len(reqs) != 2 {
		t.Fatalf("hymn requests = %d, want 2", len(reqs))
	}
	for _, h := range []string{"If-None-Match", "If-Modified-Since"} {
		if got := reqs[1].Get(h); got != "" {
			t.Fatalf("%s = %q after selector change, want none", h, got)
		}
	}
	if sum.Saved != 1 || sum.NotModified != 0 {
		t.Fatalf("summary %+v, want the hymn re-saved", sum)
	}
	h := activeHymns(t, s)[base+hymnPrefix+"1"]
	if h.ParserVersion != extractionVersion(src.Content, src.Exclude, src.Title) || h.ParserVersion == extractionVersion(nil, nil, nil) {
		t.Fatalf("parser version %q after selector change", h.ParserVersion)
	}
}

func TestLiveTitleRulesForceReextraction(t *testing.T) {
	w := &wire{}
	page := &hymnPage{title: "Sheet <strong>Bài một</strong> PDF", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{hymnPrefix + "1": page.serve})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	mustRun(t, s, liveConfig(fixtureSource(base, hymnPrefix+"1")), opt)

	src := fixtureSource(base, hymnPrefix+"1")
	src.Title = []config.SelectorPath{mustTitlePath(t, "h1 strong")}
	clock.time = clock.now().Add(revisitGap)
	sum := mustRun(t, s, liveConfig(src), opt)
	reqs := page.requests()
	if len(reqs) != 2 {
		t.Fatalf("hymn requests = %d, want 2", len(reqs))
	}
	for _, h := range []string{"If-None-Match", "If-Modified-Since"} {
		if got := reqs[1].Get(h); got != "" {
			t.Fatalf("%s = %q after title rule added, want none", h, got)
		}
	}
	if sum.Saved != 1 || sum.NotModified != 0 {
		t.Fatalf("summary %+v, want the hymn re-saved", sum)
	}
	h := activeHymns(t, s)[base+hymnPrefix+"1"]
	if h.Title != "Bài một" {
		t.Fatalf("title = %q after title rule added, want %q", h.Title, "Bài một")
	}
	if h.ParserVersion != extractionVersion(src.Content, src.Exclude, src.Title) {
		t.Fatalf("parser version %q after title rule added", h.ParserVersion)
	}
}

func TestExtractionVersionPinsTitleRules(t *testing.T) {
	content := []config.Selector{{Kind: config.SelectTag, Name: "div"}}
	exclude := []config.Selector{{Kind: config.SelectClass, Name: "share"}}
	sum := sha256.Sum256([]byte(fmt.Sprint(content, "|", exclude)))
	want := extract.Version + "+" + hex.EncodeToString(sum[:])[:12]
	if got := extractionVersion(content, exclude, nil); got != want {
		t.Fatalf("extractionVersion without title = %q; want %q", got, want)
	}
	if got := extractionVersion(content, exclude, []config.SelectorPath{mustTitlePath(t, "h1 strong")}); got == want {
		t.Fatalf("extractionVersion with title = %q; want it to differ from %q", got, want)
	}
}

func mustTitlePath(t *testing.T, s string) config.SelectorPath {
	t.Helper()
	p, err := config.ParseSelectorPath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLiveFeedHintSkipsUnchangedHymn(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(feedSource(base))
	mustRun(t, s, cfg, opt)
	before := urlAt(t, s, base+hymnPrefix+"1")
	if before.ListedUpdatedAt.IsZero() {
		t.Fatal("feed hint was not stored on the hymn")
	}

	clock.time = clock.now().Add(revisitGap)
	start := clock.now()
	sum := mustRun(t, s, cfg, opt)
	if sum.Unchanged != 1 || sum.NotModified != 0 || w.count(hymnPrefix+"1") != 1 {
		t.Fatalf("summary %+v, wire %+v", sum, w.uris)
	}
	after := urlAt(t, s, base+hymnPrefix+"1")
	if !after.LastSuccessAt.Equal(before.LastSuccessAt) || !after.LastFetchAt.Equal(before.LastFetchAt) ||
		after.LastFetchKind != before.LastFetchKind {
		t.Fatalf("skip recorded a fetch: before %+v, after %+v", before, after)
	}
	wantNextFrom(t, after, start, hymnRevisit)
}

func TestLiveNewerFeedHintRefetchesHymn(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(feedSource(base))
	mustRun(t, s, cfg, opt)

	clock.time = clock.now().Add(revisitGap)
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
	page.changed.Store(true)
	sum := mustRun(t, s, cfg, opt)
	if sum.Unchanged != 0 || sum.Saved != 1 || sum.Advanced != 0 || w.count(hymnPrefix+"1") != 2 {
		t.Fatalf("summary %+v, wire %+v", sum, w.uris)
	}
	if reqs := page.requests(); len(reqs) != 2 || reqs[1].Get("If-None-Match") != etagV1 {
		t.Fatalf("re-fetch was not conditional: %+v", reqs)
	}
}

func TestLiveStaleFeedHintRevalidatesHymn(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(feedSource(base))
	mustRun(t, s, cfg, opt)

	clock.time = clock.now().Add(revisitGap)
	feed.set(http.StatusInternalServerError, "try later")
	sum := mustRun(t, s, cfg, opt)
	if sum.Unchanged != 0 || sum.NotModified != 1 || w.count(hymnPrefix+"1") != 2 {
		t.Fatalf("summary %+v, wire %+v", sum, w.uris)
	}
	if reqs := page.requests(); len(reqs) != 2 || reqs[1].Get("If-None-Match") != etagV1 {
		t.Fatalf("stale hint did not send a conditional GET: %+v", reqs)
	}
}

func TestLiveFutureFeedHintIsIgnored(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một"}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(2*time.Hour), hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	mustRun(t, s, liveConfig(feedSource(base)), opt)

	u := urlAt(t, s, base+hymnPrefix+"1")
	if !u.ListedUpdatedAt.IsZero() || !u.ListedSeenAt.IsZero() {
		t.Fatalf("future hint stored: updated %v, seen %v", u.ListedUpdatedAt, u.ListedSeenAt)
	}
}

func TestLiveFeedIsRequestedBeforeDueHymn(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một"}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(feedSource(base))
	// The cap stops run 1 after robots.txt and the feed, leaving the hymn due with an earlier schedule than the feed.
	cfg.MaxRequests = 2
	sum, err := runLive(t.Context(), s, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil || sum.Outcome != OutcomeMaxRequests || w.count(hymnPrefix+"1") != 0 {
		t.Fatalf("first run %+v, %v, wire %+v", sum, err, w.uris)
	}

	clock.time = clock.now().Add(revisitGap)
	n := w.total()
	mustRun(t, s, liveConfig(feedSource(base)), opt)
	order := w.since(n)
	fi, hi := slices.Index(order, feedPath), slices.Index(order, hymnPrefix+"1")
	if fi < 0 || hi < 0 || fi > hi {
		t.Fatalf("request order %v, want the feed before the hymn", order)
	}
}

func TestLiveMissingHymnIsNotSkipped(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	updated := clock.now().Add(-time.Hour)
	feed.set(http.StatusOK, updatedAtomFeed(base, updated, hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(feedSource(base))
	mustRun(t, s, cfg, opt)

	// The feed fails, so the hint goes stale and the hymn is revalidated; the page is gone.
	clock.time = clock.now().Add(revisitGap)
	feed.set(http.StatusInternalServerError, "try later")
	page.missing.Store(true)
	mustRun(t, s, cfg, opt)
	if got := urlAt(t, s, base+hymnPrefix+"1").LastFetchKind; got != state.FetchMissing {
		t.Fatalf("second run fetch kind %q, want missing", got)
	}

	// The feed is fresh and not newer than the last success, but the last fetch was missing.
	clock.time = clock.now().Add(8 * 24 * time.Hour)
	feed.set(http.StatusOK, updatedAtomFeed(base, updated, hymnPrefix+"1"))
	page.missing.Store(false)
	page.changed.Store(true)
	sum := mustRun(t, s, cfg, opt)
	if sum.Unchanged != 0 || sum.Saved != 1 || w.count(hymnPrefix+"1") != 3 {
		t.Fatalf("summary %+v, wire %+v", sum, w.uris)
	}
	if _, ok := activeHymns(t, s)[base+hymnPrefix+"1"]; !ok {
		t.Fatal("recovered hymn was not stored")
	}
}

func TestLiveChangedSelectorsOverrideFeedHint(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	mustRun(t, s, liveConfig(feedSource(base)), opt)

	src := feedSource(base)
	src.Content = []config.Selector{{Kind: config.SelectTag, Name: "div"}}
	clock.time = clock.now().Add(revisitGap)
	sum := mustRun(t, s, liveConfig(src), opt)
	if sum.Unchanged != 0 || sum.Saved != 1 || w.count(hymnPrefix+"1") != 2 {
		t.Fatalf("summary %+v, wire %+v", sum, w.uris)
	}
	reqs := page.requests()
	if len(reqs) != 2 {
		t.Fatalf("hymn requests = %d, want 2", len(reqs))
	}
	for _, h := range []string{"If-None-Match", "If-Modified-Since"} {
		if got := reqs[1].Get(h); got != "" {
			t.Fatalf("%s = %q after selector change, want none", h, got)
		}
	}
	h := activeHymns(t, s)[base+hymnPrefix+"1"]
	if h.ParserVersion != extractionVersion(src.Content, src.Exclude, src.Title) {
		t.Fatalf("parser version %q after selector change", h.ParserVersion)
	}
}

func TestLiveOldSuccessRevalidatesDespiteHint(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(feedSource(base))
	mustRun(t, s, cfg, opt)

	// The hint is fresh and unchanged, but the last success is older than maxSkipAge.
	clock.time = clock.now().Add(maxSkipAge + time.Hour)
	sum := mustRun(t, s, cfg, opt)
	if sum.Unchanged != 0 || sum.NotModified != 1 || w.count(hymnPrefix+"1") != 2 {
		t.Fatalf("summary %+v, wire %+v", sum, w.uris)
	}
	if reqs := page.requests(); len(reqs) != 2 || reqs[1].Get("If-None-Match") != etagV1 {
		t.Fatalf("old success was not revalidated conditionally: %+v", reqs)
	}
}

// pullGap is past the 24 h feed revisit and well short of the 30 d hymn revisit.
const pullGap = 2 * 24 * time.Hour

func TestLiveNewerFeedHintPullsRevisitForward(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(feedSource(base))
	mustRun(t, s, cfg, opt)

	clock.time = clock.now().Add(pullGap)
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
	page.changed.Store(true)
	start := clock.now()
	sum := mustRun(t, s, cfg, opt)
	if sum.Advanced != 1 || sum.Saved != 1 || w.count(hymnPrefix+"1") != 2 {
		t.Fatalf("summary %+v, wire %+v", sum, w.uris)
	}
	if reqs := page.requests(); len(reqs) != 2 || reqs[1].Get("If-None-Match") != etagV1 {
		t.Fatalf("pulled re-fetch was not conditional: %+v", reqs)
	}
	wantNextFrom(t, urlAt(t, s, base+hymnPrefix+"1"), start, hymnRevisit)
}

func TestLiveOlderFeedHintKeepsRevisit(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(feedSource(base))
	mustRun(t, s, cfg, opt)
	before := urlAt(t, s, base+hymnPrefix+"1")

	clock.time = clock.now().Add(pullGap)
	sum := mustRun(t, s, cfg, opt)
	if sum.Advanced != 0 || w.count(hymnPrefix+"1") != 1 {
		t.Fatalf("summary %+v, wire %+v", sum, w.uris)
	}
	after := urlAt(t, s, base+hymnPrefix+"1")
	if !after.NextFetchAt.Equal(before.NextFetchAt) {
		t.Fatalf("next fetch moved from %v to %v for an old hint", before.NextFetchAt, after.NextFetchAt)
	}
}

func TestLiveNewerFeedHintSkipsUnsuccessfulHymn(t *testing.T) {
	cases := []struct {
		name    string
		missing bool                                   // run 1 answers 404
		record  func(now time.Time) state.FetchOutcome // applied after run 1, nil for none
	}{
		{name: "never succeeded", missing: true},
		{name: "failure after success", record: func(now time.Time) state.FetchOutcome {
			return state.FetchOutcome{Kind: state.FetchFailure, HTTPStatus: http.StatusInternalServerError,
				FetchedAt: now, NextFetchAt: now.Add(5 * 24 * time.Hour)}
		}},
		{name: "missing after success", record: func(now time.Time) state.FetchOutcome {
			return state.FetchOutcome{Kind: state.FetchMissing, HTTPStatus: http.StatusNotFound,
				FetchedAt: now, NextFetchAt: now.Add(missingRevisit)}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := &wire{}
			feed := &feedSwitch{}
			page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
			base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
				return liveSite(t, w, feedHymnPages(base, feed, page))
			})
			feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
			s := testStore(t, filepath.Join(t.TempDir(), stateFile))
			cfg := liveConfig(feedSource(base))
			page.missing.Store(tc.missing)
			mustRun(t, s, cfg, opt)
			if tc.record != nil {
				id := urlAt(t, s, base+hymnPrefix+"1").ID
				if err := s.RecordFetch(t.Context(), id, tc.record(clock.now())); err != nil {
					t.Fatal(err)
				}
			}
			before := urlAt(t, s, base+hymnPrefix+"1")
			requests := w.count(hymnPrefix + "1")

			page.missing.Store(false)
			clock.time = clock.now().Add(pullGap)
			feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
			sum := mustRun(t, s, cfg, opt)
			if sum.Advanced != 0 || w.count(hymnPrefix+"1") != requests {
				t.Fatalf("summary %+v, wire %+v", sum, w.uris)
			}
			after := urlAt(t, s, base+hymnPrefix+"1")
			if !after.NextFetchAt.Equal(before.NextFetchAt) {
				t.Fatalf("next fetch moved from %v to %v", before.NextFetchAt, after.NextFetchAt)
			}
		})
	}
}

func TestLiveHintAfterSameRunFetchDoesNotRepeatHymn(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	pages := map[string]*hymnPage{
		"1": {title: "Bài một", etag: etagV1, lastMod: lastModHeader},
		"2": {title: "Bài hai"},
		"3": {title: "Bài ba"},
	}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		handlers := feedHymnPages(base, feed, pages["1"])
		handlers[hymnPrefix+"2"] = pages["2"].serve
		handlers[hymnPrefix+"3"] = pages["3"].serve
		return liveSite(t, w, handlers)
	})
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour),
		hymnPrefix+"1", hymnPrefix+"2", hymnPrefix+"3"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(feedSource(base))
	mustRun(t, s, cfg, opt)

	// Hymns are due before the feed, and the feed becomes due after the first hymn's pacing wait.
	now := clock.now().Add(pullGap)
	clock.time = now
	for _, p := range []string{hymnPrefix + "1", hymnPrefix + "2", hymnPrefix + "3"} {
		if err := s.DeferURL(t.Context(), urlAt(t, s, base+p).ID, now.Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeferURL(t.Context(), urlAt(t, s, base+feedPath).ID, now.Add(6*time.Second)); err != nil {
		t.Fatal(err)
	}
	feed.set(http.StatusOK, updatedAtomFeed(base, now.Add(30*time.Minute),
		hymnPrefix+"1", hymnPrefix+"2", hymnPrefix+"3"))
	pages["1"].changed.Store(true)

	n := w.total()
	sum := mustRun(t, s, cfg, opt)
	order := w.since(n)
	hi, fi := slices.Index(order, hymnPrefix+"1"), slices.Index(order, feedPath)
	if hi < 0 || fi < 0 || hi > fi {
		t.Fatalf("request order %v, want hymn 1 before the feed", order)
	}
	hymnOneRequests := 0
	for _, uri := range order {
		if uri == hymnPrefix+"1" {
			hymnOneRequests++
		}
	}
	if hymnOneRequests != 1 || sum.Advanced != 0 {
		t.Fatalf("summary %+v, hymn 1 requested %d times in run 2, order %v", sum, hymnOneRequests, order)
	}
	h := urlAt(t, s, base+hymnPrefix+"1")
	if h.FailureCount != 0 || h.LastFetchKind != state.FetchSuccess {
		t.Fatalf("hymn 1 after run 2: failures %d, kind %q", h.FailureCount, h.LastFetchKind)
	}
}

func TestLiveFutureFeedHintPullsAtMostOnce(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(30*time.Minute), hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(feedSource(base))
	mustRun(t, s, cfg, opt)

	clock.time = clock.now().Add(pullGap)
	sum := mustRun(t, s, cfg, opt)
	if sum.Advanced != 1 || w.count(hymnPrefix+"1") != 2 {
		t.Fatalf("run 2 summary %+v, wire %+v", sum, w.uris)
	}
	if reqs := page.requests(); len(reqs) != 2 || reqs[1].Get("If-None-Match") != etagV1 {
		t.Fatalf("pulled re-fetch was not conditional: %+v", reqs)
	}
	afterRun2 := urlAt(t, s, base+hymnPrefix+"1")

	clock.time = clock.now().Add(pullGap)
	sum = mustRun(t, s, cfg, opt)
	if sum.Advanced != 0 || w.count(hymnPrefix+"1") != 2 {
		t.Fatalf("run 3 summary %+v, wire %+v", sum, w.uris)
	}
	if after := urlAt(t, s, base+hymnPrefix+"1"); !after.NextFetchAt.Equal(afterRun2.NextFetchAt) {
		t.Fatalf("next fetch moved from %v to %v in run 3", afterRun2.NextFetchAt, after.NextFetchAt)
	}
}

// selectorGap is well inside the 30 d hymn revisit, so only a selector change makes a hymn due.
const selectorGap = 2 * 24 * time.Hour

func TestLiveSelectorChangeMakesStoredHymnsDueAtOnce(t *testing.T) {
	w := &wire{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{hymnPrefix + "1": page.serve})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	mustRun(t, s, liveConfig(fixtureSource(base, hymnPrefix+"1")), opt)

	src := fixtureSource(base, hymnPrefix+"1")
	src.Content = []config.Selector{{Kind: config.SelectTag, Name: "div"}}
	clock.time = clock.now().Add(selectorGap)
	runAt := clock.now()
	sum := mustRun(t, s, liveConfig(src), opt)
	reqs := page.requests()
	if len(reqs) != 2 || w.count(hymnPrefix+"1") != 2 {
		t.Fatalf("hymn requests = %d, wire %+v; want 2", len(reqs), w.uris)
	}
	for _, h := range []string{"If-None-Match", "If-Modified-Since"} {
		if got := reqs[1].Get(h); got != "" {
			t.Fatalf("%s = %q after selector change, want none", h, got)
		}
	}
	if sum.Outdated != 1 || sum.Saved != 1 {
		t.Fatalf("summary %+v, want one outdated hymn re-saved", sum)
	}
	url := base + hymnPrefix + "1"
	if h := activeHymns(t, s)[url]; h.ParserVersion != extractionVersion(src.Content, src.Exclude, src.Title) {
		t.Fatalf("parser version %q after selector change", h.ParserVersion)
	}
	wantNextFrom(t, urlAt(t, s, url), runAt, hymnRevisit)

	// Run 3 with the same selectors: the re-saved hymn is already current, so nothing moves.
	clock.time = clock.now().Add(selectorGap)
	sum = mustRun(t, s, liveConfig(src), opt)
	if sum.Outdated != 0 || w.count(hymnPrefix+"1") != 2 {
		t.Fatalf("third run summary %+v, wire %+v; want no outdated hymns and no new request", sum, w.uris)
	}
	wantNextFrom(t, urlAt(t, s, url), runAt, hymnRevisit)
}

func TestLiveTitleRuleChangeMakesStoredHymnsDueAtOnce(t *testing.T) {
	w := &wire{}
	page := &hymnPage{title: "Sheet <strong>Bài một</strong> PDF", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{hymnPrefix + "1": page.serve})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	mustRun(t, s, liveConfig(fixtureSource(base, hymnPrefix+"1")), opt)

	src := fixtureSource(base, hymnPrefix+"1")
	src.Title = []config.SelectorPath{mustTitlePath(t, "h1 strong")}
	clock.time = clock.now().Add(selectorGap)
	sum := mustRun(t, s, liveConfig(src), opt)
	if reqs := page.requests(); len(reqs) != 2 || sum.Outdated != 1 {
		t.Fatalf("hymn requests = %d, summary %+v; want 2 requests and one outdated hymn", len(reqs), sum)
	}
	if h := activeHymns(t, s)[base+hymnPrefix+"1"]; h.Title != "Bài một" {
		t.Fatalf("title = %q after title rule added, want %q", h.Title, "Bài một")
	}
}

func TestLiveUnchangedSelectorsLeaveHymnScheduled(t *testing.T) {
	w := &wire{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{hymnPrefix + "1": page.serve})
	})
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	cfg := liveConfig(fixtureSource(base, hymnPrefix+"1"))
	mustRun(t, s, cfg, opt)

	clock.time = clock.now().Add(selectorGap)
	sum := mustRun(t, s, cfg, opt)
	if n := len(page.requests()); n != 1 || sum.Outdated != 0 {
		t.Fatalf("hymn requests = %d, summary %+v; want 1 request and no outdated hymns", n, sum)
	}
}

func TestLiveSelectorChangeOverridesFreshFeedHint(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	page := &hymnPage{title: "Bài một", etag: etagV1, lastMod: lastModHeader}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, feedHymnPages(base, feed, page))
	})
	// The hint predates the run-1 fetch, so only the selector change can refetch the hymn.
	feed.set(http.StatusOK, updatedAtomFeed(base, clock.now().Add(-time.Hour), hymnPrefix+"1"))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	mustRun(t, s, liveConfig(feedSource(base)), opt)

	src := feedSource(base)
	src.Content = []config.Selector{{Kind: config.SelectTag, Name: "div"}}
	clock.time = clock.now().Add(selectorGap)
	sum := mustRun(t, s, liveConfig(src), opt)
	if sum.Unchanged != 0 || sum.Outdated != 1 || w.count(hymnPrefix+"1") != 2 {
		t.Fatalf("summary %+v, wire %+v; want the hymn refetched once as outdated", sum, w.uris)
	}
	if reqs := page.requests(); len(reqs) != 2 || reqs[1].Get("If-None-Match") != "" {
		t.Fatalf("hymn requests after selector change = %d, want an unconditional second request", len(reqs))
	}
}

func TestLiveSelectorChangeResumesAfterCap(t *testing.T) {
	w := &wire{}
	base, clock, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "1": respond(200, textHTML, hymnHTML("Một", "Lời một")),
			hymnPrefix + "2": respond(200, textHTML, hymnHTML("Hai", "Lời hai")),
			hymnPrefix + "3": respond(200, textHTML, hymnHTML("Ba", "Lời ba")),
		})
	})
	path := filepath.Join(t.TempDir(), stateFile)
	s := testStore(t, path)
	seeds := []string{hymnPrefix + "1", hymnPrefix + "2", hymnPrefix + "3"}
	mustRun(t, s, liveConfig(fixtureSource(base, seeds...)), opt)

	src := fixtureSource(base, seeds...)
	src.Content = []config.Selector{{Kind: config.SelectTag, Name: "div"}}
	cfg := liveConfig(src)
	// The robots fetch may or may not count toward the cap, so 2 leaves one or two hymns refetched.
	cfg.MaxRequests = 2
	clock.time = clock.now().Add(selectorGap)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sum, err := runLive(t.Context(), s, cfg, logger, opt)
	if err != nil || sum.Outcome != OutcomeMaxRequests {
		t.Fatalf("second run %+v, %v; want max-requests", sum, err)
	}
	if sum.Outdated != 3 {
		t.Fatalf("outdated = %d after capped run, want 3", sum.Outdated)
	}
	refetched, pending := 0, 0
	for _, p := range seeds {
		url := base + p
		u := urlAt(t, s, url)
		switch w.count(p) {
		case 1:
			pending++
			if u.NextFetchAt.After(clock.now()) || activeHymns(t, s)[url].ParserVersion != extractionVersion(nil, nil, nil) {
				t.Fatalf("%s not refetched should stay due with the old version: next %v", url, u.NextFetchAt)
			}
		case 2:
			refetched++
			if h := activeHymns(t, s)[url]; h.ParserVersion != extractionVersion(src.Content, src.Exclude, src.Title) {
				t.Fatalf("%s refetched with parser version %q", url, h.ParserVersion)
			}
		default:
			t.Fatalf("%s requested %d times in capped run", url, w.count(p))
		}
	}
	if refetched < 1 || pending < 1 {
		t.Fatalf("capped run refetched %d and left %d pending; want both at least 1", refetched, pending)
	}

	sum = mustRun(t, s, liveConfig(src), opt)
	if sum.Outdated != 0 {
		t.Fatalf("resumed run outdated = %d, want 0", sum.Outdated)
	}
	for _, p := range seeds {
		if n := w.count(p); n != 2 {
			t.Fatalf("%s requested %d times over three runs, want 2", p, n)
		}
	}
	wantOutcome(t, path, OutcomeDone, OutcomeMaxRequests, OutcomeDone)
}

// hymnPaths returns the paths of hymns 1 to n.
func hymnPaths(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d", hymnPrefix, i+1)
	}
	return out
}

// capFixture serves robots.txt listing the feed, the feed and hymns 1 to n; the test sets the feed body.
func capFixture(t *testing.T, w *wire, feed *feedSwitch, n int) (string, *fetchTestClock, fetchOptions) {
	return liveFixture(t, func(base string) http.HandlerFunc {
		pages := map[string]http.HandlerFunc{
			robotsPath: respond(200, textPlain, "User-agent: *\nSitemap: "+base+feedPath+"\n"),
			feedPath:   feed.serve,
		}
		for _, p := range hymnPaths(n) {
			pages[p] = respond(200, textHTML, hymnHTML("Bài", "Lời ca"))
		}
		return liveSite(t, w, pages)
	})
}

func TestLiveMaxPagesCapsNewHymns(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	base, clock, opt := capFixture(t, w, feed, 4)
	paths := hymnPaths(4)
	feed.set(200, updatedAtomFeed(base, clock.now().Add(-24*time.Hour), paths...))
	src := feedSource(base)
	src.MaxPages = 2
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	sum := mustRun(t, s, liveConfig(src), opt)
	if sum.Capped != 2 {
		t.Fatalf("capped = %d, want 2", sum.Capped)
	}
	for i, p := range paths {
		want := 0
		if i < 2 {
			want = 1
		}
		if n := w.count(p); n != want {
			t.Fatalf("%s requested %d times, want %d", p, n, want)
		}
	}
	if len(activeHymns(t, s)) != 2 {
		t.Fatalf("active hymns = %d, want 2", len(activeHymns(t, s)))
	}
	if _, err := s.ReadURL(t.Context(), base+paths[2]); err == nil {
		t.Fatalf("capped hymn %s was queued", paths[2])
	}

	// Known hymns are not new, so the cap does not block them; a newer listed update refetches them.
	clock.time = clock.now().Add(selectorGap)
	feed.set(200, updatedAtomFeed(base, clock.now().Add(-time.Minute), paths...))
	sum = mustRun(t, s, liveConfig(src), opt)
	if sum.Capped != 2 {
		t.Fatalf("capped on second run = %d, want 2", sum.Capped)
	}
	if w.count(paths[0]) != 2 || w.count(paths[1]) != 2 {
		t.Fatalf("known hymns requested %d and %d times, want 2 each", w.count(paths[0]), w.count(paths[1]))
	}
	if w.count(paths[2]) != 0 || w.count(paths[3]) != 0 {
		t.Fatalf("capped hymns requested on second run: %+v", w.uris)
	}
}

func TestLiveMaxPagesZeroQueuesEveryHymn(t *testing.T) {
	w := &wire{}
	feed := &feedSwitch{}
	base, clock, opt := capFixture(t, w, feed, 4)
	paths := hymnPaths(4)
	feed.set(200, updatedAtomFeed(base, clock.now().Add(-24*time.Hour), paths...))
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	sum := mustRun(t, s, liveConfig(feedSource(base)), opt)
	if sum.Capped != 0 || len(activeHymns(t, s)) != 4 {
		t.Fatalf("capped = %d, active hymns = %d; want 0 and 4", sum.Capped, len(activeHymns(t, s)))
	}
	for _, p := range paths {
		if n := w.count(p); n != 1 {
			t.Fatalf("%s requested %d times, want 1", p, n)
		}
	}
}

func TestSourceVersionWithoutAssetRulesMatchesExtractionVersion(t *testing.T) {
	content := []config.Selector{{Kind: config.SelectTag, Name: "div"}}
	exclude := []config.Selector{{Kind: config.SelectClass, Name: "share"}}
	title := []config.SelectorPath{mustTitlePath(t, "h1 strong")}
	src := LiveSource{Content: content, Exclude: exclude, Title: title}
	if got, want := sourceVersion(src), extractionVersion(content, exclude, title); got != want {
		t.Fatalf("sourceVersion = %q; want extractionVersion %q", got, want)
	}
}

func TestSourceVersionTracksAssetRulesAndHosts(t *testing.T) {
	content := []config.Selector{{Kind: config.SelectTag, Name: "div"}}
	rule := func(pattern string) config.AssetRule {
		return config.AssetRule{Type: config.AssetTypeImage, Tag: "img", URL: regexp.MustCompile(pattern)}
	}
	base := LiveSource{Content: content}
	withRule := base
	withRule.Assets = []config.AssetRule{rule(`^https://a\.example/`)}
	withHost := withRule
	withHost.AssetHosts = []string{"https://h1.example"}
	withTwoHosts := withRule
	withTwoHosts.AssetHosts = []string{"https://h1.example", "https://h2.example"}
	cases := []struct {
		name string
		src  LiveSource
	}{
		{"no rules", base},
		{"added rule", withRule},
		{"changed regexp", func() LiveSource {
			s := base
			s.Assets = []config.AssetRule{rule(`^https://b\.example/`)}
			return s
		}()},
		{"added host", withHost},
		{"added second host", withTwoHosts},
	}
	seen := map[string]string{}
	for _, tc := range cases {
		v := sourceVersion(tc.src)
		if again := sourceVersion(tc.src); again != v {
			t.Fatalf("%s: sourceVersion not stable: %q then %q", tc.name, v, again)
		}
		for name, other := range seen {
			if other == v {
				t.Fatalf("%s and %s share version %q; want distinct", tc.name, name, v)
			}
		}
		seen[tc.name] = v
	}
}

func TestLiveStoresOnlyHTTPSAllowlistedAssets(t *testing.T) {
	const assetHost = "https://sheets.example"
	page := `<!doctype html><html><head><title>Mẫu</title></head><body><h1>Bài Mẫu</h1><div>` +
		`<p>Lời ca</p>` +
		`<img src="` + assetHost + `/p/1-0.jpg" alt="Trang 1">` +
		`<img src="/p/2-0.jpg" alt="Trang 2">` +
		`</div></body></html>`
	w := &wire{}
	base, _, opt := liveFixture(t, func(base string) http.HandlerFunc {
		return liveSite(t, w, map[string]http.HandlerFunc{
			hymnPrefix + "1": respond(200, textHTML, page),
		})
	})
	src := fixtureSource(base, hymnPrefix+"1")
	src.AssetHosts = []string{assetHost}
	src.Assets = []config.AssetRule{{Type: config.AssetTypeImage, Tag: "img", URL: regexp.MustCompile(`^https://sheets\.example/p/`)}}
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	mustRun(t, s, liveConfig(src), opt)

	hymn, ok := activeHymns(t, s)[base+hymnPrefix+"1"]
	if !ok {
		t.Fatal("hymn not stored")
	}
	wantAssets := []state.Asset{{URL: assetHost + "/p/1-0.jpg", Label: "Trang 1", Type: config.AssetTypeImage}}
	if !reflect.DeepEqual(hymn.Assets, wantAssets) {
		t.Fatalf("assets = %+v; want %+v (the relative http asset must be dropped)", hymn.Assets, wantAssets)
	}
	if !reflect.DeepEqual(hymn.AssetHosts, []string{assetHost}) {
		t.Fatalf("asset hosts = %q; want [%s]", hymn.AssetHosts, assetHost)
	}
}

const nextDueOrigin = "https://nextdue.invalid"

// nextDueRun registers srcs in s and returns a liveRun over them with the clock fixed at now.
func nextDueRun(t *testing.T, s *state.Store, now time.Time, srcs ...LiveSource) *liveRun {
	t.Helper()
	r := &liveRun{store: s, now: func() time.Time { return now }}
	for _, src := range srcs {
		err := s.UpsertSource(t.Context(), state.Source{ID: src.ID, Origin: src.Origin, LyricMode: src.LyricMode,
			Enabled: true, ConfigHash: src.ConfigHash})
		if err != nil {
			t.Fatal(err)
		}
		r.sources = append(r.sources, &liveSource{LiveSource: src})
	}
	return r
}

func wantNextDue(t *testing.T, r *liveRun, src *liveSource, want string) {
	t.Helper()
	u, err := r.nextDueFor(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	if u == nil || u.URL != want {
		t.Fatalf("nextDueFor = %+v, want %s", u, want)
	}
}

func enqueueURL(t *testing.T, s *state.Store, seed state.URLSeed) {
	t.Helper()
	if _, err := s.QueueURL(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
}

// fetchedHymn stores a successful hymn fetch for url under source.
func fetchedHymn(t *testing.T, s *state.Store, source, url string, fetched, next time.Time) {
	t.Helper()
	h := state.Hymn{SourceID: source, URL: url, Title: "Bài", Lyrics: "Lời", Language: "vi", ParserVersion: "test-v1"}
	out := state.FetchOutcome{Kind: state.FetchSuccess, FetchedAt: fetched, NextFetchAt: next, HTTPStatus: 200}
	if err := s.SaveHymnFetch(t.Context(), h, out); err != nil {
		t.Fatal(err)
	}
}

func TestNextDueFetchesNeverFetchedBeforeRevisit(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	r := nextDueRun(t, s, now, fixtureSource(nextDueOrigin))
	revisit := nextDueOrigin + hymnPrefix + "1"
	never := nextDueOrigin + hymnPrefix + "2"
	fetchedHymn(t, s, liveSourceID, revisit, now.Add(-49*time.Hour), now.Add(-48*time.Hour))
	enqueueURL(t, s, state.URLSeed{SourceID: liveSourceID, URL: never, Kind: state.URLKindHymn,
		DiscoveredAt: now, NextFetchAt: now.Add(-time.Hour)})
	wantNextDue(t, r, r.sources[0], never)

	fetchedHymn(t, s, liveSourceID, never, now, now.Add(24*time.Hour))
	wantNextDue(t, r, r.sources[0], revisit)

	sitemap := nextDueOrigin + "/sitemap.xml"
	enqueueURL(t, s, state.URLSeed{SourceID: liveSourceID, URL: sitemap, Kind: state.URLKindSitemap,
		DiscoveredAt: now, NextFetchAt: now.Add(-30 * time.Minute)})
	wantNextDue(t, r, r.sources[0], sitemap)
}

// Each source's nextDueFor sees only its own queue; skipping stopped sources is work's job.
func TestNextDueIsIndependentPerSource(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	const xOrigin, yOrigin = "https://x-nextdue.invalid", "https://y-nextdue.invalid"
	s := testStore(t, filepath.Join(t.TempDir(), stateFile))
	x := LiveSource{ID: "x", Origin: xOrigin, LyricMode: config.LyricModeText, ConfigHash: liveHash}
	y := LiveSource{ID: "y", Origin: yOrigin, LyricMode: config.LyricModeText, ConfigHash: liveHash}
	r := nextDueRun(t, s, now, x, y)
	revisit := xOrigin + hymnPrefix + "1"
	never := yOrigin + hymnPrefix + "1"
	fetchedHymn(t, s, "x", revisit, now.Add(-49*time.Hour), now.Add(-48*time.Hour))
	enqueueURL(t, s, state.URLSeed{SourceID: "y", URL: never, Kind: state.URLKindHymn,
		DiscoveredAt: now, NextFetchAt: now.Add(-time.Hour)})
	wantNextDue(t, r, r.sources[0], revisit)
	wantNextDue(t, r, r.sources[1], never)
}
