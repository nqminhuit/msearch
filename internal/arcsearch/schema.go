package arcsearch

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"msearch/internal/config"
)

const (
	// SchemaVersion is stored in PRAGMA user_version; it is independent of the hymn snapshot.
	SchemaVersion = 1
	// BuilderVersion identifies the builder implementation independently of the format.
	BuilderVersion = "1"
	// Tokenizer is the FTS5 tokenizer spec; Co keeps private-use characters inside words.
	Tokenizer = "unicode61 remove_diacritics 2 categories 'L* N* Co M*'"

	MaxQueryRunes    = 500
	MaxQueryWords    = 32
	PageSize         = 20
	MaxPage          = 50
	SnippetTokens    = 32
	MaxSymbolRunes   = 64
	MaxSymbolsPerDoc = 4096
	MaxFilterRunes   = 64
)

const (
	metaSchemaVersion  = "schema_version"
	metaBuilderVersion = "builder_version"
	metaBuiltAt        = "built_at"
	metaContentID      = "content_id"
	metaDocumentCount  = "document_count"
	metaTokenizer      = "tokenizer"
	metaSourceCounts   = "source_counts"
)

var metadataKeys = []string{metaSchemaVersion, metaBuilderVersion, metaBuiltAt, metaContentID,
	metaDocumentCount, metaTokenizer, metaSourceCounts}

// Metadata describes a validated archive index. ContentID identifies the
// searchable data and format, not the file bytes or the build time.
type Metadata struct {
	SchemaVersion  int
	BuilderVersion string
	BuiltAt        time.Time
	ContentID      string
	DocumentCount  int
	Tokenizer      string
	SourceCounts   map[string]int // keyed "<collection>/<source>"
}

func (m Metadata) fields() (map[string]string, error) {
	counts, err := json.Marshal(m.SourceCounts)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		metaSchemaVersion:  strconv.Itoa(m.SchemaVersion),
		metaBuilderVersion: m.BuilderVersion,
		metaBuiltAt:        m.BuiltAt.Format(time.RFC3339Nano),
		metaContentID:      m.ContentID,
		metaDocumentCount:  strconv.Itoa(m.DocumentCount),
		metaTokenizer:      m.Tokenizer,
		metaSourceCounts:   string(counts),
	}, nil
}

func schemaSQL() string {
	return `
CREATE TABLE metadata (key TEXT PRIMARY KEY, value TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE documents (
	seq INTEGER PRIMARY KEY,
	id TEXT NOT NULL UNIQUE CHECK (length(id) = 32),
	collection TEXT NOT NULL, source_id TEXT NOT NULL, version TEXT NOT NULL,
	source_document_id TEXT NOT NULL, canonical_url TEXT NOT NULL,
	language TEXT NOT NULL, license TEXT NOT NULL, attribution TEXT NOT NULL,
	status TEXT NOT NULL, fetched_at TEXT NOT NULL, content_hash TEXT NOT NULL,
	title TEXT NOT NULL, headings TEXT NOT NULL, code TEXT NOT NULL, body TEXT NOT NULL
);
CREATE INDEX documents_filter ON documents (collection, source_id, version);
CREATE TABLE symbols (symbol TEXT NOT NULL, doc INTEGER NOT NULL, PRIMARY KEY (symbol, doc)) WITHOUT ROWID;
CREATE VIRTUAL TABLE archive_fts USING fts5 (title, headings, code, body,
	content = 'documents', content_rowid = 'seq',
	tokenize = '` + strings.ReplaceAll(Tokenizer, "'", "''") + `');`
}

// readMetadata checks required metadata and compatibility with this reader.
// It does not scan document or FTS contents.
func readMetadata(ctx context.Context, db *sql.DB) (Metadata, error) {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return Metadata{}, fmt.Errorf("read schema version: %w", err)
	}
	if version != SchemaVersion {
		return Metadata{}, fmt.Errorf("unsupported schema version %d (requires %d)", version, SchemaVersion)
	}
	rows, err := db.QueryContext(ctx, `SELECT key, value FROM metadata WHERE key IN (`+
		strings.TrimSuffix(strings.Repeat("?,", len(metadataKeys)), ",")+`)`, stringsToAny(metadataKeys)...)
	if err != nil {
		return Metadata{}, fmt.Errorf("read metadata: %w", err)
	}
	defer rows.Close()
	fields := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return Metadata{}, fmt.Errorf("read metadata: %w", err)
		}
		if _, dup := fields[k]; dup || strings.TrimSpace(v) == "" {
			return Metadata{}, errors.New("repeated or empty metadata value")
		}
		fields[k] = v
	}
	if err := rows.Err(); err != nil {
		return Metadata{}, fmt.Errorf("read metadata: %w", err)
	}
	if len(fields) != len(metadataKeys) {
		return Metadata{}, errors.New("missing required metadata")
	}
	if fields[metaSchemaVersion] != strconv.Itoa(version) || fields[metaTokenizer] != Tokenizer {
		return Metadata{}, errors.New("incompatible schema or tokenizer metadata")
	}
	builtAt, err := time.Parse(time.RFC3339Nano, fields[metaBuiltAt])
	if err != nil || builtAt.IsZero() {
		return Metadata{}, errors.New("invalid build time metadata")
	}
	contentID := fields[metaContentID]
	if _, err := hex.DecodeString(contentID); err != nil || len(contentID) != 64 || strings.ToLower(contentID) != contentID {
		return Metadata{}, errors.New("invalid content ID metadata")
	}
	count, err := strconv.Atoi(fields[metaDocumentCount])
	if err != nil || count <= 0 {
		return Metadata{}, errors.New("invalid document count metadata")
	}
	var counts map[string]int
	if json.Unmarshal([]byte(fields[metaSourceCounts]), &counts) != nil || !validSourceCounts(counts, count) {
		return Metadata{}, errors.New("invalid source metadata")
	}
	return Metadata{
		SchemaVersion: version, BuilderVersion: fields[metaBuilderVersion], BuiltAt: builtAt.UTC(),
		ContentID: contentID, DocumentCount: count, Tokenizer: Tokenizer, SourceCounts: counts,
	}, nil
}

func validSourceCounts(counts map[string]int, total int) bool {
	if len(counts) == 0 {
		return false
	}
	sum := 0
	for key, n := range counts {
		collection, source, ok := strings.Cut(key, "/")
		if !ok || n <= 0 || !config.ValidArchiveCollection(collection) || !sourceIDPattern.MatchString(source) {
			return false
		}
		sum += n
	}
	return sum == total
}

func stringsToAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}
