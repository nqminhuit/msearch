package archive

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCrashBetweenRenamesRollsForward(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	meta := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	s.afterContentRename = func() error { return errCrash }
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV2)); !errors.Is(err, errCrash) {
		t.Fatalf("WriteDocument error = %v, want %v", err, errCrash)
	}
	if _, _, err := ReadDocument(dir, meta.Collection, meta.SourceID, meta.ID); !errors.Is(err, ErrInconsistent) {
		t.Fatalf("ReadDocument between renames error = %v, want ErrInconsistent", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = openTestStore(t, dir, testLimits())
	rep, err := s.Reconcile(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if rep.RolledForward != 1 || rep.Updated != 1 {
		t.Fatalf("Reconcile report = %+v, want RolledForward 1 and Updated 1", rep)
	}
	_, content, err := ReadDocument(dir, meta.Collection, meta.SourceID, meta.ID)
	if err != nil || string(content) != contentV2 {
		t.Fatalf("content after roll forward = %q, %v; want %q", content, err, contentV2)
	}
	for _, name := range []string{stagedContent, stagedMetadata} {
		if _, err := os.Stat(docFile(dir, meta, name)); !os.IsNotExist(err) {
			t.Fatalf("staged file %s left behind: %v", name, err)
		}
	}
}

func TestReconcileRollsBackStrayStagedContent(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	meta := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docFile(dir, meta, stagedContent), []byte("<main>stray</main>"), fileMode); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Reconcile(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if rep.RolledBack != 1 {
		t.Fatalf("Reconcile report = %+v, want RolledBack 1", rep)
	}
	if _, err := os.Stat(docFile(dir, meta, stagedContent)); !os.IsNotExist(err) {
		t.Fatalf("stray staged file left behind: %v", err)
	}
	_, content, err := ReadDocument(dir, meta.Collection, meta.SourceID, meta.ID)
	if err != nil || string(content) != contentV1 {
		t.Fatalf("content = %q, %v; want %q", content, err, contentV1)
	}
}

func TestReconcileRemovesInterruptedFirstWrite(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	meta := testMeta("Synthetic title")
	docPath := docDir(dir, meta.Collection, meta.SourceID, meta.ID)
	if err := os.MkdirAll(docPath, dirMode); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{stagedContent, stagedMetadata} {
		if err := os.WriteFile(filepath.Join(docPath, name), []byte("partial"), fileMode); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := s.Reconcile(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if rep.RolledBack != 2 {
		t.Fatalf("Reconcile report = %+v, want RolledBack 2", rep)
	}
	if _, err := os.Stat(docPath); !os.IsNotExist(err) {
		t.Fatalf("empty document directory left behind: %v", err)
	}
}

func TestReconcileRemovesRowWhoseDirectoryIsGone(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	meta := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(docDir(dir, meta.Collection, meta.SourceID, meta.ID)); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Reconcile(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Removed != 1 {
		t.Fatalf("Reconcile report = %+v, want Removed 1", rep)
	}
	if n := stateRowCount(t, dir); n != 0 {
		t.Fatalf("state rows = %d, want 0", n)
	}
}

func TestReconcileKeepsHashMismatchedDocument(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	meta := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	tampered := []byte("<main>changed on disk</main>")
	if err := os.WriteFile(docFile(dir, meta, ContentName), tampered, fileMode); err != nil {
		t.Fatal(err)
	}
	metaBefore, err := os.ReadFile(docFile(dir, meta, MetadataName))
	if err != nil {
		t.Fatal(err)
	}

	rep, err := s.Reconcile(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Inconsistent != 1 || rep.Removed != 0 || rep.Updated != 0 {
		t.Fatalf("Reconcile report = %+v, want Inconsistent 1 only", rep)
	}
	if got, _ := os.ReadFile(docFile(dir, meta, ContentName)); string(got) != string(tampered) {
		t.Fatalf("content.html was modified by Reconcile: %q", got)
	}
	if got, _ := os.ReadFile(docFile(dir, meta, MetadataName)); string(got) != string(metaBefore) {
		t.Fatal("metadata.json was modified by Reconcile")
	}
	var hash string
	queryState(t, dir, `SELECT content_hash FROM documents WHERE id = ?`, &hash, meta.ID)
	if hash != testHash(contentV1) {
		t.Fatalf("state content_hash = %s, want the original %s", hash, testHash(contentV1))
	}
}

func TestReconcileCountsOneFileDocumentAsInconsistent(t *testing.T) {
	cases := []struct{ name, file string }{
		{"content only", ContentName},
		{"metadata only", MetadataName},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openTestStore(t, dir, testLimits())
			meta := testMeta("Synthetic title")
			docPath := docDir(dir, meta.Collection, meta.SourceID, meta.ID)
			if err := os.MkdirAll(docPath, dirMode); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(docPath, c.file), []byte("{}"), fileMode); err != nil {
				t.Fatal(err)
			}
			rep, err := s.Reconcile(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if rep.Inconsistent != 1 || rep.Added != 0 {
				t.Fatalf("Reconcile report = %+v, want Inconsistent 1", rep)
			}
		})
	}
}

func TestCrashBeforeContentRenameRollsBack(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	meta := testMeta("Synthetic title")
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Staged v2 files as a crash before the content rename leaves them: valid metadata whose hash is not the installed content.
	next := meta
	next.Title = "Unpublished synthetic title"
	next.FormatVersion = formatVersion
	next.ContentHash = hashContent([]byte(contentV2))
	next.ArchivePath = relPath(meta.Collection, meta.SourceID, meta.ID)
	nextBytes, err := next.encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docFile(dir, meta, stagedContent), []byte(contentV2), fileMode); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docFile(dir, meta, stagedMetadata), nextBytes, fileMode); err != nil {
		t.Fatal(err)
	}

	s = openTestStore(t, dir, testLimits())
	rep, err := s.Reconcile(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if rep.RolledBack != 2 || rep.RolledForward != 0 || rep.Inconsistent != 0 {
		t.Fatalf("Reconcile report = %+v, want RolledBack 2 and nothing rolled forward", rep)
	}
	got, content, err := ReadDocument(dir, meta.Collection, meta.SourceID, meta.ID)
	if err != nil || string(content) != contentV1 || got.Title != meta.Title {
		t.Fatalf("after rollback: title %q, content %q, err %v; want v1", got.Title, content, err)
	}
	for _, name := range []string{stagedContent, stagedMetadata} {
		if _, err := os.Stat(docFile(dir, meta, name)); !os.IsNotExist(err) {
			t.Fatalf("staged file %s left behind: %v", name, err)
		}
	}
}
