// Package index builds self-contained search snapshots from committed state.
package index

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
	"slices"
	"strings"
	"time"
	"unicode"

	"msearch/internal/config"
	"msearch/internal/index/snapshot"
	"msearch/internal/normalize"
	"msearch/internal/search"
	"msearch/internal/state"
)

// BuilderVersion identifies the builder implementation independently of the
// search format version.
const BuilderVersion = "3"

type Metadata = snapshot.Metadata

// Artifact describes a locally published snapshot. SHA256 and Size describe
// its bytes, whereas Metadata.ContentID identifies the searchable content.
type Artifact struct {
	Metadata
	SHA256 string
	Size   int64
}

// Build creates and validates a new snapshot without changing state or an
// existing output. Both arguments are local filenames. The output directory
// must support hard links, used for atomic publication without replacement.
func Build(ctx context.Context, statePath, outPath string) (Artifact, error) {
	if outPath == "" || strings.ContainsRune(outPath, 0) {
		return Artifact{}, errors.New("index: invalid output filename")
	}
	if _, err := os.Lstat(outPath); err == nil {
		return Artifact{}, errors.New("index: output already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return Artifact{}, fmt.Errorf("index: inspect output: %w", err)
	}
	if err := checkStandalone(outPath); err != nil {
		return Artifact{}, err
	}
	hymns, err := readState(ctx, statePath)
	if err != nil {
		return Artifact{}, err
	}
	docs, meta, err := prepare(ctx, hymns)
	if err != nil {
		return Artifact{}, err
	}

	f, err := os.CreateTemp(filepath.Dir(outPath), ".hymnindex-*.sqlite")
	if err != nil {
		return Artifact{}, fmt.Errorf("index: create temporary index: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	for _, suffix := range sqliteSidecars {
		defer os.Remove(tmp + suffix)
	}
	if err := f.Close(); err != nil {
		return Artifact{}, fmt.Errorf("index: close temporary file: %w", err)
	}
	if err := writeDatabase(ctx, tmp, docs, meta); err != nil {
		return Artifact{}, fmt.Errorf("index: write snapshot: %w", err)
	}
	if err := checkStandalone(tmp); err != nil {
		return Artifact{}, err
	}
	// Exercise the same immutable reader the service will use, not just the
	// write connection. That pool must be closed before hashing/publishing.
	reader, err := search.Open(ctx, tmp)
	if err != nil {
		return Artifact{}, fmt.Errorf("index: snapshot failed search smoke check: %w", err)
	}
	if err := reader.Close(); err != nil {
		return Artifact{}, fmt.Errorf("index: close snapshot reader: %w", err)
	}
	if err := checkStandalone(tmp); err != nil {
		return Artifact{}, err
	}
	digest, size, err := digestFile(tmp)
	if err != nil {
		return Artifact{}, fmt.Errorf("index: checksum snapshot: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Artifact{}, err
	}
	// A check followed by Rename would race: Rename can overwrite an output
	// created by another process during the build. Link never replaces it.
	if err := os.Link(tmp, outPath); err != nil {
		return Artifact{}, fmt.Errorf("index: publish snapshot without replacement: %w", err)
	}
	return Artifact{Metadata: meta, SHA256: digest, Size: size}, nil
}

func readState(ctx context.Context, path string) ([]state.ActiveHymn, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("index: inspect state: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("index: state must be an existing regular file")
	}
	store, err := state.OpenReadOnly(ctx, path)
	if err != nil {
		return nil, err
	}
	hymns, err := store.ReadActiveHymns(ctx)
	closeErr := store.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, fmt.Errorf("index: close state: %w", closeErr)
	}
	return hymns, nil
}

type document struct {
	ID, URLID                             int64
	SourceID, URL                         string
	Title, AlternateTitles                string
	Composer, Lyricist, Opening, Language string
	Authors, Lyrics                       string
	Categories, Assets                    json.RawMessage
	Search                                [5]string
}

func prepare(ctx context.Context, hymns []state.ActiveHymn) ([]document, Metadata, error) {
	if len(hymns) == 0 {
		return nil, Metadata{}, errors.New("index: no active hymns; refusing to build an empty snapshot")
	}
	meta := Metadata{
		SchemaVersion: snapshot.SchemaVersion, NormalizationVersion: normalize.Version,
		BuilderVersion: BuilderVersion, BuiltAt: time.Now().UTC(), DocumentCount: len(hymns),
		SourceCounts: map[string]int{},
	}
	origins := map[string]string{}
	for _, h := range hymns {
		if !config.ValidSourceOrigin(h.SourceID, h.Origin) {
			return nil, Metadata{}, fmt.Errorf("index: source %q has an invalid origin", h.SourceID)
		}
		if prev, ok := origins[h.SourceID]; ok && prev != h.Origin {
			return nil, Metadata{}, fmt.Errorf("index: source %q has conflicting origins", h.SourceID)
		}
		origins[h.SourceID] = h.Origin
	}
	byOrigin := map[string]bool{}
	for _, origin := range origins {
		if byOrigin[origin] {
			return nil, Metadata{}, errors.New("index: sources share an origin")
		}
		byOrigin[origin] = true
	}
	meta.SourceOrigins = origins
	assetHosts := map[string][]string{}
	for _, h := range hymns {
		hosts := append([]string{}, h.AssetHosts...)
		if prev, ok := assetHosts[h.SourceID]; ok && !slices.Equal(prev, hosts) {
			return nil, Metadata{}, fmt.Errorf("index: source %q has conflicting asset hosts", h.SourceID)
		}
		assetHosts[h.SourceID] = hosts
	}
	meta.SourceAssetHosts = assetHosts
	// Hash the format versions and exact stored display/search fields in stable
	// ID order, not parser versions, dates, builder versions or state hashes.
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	if err := enc.Encode([]any{"hymn-index-content", meta.SchemaVersion, meta.NormalizationVersion, origins, assetHosts}); err != nil {
		return nil, Metadata{}, err
	}
	docs := make([]document, 0, len(hymns))
	for _, h := range hymns {
		if err := ctx.Err(); err != nil {
			return nil, Metadata{}, err
		}
		doc, err := prepareDocument(h, origins[h.SourceID])
		if err != nil {
			return nil, Metadata{}, fmt.Errorf("index: hymn %d: %w", h.ID, err)
		}
		if err := enc.Encode(doc); err != nil {
			return nil, Metadata{}, fmt.Errorf("index: encode hymn %d: %w", h.ID, err)
		}
		meta.SourceCounts[doc.SourceID]++
		docs = append(docs, doc)
	}
	meta.ContentID = hex.EncodeToString(hash.Sum(nil))
	return docs, meta, nil
}

func prepareDocument(h state.ActiveHymn, origin string) (document, error) {
	if h.ID < 1 || h.URLID < 1 || h.Origin != origin || !config.ValidSourceOrigin(h.SourceID, origin) ||
		strings.ContainsRune(h.URL, '#') || !snapshot.SameOriginLink(h.URL, origin) {
		return document{}, errors.New("invalid hymn provenance")
	}
	if !config.AllowsMode(h.SourceID, h.LyricMode) {
		return document{}, errors.New("invalid stored source lyric mode")
	}
	// Build from an independent allowlist: only synthetic and text modes can
	// contribute these fields. Don't trust state to have scrubbed them.
	var opening, lyrics string
	assets := []state.Asset{}
	switch h.LyricMode {
	case config.LyricModeSynthetic, config.LyricModeText:
		opening, lyrics = h.OpeningLine, h.Lyrics
		if len(h.Assets) > snapshot.MaxAssets {
			return document{}, errors.New("too many assets")
		}
		for _, asset := range h.Assets {
			if !snapshot.AllowedAssetLink(asset.URL, origin, h.AssetHosts) {
				return document{}, errors.New("invalid asset URL")
			}
		}
		assets = append(assets, h.Assets...)
	case config.LyricModeMetadataOnly:
	}
	categories, err := json.Marshal(append([]string{}, h.Categories...))
	if err != nil {
		return document{}, err
	}
	assetJSON, err := json.Marshal(assets)
	if err != nil {
		return document{}, err
	}
	authors := h.Composer + " " + h.Lyricist
	lyrics = cleanLyrics(lyrics)
	doc := document{
		ID: h.ID, URLID: h.URLID, SourceID: h.SourceID, URL: h.URL, Title: h.Title,
		AlternateTitles: h.AlternateTitles, Composer: h.Composer, Lyricist: h.Lyricist,
		Opening: opening, Language: h.Language, Categories: categories, Assets: assetJSON,
		// Only a bounded lyric snippet is shown. Authors and Lyrics must be the
		// exact strings normalized below so snippet highlights align by token.
		Authors: authors, Lyrics: lyrics,
		Search: [5]string{
			normalize.Text(h.Title), normalize.Text(h.AlternateTitles), normalize.Text(authors),
			normalize.Text(opening), normalize.Text(lyrics),
		},
	}
	if doc.Search[0] == "" {
		return document{}, errors.New("title has no searchable text")
	}
	return doc, nil
}

// cleanLyrics replaces control characters with spaces and drops combining marks
// not attached to a letter, number or mark, which FTS5 would tokenize alone.
func cleanLyrics(text string) string {
	var b strings.Builder
	attach := false
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			r = ' '
		}
		if unicode.IsMark(r) && !attach {
			continue
		}
		b.WriteRune(r)
		attach = unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
	}
	return b.String()
}

func writeDatabase(ctx context.Context, path string, docs []document, meta Metadata) (err error) {
	dsn, err := snapshot.FileURI(path, "mode=rw&_journal_mode=DELETE&_synchronous=FULL")
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	db.SetMaxOpenConns(1)
	if err := insert(ctx, db, docs, meta); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "PRAGMA optimize"); err != nil {
		return err
	}
	return verify(ctx, db, len(docs))
}

const schema = `
CREATE TABLE metadata (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
) WITHOUT ROWID;
CREATE TABLE documents (
	id INTEGER PRIMARY KEY CHECK (id > 0),
	url_id INTEGER NOT NULL UNIQUE CHECK (url_id > 0),
	source_id TEXT NOT NULL,
	url TEXT NOT NULL UNIQUE,
	title TEXT NOT NULL,
	alternate_titles TEXT NOT NULL,
	composer TEXT NOT NULL,
	lyricist TEXT NOT NULL,
	opening_line TEXT NOT NULL,
	authors TEXT NOT NULL,
	lyrics TEXT NOT NULL,
	language TEXT NOT NULL,
	categories_json TEXT NOT NULL CHECK (json_valid(categories_json)),
	assets_json TEXT NOT NULL CHECK (json_valid(assets_json)),
	title_search TEXT NOT NULL CHECK (length(title_search) > 0),
	alternate_search TEXT NOT NULL,
	authors_search TEXT NOT NULL,
	opening_search TEXT NOT NULL,
	lyrics_search TEXT NOT NULL
);
-- External content: the index holds normalized text inserted explicitly, while
-- snippet() reads display text from documents and highlights by token position.
CREATE VIRTUAL TABLE hymn_fts USING fts5 (
	title, alternate_titles, authors, opening_line, lyrics,
	content = 'documents', content_rowid = 'id',
	tokenize = 'unicode61 remove_diacritics 2 categories ''L* N* M*'''
);`

func insert(ctx context.Context, db *sql.DB, docs []document, meta Metadata) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", snapshot.SchemaVersion)); err != nil {
		return err
	}
	documentStmt, err := tx.PrepareContext(ctx, `INSERT INTO documents (
		id, url_id, source_id, url, title, alternate_titles, composer, lyricist, opening_line, authors, lyrics, language,
		categories_json, assets_json, title_search, alternate_search, authors_search, opening_search, lyrics_search
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer documentStmt.Close()
	ftsStmt, err := tx.PrepareContext(ctx, `INSERT INTO hymn_fts (rowid, title, alternate_titles,
		authors, opening_line, lyrics) VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer ftsStmt.Close()
	for _, d := range docs {
		s := d.Search
		if _, err := documentStmt.ExecContext(ctx, d.ID, d.URLID, d.SourceID, d.URL,
			d.Title, d.AlternateTitles, d.Composer, d.Lyricist, d.Opening, d.Authors, d.Lyrics, d.Language,
			string(d.Categories), string(d.Assets), s[0], s[1], s[2], s[3], s[4]); err != nil {
			return fmt.Errorf("insert document %d: %w", d.ID, err)
		}
		if _, err := ftsStmt.ExecContext(ctx, d.ID, s[0], s[1], s[2], s[3], s[4]); err != nil {
			return fmt.Errorf("insert FTS row %d: %w", d.ID, err)
		}
	}
	fields, err := meta.Fields()
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if _, err := tx.ExecContext(ctx, "INSERT INTO metadata (key, value) VALUES (?, ?)", key, fields[key]); err != nil {
			return fmt.Errorf("insert metadata: %w", err)
		}
	}
	return tx.Commit()
}

func verify(ctx context.Context, db *sql.DB, expected int) error {
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return fmt.Errorf("check database integrity: %w", err)
	}
	if integrity != "ok" {
		return errors.New("database failed integrity check")
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO hymn_fts (hymn_fts) VALUES ('integrity-check')"); err != nil {
		return fmt.Errorf("check FTS integrity: %w", err)
	}
	var documents, fts, matched int
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM documents), (SELECT count(*) FROM hymn_fts_docsize),
		(SELECT count(*) FROM hymn_fts_docsize AS s JOIN documents AS d ON d.id = s.id)`).Scan(&documents, &fts, &matched); err != nil {
		return fmt.Errorf("check document/FTS agreement: %w", err)
	}
	if expected <= 0 || documents != expected || fts != expected || matched != expected {
		return fmt.Errorf("invalid counts: expected %d, documents %d, FTS %d, matching %d", expected, documents, fts, matched)
	}
	return nil
}

var sqliteSidecars = [...]string{"-journal", "-wal", "-shm"}

func checkStandalone(path string) error {
	for _, suffix := range sqliteSidecars {
		if _, err := os.Lstat(path + suffix); err == nil {
			return errors.New("index: SQLite sidecar files remain")
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("index: check SQLite sidecars: %w", err)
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
