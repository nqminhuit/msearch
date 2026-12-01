package crawl

import (
	"bytes"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"msearch/internal/config"
	"msearch/internal/state"
)

func TestLoopbackCrawlResumes(t *testing.T) {
	const (
		sourceID = "paper-fixture"
		otherID  = "same-host-fixture"
		v1       = "fixture-v1"
		v2       = "fixture-v2"
		path     = "/approved/hymn?edition=1"
		moved    = "/approved/hymn?edition=2"
		denied   = "/approved/hymn?edition=3"
		etag     = `"paper-one"`
		newETag  = `"paper-two"`
		modified = "Wed, 21 Oct 2015 07:28:00 GMT"
		opening  = "Mo dau giay tim"
		lyrics   = "Loi hat may giay"
		asset    = "/asset/score-paper-star.pdf"
		title    = "Đèn Sao Giấy"
		body     = `<h1>` + title + `</h1><p>` + opening + `</p><p>` + lyrics + `</p><a href="` + asset + `">score</a>`
	)
	start := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	var hits, pageHits atomic.Int32
	checkConditional := func(r *http.Request, tag, date string) {
		t.Helper()
		if r.Header.Get("If-None-Match") != tag || r.Header.Get("If-Modified-Since") != date {
			t.Errorf("%s: wrong conditional headers: %v; want %q, %q", r.URL, r.Header, tag, date)
		}
	}
	srv, cfg, clock, opt := offlineFixture(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Date", start.Format(http.TimeFormat))
		switch r.URL.RequestURI() {
		case "/robots.txt":
			fixtureRobots(w, "User-agent: *\nDisallow: "+denied+"\n")
		case moved:
			checkConditional(r, "", "")
			w.Header().Set("ETag", `"different-page"`)
			fixtureHTML(w, "<h1>Trang Giấy Khác</h1>")
		case path:
			switch n := pageHits.Add(1); n {
			case 1, 5:
				checkConditional(r, "", "") // Initial fetch or a new parser version.
				tag := etag
				if n == 5 {
					tag = newETag
				}
				w.Header().Set("ETag", tag)
				w.Header().Set("Last-Modified", modified)
				fixtureHTML(w, body)
			case 2:
				checkConditional(r, etag, modified)
				w.WriteHeader(http.StatusNotModified)
			case 3:
				checkConditional(r, etag, modified)
				w.Header().Set("ETag", `"broken-layout"`)
				w.Header().Set("Last-Modified", "Thu, 22 Oct 2015 07:28:00 GMT")
				fixtureHTML(w, "<p>No title here</p>")
			case 4:
				checkConditional(r, etag, modified)
				w.Header().Set("Retry-After", "300")
				w.WriteHeader(http.StatusTooManyRequests)
			case 6, 7:
				checkConditional(r, newETag, modified)
				where := moved
				if n == 7 {
					where = denied
				}
				http.Redirect(w, r, where, http.StatusFound)
			default:
				t.Errorf("unexpected page request #%d", n)
			}
		default:
			t.Errorf("unexpected request: %s", r.URL)
		}
	})
	clock.time = start
	ctx := t.Context()
	filename := filepath.Join(t.TempDir(), "state.sqlite")
	page, other := srv.URL+path, srv.URL+"/approved/other"
	brokenLayout := errors.New("fixture layout drift")
	parsed := 0
	parse := func(b []byte) (state.Hymn, error) {
		parsed++
		if string(b) != body {
			return state.Hymn{}, brokenLayout
		}
		// Deliberately let the stub hand all fields to state: the persisted
		// metadata-only mode must exclude these even for a careless parser.
		return state.Hymn{Title: title, Composer: "Mực Xanh", Categories: []string{"Giả Lập"},
			OpeningLine: opening, Lyrics: lyrics, Assets: []state.Asset{{URL: srv.URL + asset, Type: "score"}}}, nil
	}

	var s *state.Store
	var f *Fetcher
	closeRun := func() {
		t.Helper()
		f.Close()
		if err := s.FinishRun(ctx, f.runID, state.RunFinish{FinishedAt: opt.now(), Outcome: "fixture-complete"}); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	openRun := func(id string, at time.Time) {
		t.Helper()
		if s != nil {
			closeRun()
		}
		clock.time = at
		s = testStore(t, filename)
		f = testFetcher(t, s, id, cfg, opt)
	}
	seed := func(id, target string, due time.Time) {
		t.Helper()
		if err := s.UpsertSource(ctx, state.Source{
			ID: id, Origin: srv.URL, Enabled: true, ConfigHash: "fixture", LyricMode: config.LyricModeMetadataOnly,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.QueueURL(ctx, state.URLSeed{SourceID: id, URL: target, Kind: state.URLKindHymn,
			DiscoveredAt: opt.now(), NextFetchAt: due}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(target string) state.URLState {
		t.Helper()
		u, err := s.ReadURL(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	check := func(id, version string, want state.FetchKind, wantErr error) {
		t.Helper()
		if got, err := f.revisitOne(ctx, id, version, parse); got != want || !errors.Is(err, wantErr) {
			t.Fatalf("run %s: revisit = %q, %v; want %q, %v", f.runID, got, err, want, wantErr)
		}
	}
	checkOutcome := func(u state.URLState, kind state.FetchKind, status int, next time.Time, failures int64) {
		t.Helper()
		if u.LastFetchKind != kind || u.HTTPStatus != status || !u.LastFetchAt.Equal(opt.now()) ||
			!u.NextFetchAt.Equal(next) || u.FailureCount != failures {
			t.Fatalf("run %s: wrong fetch history: %+v; want %s, HTTP %d, next %v, %d failures", f.runID, u, kind, status, next, failures)
		}
	}
	checkRepresentation := func(u state.URLState, hash, tag, version string, succeeded time.Time) {
		t.Helper()
		if u.Status != "active" || u.ContentHash != hash || u.ETag != tag || u.LastModified != modified ||
			u.ParserVersion != version || !u.LastSuccessAt.Equal(succeeded) {
			t.Fatalf("run %s: wrong representation: %+v", f.runID, u)
		}
	}
	readMetadata := func() state.ActiveHymn {
		t.Helper()
		h, err := s.ReadActiveHymns(ctx)
		if err != nil || len(h) != 1 || h[0].LyricMode != config.LyricModeMetadataOnly || h[0].SourceID != sourceID ||
			h[0].URL != page || h[0].Title != title || h[0].Composer != "Mực Xanh" || len(h[0].Categories) != 1 ||
			h[0].Categories[0] != "Giả Lập" || h[0].OpeningLine != "" || h[0].Lyrics != "" || len(h[0].Assets) != 0 {
			t.Fatalf("run %s: wrong stored metadata: %+v, %v", f.runID, h, err)
		}
		return h[0]
	}

	openRun("fresh", start)
	seed(sourceID, page, start)
	queued := read(page)
	check(sourceID, v1, state.FetchSuccess, nil)
	first, metadata := read(page), readMetadata()
	if first.ID != queued.ID || first.ID != metadata.URLID || first.ContentHash == "" || first.ContentHash != metadata.ContentHash {
		t.Fatalf("200 did not commit state and metadata on the queued identity: %+v, %+v", first, metadata)
	}
	checkOutcome(first, state.FetchSuccess, 200, opt.now().Add(time.Hour), 0)
	checkRepresentation(first, first.ContentHash, etag, v1, opt.now())
	check(sourceID, v1, "", nil) // Not yet due, so no call.
	if hits.Load() != 2 {
		t.Fatalf("fresh run must fetch only robots and one page, saw %d requests", hits.Load())
	}

	openRun("conditional", first.NextFetchAt)
	check(sourceID, v1, state.FetchNotModified, nil)
	unchanged := read(page)
	checkOutcome(unchanged, state.FetchNotModified, 304, opt.now().Add(time.Hour), 0)
	checkRepresentation(unchanged, first.ContentHash, etag, v1, opt.now())
	if got := readMetadata(); !reflect.DeepEqual(got, metadata) || parsed != 1 {
		t.Fatalf("304 changed the extraction or invoked parser: %+v, parses=%d", got, parsed)
	}

	openRun("drift", unchanged.NextFetchAt)
	check(sourceID, v1, state.FetchParserFailure, brokenLayout)
	broken := read(page)
	checkOutcome(broken, state.FetchParserFailure, 200, opt.now().Add(time.Minute), 1)
	checkRepresentation(broken, first.ContentHash, etag, v1, unchanged.LastSuccessAt)
	if got := readMetadata(); !reflect.DeepEqual(got, metadata) {
		t.Fatalf("broken 200 changed metadata: %+v", got)
	}

	openRun("throttled", broken.NextFetchAt)
	seed(otherID, other, opt.now())
	pending := read(other)
	check(sourceID, v1, state.FetchFailure, nil)
	pause := opt.now().Add(5 * time.Minute)
	throttled := read(page)
	checkOutcome(throttled, state.FetchFailure, 429, pause, 2)
	checkRepresentation(throttled, first.ContentHash, etag, v1, unchanged.LastSuccessAt)
	beforePause := hits.Load()
	check(otherID, v1, "", ErrHostStopped)
	openRun("before-retry-after", pause.Add(-time.Second))
	check(sourceID, v2, "", nil) // The page's next fetch is not due.
	var admission *AdmissionError
	if got, err := f.revisitOne(ctx, otherID, v1, parse); got != "" || !errors.As(err, &admission) ||
		admission.Reason != state.DenialHostPaused || !admission.RetryAt.Equal(pause) {
		t.Fatalf("due same-host page not paused after reopen: %q, %v (%+v)", got, err, admission)
	}
	if hits.Load() != beforePause || read(other) != pending || read(page) != throttled {
		t.Fatal("gate denial sent a request or changed URL history")
	}

	openRun("after-retry-after", pause)
	check(sourceID, v2, state.FetchSuccess, nil)
	resumed := read(page)
	checkOutcome(resumed, state.FetchSuccess, 200, pause.Add(time.Hour), 0)
	checkRepresentation(resumed, first.ContentHash, newETag, v2, pause)
	if hits.Load() != beforePause+1 || parsed != 3 {
		t.Fatalf("resume should make one unconditional GET and parse it: hits=%d, parses=%d", hits.Load(), parsed)
	}

	openRun("redirected", resumed.NextFetchAt)
	check(sourceID, v2, state.FetchFailure, errRevisitIdentity)
	redirect := read(page)
	checkOutcome(redirect, state.FetchFailure, 0, opt.now().Add(time.Minute), 1)
	checkRepresentation(redirect, first.ContentHash, newETag, v2, resumed.LastSuccessAt)
	if _, err := s.ReadURL(ctx, srv.URL+moved); !errors.Is(err, sql.ErrNoRows) || parsed != 3 {
		t.Fatalf("redirect target was indexed or parsed: %v, parses=%d", err, parsed)
	}

	openRun("redirect-disallowed", redirect.NextFetchAt)
	beforeDenial := hits.Load()
	check(sourceID, v2, "", ErrRobotsDisallowed)
	if hits.Load() != beforeDenial+1 || read(page) != redirect || parsed != 3 {
		t.Fatal("disallowed redirect hop was requested or changed the queued representation")
	}
	closeRun()
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{opening, lyrics, asset, "<h1>" + title} {
		if bytes.Contains(data, []byte(raw)) {
			t.Errorf("state file contains excluded fixture content %q", raw)
		}
	}
}
