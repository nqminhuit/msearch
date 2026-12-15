package archive

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"msearch/internal/config"
	archivemigrations "msearch/migrations/archive"
)

const (
	testSourceID  = "synthetic-docs"
	testKey       = "synthetic-doc-1"
	otherKey      = "synthetic-doc-2"
	badCollection = "hymns"
	contentV1     = "<main>first synthetic version</main>"
	contentV2     = "<main>second synthetic version</main>"
	// Same length as contentV1, different bytes.
	contentV1Same = "<main>third synthetic version</main>"
)

var (
	testFetchedAt = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	errCrash      = errors.New("simulated crash")
)

func testLimits() config.ArchiveLimits {
	return config.ArchiveLimits{MaxTotalBytes: 1 << 30, MaxResponseBytes: 1 << 20, MaxAssetBytes: 1 << 20, MinFreeDiskBytes: 1 << 20}
}

// openTestStore opens dir with ample free disk space and closes the store at test end.
func openTestStore(t *testing.T, dir string, limits config.ArchiveLimits) *Store {
	t.Helper()
	s, err := Open(t.Context(), dir, limits)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	s.freeSpace = func(string) (uint64, error) { return 1 << 40, nil }
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func testMetaFor(key, title string) Metadata {
	m := Metadata{Collection: config.CollectionDocs, SourceID: testSourceID, Version: "v1", SourceDocumentID: key,
		Title: title, Status: StatusComplete, FetchedAt: testFetchedAt}
	m.ID = DocumentID(m.Collection, m.SourceID, m.Version, key)
	return m
}

func testMeta(title string) Metadata { return testMetaFor(testKey, title) }

func testHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func docFile(dir string, m Metadata, name string) string {
	return filepath.Join(docDir(dir, m.Collection, m.SourceID, m.ID), name)
}

// documentFiles lists every regular file under archives/.
func documentFiles(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(filepath.Join(dir, archivesDir), func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// queryState reads one value from the state database with a separate connection.
func queryState(t *testing.T, dir string, query string, dest any, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(dir, StateDBName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(query, args...).Scan(dest); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
}

func stateRowCount(t *testing.T, dir string) int {
	t.Helper()
	var n int
	queryState(t, dir, `SELECT count(*) FROM documents`, &n)
	return n
}

func TestDocumentIDIsStableAndDistinct(t *testing.T) {
	const pattern = `^[0-9a-f]{32}$`
	base := DocumentID(config.CollectionDocs, testSourceID, "v1", testKey)
	if again := DocumentID(config.CollectionDocs, testSourceID, "v1", testKey); again != base {
		t.Fatalf("DocumentID not deterministic: %s then %s", base, again)
	}
	if !regexp.MustCompile(pattern).MatchString(base) {
		t.Fatalf("DocumentID = %q, want 32 lowercase hex characters", base)
	}
	for name, id := range map[string]string{
		"version":    DocumentID(config.CollectionDocs, testSourceID, "v2", testKey),
		"collection": DocumentID("qa", testSourceID, "v1", testKey),
		"source":     DocumentID(config.CollectionDocs, "other-docs", "v1", testKey),
		"key":        DocumentID(config.CollectionDocs, testSourceID, "v1", otherKey),
	} {
		if id == base {
			t.Errorf("DocumentID ignores %s", name)
		}
	}
	if DocumentID("a", "bc", "v1", testKey) == DocumentID("ab", "c", "v1", testKey) {
		t.Fatal("DocumentID collides when field boundaries move")
	}
}

func TestReadDocumentWithoutStateDatabase(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	meta := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, StateDBName)); err != nil {
		t.Fatal(err)
	}

	got, content, err := ReadDocument(dir, meta.Collection, meta.SourceID, meta.ID)
	if err != nil {
		t.Fatalf("ReadDocument: %v", err)
	}
	if string(content) != contentV1 {
		t.Fatalf("content = %q, want %q", content, contentV1)
	}
	if got.ID != meta.ID || got.Title != meta.Title || got.FormatVersion != formatVersion ||
		got.ContentHash != testHash(contentV1) || got.ArchivePath != "archives/docs/"+testSourceID+"/"+meta.ID {
		t.Fatalf("metadata = %+v", got)
	}
	if !got.FetchedAt.Equal(testFetchedAt) || got.FetchedAt.Location() != time.UTC {
		t.Fatalf("fetched_at = %v, want %v in UTC", got.FetchedAt, testFetchedAt)
	}
	raw, err := os.ReadFile(docFile(dir, meta, MetadataName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"fetched_at": "2026-12-01T09:30:00Z"`) {
		t.Fatalf("metadata.json does not store fetched_at in UTC:\n%s", raw)
	}
}

func TestCrashBeforeStateWriteIsRecovered(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	s.beforeState = func() error { return errCrash }
	meta := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); !errors.Is(err, errCrash) {
		t.Fatalf("WriteDocument error = %v, want %v", err, errCrash)
	}
	if _, _, err := ReadDocument(dir, meta.Collection, meta.SourceID, meta.ID); err != nil {
		t.Fatalf("files unreadable after crash: %v", err)
	}
	if n := stateRowCount(t, dir); n != 0 {
		t.Fatalf("state rows after crash = %d, want 0", n)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = openTestStore(t, dir, testLimits())
	rep, err := s.Reconcile(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Added != 1 {
		t.Fatalf("Reconcile report = %+v, want Added 1", rep)
	}
	var hash string
	queryState(t, dir, `SELECT content_hash FROM documents WHERE id = ?`, &hash, meta.ID)
	if hash != testHash(contentV1) {
		t.Fatalf("state content_hash = %s, want %s", hash, testHash(contentV1))
	}
}

func TestQuotaRefusesSecondDocument(t *testing.T) {
	dir := t.TempDir()
	first, second := testMeta("First"), testMetaFor(otherKey, "Second")
	s := openTestStore(t, dir, testLimits())
	if _, err := s.WriteDocument(t.Context(), first, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	usage := s.Usage()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// The budget now fits exactly the first document.
	s = openTestStore(t, dir, config.ArchiveLimits{MaxTotalBytes: usage, MaxResponseBytes: usage, MaxAssetBytes: usage, MinFreeDiskBytes: 1024})
	if _, err := s.WriteDocument(t.Context(), second, []byte(contentV2)); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("second document error = %v, want ErrQuotaExceeded", err)
	}
	if _, _, err := ReadDocument(dir, first.Collection, first.SourceID, first.ID); err != nil {
		t.Fatalf("first document damaged: %v", err)
	}
	if _, err := os.Stat(docDir(dir, second.Collection, second.SourceID, second.ID)); !os.IsNotExist(err) {
		t.Fatalf("refused document left a directory: %v", err)
	}
	if n := len(documentFiles(t, dir)); n != 2 {
		t.Fatalf("archive files = %d, want 2", n)
	}
	if n := stateRowCount(t, dir); n != 1 {
		t.Fatalf("state rows = %d, want 1", n)
	}
	if got := s.Usage(); got != usage {
		t.Fatalf("Usage after refusal = %d, want %d", got, usage)
	}

	// Same-size replacement adds no bytes, so it fits the full budget.
	if _, err := s.WriteDocument(t.Context(), first, []byte(contentV1Same)); err != nil {
		t.Fatalf("same-size replacement: %v", err)
	}
	if got := s.Usage(); got != usage {
		t.Fatalf("Usage after replacement = %d, want %d", got, usage)
	}
	_, content, err := ReadDocument(dir, first.Collection, first.SourceID, first.ID)
	if err != nil || string(content) != contentV1Same {
		t.Fatalf("replaced content = %q, %v; want %q", content, err, contentV1Same)
	}
}

func TestWriteRefusedBeforeAnyFileChange(t *testing.T) {
	cases := []struct {
		name    string
		limits  config.ArchiveLimits
		free    uint64
		content string
		want    error
	}{
		{"larger than max_response_bytes", config.ArchiveLimits{MaxTotalBytes: 1 << 30, MaxResponseBytes: 10, MaxAssetBytes: 10, MinFreeDiskBytes: 1024}, 1 << 40, "eleven byte", ErrTooLarge},
		{"free space below minimum", testLimits(), 1<<20 - 1, contentV1, ErrLowDiskSpace},
		{"free space at minimum but short of minimum plus document", testLimits(), 1 << 20, contentV1, ErrLowDiskSpace},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openTestStore(t, dir, c.limits)
			s.freeSpace = func(string) (uint64, error) { return c.free, nil }
			meta := testMeta("Synthetic title")
			if _, err := s.WriteDocument(t.Context(), meta, []byte(c.content)); !errors.Is(err, c.want) {
				t.Fatalf("WriteDocument error = %v, want %v", err, c.want)
			}
			if n := len(documentFiles(t, dir)); n != 0 {
				t.Fatalf("archive files = %d, want 0", n)
			}
			if n := stateRowCount(t, dir); n != 0 {
				t.Fatalf("state rows = %d, want 0", n)
			}
			if got := s.Usage(); got != 0 {
				t.Fatalf("Usage = %d, want 0", got)
			}
		})
	}
}

func TestRewriteUnchangedKeepsFirstFetchTime(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	meta := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, name := range []string{ContentName, MetadataName} {
		if err := os.Chtimes(docFile(dir, meta, name), past, past); err != nil {
			t.Fatal(err)
		}
	}

	later := meta
	later.FetchedAt = testFetchedAt.Add(time.Hour)
	res, err := s.WriteDocument(t.Context(), later, []byte(contentV1))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Unchanged || !res.Metadata.FetchedAt.Equal(testFetchedAt) {
		t.Fatalf("WriteResult = %+v, want Unchanged with fetched_at %v", res, testFetchedAt)
	}
	got, _, err := ReadDocument(dir, meta.Collection, meta.SourceID, meta.ID)
	if err != nil || !got.FetchedAt.Equal(testFetchedAt) {
		t.Fatalf("stored fetched_at = %v, %v; want %v", got.FetchedAt, err, testFetchedAt)
	}
	for _, name := range []string{ContentName, MetadataName} {
		info, err := os.Stat(docFile(dir, meta, name))
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(past) {
			t.Fatalf("%s was rewritten: mtime %v, want %v", name, info.ModTime(), past)
		}
	}
}

func TestRewriteWithNewTitleRewritesMetadata(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	meta := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	renamed := testMeta("Renamed synthetic title")
	res, err := s.WriteDocument(t.Context(), renamed, []byte(contentV1))
	if err != nil {
		t.Fatal(err)
	}
	if res.Unchanged {
		t.Fatal("title change reported as Unchanged")
	}
	got, content, err := ReadDocument(dir, meta.Collection, meta.SourceID, meta.ID)
	if err != nil || got.Title != "Renamed synthetic title" || string(content) != contentV1 {
		t.Fatalf("after rewrite: title %q, content %q, err %v", got.Title, content, err)
	}
}

func TestWriteRejectsInvalidMetadataWithoutWriting(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(m *Metadata)
	}{
		{"bad collection", func(m *Metadata) { m.Collection = badCollection }},
		{"bad source id", func(m *Metadata) { m.SourceID = "Bad_Source" }},
		{"id does not match", func(m *Metadata) { m.ID = strings.Repeat("0", 32) }},
		{"no source_document_id or canonical_url", func(m *Metadata) { m.SourceDocumentID = "" }},
		{"bad status", func(m *Metadata) { m.Status = "draft" }},
		{"empty title", func(m *Metadata) { m.Title = "" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openTestStore(t, dir, testLimits())
			meta := testMeta("Synthetic title")
			c.mutate(&meta)
			if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err == nil {
				t.Fatal("WriteDocument accepted invalid metadata")
			}
			if n := len(documentFiles(t, dir)); n != 0 {
				t.Fatalf("archive files = %d, want 0", n)
			}
			if n := stateRowCount(t, dir); n != 0 {
				t.Fatalf("state rows = %d, want 0", n)
			}
			if got := s.Usage(); got != 0 {
				t.Fatalf("Usage = %d, want 0", got)
			}
		})
	}
}

func TestOpenLocksDirectory(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	if _, err := Open(t.Context(), dir, testLimits()); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Open error = %v, want ErrLocked", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(t.Context(), dir, testLimits())
	if err != nil {
		t.Fatalf("Open after Close: %v", err)
	}
	_ = reopened.Close()
}

func TestOpenMissingDirectoryFails(t *testing.T) {
	if _, err := Open(t.Context(), filepath.Join(t.TempDir(), "missing"), testLimits()); err == nil {
		t.Fatal("Open succeeded on a missing directory")
	}
}

func TestUsageSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	if _, err := s.WriteDocument(t.Context(), testMeta("Synthetic title"), []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	before := s.Usage()
	if before <= 0 {
		t.Fatalf("Usage after write = %d, want > 0", before)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openTestStore(t, dir, testLimits())
	if got := reopened.Usage(); got != before {
		t.Fatalf("Usage after reopen = %d, want %d", got, before)
	}
}

func TestMigrationsSetSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	var version int
	queryState(t, dir, `PRAGMA user_version`, &version)
	if want := len(archivemigrations.Scripts()); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

func TestOpenRefusesNewerSchemaAndReleasesLock(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(dir, StateDBName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := Open(t.Context(), dir, testLimits()); err == nil || errors.Is(err, ErrLocked) {
		t.Fatalf("Open error = %v, want a schema version error", err)
	}
	lock, err := AcquireLock(dir)
	if err != nil {
		t.Fatalf("lock still held after failed Open: %v", err)
	}
	_ = lock.Release()
}

func TestStoreWritesOnlyArchiveFiles(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	meta := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	s.afterContentRename = func() error { return errCrash }
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV2)); !errors.Is(err, errCrash) {
		t.Fatalf("crash write error = %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, dir, testLimits())
	if _, err := s.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}

	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name := e.Name(); name == "state.sqlite" || name == "search.sqlite" {
			t.Errorf("unexpected file %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// diskUsage sums the regular files under archives/ and assets/.
func diskUsage(t *testing.T, dir string) int64 {
	t.Helper()
	var total int64
	for _, sub := range []string{archivesDir, assetsDir} {
		err := filepath.WalkDir(filepath.Join(dir, sub), func(_ string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.Type().IsRegular() {
				info, err := e.Info()
				if err != nil {
					return err
				}
				total += info.Size()
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return total
}

func TestUsageMatchesDiskAfterFailedWrite(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	meta := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	s.afterContentRename = func() error { return errCrash }
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV2+" plus extra bytes")); !errors.Is(err, errCrash) {
		t.Fatalf("WriteDocument error = %v, want %v", err, errCrash)
	}
	if got, want := s.Usage(), diskUsage(t, dir); got != want {
		t.Fatalf("Usage = %d, want %d bytes on disk", got, want)
	}
}
