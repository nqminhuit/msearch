package state

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mattn/go-sqlite3"
)

func TestOpenReadOnlyRequiresExistingCurrentSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.sqlite")
	if s, err := OpenReadOnly(t.Context(), path); err == nil {
		s.Close()
		t.Fatal("opened missing database")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing database path was changed: %v", err)
	}
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, version := range []string{"0", "2000"} {
		exec(t, db, `PRAGMA user_version = `+version)
		if s, err := OpenReadOnly(t.Context(), path); err == nil {
			s.Close()
			t.Fatalf("opened database with schema version %s", version)
		}
		if n := integer(t, db, `SELECT count(*) FROM sqlite_master`); n != 0 {
			t.Fatalf("read-only open created %d schema objects", n)
		}
	}
}

func TestOpenReadOnlyReadsCommittedWAL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("filenames cannot contain '?' on Windows")
	}
	path := filepath.Join(t.TempDir(), "đ # ?mode=rw.sqlite")
	writer := openTestStore(t, path)
	var journalMode string
	if err := writer.db.QueryRowContext(t.Context(), `PRAGMA journal_mode = WAL`).Scan(&journalMode); err != nil || journalMode != "wal" {
		t.Fatalf("set WAL mode: %q, %v", journalMode, err)
	}
	addSource(t, writer, syntheticSource)
	if err := writer.UpsertHymn(t.Context(), fixtureHymn()); err != nil {
		t.Fatal(err)
	}
	tx, err := writer.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), `UPDATE hymns SET title = 'uncommitted'`); err != nil {
		t.Fatal(err)
	}
	r, err := OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := oneHymn(t, r).Title; got != fixtureHymn().Title {
		t.Fatalf("read title %q instead of the committed WAL title", got)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var sqliteErr sqlite3.Error
	err = r.UpsertSource(t.Context(), syntheticSource)
	if !errors.As(err, &sqliteErr) || sqliteErr.Code != sqlite3.ErrReadonly {
		t.Fatalf("writing through read-only state: %v", err)
	}
}
