package archive

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"msearch/internal/config"
)

// Document statuses.
const (
	StatusComplete = "complete"
	StatusPartial  = "partial"

	formatVersion = 1
	hashPrefix    = "sha256:"
)

// Metadata is the content of metadata.json next to content.html.
type Metadata struct {
	FormatVersion    int        `json:"format_version"` // set by the store
	ID               string     `json:"id"`
	Collection       string     `json:"collection"`
	SourceID         string     `json:"source_id"`
	SourceDocumentID string     `json:"source_document_id,omitempty"`
	CanonicalURL     string     `json:"canonical_url,omitempty"`
	Title            string     `json:"title"`
	Version          string     `json:"version,omitempty"`
	Language         string     `json:"language,omitempty"`
	Authors          []string   `json:"authors,omitempty"`
	License          string     `json:"license,omitempty"`
	Attribution      string     `json:"attribution,omitempty"`
	PublishedAt      *time.Time `json:"published_at,omitempty"`
	UpdatedAt        *time.Time `json:"updated_at,omitempty"`
	FetchedAt        time.Time  `json:"fetched_at"`
	ContentHash      string     `json:"content_hash"` // "sha256:<hex>" of content.html; set by the store
	ArchivePath      string     `json:"archive_path"` // set by the store
	Status           string     `json:"status"`
}

func (m Metadata) key() string {
	if m.SourceDocumentID != "" {
		return m.SourceDocumentID
	}
	return m.CanonicalURL
}

// Validate checks the fields the caller controls.
func (m Metadata) Validate() error {
	switch {
	case !config.ValidArchiveCollection(m.Collection):
		return errors.New("archive: invalid collection")
	case !sourceIDPattern.MatchString(m.SourceID):
		return errors.New("archive: invalid source_id")
	case m.Title == "":
		return errors.New("archive: title is required")
	case m.key() == "":
		return errors.New("archive: source_document_id or canonical_url is required")
	case m.ID != DocumentID(m.Collection, m.SourceID, m.Version, m.key()):
		return errors.New("archive: id does not match collection, source_id, version and document key")
	case m.Status != StatusComplete && m.Status != StatusPartial:
		return fmt.Errorf("archive: status must be %q or %q", StatusComplete, StatusPartial)
	case m.FetchedAt.IsZero():
		return errors.New("archive: fetched_at is required")
	}
	return nil
}

// normalized returns a copy with all times in UTC.
func (m Metadata) normalized() Metadata {
	m.FetchedAt = m.FetchedAt.UTC()
	for _, p := range []**time.Time{&m.PublishedAt, &m.UpdatedAt} {
		if *p != nil {
			t := (*p).UTC()
			*p = &t
		}
	}
	return m
}

// encode is deterministic: indented JSON with a trailing newline.
func (m Metadata) encode() ([]byte, error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("archive: encode metadata: %w", err)
	}
	return append(b, '\n'), nil
}

func decodeMetadata(b []byte) (Metadata, error) {
	var m Metadata
	if err := json.Unmarshal(b, &m); err != nil {
		return Metadata{}, fmt.Errorf("decode metadata: %w", err)
	}
	return m, nil
}

func hashContent(content []byte) string {
	sum := sha256.Sum256(content)
	return hashPrefix + hex.EncodeToString(sum[:])
}
