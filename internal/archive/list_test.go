package archive

import (
	"os"
	"path/filepath"
	"testing"

	"msearch/internal/config"
)

const (
	listOtherSource = "other-source"
	listStrayFile   = "stray.txt"
)

func listMeta(collection, sourceID, key string) Metadata {
	m := Metadata{Collection: collection, SourceID: sourceID, Version: "v1", SourceDocumentID: key,
		Title: "Synthetic " + key, Status: StatusComplete, FetchedAt: testFetchedAt}
	m.ID = DocumentID(collection, sourceID, m.Version, key)
	return m
}

func TestListDocumentsSortsAndCountsSkipped(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir, testLimits())
	notes := listMeta(config.CollectionNotes, testSourceID, "synthetic-note")
	other := listMeta(config.CollectionDocs, listOtherSource, "synthetic-other")
	docs := listMeta(config.CollectionDocs, testSourceID, testKey)
	for _, m := range []Metadata{notes, other, docs} {
		if _, err := store.WriteDocument(t.Context(), m, []byte(contentV1)); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(dir, archivesDir)
	if err := os.WriteFile(filepath.Join(root, listStrayFile), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(root, config.CollectionDocs, ".hidden"), filepath.Join(root, config.CollectionDocs, "Bad_Source")} {
		if err := os.Mkdir(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	locs, skipped, err := ListDocuments(dir)
	if err != nil {
		t.Fatalf("ListDocuments: %v", err)
	}
	want := []Location{
		{Collection: config.CollectionDocs, SourceID: listOtherSource, ID: other.ID},
		{Collection: config.CollectionDocs, SourceID: testSourceID, ID: docs.ID},
		{Collection: config.CollectionNotes, SourceID: testSourceID, ID: notes.ID},
	}
	if len(locs) != len(want) {
		t.Fatalf("locations = %v, want %v", locs, want)
	}
	for i := range want {
		if locs[i] != want[i] {
			t.Fatalf("location %d = %+v, want %+v", i, locs[i], want[i])
		}
	}
	if skipped != 3 {
		t.Fatalf("skipped = %d, want 3", skipped)
	}
}

func TestListDocumentsWithoutArchivesDir(t *testing.T) {
	locs, skipped, err := ListDocuments(t.TempDir())
	if err != nil {
		t.Fatalf("ListDocuments: %v", err)
	}
	if len(locs) != 0 || skipped != 0 {
		t.Fatalf("got %d locations and %d skipped, want none", len(locs), skipped)
	}
}
