package arcsearch

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"msearch/internal/arcdoc"
	"msearch/internal/archive"
	"msearch/internal/index/snapshot"
)

// batchSize bounds the documents per transaction.
const batchSize = 500

var sqliteSidecars = [...]string{"-journal", "-wal", "-shm"}

// SkippedDoc is a listed document that could not be indexed.
type SkippedDoc struct {
	Location archive.Location
	Reason   string
}

// Artifact describes a locally published index. SHA256 and Size describe its
// bytes, whereas Metadata.ContentID identifies the searchable content.
type Artifact struct {
	Metadata
	SHA256  string
	Size    int64
	Skipped []SkippedDoc
}

// Build reads the archive files in dir and publishes a new index at outPath
// without replacing an existing file. It holds the archive writer lock, never
// opens a state database, and keeps one document in memory at a time. The
// output directory must support hard links.
func Build(ctx context.Context, dir, outPath string) (Artifact, error) {
	if outPath == "" || strings.ContainsRune(outPath, 0) {
		return Artifact{}, errors.New("arcsearch: invalid output filename")
	}
	if _, err := os.Lstat(outPath); err == nil {
		return Artifact{}, errors.New("arcsearch: output already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return Artifact{}, fmt.Errorf("arcsearch: inspect output: %w", err)
	}
	if err := checkStandalone(outPath); err != nil {
		return Artifact{}, err
	}
	lock, err := archive.AcquireLock(dir)
	if errors.Is(err, archive.ErrLocked) {
		return Artifact{}, fmt.Errorf("arcsearch: archive directory in use by another arcingest or arcindex run: %w", err)
	}
	if err != nil {
		return Artifact{}, err
	}
	defer lock.Release()
	locs, _, err := archive.ListDocuments(dir)
	if err != nil {
		return Artifact{}, err
	}

	f, err := os.CreateTemp(filepath.Dir(outPath), ".arcindex-*.sqlite")
	if err != nil {
		return Artifact{}, fmt.Errorf("arcsearch: create temporary index: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	for _, suffix := range sqliteSidecars {
		defer os.Remove(tmp + suffix)
	}
	if err := f.Close(); err != nil {
		return Artifact{}, fmt.Errorf("arcsearch: close temporary file: %w", err)
	}
	meta, skipped, err := writeDatabase(ctx, dir, tmp, locs)
	if err != nil {
		return Artifact{}, err
	}
	if err := checkStandalone(tmp); err != nil {
		return Artifact{}, err
	}
	// Exercise the same immutable reader the service will use before publishing.
	reader, err := Open(ctx, tmp)
	if err != nil {
		return Artifact{}, fmt.Errorf("arcsearch: index failed search smoke check: %w", err)
	}
	if err := reader.Close(); err != nil {
		return Artifact{}, fmt.Errorf("arcsearch: close index reader: %w", err)
	}
	if err := checkStandalone(tmp); err != nil {
		return Artifact{}, err
	}
	digest, size, err := digestFile(tmp)
	if err != nil {
		return Artifact{}, fmt.Errorf("arcsearch: checksum index: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Artifact{}, err
	}
	// The index is built with synchronous=OFF, so flush it before it becomes visible.
	if err := syncFile(tmp); err != nil {
		return Artifact{}, fmt.Errorf("arcsearch: sync index: %w", err)
	}
	// Link never replaces an output created by another process during the build.
	if err := os.Link(tmp, outPath); err != nil {
		return Artifact{}, fmt.Errorf("arcsearch: publish index without replacement: %w", err)
	}
	// Persist the new directory entry so a crash cannot lose the published name.
	if err := syncDir(filepath.Dir(outPath)); err != nil {
		return Artifact{}, fmt.Errorf("arcsearch: sync output directory: %w", err)
	}
	return Artifact{Metadata: meta, SHA256: digest, Size: size, Skipped: skipped}, nil
}

func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func syncDir(dir string) error { return syncFile(dir) }

func writeDatabase(ctx context.Context, dir, path string, locs []archive.Location) (_ Metadata, _ []SkippedDoc, err error) {
	// The file is temporary and checked afterwards, so skip the fsync cost.
	dsn, err := snapshot.FileURI(path, "mode=rw&_journal_mode=DELETE&_synchronous=OFF")
	if err != nil {
		return Metadata{}, nil, err
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return Metadata{}, nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	db.SetMaxOpenConns(1)

	if _, err := db.ExecContext(ctx, schemaSQL()); err != nil {
		return Metadata{}, nil, fmt.Errorf("arcsearch: create schema: %w", err)
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", SchemaVersion)); err != nil {
		return Metadata{}, nil, err
	}
	meta, skipped, err := insertDocuments(ctx, db, dir, locs)
	if err != nil {
		return Metadata{}, nil, err
	}
	if meta.DocumentCount == 0 {
		return Metadata{}, nil, errors.New("arcsearch: no documents to index")
	}
	if err := insertMetadata(ctx, db, meta); err != nil {
		return Metadata{}, nil, err
	}
	if _, err := db.ExecContext(ctx, "PRAGMA optimize"); err != nil {
		return Metadata{}, nil, err
	}
	if err := verify(ctx, db, meta.DocumentCount); err != nil {
		return Metadata{}, nil, err
	}
	return meta, skipped, nil
}

type batch struct {
	tx            *sql.Tx
	doc, fts, sym *sql.Stmt
}

func beginBatch(ctx context.Context, db *sql.DB) (*batch, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	b := &batch{tx: tx}
	if b.doc, err = tx.PrepareContext(ctx, `INSERT INTO documents (seq, id, collection, source_id, version,
		source_document_id, canonical_url, language, license, attribution, status, fetched_at, content_hash,
		title, headings, code, body) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`); err != nil {
		tx.Rollback()
		return nil, err
	}
	if b.fts, err = tx.PrepareContext(ctx, `INSERT INTO archive_fts (rowid, title, headings, code, body)
		VALUES (?, ?, ?, ?, ?)`); err != nil {
		tx.Rollback()
		return nil, err
	}
	if b.sym, err = tx.PrepareContext(ctx, `INSERT INTO symbols (symbol, doc) VALUES (?, ?)`); err != nil {
		tx.Rollback()
		return nil, err
	}
	return b, nil
}

func (b *batch) commit() error { return b.tx.Commit() }

// rollback is safe after commit; it releases statements and the transaction.
func (b *batch) rollback() { b.tx.Rollback() }

func insertDocuments(ctx context.Context, db *sql.DB, dir string, locs []archive.Location) (Metadata, []SkippedDoc, error) {
	meta := Metadata{
		SchemaVersion: SchemaVersion, BuilderVersion: BuilderVersion, BuiltAt: time.Now().UTC(),
		Tokenizer: Tokenizer, SourceCounts: map[string]int{},
	}
	// The content ID covers the format and every stored row field in order,
	// not the build time or builder version.
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	if err := enc.Encode([]any{"archive-index-content", SchemaVersion, Tokenizer}); err != nil {
		return Metadata{}, nil, err
	}
	var skipped []SkippedDoc
	var b *batch
	defer func() {
		if b != nil {
			b.rollback()
		}
	}()
	seq := int64(0)
	for _, loc := range locs {
		if err := ctx.Err(); err != nil {
			return Metadata{}, nil, err
		}
		row, reason, err := readRow(dir, loc)
		if err != nil {
			return Metadata{}, nil, err
		}
		if reason != "" {
			skipped = append(skipped, SkippedDoc{Location: loc, Reason: reason})
			continue
		}
		if b == nil {
			if b, err = beginBatch(ctx, db); err != nil {
				return Metadata{}, nil, err
			}
		}
		seq++
		if err := row.insert(ctx, b, seq); err != nil {
			return Metadata{}, nil, err
		}
		if err := enc.Encode(row.fields()); err != nil {
			return Metadata{}, nil, fmt.Errorf("arcsearch: encode document %s: %w", loc.ID, err)
		}
		meta.SourceCounts[loc.Collection+"/"+loc.SourceID]++
		if seq%batchSize == 0 {
			err := b.commit()
			b.rollback()
			b = nil
			if err != nil {
				return Metadata{}, nil, err
			}
		}
	}
	if b != nil {
		err := b.commit()
		b.rollback()
		b = nil
		if err != nil {
			return Metadata{}, nil, err
		}
	}
	meta.DocumentCount = int(seq)
	meta.ContentID = hex.EncodeToString(hash.Sum(nil))
	return meta, skipped, nil
}

type row struct {
	id, collection, sourceID, version, sourceDocumentID, canonicalURL string
	language, license, attribution, status, fetchedAt, contentHash    string
	title, headings, code, body                                       string
	symbols                                                           []string
}

func (r row) fields() []any {
	return []any{r.id, r.collection, r.sourceID, r.version, r.sourceDocumentID, r.canonicalURL,
		r.language, r.license, r.attribution, r.status, r.fetchedAt, r.contentHash,
		r.title, r.headings, r.code, r.body}
}

// readRow loads one document. A document that is missing, inconsistent or
// unparsable gives a skip reason; other errors abort the build.
func readRow(dir string, loc archive.Location) (row, string, error) {
	m, content, err := archive.ReadDocument(dir, loc.Collection, loc.SourceID, loc.ID)
	if errors.Is(err, archive.ErrNotFound) || errors.Is(err, archive.ErrInconsistent) {
		return row{}, err.Error(), nil
	}
	if err != nil {
		return row{}, "", err
	}
	text, err := arcdoc.PlainText(content)
	if err != nil {
		return row{}, err.Error(), nil
	}
	r := row{
		id: m.ID, collection: m.Collection, sourceID: m.SourceID, version: m.Version,
		sourceDocumentID: m.SourceDocumentID, canonicalURL: m.CanonicalURL, language: m.Language,
		license: m.License, attribution: m.Attribution, status: m.Status,
		fetchedAt: m.FetchedAt.UTC().Format(time.RFC3339Nano), contentHash: m.ContentHash,
		title: m.Title, headings: strings.Join(text.Headings, "\n"), code: strings.Join(text.Code, "\n"), body: text.Body,
	}
	r.symbols = symbols(r.title+"\n"+r.body, MaxSymbolsPerDoc)
	return r, "", nil
}

func (r row) insert(ctx context.Context, b *batch, seq int64) error {
	args := append([]any{seq}, r.fields()...)
	if _, err := b.doc.ExecContext(ctx, args...); err != nil {
		return fmt.Errorf("arcsearch: insert document %s: %w", r.id, err)
	}
	if _, err := b.fts.ExecContext(ctx, seq, r.title, r.headings, r.code, r.body); err != nil {
		return fmt.Errorf("arcsearch: insert FTS row %s: %w", r.id, err)
	}
	for _, s := range r.symbols {
		if _, err := b.sym.ExecContext(ctx, s, seq); err != nil {
			return fmt.Errorf("arcsearch: insert symbol for %s: %w", r.id, err)
		}
	}
	return nil
}

func insertMetadata(ctx context.Context, db *sql.DB, meta Metadata) error {
	fields, err := meta.fields()
	if err != nil {
		return err
	}
	for _, key := range metadataKeys {
		if _, err := db.ExecContext(ctx, "INSERT INTO metadata (key, value) VALUES (?, ?)", key, fields[key]); err != nil {
			return fmt.Errorf("arcsearch: insert metadata: %w", err)
		}
	}
	return nil
}

func verify(ctx context.Context, db *sql.DB, expected int) error {
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return fmt.Errorf("arcsearch: check database integrity: %w", err)
	}
	if integrity != "ok" {
		return errors.New("arcsearch: database failed integrity check")
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO archive_fts (archive_fts) VALUES ('integrity-check')"); err != nil {
		return fmt.Errorf("arcsearch: check FTS integrity: %w", err)
	}
	var documents, fts int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM documents),
		(SELECT count(*) FROM archive_fts_docsize)`).Scan(&documents, &fts); err != nil {
		return fmt.Errorf("arcsearch: check document/FTS agreement: %w", err)
	}
	if documents != expected || fts != expected {
		return fmt.Errorf("arcsearch: invalid counts: expected %d, documents %d, FTS %d", expected, documents, fts)
	}
	return nil
}

func checkStandalone(path string) error {
	for _, suffix := range sqliteSidecars {
		if _, err := os.Lstat(path + suffix); err == nil {
			return errors.New("arcsearch: SQLite sidecar files remain")
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("arcsearch: check SQLite sidecars: %w", err)
		}
	}
	return nil
}

func digestFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), size, err
}
