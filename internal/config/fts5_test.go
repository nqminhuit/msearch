package config_test

import (
	"database/sql"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// Intentionally untagged: skipping the required FTS5 tag must fail, not skip.
func TestSQLiteFTS5(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `CREATE VIRTUAL TABLE hymns USING fts5(title)`); err != nil {
		t.Fatalf("SQLite FTS5 is required (CGO_ENABLED=1, -tags sqlite_fts5): %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO hymns(title) VALUES (?), (?)`, "Đèn sao", "Giọt sương"); err != nil {
		t.Fatal(err)
	}
	var count int
	var title string
	if err := db.QueryRowContext(ctx, `SELECT count(*), coalesce(max(title), '') FROM hymns WHERE hymns MATCH ?`, "sao").Scan(&count, &title); err != nil {
		t.Fatal(err)
	}
	if count != 1 || title != "Đèn sao" {
		t.Fatalf("FTS5 MATCH returned count=%d, title=%q; want 1, %q", count, title, "Đèn sao")
	}
}
