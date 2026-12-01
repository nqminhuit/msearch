package state

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mattn/go-sqlite3"

	statemigrations "msearch/migrations/state"
)

func TestMigrateRollback(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	first := `CREATE TABLE fixture (id INTEGER PRIMARY KEY); INSERT INTO fixture VALUES (1);`
	failed := `CREATE TABLE incomplete (id INTEGER PRIMARY KEY); INSERT INTO no_such_table VALUES (1);`
	if err := migrate(t.Context(), db, []string{first, failed}); err == nil || !strings.Contains(err.Error(), "migration 2") {
		t.Fatalf("failed migration returned %v", err)
	}
	if got := integer(t, db, `PRAGMA user_version`); got != 0 {
		t.Fatalf("schema version after rollback = %d, want 0", got)
	}
	if got := integer(t, db, `SELECT count(*) FROM sqlite_master WHERE type = 'table'`); got != 0 {
		t.Fatalf("tables after rollback = %d, want 0", got)
	}

	if err := migrate(t.Context(), db, []string{first}); err != nil {
		t.Fatal(err)
	}
	if err := migrate(t.Context(), db, []string{first, failed}); err == nil {
		t.Fatal("bad upgrade succeeded")
	}
	if got := integer(t, db, `PRAGMA user_version`); got != 1 {
		t.Fatalf("schema version after failed upgrade = %d, want 1", got)
	}
	if got := integer(t, db, `SELECT count(*) FROM fixture`); got != 1 {
		t.Fatalf("previously committed rows = %d, want 1", got)
	}
	if got := integer(t, db, `SELECT count(*) FROM sqlite_master WHERE name = 'incomplete'`); got != 0 {
		t.Fatalf("failed migration's table count = %d, want 0", got)
	}
}

func TestOpenRejectsNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "future.sqlite")
	s := openTestStore(t, path)
	exec(t, s.db, `PRAGMA user_version = 2000`)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := Open(t.Context(), path); err == nil || !strings.Contains(err.Error(), "unsupported schema version 2000") {
		if got != nil {
			_ = got.Close()
		}
		t.Fatalf("Open newer schema: got %v, %v", got, err)
	}
}

func TestSchemaAndForeignKeysOnFreshConnections(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	if got := integer(t, s.db, `PRAGMA user_version`); got != len(statemigrations.Scripts()) {
		t.Fatalf("user_version = %d", got)
	}
	if got := integer(t, s.db, `SELECT count(*) FROM sqlite_master WHERE type = 'table'
		AND name IN ('sources', 'urls', 'hymns', 'robots_cache', 'crawl_runs')`); got != 5 {
		t.Fatalf("found %d of the 5 state tables", got)
	}
	for name, cols := range map[string]string{
		"urls_next_fetch_at_id":        "next_fetch_at,id",
		"urls_source_id_next_fetch_at": "source_id,next_fetch_at",
	} {
		var got string
		if err := s.db.QueryRowContext(t.Context(), `SELECT coalesce(group_concat(name, ','), '')
			FROM (SELECT name FROM pragma_index_info(?) ORDER BY seqno)`, name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != cols {
			t.Errorf("%s columns = %q, want %q", name, got, cols)
		}
	}

	// Closing every idle connection forces go-sqlite3 to apply the DSN on a
	// new connection for each statement, not just the migration connection.
	s.db.SetMaxIdleConns(0)
	for _, stmt := range []string{
		`INSERT INTO urls (source_id, url, kind, discovered_at, next_fetch_at, status)
		 VALUES ('no-parent', 'https://offline.invalid/fixture', 'hymn', 0, 0, 'active')`,
		`INSERT INTO hymns (url_id, title, content_hash, parser_version, extracted_at, updated_at)
		 VALUES (42, 'Synthetic', 'hash', 'test-v1', 0, 0)`,
	} {
		_, err := s.db.ExecContext(t.Context(), stmt)
		var sqliteErr sqlite3.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.ExtendedCode != sqlite3.ErrConstraintForeignKey {
			t.Errorf("expected foreign-key violation, got %v", err)
		}
	}
}

func TestLiteralFilenameAndRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("filenames cannot contain '?' on Windows")
	}
	path := filepath.Join(t.TempDir(), "hát %2F# ?mode=memory&_foreign_keys=off.sqlite")
	s := openTestStore(t, path)
	addSource(t, s, syntheticSource)
	h := fixtureHymn()
	if err := s.UpsertHymn(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	before := oneHymn(t, s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("literal database filename: %v", err)
	}

	s = openTestStore(t, path)
	after := oneHymn(t, s)
	assertHymnEqual(t, after, before)
	if got := integer(t, s.db, `PRAGMA foreign_keys`); got != 1 {
		t.Fatalf("foreign_keys = %d after reopen", got)
	}
}

func openTestStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func exec(t *testing.T, db *sql.DB, stmt string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), stmt, args...); err != nil {
		t.Fatal(err)
	}
}

func integer(t *testing.T, db *sql.DB, stmt string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), stmt).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
