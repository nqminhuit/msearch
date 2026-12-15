package archive

import (
	"errors"
	"os"
	"strings"
	"testing"

	"msearch/internal/config"
)

func TestReadDocumentRejectsUnsafeLocation(t *testing.T) {
	dir := t.TempDir()
	meta := testMeta("Synthetic title")
	s := openTestStore(t, dir, testLimits())
	if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, collection, sourceID, id string }{
		{"parent traversal in id", config.CollectionDocs, testSourceID, "../" + meta.ID},
		{"non-hex id", config.CollectionDocs, testSourceID, strings.Repeat("g", 32)},
		{"short id", config.CollectionDocs, testSourceID, meta.ID[:31]},
		{"parent traversal in source", config.CollectionDocs, "../docs", meta.ID},
		{"unknown collection", badCollection, testSourceID, meta.ID},
		{"traversal in collection", "../docs", testSourceID, meta.ID},
		{"invalid source id", config.CollectionDocs, "Bad_Source", meta.ID},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, content, err := ReadDocument(dir, c.collection, c.sourceID, c.id)
			if !errors.Is(err, ErrNotFound) {
				t.Fatalf("ReadDocument error = %v, want ErrNotFound", err)
			}
			if content != nil || got.ID != "" {
				t.Fatalf("ReadDocument returned data for an invalid location: %+v, %q", got, content)
			}
		})
	}
}

func TestReadDocumentRejectsMetadataThatDisagreesWithDirectory(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(m *Metadata)
	}{
		{"unsupported format_version", func(m *Metadata) { m.FormatVersion = 2 }},
		{"archive_path names another directory", func(m *Metadata) { m.ArchivePath = "archives/docs/" + testSourceID + "/elsewhere" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openTestStore(t, dir, testLimits())
			meta := testMeta("Synthetic title")
			if _, err := s.WriteDocument(t.Context(), meta, []byte(contentV1)); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(docFile(dir, meta, MetadataName))
			if err != nil {
				t.Fatal(err)
			}
			m, err := decodeMetadata(raw)
			if err != nil {
				t.Fatal(err)
			}
			c.mutate(&m)
			edited, err := m.encode()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(docFile(dir, meta, MetadataName), edited, fileMode); err != nil {
				t.Fatal(err)
			}
			if _, _, err := ReadDocument(dir, meta.Collection, meta.SourceID, meta.ID); !errors.Is(err, ErrInconsistent) {
				t.Fatalf("ReadDocument error = %v, want ErrInconsistent", err)
			}
		})
	}
}
