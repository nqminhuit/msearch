package arcsearch

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"msearch/internal/archive"
	"msearch/internal/config"
)

// queryAll returns the ordered ID and snippet of each result for every query.
func queryAll(t testing.TB, path string, queries []string) [][]string {
	t.Helper()
	idx := openIndex(t, path)
	var out [][]string
	for _, q := range queries {
		var rows []string
		for _, r := range search(t, idx, Query{Text: q}).Results {
			rows = append(rows, r.ID+" "+snippetText(r))
		}
		out = append(out, rows)
	}
	return out
}

func leftoverTemp(t testing.TB, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, ".arcindex-*"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

func requireAbsent(t testing.TB, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s: Lstat error = %v, want not exist", path, err)
	}
}

func TestBuildRebuildIsEquivalent(t *testing.T) {
	dir := makeArchive(t,
		tdoc("r1", "Widget guide", "<h2>Widget setup</h2><p>widget tuning steps</p>"),
		tdoc("r2", "Shared notes", "<p>shared widget and gadget</p>"),
		tdoc("r3", "Gadget", "<pre>go test ./...</pre><p>gadget gadget</p>"),
		tdoc("r4", "Cancel", "<p>context.WithCancel usage</p>"),
		tdoc("r5", "Plain", "<p>plain text about gadgets</p>"),
	)
	queries := []string{"widget", "gadget", "context.WithCancel", "go test", "shared gadget"}
	out := filepath.Join(dir, archive.SnapshotName)
	first, err := Build(t.Context(), dir, out)
	if err != nil {
		t.Fatalf("first Build: %v", err)
	}
	before := queryAll(t, out, queries)
	for _, name := range []string{archive.SnapshotName, archive.StateDBName} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatalf("remove %s: %v", name, err)
		}
	}
	second, err := Build(t.Context(), dir, out)
	if err != nil {
		t.Fatalf("second Build: %v", err)
	}
	if first.ContentID != second.ContentID || first.DocumentCount != second.DocumentCount {
		t.Fatalf("content ID %q (%d docs) vs %q (%d docs)", first.ContentID, first.DocumentCount, second.ContentID, second.DocumentCount)
	}
	if after := queryAll(t, out, queries); !reflect.DeepEqual(before, after) {
		t.Fatalf("results after rebuild = %q, want %q", after, before)
	}
}

func TestBuildRefusesExistingOutput(t *testing.T) {
	dir := makeArchive(t, tdoc("existing", "Existing", testBody))
	out := filepath.Join(dir, archive.SnapshotName)
	const sentinel = "existing index bytes"
	if err := os.WriteFile(out, []byte(sentinel), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(t.Context(), dir, out); err == nil {
		t.Fatal("Build over an existing output succeeded")
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != sentinel {
		t.Fatalf("existing output changed to %q", got)
	}
}

func TestBuildLockHeldFails(t *testing.T) {
	dir := makeArchive(t, tdoc("locked", "Locked", testBody))
	lock, err := archive.AcquireLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	out := filepath.Join(dir, archive.SnapshotName)
	if _, err := Build(t.Context(), dir, out); !errors.Is(err, archive.ErrLocked) {
		t.Fatalf("Build error = %v, want ErrLocked", err)
	}
	requireAbsent(t, out)
}

func TestBuildSkipsCorruptDocument(t *testing.T) {
	docs := []testDoc{
		tdoc("ok-1", "Intact one", "<p>intact text</p>"),
		tdoc("bad-1", "Damaged", "<p>original text</p>"),
		tdoc("ok-2", "Intact two", "<p>more intact text</p>"),
	}
	dir := makeArchive(t, docs...)
	bad := archive.DocumentID(config.CollectionDocs, testSourceID, testVersion, "bad-1")
	content := filepath.Join(dir, testArchivesDir, config.CollectionDocs, testSourceID, bad, archive.ContentName)
	if err := os.WriteFile(content, []byte("<p>tampered text</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	art, err := Build(t.Context(), dir, filepath.Join(dir, archive.SnapshotName))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(art.Skipped) != 1 || art.Skipped[0].Location.ID != bad || art.Skipped[0].Reason == "" {
		t.Fatalf("Skipped = %+v, want only the damaged document with a reason", art.Skipped)
	}
	if art.DocumentCount != 2 {
		t.Fatalf("DocumentCount = %d, want 2", art.DocumentCount)
	}
}

func TestBuildEmptyArchiveLeavesNoOutput(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, archive.SnapshotName)
	if _, err := Build(t.Context(), dir, out); err == nil {
		t.Fatal("Build of an empty archive succeeded")
	}
	requireAbsent(t, out)
	if left := leftoverTemp(t, dir); len(left) != 0 {
		t.Fatalf("temporary files left: %q", left)
	}
}

func TestBuildCancelledContextLeavesNoOutput(t *testing.T) {
	dir := makeArchive(t, tdoc("cancelled", "Cancelled", testBody))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out := filepath.Join(dir, archive.SnapshotName)
	if _, err := Build(ctx, dir, out); !errors.Is(err, context.Canceled) {
		t.Fatalf("Build error = %v, want context.Canceled", err)
	}
	requireAbsent(t, out)
	if left := leftoverTemp(t, dir); len(left) != 0 {
		t.Fatalf("temporary files left: %q", left)
	}
}

// mutatedIndex builds an index and applies one SQL statement to it.
func mutatedIndex(t testing.TB, stmt string) string {
	t.Helper()
	path := buildIndex(t, makeArchive(t, tdoc("mutated", "Mutated", testBody)))
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(stmt); err != nil {
		t.Fatalf("mutate %q: %v", stmt, err)
	}
	return path
}

func TestOpenRejectsIncompatibleIndex(t *testing.T) {
	cases := []struct{ name, stmt string }{
		{"wrong user_version", "PRAGMA user_version = 2"},
		{"wrong tokenizer", "UPDATE metadata SET value = 'trigram' WHERE key = 'tokenizer'"},
		{"missing metadata key", "DELETE FROM metadata WHERE key = 'content_id'"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Open(t.Context(), mutatedIndex(t, c.stmt)); err == nil {
				t.Fatal("Open accepted the index")
			}
		})
	}
	t.Run("non-regular path", func(t *testing.T) {
		if _, err := Open(t.Context(), t.TempDir()); err == nil {
			t.Fatal("Open accepted a directory")
		}
	})
}

func TestBuildNeverCreatesStateDB(t *testing.T) {
	dir := makeArchive(t, tdoc("isolated", "Isolated", testBody))
	if err := os.Remove(filepath.Join(dir, archive.StateDBName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(t.Context(), dir, filepath.Join(dir, archive.SnapshotName)); err != nil {
		t.Fatalf("Build: %v", err)
	}
	requireAbsent(t, filepath.Join(dir, archive.StateDBName))
}
