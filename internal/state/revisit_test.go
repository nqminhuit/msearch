package state

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestQueueAndDueFilters(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	addSource(t, s, Source{ID: "disabled", Origin: "https://disabled.invalid", ConfigHash: "test"})
	addSource(t, s, Source{ID: "other", Origin: "https://other.invalid", ConfigHash: "test", Enabled: true})
	now := unixTime(100)
	a := URLSeed{SourceID: syntheticSource.ID, URL: syntheticSource.Origin + "/feed", Kind: URLKindFeed,
		DiscoveredAt: now.Add(-time.Hour), NextFetchAt: now}
	aID := queueTestURL(t, s, a)
	seed := a
	seed.DiscoveredAt, seed.NextFetchAt = now, now.Add(time.Hour)
	if other := queueTestURL(t, s, seed); other != aID {
		t.Fatalf("rediscovery got ID %d, want %d", other, aID)
	}
	got := mustURL(t, s, a.URL)
	if got.Status != "pending" || !got.NextFetchAt.Equal(a.NextFetchAt) || !got.DiscoveredAt.Equal(a.DiscoveredAt) || !got.LastFetchAt.IsZero() {
		t.Fatalf("rediscovery changed state: %+v", got)
	}
	for _, conflict := range []URLSeed{
		{SourceID: a.SourceID, URL: a.URL, Kind: URLKindSitemap, DiscoveredAt: now, NextFetchAt: now},
		{SourceID: "other", URL: a.URL, Kind: a.Kind, DiscoveredAt: now, NextFetchAt: now},
	} {
		if _, err := s.QueueURL(t.Context(), conflict); err == nil {
			t.Fatal("queue overwrote provenance or kind")
		}
	}
	bID := queueTestURL(t, s, URLSeed{SourceID: a.SourceID, URL: syntheticSource.Origin + "/sitemap",
		Kind: URLKindSitemap, DiscoveredAt: a.DiscoveredAt, NextFetchAt: now.Add(-time.Second)})
	cID := queueTestURL(t, s, URLSeed{SourceID: "other", URL: "https://other.invalid/feed",
		Kind: URLKindFeed, DiscoveredAt: a.DiscoveredAt, NextFetchAt: now})
	queueTestURL(t, s, URLSeed{SourceID: "disabled", URL: "https://disabled.invalid/feed",
		Kind: URLKindFeed, DiscoveredAt: now, NextFetchAt: now})
	queueTestURL(t, s, URLSeed{SourceID: a.SourceID, URL: syntheticSource.Origin + "/future",
		Kind: URLKindFeed, DiscoveredAt: now, NextFetchAt: now.Add(time.Hour)})
	blocked := queueTestURL(t, s, URLSeed{SourceID: a.SourceID, URL: syntheticSource.Origin + "/blocked",
		Kind: URLKindListing, DiscoveredAt: now, NextFetchAt: now})
	exec(t, s.db, `UPDATE urls SET status = 'blocked' WHERE id = ?`, blocked)
	assertDue(t, s, DueQuery{Now: now, Limit: 10}, bID, aID, cID)
	assertDue(t, s, DueQuery{Now: now, Limit: 1}, bID)
	assertDue(t, s, DueQuery{Now: now, Kind: URLKindFeed, Limit: 10}, aID, cID)
	assertDue(t, s, DueQuery{Now: now, SourceID: a.SourceID, Kind: URLKindFeed, Limit: 10}, aID)
	if _, err := s.ReadURL(t.Context(), syntheticSource.Origin+"/not-queued"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unseen URL: %v", err)
	}
}

func TestRevisitPersistsValidatorsAndKeepsGoodExtraction(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	s := openTestStore(t, path)
	addSource(t, s, syntheticSource)
	h := fixtureHymn()
	now := unixTime(300)
	id := queueTestURL(t, s, URLSeed{SourceID: h.SourceID, URL: h.URL, Kind: URLKindHymn, DiscoveredAt: now, NextFetchAt: now})
	modified := "Thu, 01 Jan 1970 00:04:00 GMT"
	next := now.Add(time.Hour)
	out := FetchOutcome{Kind: FetchSuccess, FetchedAt: now, NextFetchAt: next, HTTPStatus: 200, ETag: `"v1"`, LastModified: modified}
	if err := s.RecordFetch(ctx, id, out); err == nil {
		t.Fatal("marked success with no hymn extraction")
	}
	if err := s.SaveHymnFetch(ctx, h, out); err != nil {
		t.Fatal(err)
	}
	original := oneHymn(t, s)
	if original.URLID != id || original.UpdatedAt != now.Unix() || original.ExtractedAt != now.Unix() {
		t.Fatalf("first fetch did not set deterministic extraction data: %+v", original)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	got := mustURL(t, s, h.URL)
	if got.ETag != `"v1"` || got.LastModified != modified || got.ParserVersion != h.ParserVersion ||
		got.ContentHash != original.ContentHash || !got.LastSuccessAt.Equal(now) || !got.NextFetchAt.Equal(next) ||
		got.HTTPStatus != 200 || got.Status != "active" || got.LastFetchKind != FetchSuccess {
		t.Fatalf("first fetch after reopen: %+v", got)
	}
	assertDue(t, s, DueQuery{Now: next.Add(-time.Second), Limit: 1})
	assertDue(t, s, DueQuery{Now: next, Limit: 1}, id)

	for i, fail := range []FetchOutcome{
		{Kind: FetchParserFailure, HTTPStatus: 200, ETag: `"unprocessable"`},
		{Kind: FetchFailure, HTTPStatus: 0, ETag: `"transient"`},
	} {
		fail.FetchedAt = next.Add(time.Duration(i) * time.Hour)
		fail.NextFetchAt = fail.FetchedAt.Add(time.Hour)
		if err := s.RecordFetch(ctx, id, fail); err != nil {
			t.Fatal(err)
		}
		got = mustURL(t, s, h.URL)
		if got.FailureCount != int64(i+1) || got.LastFetchKind != fail.Kind || got.HTTPStatus != fail.HTTPStatus ||
			!got.LastFetchAt.Equal(fail.FetchedAt) || !got.NextFetchAt.Equal(fail.NextFetchAt) || !got.LastSuccessAt.Equal(now) ||
			got.ETag != `"v1"` || got.LastModified != modified {
			t.Fatalf("failed fetch did not retain good state: %+v", got)
		}
		assertHymnEqual(t, oneHymn(t, s), original)
	}

	out = FetchOutcome{Kind: FetchNotModified, FetchedAt: got.NextFetchAt, NextFetchAt: got.NextFetchAt.Add(24 * time.Hour),
		HTTPStatus: 304, ETag: `W/"v1"`}
	if err := s.RecordFetch(ctx, id, out); err != nil {
		t.Fatal(err)
	}
	got = mustURL(t, s, h.URL)
	if got.FailureCount != 0 || got.MissingCount != 0 || got.ETag != out.ETag || got.LastModified != modified ||
		!got.LastSuccessAt.Equal(out.FetchedAt) || !got.NextFetchAt.Equal(out.NextFetchAt) ||
		got.HTTPStatus != 304 || got.LastFetchKind != FetchNotModified || got.ContentHash != original.ContentHash {
		t.Fatalf("unexpected 304 metadata: %+v", got)
	}
	assertHymnEqual(t, oneHymn(t, s), original)
	assertDue(t, s, DueQuery{Now: out.FetchedAt, Limit: 1})

	// A stale success fails after upsert; even extraction and hash roll back.
	changed := h
	changed.Title = "Revised"
	out = FetchOutcome{Kind: FetchSuccess, FetchedAt: now, NextFetchAt: next, HTTPStatus: 200}
	if err := s.SaveHymnFetch(ctx, changed, out); err == nil {
		t.Fatal("accepted stale fetch")
	}
	assertHymnEqual(t, oneHymn(t, s), original)
	if after := mustURL(t, s, h.URL); after != got {
		t.Fatalf("stale write changed URL: %+v", after)
	}
	// New 200 without validators clears the previous representation's headers.
	out.FetchedAt, out.NextFetchAt = got.NextFetchAt, got.NextFetchAt.Add(24*time.Hour)
	if err := s.SaveHymnFetch(ctx, changed, out); err != nil {
		t.Fatal(err)
	}
	if after := mustURL(t, s, h.URL); after.ETag != "" || after.LastModified != "" || after.ContentHash == original.ContentHash {
		t.Fatalf("200 did not replace representation: %+v", after)
	}
}

func TestMissingConfirmationRequiresSeparatedRevisit(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	h := fixtureHymn()
	now := unixTime(300)
	if err := s.SaveHymnFetch(t.Context(), h, FetchOutcome{Kind: FetchSuccess, FetchedAt: now,
		NextFetchAt: now.Add(time.Hour), HTTPStatus: 200, ETag: `"v1"`}); err != nil {
		t.Fatal(err)
	}
	original := oneHymn(t, s)
	id := original.URLID
	miss := FetchOutcome{Kind: FetchMissing, FetchedAt: now.Add(time.Hour), NextFetchAt: now.Add(24 * time.Hour), HTTPStatus: 404}
	for range 2 { // Replaying the same logical fetch cannot confirm absence.
		if err := s.RecordFetch(t.Context(), id, miss); err != nil {
			t.Fatal(err)
		}
		assertHymnEqual(t, oneHymn(t, s), original)
		if got := mustURL(t, s, h.URL); got.Status != "active" || got.MissingCount != 1 || got.ETag != `"v1"` {
			t.Fatalf("first miss hid or modified the hymn: %+v", got)
		}
	}
	miss.FetchedAt, miss.NextFetchAt, miss.HTTPStatus = miss.NextFetchAt, miss.NextFetchAt.Add(time.Hour), 410
	if err := s.RecordFetch(t.Context(), id, miss); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.ReadActiveHymns(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("confirmed missing page is visible: %+v, %v", rows, err)
	}
	if got := mustURL(t, s, h.URL); got.Status != "missing" || got.MissingCount != 2 || got.ContentHash != original.ContentHash {
		t.Fatalf("confirmed miss did not preserve extraction: %+v", got)
	}
	assertDue(t, s, DueQuery{Now: miss.NextFetchAt, Limit: 1}, id)
	if err := s.RecordFetch(t.Context(), id, FetchOutcome{Kind: FetchNotModified, HTTPStatus: 304,
		FetchedAt: miss.NextFetchAt, NextFetchAt: miss.NextFetchAt.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	assertHymnEqual(t, oneHymn(t, s), original)
}

func TestUnexpected304DoesNotCreateSuccess(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	now := unixTime(300)
	seed := URLSeed{SourceID: syntheticSource.ID, URL: syntheticSource.Origin + "/feed", Kind: URLKindFeed, DiscoveredAt: now, NextFetchAt: now}
	id := queueTestURL(t, s, seed)
	before := mustURL(t, s, seed.URL)
	if err := s.RecordFetch(t.Context(), id, FetchOutcome{Kind: FetchNotModified, HTTPStatus: 304, FetchedAt: now,
		NextFetchAt: now.Add(time.Hour), ETag: `"bogus"`}); err == nil {
		t.Fatal("accepted 304 without a prior success")
	}
	if got := mustURL(t, s, seed.URL); got != before {
		t.Fatalf("non-success modified history: %+v", got)
	}
}

func TestCountURLsByKindAndSource(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	addSource(t, s, Source{ID: "other", Origin: "https://other.invalid", ConfigHash: "test", Enabled: true})
	now := unixTime(100)
	for _, seed := range []URLSeed{
		{SourceID: syntheticSource.ID, URL: syntheticSource.Origin + "/nhac/1-a", Kind: URLKindHymn, DiscoveredAt: now, NextFetchAt: now},
		{SourceID: syntheticSource.ID, URL: syntheticSource.Origin + "/nhac/2-b", Kind: URLKindHymn, DiscoveredAt: now, NextFetchAt: now},
		{SourceID: syntheticSource.ID, URL: syntheticSource.Origin + "/list", Kind: URLKindListing, DiscoveredAt: now, NextFetchAt: now},
		{SourceID: "other", URL: "https://other.invalid/nhac/1-a", Kind: URLKindHymn, DiscoveredAt: now, NextFetchAt: now},
	} {
		queueTestURL(t, s, seed)
	}
	for _, tc := range []struct {
		name, source, kind string
		want               int64
	}{
		{"hymns of the source", syntheticSource.ID, URLKindHymn, 2},
		{"listings of the source", syntheticSource.ID, URLKindListing, 1},
		{"kind not held", syntheticSource.ID, URLKindSitemap, 0},
		{"other source's hymns", "other", URLKindHymn, 1},
		{"unknown source", "missing", URLKindHymn, 0},
	} {
		got, err := s.CountURLs(t.Context(), tc.source, tc.kind)
		if err != nil || got != tc.want {
			t.Errorf("%s: CountURLs = %d, %v; want %d", tc.name, got, err, tc.want)
		}
	}
}

func TestDueURLsNeverFetchedFilter(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	now := unixTime(100)
	b := syntheticSource.Origin + "/hymn/b"
	c := syntheticSource.Origin + "/hymn/c"
	a := queueTestURL(t, s, URLSeed{SourceID: syntheticSource.ID, URL: syntheticSource.Origin + "/hymn/a",
		Kind: URLKindHymn, DiscoveredAt: now, NextFetchAt: now.Add(-time.Hour)})
	saveFetchedHymn(t, s, syntheticSource.ID, b, now.Add(-4*time.Hour), now.Add(-3*time.Hour))
	queueTestURL(t, s, URLSeed{SourceID: syntheticSource.ID, URL: c, Kind: URLKindHymn,
		DiscoveredAt: now, NextFetchAt: now.Add(-2 * time.Hour)})
	if err := s.RecordFetch(t.Context(), mustURL(t, s, c).ID, FetchOutcome{Kind: FetchFailure,
		FetchedAt: now.Add(-5 * time.Hour), NextFetchAt: now.Add(-2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	bID, cID := mustURL(t, s, b).ID, mustURL(t, s, c).ID
	assertDue(t, s, DueQuery{Now: now, NeverFetched: true, Limit: 10}, a)
	assertDue(t, s, DueQuery{Now: now, Limit: 10}, bID, cID, a)
}

func TestDueURLsNeverFetchedWithSourceAndKind(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	addSource(t, s, Source{ID: "other", Origin: "https://other.invalid", ConfigHash: "test", Enabled: true})
	addSource(t, s, Source{ID: "third", Origin: "https://third.invalid", ConfigHash: "test", Enabled: true})
	now := unixTime(100)
	first := queueTestURL(t, s, URLSeed{SourceID: syntheticSource.ID, URL: syntheticSource.Origin + "/hymn/1",
		Kind: URLKindHymn, DiscoveredAt: now, NextFetchAt: now})
	second := queueTestURL(t, s, URLSeed{SourceID: "other", URL: "https://other.invalid/hymn/2",
		Kind: URLKindHymn, DiscoveredAt: now, NextFetchAt: now})
	queueTestURL(t, s, URLSeed{SourceID: "third", URL: "https://third.invalid/sitemap.xml",
		Kind: URLKindSitemap, DiscoveredAt: now, NextFetchAt: now.Add(-time.Hour)})
	assertDue(t, s, DueQuery{Now: now, NeverFetched: true, SourceID: syntheticSource.ID, Limit: 10}, first)
	assertDue(t, s, DueQuery{Now: now, NeverFetched: true, SourceID: "other", Limit: 10}, second)
	assertDue(t, s, DueQuery{Now: now, NeverFetched: true, Kind: URLKindHymn, Limit: 10}, first, second)
}

// saveFetchedHymn stores a successful hymn fetch for a URL under source.
func saveFetchedHymn(t *testing.T, s *Store, source, url string, fetched, next time.Time) {
	t.Helper()
	h := fixtureHymn()
	h.SourceID, h.URL, h.Assets = source, url, nil
	out := FetchOutcome{Kind: FetchSuccess, FetchedAt: fetched, NextFetchAt: next, HTTPStatus: 200}
	if err := s.SaveHymnFetch(t.Context(), h, out); err != nil {
		t.Fatal(err)
	}
}

func queueTestURL(t *testing.T, s *Store, seed URLSeed) int64 {
	t.Helper()
	id, err := s.QueueURL(t.Context(), seed)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mustURL(t *testing.T, s *Store, url string) URLState {
	t.Helper()
	u, err := s.ReadURL(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func assertDue(t *testing.T, s *Store, q DueQuery, want ...int64) {
	t.Helper()
	due, err := s.DueURLs(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, row := range due {
		ids = append(ids, row.ID)
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("due query %+v = %v, want %v", q, ids, want)
	}
}

func TestQueueURLConflictIsSentinel(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	addSource(t, s, Source{ID: "other", Origin: "https://other.invalid", ConfigHash: "test", Enabled: true})
	now := unixTime(100)
	feed := syntheticSource.Origin + "/feed"
	queueTestURL(t, s, URLSeed{SourceID: syntheticSource.ID, URL: feed, Kind: URLKindFeed, DiscoveredAt: now, NextFetchAt: now})
	for _, conflict := range []URLSeed{
		{SourceID: syntheticSource.ID, URL: feed, Kind: URLKindSitemap, DiscoveredAt: now, NextFetchAt: now},
		{SourceID: "other", URL: feed, Kind: URLKindFeed, DiscoveredAt: now, NextFetchAt: now},
	} {
		if _, err := s.QueueURL(t.Context(), conflict); !errors.Is(err, ErrURLConflict) {
			t.Fatalf("QueueURL(%+v) error = %v, want ErrURLConflict", conflict, err)
		}
	}
}

func TestQueueURLKeepsNewestListedHint(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	url := syntheticSource.Origin + "/hymn/1"
	now := unixTime(300)
	first := URLSeed{SourceID: syntheticSource.ID, URL: url, Kind: URLKindHymn, DiscoveredAt: now, NextFetchAt: now,
		ListedUpdatedAt: unixTime(200), ListedSeenAt: unixTime(250)}
	id := queueTestURL(t, s, first)
	got := mustURL(t, s, url)
	if !got.ListedUpdatedAt.Equal(unixTime(200)) || !got.ListedSeenAt.Equal(unixTime(250)) {
		t.Fatalf("first hint not stored: %+v", got)
	}
	wantSchedule := func(step string, got URLState) {
		t.Helper()
		if !got.NextFetchAt.Equal(now) || !got.DiscoveredAt.Equal(now) || got.Status != "pending" {
			t.Fatalf("%s changed the schedule: %+v", step, got)
		}
	}
	wantHint := func(step string, got URLState, updated, seen int64) {
		t.Helper()
		if !got.ListedUpdatedAt.Equal(unixTime(updated)) || !got.ListedSeenAt.Equal(unixTime(seen)) {
			t.Fatalf("%s hint = %v / %v, want %v / %v", step, got.ListedUpdatedAt, got.ListedSeenAt,
				unixTime(updated), unixTime(seen))
		}
	}

	older := first
	older.DiscoveredAt, older.NextFetchAt = now.Add(time.Hour), now.Add(time.Hour)
	older.ListedUpdatedAt, older.ListedSeenAt = unixTime(100), unixTime(400)
	if got := queueTestURL(t, s, older); got != id {
		t.Fatalf("requeue got ID %d, want %d", got, id)
	}
	got = mustURL(t, s, url)
	wantHint("older updated, newer seen", got, 200, 400)
	wantSchedule("older updated, newer seen", got)

	newer := older
	newer.ListedUpdatedAt, newer.ListedSeenAt = unixTime(500), unixTime(300)
	queueTestURL(t, s, newer)
	got = mustURL(t, s, url)
	wantHint("newer updated, older seen", got, 500, 400)
	wantSchedule("newer updated, older seen", got)

	plain := older
	plain.ListedUpdatedAt, plain.ListedSeenAt = time.Time{}, time.Time{}
	queueTestURL(t, s, plain)
	got = mustURL(t, s, url)
	wantHint("no hint", got, 500, 400)
	wantSchedule("no hint", got)
}

func TestQueueURLRejectsPartialListedHint(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	url := syntheticSource.Origin + "/hymn/1"
	now := unixTime(300)
	for _, seed := range []URLSeed{
		{ListedUpdatedAt: unixTime(200)},
		{ListedSeenAt: unixTime(250)},
	} {
		seed.SourceID, seed.URL, seed.Kind = syntheticSource.ID, url, URLKindHymn
		seed.DiscoveredAt, seed.NextFetchAt = now, now
		if _, err := s.QueueURL(t.Context(), seed); err == nil {
			t.Fatalf("accepted partial hint %+v", seed)
		}
	}
	if _, err := s.ReadURL(t.Context(), url); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("partial hint stored a URL: %v", err)
	}
}

func TestDeferURLChangesOnlySchedule(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	h := fixtureHymn()
	now := unixTime(300)
	if err := s.SaveHymnFetch(t.Context(), h, FetchOutcome{Kind: FetchSuccess, FetchedAt: now,
		NextFetchAt: now.Add(time.Hour), HTTPStatus: 200, ETag: `"v1"`}); err != nil {
		t.Fatal(err)
	}
	before := mustURL(t, s, h.URL)
	next := now.Add(30 * 24 * time.Hour)
	if err := s.DeferURL(t.Context(), before.ID, next); err != nil {
		t.Fatal(err)
	}
	want := before
	want.NextFetchAt = next
	if got := mustURL(t, s, h.URL); got != want {
		t.Fatalf("defer changed more than the schedule:\n%+v\nwant\n%+v", got, want)
	}
	if err := s.DeferURL(t.Context(), before.ID+1000, next); err == nil {
		t.Fatal("deferred an unknown URL")
	}
	if err := s.DeferURL(t.Context(), before.ID, time.Time{}); err == nil {
		t.Fatal("accepted a zero deferred time")
	}
	if got := mustURL(t, s, h.URL); got != want {
		t.Fatalf("rejected defer changed the URL: %+v", got)
	}
}

func TestAdvanceOutdatedHymns(t *testing.T) {
	ctx := t.Context()
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, Source{ID: "a", Origin: "https://a.invalid", Enabled: true, ConfigHash: "test"})
	addSource(t, s, Source{ID: "b", Origin: "https://b.invalid", Enabled: true, ConfigHash: "test"})
	now := unixTime(1_000_000)
	due := now.Add(30 * 24 * time.Hour)
	success := func(fetched, next time.Time) FetchOutcome {
		return FetchOutcome{Kind: FetchSuccess, FetchedAt: fetched, NextFetchAt: next, HTTPStatus: 200, ETag: `"v1"`}
	}
	saveHymn := func(source, url, version string, out FetchOutcome) {
		t.Helper()
		h := fixtureHymn()
		h.SourceID, h.URL, h.ParserVersion, h.Assets = source, url, version, nil
		if err := s.SaveHymnFetch(ctx, h, out); err != nil {
			t.Fatal(err)
		}
	}
	record := func(url string, out FetchOutcome) {
		t.Helper()
		if err := s.RecordFetch(ctx, mustURL(t, s, url).ID, out); err != nil {
			t.Fatal(err)
		}
	}
	const (
		moved     = "https://a.invalid/hymn/moved"
		notMod    = "https://a.invalid/hymn/not-modified"
		current   = "https://a.invalid/hymn/current"
		otherSrc  = "https://b.invalid/hymn/other-source"
		failing   = "https://a.invalid/hymn/failure"
		missing   = "https://a.invalid/hymn/missing"
		parserBad = "https://a.invalid/hymn/parser-failure"
		due1      = "https://a.invalid/hymn/already-due"
		listing   = "https://a.invalid/list"
		neverRun  = "https://a.invalid/hymn/never-fetched"
		backoff   = 1 * time.Hour
	)
	saveHymn("a", moved, "v1", success(now.Add(-2*time.Hour), due))
	saveHymn("a", notMod, "v1", success(now.Add(-2*time.Hour), due))
	record(notMod, FetchOutcome{Kind: FetchNotModified, FetchedAt: now.Add(-time.Hour), NextFetchAt: due,
		HTTPStatus: 304, ETag: `W/"v1"`})
	saveHymn("a", current, "v2", success(now.Add(-2*time.Hour), due))
	saveHymn("b", otherSrc, "v1", success(now.Add(-2*time.Hour), due))
	saveHymn("a", failing, "v1", success(now.Add(-2*time.Hour), due))
	record(failing, FetchOutcome{Kind: FetchFailure, FetchedAt: now.Add(-time.Hour), NextFetchAt: now.Add(backoff)})
	saveHymn("a", missing, "v1", success(now.Add(-2*time.Hour), due))
	record(missing, FetchOutcome{Kind: FetchMissing, FetchedAt: now.Add(-time.Hour), NextFetchAt: now.Add(backoff), HTTPStatus: 404})
	saveHymn("a", parserBad, "v1", success(now.Add(-2*time.Hour), due))
	record(parserBad, FetchOutcome{Kind: FetchParserFailure, FetchedAt: now.Add(-time.Hour), NextFetchAt: now.Add(backoff), HTTPStatus: 200})
	saveHymn("a", due1, "v1", success(now.Add(-2*time.Hour), now.Add(-time.Hour)))
	queueTestURL(t, s, URLSeed{SourceID: "a", URL: listing, Kind: URLKindListing, DiscoveredAt: now, NextFetchAt: due})
	record(listing, success(now.Add(-2*time.Hour), due))
	queueTestURL(t, s, URLSeed{SourceID: "a", URL: neverRun, Kind: URLKindHymn, DiscoveredAt: now, NextFetchAt: due})

	n, err := s.AdvanceOutdatedHymns(ctx, "a", "v2", now)
	if err != nil || n != 2 {
		t.Fatalf("AdvanceOutdatedHymns = %d, %v; want 2 moved", n, err)
	}
	for url, want := range map[string]time.Time{
		moved: now, notMod: now, current: due, otherSrc: due, failing: now.Add(backoff),
		missing: now.Add(backoff), parserBad: now.Add(backoff), due1: now.Add(-time.Hour),
		listing: due, neverRun: due,
	} {
		if got := mustURL(t, s, url); !got.NextFetchAt.Equal(want) {
			t.Fatalf("%s next fetch %v, want %v", url, got.NextFetchAt, want)
		}
	}

	for _, bad := range []struct {
		source, version string
		at              time.Time
	}{
		{"", "v2", now},
		{"a", "", now},
		{"a", "v2", time.Time{}},
	} {
		if _, err := s.AdvanceOutdatedHymns(ctx, bad.source, bad.version, bad.at); err == nil {
			t.Fatalf("AdvanceOutdatedHymns(%q, %q, %v) accepted invalid input", bad.source, bad.version, bad.at)
		}
	}
}
