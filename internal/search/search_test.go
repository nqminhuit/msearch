package search

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestMatchExpression(t *testing.T) {
	if got, want := matchExpression([]string{`alpha`, `b"eta`, `OR`}), `"alpha" AND "b""eta" AND "OR"`; got != want {
		t.Fatalf("MATCH expression = %s, want %s", got, want)
	}
}

func TestImmutablePoolAppliesPragmasToEveryConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.sqlite")
	writer, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, execErr := writer.ExecContext(t.Context(), "CREATE TABLE dummy (id INTEGER)")
	if err := errors.Join(execErr, writer.Close()); err != nil {
		t.Fatal(err)
	}
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := db.Stats().MaxOpenConnections; got != 2 {
		t.Fatalf("max connections = %d, want 2", got)
	}
	for n := range 2 {
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close() // Keep both in use while verifying the pool limit.
		for pragma, want := range map[string]int{"cache_size": -4096, "mmap_size": 0, "query_only": 1} {
			var got int
			if err := conn.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil || got != want {
				t.Errorf("connection %d: %s = %d, %v; want %d", n+1, pragma, got, err, want)
			}
		}
		if _, err := conn.ExecContext(t.Context(), "PRAGMA query_only=OFF"); err != nil {
			t.Fatal(err)
		}
		// Even if query_only is disabled, the file itself was opened read-only.
		if _, err := conn.ExecContext(t.Context(), "INSERT INTO dummy VALUES (1)"); err == nil {
			t.Fatal("reader connection wrote to the file")
		}
	}
	i := &Index{db: db}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	if _, err := i.Search(ctx, Query{Text: "Đức Mẹ"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("search waiting for a pooled connection: %v", err)
	}
	if stats := db.Stats(); stats.InUse != 2 || stats.WaitCount != 1 {
		t.Fatalf("unexpected pool stats: %+v", stats)
	}
}
