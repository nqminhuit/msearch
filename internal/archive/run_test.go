package archive

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"msearch/internal/config"
	archivemigrations "msearch/migrations/archive"
)

const (
	testRunDuration = 90 * time.Second
	testRunReason   = "remote image omitted"
	testRunError    = "archive budget exceeded"
)

// execState runs statements against the state database with a separate connection.
func execState(t *testing.T, dir string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(dir, StateDBName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
}

func testRunReport(status string) RunReport {
	return RunReport{
		SourceID: testSourceID, Collection: config.CollectionDocs,
		StartedAt: testFetchedAt, FinishedAt: testFetchedAt.Add(testRunDuration), Status: status,
		Fetched: 4, Archived: 2, Unchanged: 1, Partial: 1, Skipped: 1, Failed: 1, BytesStored: 2048,
		Issues: []Issue{{Path: "a.html", Kind: IssueFailed, Reason: "empty"}, {Path: "b.html", Kind: IssueSkipped, Reason: "symlink"}},
	}
}

func onlySource(t *testing.T, dir string) SourceStatus {
	t.Helper()
	st, err := Status(t.Context(), dir)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(st.Sources) != 1 {
		t.Fatalf("Status sources = %+v, want one", st.Sources)
	}
	return st.Sources[0]
}

func TestRecordRunThenStatusReportsCountsAndIssues(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	complete := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), complete, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	partial := testMetaFor(otherKey, "Synthetic partial")
	partial.Status = StatusPartial
	if _, err := s.WriteDocument(t.Context(), partial, []byte(contentV2)); err != nil {
		t.Fatal(err)
	}
	id, err := s.RecordRun(t.Context(), testRunReport(RunCompleted))
	if err != nil {
		t.Fatalf("RecordRun: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	src := onlySource(t, dir)
	if src.Collection != config.CollectionDocs || src.SourceID != testSourceID || src.Complete != 1 || src.Partial != 1 {
		t.Fatalf("source = %+v, want 1 complete and 1 partial document", src)
	}
	last := src.LastRun
	if last == nil || src.LastCompleted == nil {
		t.Fatalf("LastRun = %v, LastCompleted = %v; want both set", last, src.LastCompleted)
	}
	if last.ID != id || last.Status != RunCompleted || !last.StartedAt.Equal(testFetchedAt) || last.Duration != testRunDuration {
		t.Fatalf("last run = %+v, want id %d completed starting %v for %v", last, id, testFetchedAt, testRunDuration)
	}
	if last.Fetched != 4 || last.Archived != 2 || last.Unchanged != 1 || last.Partial != 1 || last.Skipped != 1 ||
		last.Failed != 1 || last.BytesStored != 2048 || last.IssuesDropped != 0 || last.Error != "" {
		t.Fatalf("last run counts = %+v", last)
	}
	if want := testRunReport(RunCompleted).Issues; !slices.Equal(last.Issues, want) {
		t.Fatalf("last run issues = %+v, want %+v", last.Issues, want)
	}
	if src.LastCompleted.ID != id {
		t.Fatalf("LastCompleted.ID = %d, want %d", src.LastCompleted.ID, id)
	}
}

func TestRecordRunCapsStoredIssues(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	rep := testRunReport(RunCompleted)
	rep.Issues = make([]Issue, MaxRunIssues+1)
	for i := range rep.Issues {
		rep.Issues[i] = Issue{Path: fmt.Sprintf("f%04d.html", i), Kind: IssueWarning, Reason: testRunReason}
	}
	id, err := s.RecordRun(t.Context(), rep)
	if err != nil {
		t.Fatalf("RecordRun: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	var stored, dropped, overflow int
	queryState(t, dir, `SELECT count(*) FROM import_issues WHERE run_id = ?`, &stored, id)
	queryState(t, dir, `SELECT issues_dropped FROM import_runs WHERE id = ?`, &dropped, id)
	queryState(t, dir, `SELECT count(*) FROM import_issues WHERE run_id = ? AND path = ?`, &overflow, id, "f1000.html")
	if stored != MaxRunIssues || dropped != 1 || overflow != 0 {
		t.Fatalf("stored = %d, issues_dropped = %d, overflow rows = %d; want %d, 1, 0", stored, dropped, overflow, MaxRunIssues)
	}

	src := onlySource(t, dir)
	if src.LastRun == nil || len(src.LastRun.Issues) != StatusIssueLimit || src.LastRun.IssuesDropped != 1 {
		t.Fatalf("last run = %+v, want %d issues shown and 1 dropped", src.LastRun, StatusIssueLimit)
	}
	if src.LastRun.Issues[0].Path != "f0000.html" || src.LastRun.Issues[StatusIssueLimit-1].Path != "f0019.html" {
		t.Fatalf("shown issues are not the first in order: %+v", src.LastRun.Issues)
	}
}

func TestStatusWithoutDatabaseCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	st, err := Status(t.Context(), dir)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(st.Sources) != 0 {
		t.Fatalf("Status sources = %+v, want none", st.Sources)
	}
	if _, err := os.Stat(filepath.Join(dir, StateDBName)); !os.IsNotExist(err) {
		t.Fatalf("Status created the state database: %v", err)
	}
}

func TestStatusOnUnmigratedDatabaseIsEmpty(t *testing.T) {
	dir := t.TempDir()
	execState(t, dir, `CREATE TABLE scratch (x INTEGER)`)
	st, err := Status(t.Context(), dir)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(st.Sources) != 0 {
		t.Fatalf("Status sources = %+v, want none", st.Sources)
	}
}

func TestStatusOnVersionOneHidesRuns(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	if _, err := s.WriteDocument(t.Context(), testMeta("Synthetic title"), []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordRun(t.Context(), testRunReport(RunCompleted)); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	execState(t, dir, `PRAGMA user_version = 1`)

	src := onlySource(t, dir)
	if src.Complete != 1 || src.LastRun != nil || src.LastCompleted != nil {
		t.Fatalf("source = %+v, want the document count and no runs", src)
	}
}

func TestStatusWorksWhileStoreHoldsLock(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	id, err := s.RecordRun(t.Context(), testRunReport(RunCompleted))
	if err != nil {
		t.Fatal(err)
	}
	st, err := Status(t.Context(), dir)
	if err != nil {
		t.Fatalf("Status with the writer lock held: %v", err)
	}
	if len(st.Sources) != 1 || st.Sources[0].LastRun == nil || st.Sources[0].LastRun.ID != id {
		t.Fatalf("Status = %+v, want the run %d", st.Sources, id)
	}
}

func TestStatusLastCompletedSkipsNewerStoppedRun(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	completedID, err := s.RecordRun(t.Context(), testRunReport(RunCompleted))
	if err != nil {
		t.Fatal(err)
	}
	stopped := testRunReport(RunStopped)
	stopped.Error = testRunError
	stoppedID, err := s.RecordRun(t.Context(), stopped)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	src := onlySource(t, dir)
	if src.LastRun == nil || src.LastRun.ID != stoppedID || src.LastRun.Status != RunStopped || src.LastRun.Error != testRunError {
		t.Fatalf("LastRun = %+v, want stopped run %d", src.LastRun, stoppedID)
	}
	if len(src.LastRun.Issues) != 2 {
		t.Fatalf("LastRun issues = %+v, want the two stored issues", src.LastRun.Issues)
	}
	if src.LastCompleted == nil || src.LastCompleted.ID != completedID || src.LastCompleted.Status != RunCompleted {
		t.Fatalf("LastCompleted = %+v, want completed run %d", src.LastCompleted, completedID)
	}
	if src.LastCompleted.Issues != nil {
		t.Fatalf("LastCompleted carries issues %+v though it is not the last run", src.LastCompleted.Issues)
	}
}

func TestMigrationTwoKeepsExistingDocuments(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	if _, err := s.WriteDocument(t.Context(), testMeta("Synthetic title"), []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	execState(t, dir, `DROP TABLE import_issues`, `DROP TABLE import_runs`, `PRAGMA user_version = 1`)

	s = openTestStore(t, dir, testLimits())
	defer s.Close()
	if n := stateRowCount(t, dir); n != 1 {
		t.Fatalf("documents rows after migration = %d, want 1", n)
	}
	var version int
	queryState(t, dir, `PRAGMA user_version`, &version)
	if version != 3 {
		t.Fatalf("user_version = %d, want 3", version)
	}
	if id, err := s.RecordRun(t.Context(), testRunReport(RunCompleted)); err != nil || id <= 0 {
		t.Fatalf("RecordRun after migration = %d, %v", id, err)
	}
}

func TestRecordRunRoundTripsAssetCounters(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	rep := testRunReport(RunCompleted)
	rep.AssetsStored, rep.AssetsReused, rep.AssetsFailed, rep.AssetBytesStored = 3, 2, 1, 4096
	id, err := s.RecordRun(t.Context(), rep)
	if err != nil {
		t.Fatal(err)
	}

	got := onlySource(t, dir).LastRun
	if got == nil || got.ID != id {
		t.Fatalf("LastRun = %+v, want run %d", got, id)
	}
	if got.AssetsStored != 3 || got.AssetsReused != 2 || got.AssetsFailed != 1 || got.AssetBytesStored != 4096 {
		t.Fatalf("asset counters = stored %d reused %d failed %d bytes %d, want 3 2 1 4096",
			got.AssetsStored, got.AssetsReused, got.AssetsFailed, got.AssetBytesStored)
	}
}

func TestRecordRunRejectsNegativeAssetCounters(t *testing.T) {
	mutations := map[string]func(*RunReport){
		"assets stored":      func(r *RunReport) { r.AssetsStored = -1 },
		"assets reused":      func(r *RunReport) { r.AssetsReused = -1 },
		"assets failed":      func(r *RunReport) { r.AssetsFailed = -1 },
		"asset bytes stored": func(r *RunReport) { r.AssetBytesStored = -1 },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			s := openTestStore(t, t.TempDir(), testLimits())
			rep := testRunReport(RunCompleted)
			mutate(&rep)
			if _, err := s.RecordRun(t.Context(), rep); err == nil {
				t.Fatalf("RecordRun accepted a negative %s counter", name)
			}
		})
	}
}

func TestStatusOnVersionTwoReportsRunsWithZeroAssetCounters(t *testing.T) {
	dir := t.TempDir()
	scripts := archivemigrations.Scripts()
	execState(t, dir, scripts[0], scripts[1], `PRAGMA user_version = 2`)
	started := testFetchedAt.UTC().Format(timeLayout)
	finished := testFetchedAt.Add(testRunDuration).UTC().Format(timeLayout)
	execState(t, dir, fmt.Sprintf(`INSERT INTO import_runs (source_id, collection, started_at, finished_at, status, fetched, archived,
  unchanged, partial, skipped, failed, bytes_stored, issues_dropped, error)
  VALUES ('%s', '%s', '%s', '%s', 'completed', 4, 2, 1, 1, 1, 1, 2048, 0, '')`,
		testSourceID, config.CollectionDocs, started, finished))

	got := onlySource(t, dir).LastRun
	if got == nil || got.Status != RunCompleted || got.Fetched != 4 || got.Partial != 1 || got.BytesStored != 2048 {
		t.Fatalf("LastRun = %+v, want the completed v2 run's counts", got)
	}
	if got.AssetsStored != 0 || got.AssetsReused != 0 || got.AssetsFailed != 0 || got.AssetBytesStored != 0 {
		t.Fatalf("asset counters = %d %d %d %d, want all zero on a version 2 database",
			got.AssetsStored, got.AssetsReused, got.AssetsFailed, got.AssetBytesStored)
	}
}
