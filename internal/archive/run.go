package archive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"msearch/internal/config"
	archivemigrations "msearch/migrations/archive"
)

// Run statuses and issue kinds as stored in import_runs and import_issues.
const (
	RunCompleted   = "completed"
	RunStopped     = "stopped"
	RunInterrupted = "interrupted"
	RunFailed      = "failed"

	IssueFailed  = "failed"
	IssueSkipped = "skipped"
	IssueWarning = "warning"
)

const (
	// MaxRunIssues caps the issues stored per run; the rest only count in IssuesDropped.
	MaxRunIssues = 1000
	// StatusIssueLimit caps the issues Status returns for a last run.
	StatusIssueLimit = 20

	// runsSchemaVersion is the user_version that introduced import_runs.
	runsSchemaVersion = 2
	// assetsSchemaVersion is the user_version that added the asset counters to import_runs.
	assetsSchemaVersion = 3
)

// Issue is one per-path problem found during a run.
type Issue struct {
	Path, Kind, Reason string
}

// RunReport is the outcome of one import run.
type RunReport struct {
	SourceID, Collection                                   string
	StartedAt, FinishedAt                                  time.Time
	Status                                                 string
	Fetched, Archived, Unchanged, Partial, Skipped, Failed int
	BytesStored                                            int64
	AssetsStored, AssetsReused, AssetsFailed               int
	AssetBytesStored                                       int64
	IssuesDropped                                          int
	Error                                                  string
	Issues                                                 []Issue
}

func validRunStatus(s string) bool {
	switch s {
	case RunCompleted, RunStopped, RunInterrupted, RunFailed:
		return true
	}
	return false
}

func validIssueKind(k string) bool {
	return k == IssueFailed || k == IssueSkipped || k == IssueWarning
}

func (r RunReport) validate() error {
	switch {
	case !config.ValidArchiveCollection(r.Collection):
		return fmt.Errorf("archive: run report: invalid collection %q", r.Collection)
	case !sourceIDPattern.MatchString(r.SourceID):
		return fmt.Errorf("archive: run report: invalid source id %q", r.SourceID)
	case !validRunStatus(r.Status):
		return fmt.Errorf("archive: run report: invalid status %q", r.Status)
	case r.IssuesDropped < 0 || r.BytesStored < 0 || r.Fetched < 0 || r.Archived < 0 ||
		r.Unchanged < 0 || r.Partial < 0 || r.Skipped < 0 || r.Failed < 0 ||
		r.AssetsStored < 0 || r.AssetsReused < 0 || r.AssetsFailed < 0 || r.AssetBytesStored < 0:
		return errors.New("archive: run report: negative count")
	}
	for _, is := range r.Issues {
		if !validIssueKind(is.Kind) {
			return fmt.Errorf("archive: run report: invalid issue kind %q", is.Kind)
		}
	}
	return nil
}

// RecordRun stores a run and up to MaxRunIssues of its issues in one transaction.
// Issues beyond the cap are added to the stored issues_dropped. It returns the run id.
func (s *Store) RecordRun(ctx context.Context, r RunReport) (int64, error) {
	if err := r.validate(); err != nil {
		return 0, err
	}
	issues, dropped := r.Issues, r.IssuesDropped
	if len(issues) > MaxRunIssues {
		dropped += len(issues) - MaxRunIssues
		issues = issues[:MaxRunIssues]
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("archive: begin run transaction: %w", err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO import_runs (source_id, collection, started_at, finished_at, status, fetched, archived,
  unchanged, partial, skipped, failed, bytes_stored, issues_dropped, error, assets_stored, assets_reused, asset_bytes_stored, assets_failed)
  VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.SourceID, r.Collection, r.StartedAt.UTC().Format(timeLayout), r.FinishedAt.UTC().Format(timeLayout), r.Status,
		r.Fetched, r.Archived, r.Unchanged, r.Partial, r.Skipped, r.Failed, r.BytesStored, dropped, r.Error,
		r.AssetsStored, r.AssetsReused, r.AssetBytesStored, r.AssetsFailed)
	if err != nil {
		return 0, fmt.Errorf("archive: write run: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("archive: write run: %w", err)
	}
	for i, is := range issues {
		if _, err := tx.ExecContext(ctx, `INSERT INTO import_issues (run_id, seq, path, kind, reason) VALUES (?, ?, ?, ?, ?)`,
			id, i, is.Path, is.Kind, is.Reason); err != nil {
			return 0, fmt.Errorf("archive: write run issue: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("archive: commit run: %w", err)
	}
	return id, nil
}

// RunSummary is a stored run. Issues is filled only for a source's last run, capped at StatusIssueLimit.
type RunSummary struct {
	ID                                                     int64
	Status                                                 string
	StartedAt, FinishedAt                                  time.Time
	Duration                                               time.Duration
	Fetched, Archived, Unchanged, Partial, Skipped, Failed int
	BytesStored                                            int64
	AssetsStored, AssetsReused, AssetsFailed               int
	AssetBytesStored                                       int64
	IssuesDropped                                          int
	Error                                                  string
	Issues                                                 []Issue
}

// SourceStatus describes one (collection, source) pair. The run fields are nil when it has no such run.
type SourceStatus struct {
	Collection, SourceID string
	Complete, Partial    int
	LastRun              *RunSummary
	LastCompleted        *RunSummary
}

// StatusReport lists sources sorted by collection, then source id.
type StatusReport struct {
	Sources []SourceStatus
}

type sourceKey struct{ collection, source string }

// Status reads archive state without locking, migrating or creating files.
// A missing database gives an empty report; schema versions below 2 have no runs.
func Status(ctx context.Context, dir string) (StatusReport, error) {
	path := filepath.Join(dir, StateDBName)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return StatusReport{}, nil
	} else if err != nil {
		return StatusReport{}, fmt.Errorf("archive: %w", err)
	}
	db, err := openDBWith(path, roQuery)
	if err != nil {
		return StatusReport{}, err
	}
	defer db.Close()

	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return StatusReport{}, fmt.Errorf("archive: read schema version: %w", err)
	}
	if version < 0 || version > len(archivemigrations.Scripts()) {
		return StatusReport{}, fmt.Errorf("archive: unsupported schema version %d", version)
	}
	if version == 0 {
		return StatusReport{}, nil
	}

	by := map[sourceKey]*SourceStatus{}
	get := func(c, s string) *SourceStatus {
		k := sourceKey{c, s}
		if by[k] == nil {
			by[k] = &SourceStatus{Collection: c, SourceID: s}
		}
		return by[k]
	}
	if err := readDocCounts(ctx, db, get); err != nil {
		return StatusReport{}, err
	}
	if version >= runsSchemaVersion {
		if err := readRuns(ctx, db, get, version >= assetsSchemaVersion); err != nil {
			return StatusReport{}, err
		}
	}

	out := StatusReport{Sources: make([]SourceStatus, 0, len(by))}
	for _, v := range by {
		out.Sources = append(out.Sources, *v)
	}
	sort.Slice(out.Sources, func(i, j int) bool {
		a, b := out.Sources[i], out.Sources[j]
		if a.Collection != b.Collection {
			return a.Collection < b.Collection
		}
		return a.SourceID < b.SourceID
	})
	return out, nil
}

func readDocCounts(ctx context.Context, db *sql.DB, get func(c, s string) *SourceStatus) error {
	rows, err := db.QueryContext(ctx, `SELECT collection, source_id, status, COUNT(*) FROM documents GROUP BY collection, source_id, status`)
	if err != nil {
		return fmt.Errorf("archive: read document counts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c, s, status string
		var n int
		if err := rows.Scan(&c, &s, &status, &n); err != nil {
			return fmt.Errorf("archive: read document counts: %w", err)
		}
		st := get(c, s)
		if status == StatusComplete {
			st.Complete = n
		} else {
			st.Partial = n
		}
	}
	return rows.Err()
}

const (
	runColumns      = `id, collection, source_id, status, started_at, finished_at, fetched, archived, unchanged, partial, skipped, failed, bytes_stored, issues_dropped, error`
	runAssetColumns = `, assets_stored, assets_reused, asset_bytes_stored, assets_failed`
)

// readRuns fills the last run and last completed run of every source.
// Databases before assetsSchemaVersion have no asset columns, so those counters stay zero.
func readRuns(ctx context.Context, db *sql.DB, get func(c, s string) *SourceStatus, withAssets bool) error {
	columns := runColumns
	if withAssets {
		columns += runAssetColumns
	}
	queries := []struct {
		where string
		set   func(*SourceStatus, *RunSummary)
	}{
		{"", func(st *SourceStatus, r *RunSummary) { st.LastRun = r }},
		{"WHERE status = '" + RunCompleted + "'", func(st *SourceStatus, r *RunSummary) { st.LastCompleted = r }},
	}
	for _, q := range queries {
		rows, err := db.QueryContext(ctx, `SELECT `+columns+` FROM import_runs WHERE id IN (SELECT MAX(id) FROM import_runs `+q.where+` GROUP BY collection, source_id)`)
		if err != nil {
			return fmt.Errorf("archive: read runs: %w", err)
		}
		err = func() error {
			defer rows.Close()
			for rows.Next() {
				var r RunSummary
				var c, s, started, finished string
				dest := []any{&r.ID, &c, &s, &r.Status, &started, &finished, &r.Fetched, &r.Archived, &r.Unchanged,
					&r.Partial, &r.Skipped, &r.Failed, &r.BytesStored, &r.IssuesDropped, &r.Error}
				if withAssets {
					dest = append(dest, &r.AssetsStored, &r.AssetsReused, &r.AssetBytesStored, &r.AssetsFailed)
				}
				if err := rows.Scan(dest...); err != nil {
					return fmt.Errorf("archive: read runs: %w", err)
				}
				var perr error
				if r.StartedAt, perr = time.Parse(timeLayout, started); perr != nil {
					return fmt.Errorf("archive: run %d started_at: %w", r.ID, perr)
				}
				if r.FinishedAt, perr = time.Parse(timeLayout, finished); perr != nil {
					return fmt.Errorf("archive: run %d finished_at: %w", r.ID, perr)
				}
				r.Duration = r.FinishedAt.Sub(r.StartedAt)
				q.set(get(c, s), &r)
			}
			return rows.Err()
		}()
		if err != nil {
			return err
		}
	}
	return readLastIssues(ctx, db, get)
}

func readLastIssues(ctx context.Context, db *sql.DB, get func(c, s string) *SourceStatus) error {
	// get only creates entries for known keys here, since every last run was just added.
	rows, err := db.QueryContext(ctx, `SELECT collection, source_id, id FROM import_runs WHERE id IN (SELECT MAX(id) FROM import_runs GROUP BY collection, source_id)`)
	if err != nil {
		return fmt.Errorf("archive: read run issues: %w", err)
	}
	type ref struct {
		c, s string
		id   int64
	}
	var refs []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.c, &r.s, &r.id); err != nil {
			rows.Close()
			return fmt.Errorf("archive: read run issues: %w", err)
		}
		refs = append(refs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range refs {
		irows, err := db.QueryContext(ctx, `SELECT path, kind, reason FROM import_issues WHERE run_id = ? ORDER BY seq LIMIT ?`, r.id, StatusIssueLimit)
		if err != nil {
			return fmt.Errorf("archive: read run issues: %w", err)
		}
		var issues []Issue
		for irows.Next() {
			var is Issue
			if err := irows.Scan(&is.Path, &is.Kind, &is.Reason); err != nil {
				irows.Close()
				return fmt.Errorf("archive: read run issues: %w", err)
			}
			issues = append(issues, is)
		}
		irows.Close()
		if err := irows.Err(); err != nil {
			return err
		}
		st := get(r.c, r.s)
		st.LastRun.Issues = issues
		if st.LastCompleted != nil && st.LastCompleted.ID == r.id {
			st.LastCompleted.Issues = issues
		}
	}
	return nil
}
