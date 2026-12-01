package state

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRequestCapsShareCanonicalHostAndRolloverAtUTCMidnight(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	// The local calendar date does not change during this test.
	now := time.Date(2026, 7, 10, 6, 59, 59, 0, time.FixedZone("UTC+7", 7*60*60))
	midnight := time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC)
	limits := RequestLimits{PerRun: 3, PerHostPerRun: 2, PerHostPerDay: 3}
	first := Source{ID: "a", Origin: "http://Bücher.invalid.:8080", Enabled: true, ConfigHash: "a"}
	second := Source{ID: "b", Origin: "https://xn--bcher-kva.invalid:9443", Enabled: true, ConfigHash: "b"}
	addSource(t, s, first)
	addSource(t, s, second)
	startTestRun(t, s, "r1", now)
	checkAdmission(t, s, "r1", first.Origin+"/robots.txt", now, limits, "", time.Time{})
	checkAdmission(t, s, "r1", second.Origin+"/redirected", now, limits, "", time.Time{})
	checkAdmission(t, s, "r1", first.Origin+"/listing", now, limits, DenialHostRunLimit, time.Time{})
	checkAdmission(t, s, "r1", "https://other.invalid/", now, limits, "", time.Time{})
	checkAdmission(t, s, "r1", "https://third.invalid/", now, limits, DenialRunLimit, time.Time{})

	startTestRun(t, s, "r2", now)
	checkAdmission(t, s, "r2", second.Origin+"/hymn", now, limits, "", time.Time{})
	checkAdmission(t, s, "r2", first.Origin+"/feed", now, limits, DenialHostDayLimit, midnight)
	checkAdmission(t, s, "r2", second.Origin+"/hymn", midnight, limits, "", time.Time{})
	checkAdmission(t, s, "r2", first.Origin+"/feed", midnight, limits, DenialHostRunLimit, time.Time{})
	startTestRun(t, s, "r3", now)
	// A clock rollback must not clear the previous date's usage.
	checkAdmission(t, s, "r3", first.Origin+"/feed", now, limits, DenialHostDayLimit, midnight)
	checkAdmission(t, s, "r3", first.Origin+"/feed", midnight, limits, "", time.Time{})
}

func TestRequestAccountingAndMonotonicHostGatesSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.sqlite")
	s := openTestStore(t, path)
	now := time.Date(2026, 7, 10, 3, 4, 5, 200_001, time.UTC)
	limits := RequestLimits{PerRun: 2, PerHostPerRun: 2, PerHostPerDay: 2, Spacing: 250 * time.Millisecond}
	const a, b, other = "http://Offline.invalid.:8080/robots.txt", "https://offline.invalid/hymn", "https://other.invalid/"
	startTestRun(t, s, "r1", now)
	checkAdmission(t, s, "r1", a, now, limits, "", time.Time{})
	spacedUntil := now.Add(251 * time.Millisecond).Truncate(time.Millisecond)
	if err := s.PauseHost(t.Context(), a, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseHost(t.Context(), b, spacedUntil); err != nil {
		t.Fatal(err)
	}
	// Persist spacing for a different host without a pause to mask it.
	checkAdmission(t, s, "r1", other, now, limits, "", time.Time{})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	if err := s.StartRun(t.Context(), testRun("r1", now)); err == nil {
		t.Fatal("duplicate start reset a run")
	}
	checkAdmission(t, s, "r1", b, now, limits, DenialRunLimit, time.Time{})
	startTestRun(t, s, "r2", now)
	lower := limits
	lower.Spacing = 0 // The new run cannot erase the earlier spacing gate.
	checkAdmission(t, s, "r2", other, now.Add(limits.Spacing), lower, DenialHostSpacing, spacedUntil)
	checkAdmission(t, s, "r2", other, spacedUntil, lower, "", time.Time{})
	pausedUntil := now.Add(2*time.Minute + time.Millisecond).Truncate(time.Millisecond)
	checkAdmission(t, s, "r2", b, pausedUntil.Add(-time.Nanosecond), lower, DenialHostPaused, pausedUntil)
	checkAdmission(t, s, "r2", b, pausedUntil, lower, "", time.Time{})
	startTestRun(t, s, "r3", now)
	checkAdmission(t, s, "r3", b, pausedUntil, lower, DenialHostDayLimit, time.Date(2026, 7, 11, 0, 0, 0, 0, time.UTC))

	finish := RunFinish{FinishedAt: pausedUntil, Outcome: "budget-exhausted", ResponseCounts: [5]int64{0, 1}, ExtractionFailures: 1}
	if err := s.FinishRun(t.Context(), "r2", finish); err != nil {
		t.Fatal(err)
	}
	if got := integer(t, s.db, `SELECT count(*) FROM crawl_runs WHERE id = 'r2' AND finished_at IS NOT NULL
		AND outcome = 'budget-exhausted' AND request_count = 2 AND response_2xx = 1 AND extraction_failures = 1`); got != 1 {
		t.Fatal("finishing did not persist summary with durable request count")
	}
	for _, id := range []string{"not-registered", "r2"} {
		if adm, err := s.AdmitRequest(t.Context(), id, b, pausedUntil, lower); !errors.Is(err, ErrRunNotActive) || adm.Allowed {
			t.Errorf("admitting %q: %+v, %v", id, adm, err)
		}
		if err := s.FinishRun(t.Context(), id, finish); !errors.Is(err, ErrRunNotActive) {
			t.Errorf("finishing %q: %v", id, err)
		}
	}
}

func TestExtendHostSpacingSurvivesReopenWithoutDebitingOrShorteningPause(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.sqlite")
	s := openTestStore(t, path)
	now := unixTime(100)
	startTestRun(t, s, "r", now)
	const robotsURL = "https://offline.invalid/robots.txt"
	const contentURL = "http://OFFLINE.invalid.:8080/hymns/a"
	limits := RequestLimits{PerRun: 2, PerHostPerRun: 2, PerHostPerDay: 2, Spacing: time.Second}
	checkAdmission(t, s, "r", robotsURL, now, limits, "", time.Time{})
	pause := now.Add(5 * time.Second)
	if err := s.PauseHost(t.Context(), robotsURL, pause); err != nil {
		t.Fatal(err)
	}
	spacing := now.Add(10*time.Second + time.Nanosecond)
	for _, until := range []time.Time{spacing, now.Add(time.Second)} {
		if err := s.ExtendHostSpacing(t.Context(), contentURL, until); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	next := spacing.Truncate(time.Millisecond).Add(time.Millisecond)
	checkAdmission(t, s, "r", contentURL, now, limits, DenialHostPaused, next)
	checkAdmission(t, s, "r", contentURL, pause, limits, DenialHostSpacing, next)
	checkAdmission(t, s, "r", contentURL, next, limits, "", time.Time{})
	checkAdmission(t, s, "r", contentURL, next.Add(time.Second), limits, DenialRunLimit, time.Time{})
}

func TestConcurrentAdmissionsAcrossStoreHandles(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limits  RequestLimits
		allowed int
		reason  DenialReason
		url     func(int) string
		runID   func(int) string
	}{
		{"global run", RequestLimits{PerRun: 7, PerHostPerRun: 50, PerHostPerDay: 50}, 7, DenialRunLimit,
			func(i int) string { return fmt.Sprintf("https://host%d.invalid/", i) }, oneRun},
		{"host per run", RequestLimits{PerRun: 50, PerHostPerRun: 7, PerHostPerDay: 50}, 7, DenialHostRunLimit, oneHost, oneRun},
		{"host across runs", RequestLimits{PerRun: 50, PerHostPerRun: 50, PerHostPerDay: 7}, 7, DenialHostDayLimit, oneHost,
			func(i int) string { return fmt.Sprintf("r%d", i%2) }},
		{"spacing", RequestLimits{PerRun: 50, PerHostPerRun: 50, PerHostPerDay: 50, Spacing: time.Second}, 1, DenialHostSpacing, oneHost, oneRun},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.sqlite")
			s := []*Store{openTestStore(t, path), openTestStore(t, path)}
			now := time.Date(2026, 7, 10, 3, 4, 5, 0, time.UTC)
			startTestRun(t, s[0], "r0", now)
			startTestRun(t, s[0], "r1", now)
			const callers = 36
			start := make(chan struct{})
			allowed := make(chan bool, callers)
			var wg sync.WaitGroup
			for i := range callers {
				wg.Go(func() {
					<-start
					a, err := s[i%2].AdmitRequest(t.Context(), tc.runID(i), tc.url(i), now, tc.limits)
					if err != nil || (a.Allowed && a.Reason != "") || (!a.Allowed && a.Reason != tc.reason) {
						t.Errorf("admission %d: %+v, %v", i, a, err)
					}
					allowed <- a.Allowed
				})
			}
			close(start)
			wg.Wait()
			close(allowed)
			count := 0
			for ok := range allowed {
				if ok {
					count++
				}
			}
			if count != tc.allowed {
				t.Errorf("allowed %d, want %d", count, tc.allowed)
			}
			for _, table := range []string{"crawl_runs", "run_host_requests", "day_host_requests"} {
				if got := integer(t, s[0].db, `SELECT SUM(request_count) FROM `+table); got != tc.allowed {
					t.Errorf("%s stored %d, want %d", table, got, tc.allowed)
				}
			}
		})
	}
}

func TestFailedDebitRollsBackAllRequestAccounting(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	now := unixTime(100)
	startTestRun(t, s, "r", now)
	exec(t, s.db, `CREATE TRIGGER reject_daily_debit BEFORE INSERT ON day_host_requests
		BEGIN SELECT RAISE(ABORT, 'test rollback'); END;`)
	limits := RequestLimits{PerRun: 1, PerHostPerRun: 1, PerHostPerDay: 1, Spacing: time.Minute}
	if got, err := s.AdmitRequest(t.Context(), "r", oneHost(0), now, limits); err == nil || got.Allowed {
		t.Fatalf("failed debit: %+v, %v", got, err)
	}
	if count := integer(t, s.db, `SELECT request_count FROM crawl_runs`); count != 0 {
		t.Fatal("failed debit charged run")
	}
	for _, table := range []string{"run_host_requests", "day_host_requests", "request_hosts"} {
		if count := integer(t, s.db, `SELECT count(*) FROM `+table); count != 0 {
			t.Errorf("failed debit wrote %s", table)
		}
	}
	exec(t, s.db, `DROP TRIGGER reject_daily_debit`)
	checkAdmission(t, s, "r", oneHost(0), now, limits, "", time.Time{})
}

func oneHost(int) string { return "https://offline.invalid/" }
func oneRun(int) string  { return "r0" }

func testRun(id string, at time.Time) Run {
	return Run{ID: id, StartedAt: at, CodeVersion: "offline-test", ConfigHash: "config"}
}

func startTestRun(t *testing.T, s *Store, id string, at time.Time) {
	t.Helper()
	if err := s.StartRun(t.Context(), testRun(id, at)); err != nil {
		t.Fatal(err)
	}
}

func checkAdmission(t *testing.T, s *Store, id, url string, now time.Time, limits RequestLimits, reason DenialReason, retry time.Time) {
	t.Helper()
	got, err := s.AdmitRequest(t.Context(), id, url, now, limits)
	if err != nil || got.Allowed != (reason == "") || got.Reason != reason || !got.RetryAt.Equal(retry) {
		t.Fatalf("admit %q %q at %s: %+v, %v; want reason %q, retry %v", id, url, now, got, err, reason, retry)
	}
}
