package archive

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ReadDocument reads a document from the archive files alone, without the
// state database or the writer lock. A reader can see ErrInconsistent for an
// instant while a writer replaces a document; treat that as transient.
func ReadDocument(dir, collection, sourceID, id string) (Metadata, []byte, error) {
	if !validLocation(collection, sourceID, id) {
		return Metadata{}, nil, fmt.Errorf("%w: invalid collection, source or id", ErrNotFound)
	}
	return loadDoc(docDir(dir, collection, sourceID, id), collection, sourceID, id)
}

// loadDoc reads and cross-checks one document directory.
func loadDoc(path, collection, sourceID, id string) (Metadata, []byte, error) {
	metaBytes, err := os.ReadFile(filepath.Join(path, MetadataName))
	if err != nil {
		return Metadata{}, nil, readErr(err)
	}
	content, err := os.ReadFile(filepath.Join(path, ContentName))
	if err != nil {
		return Metadata{}, nil, readErr(err)
	}
	meta, err := decodeMetadata(metaBytes)
	if err != nil {
		return Metadata{}, nil, fmt.Errorf("%w: %w", ErrInconsistent, err)
	}
	if err := meta.Validate(); err != nil {
		return Metadata{}, nil, fmt.Errorf("%w: %w", ErrInconsistent, err)
	}
	switch {
	case meta.FormatVersion != formatVersion:
		return Metadata{}, nil, fmt.Errorf("%w: unsupported format_version %d", ErrInconsistent, meta.FormatVersion)
	case meta.ID != id || meta.Collection != collection || meta.SourceID != sourceID || meta.ArchivePath != relPath(collection, sourceID, id):
		return Metadata{}, nil, fmt.Errorf("%w: metadata does not match its location", ErrInconsistent)
	case meta.ContentHash != hashContent(content):
		return Metadata{}, nil, fmt.Errorf("%w: content hash mismatch", ErrInconsistent)
	}
	return meta, content, nil
}

func readErr(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	return fmt.Errorf("archive: read document: %w", err)
}
