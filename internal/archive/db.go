package archive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	_ "github.com/mattn/go-sqlite3"

	archivemigrations "msearch/migrations/archive"
)

const (
	rwQuery = "_foreign_keys=on&_txlock=immediate&_busy_timeout=5000"
	roQuery = "mode=ro&_busy_timeout=5000"
)

func openDB(path string) (*sql.DB, error) {
	return openDBWith(path, rwQuery)
}

func openDBWith(path, query string) (*sql.DB, error) {
	if path == "" || strings.ContainsRune(path, 0) {
		return nil, errors.New("archive: invalid database filename")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("archive: resolve database filename: %w", err)
	}
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: query}
	db, err := sql.Open("sqlite3", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("archive: open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func migrate(ctx context.Context, db *sql.DB, scripts []string) error {
	// BEGIN IMMEDIATE serializes the version check with migrations.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("archive: begin schema transaction: %w", err)
	}
	defer tx.Rollback()

	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("archive: read schema version: %w", err)
	}
	if version < 0 || version > len(scripts) {
		return fmt.Errorf("archive: unsupported schema version %d (supports 0 through %d)", version, len(scripts))
	}
	for i, script := range scripts[version:] {
		if _, err := tx.ExecContext(ctx, script); err != nil {
			return fmt.Errorf("archive: apply migration %d: %w", version+i+1, err)
		}
	}
	if version < len(scripts) {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(scripts))); err != nil {
			return fmt.Errorf("archive: set schema version: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("archive: commit schema migrations: %w", err)
	}
	return nil
}

func openAndMigrate(ctx context.Context, path string) (*sql.DB, error) {
	db, err := openDB(path)
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, db, archivemigrations.Scripts()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// docRow is a documents row without recorded_at.
type docRow struct {
	ID, Collection, SourceID, ArchivePath, ContentHash, Status, FetchedAt string
	ContentBytes                                                          int64
}

func rowFor(m Metadata, contentBytes int64) docRow {
	return docRow{m.ID, m.Collection, m.SourceID, m.ArchivePath, m.ContentHash, m.Status, m.FetchedAt.UTC().Format(timeLayout), contentBytes}
}

type syncOutcome int

const (
	rowUnchanged syncOutcome = iota
	rowAdded
	rowUpdated
)

const upsertSQL = `INSERT INTO documents (id, collection, source_id, archive_path, content_hash, content_bytes, status, fetched_at, recorded_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET collection = excluded.collection, source_id = excluded.source_id, archive_path = excluded.archive_path,
  content_hash = excluded.content_hash, content_bytes = excluded.content_bytes, status = excluded.status,
  fetched_at = excluded.fetched_at, recorded_at = excluded.recorded_at`

// syncRow makes the documents row match want in one transaction and reports what changed.
func syncRow(ctx context.Context, db *sql.DB, want docRow, recordedAt string) (syncOutcome, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("archive: begin state transaction: %w", err)
	}
	defer tx.Rollback()
	var have docRow
	err = tx.QueryRowContext(ctx, `SELECT id, collection, source_id, archive_path, content_hash, content_bytes, status, fetched_at FROM documents WHERE id = ?`, want.ID).
		Scan(&have.ID, &have.Collection, &have.SourceID, &have.ArchivePath, &have.ContentHash, &have.ContentBytes, &have.Status, &have.FetchedAt)
	outcome := rowUnchanged
	switch {
	case errors.Is(err, sql.ErrNoRows):
		outcome = rowAdded
	case err != nil:
		return 0, fmt.Errorf("archive: read state row: %w", err)
	case have != want:
		outcome = rowUpdated
	}
	if outcome == rowUnchanged {
		return outcome, nil
	}
	if _, err := tx.ExecContext(ctx, upsertSQL, want.ID, want.Collection, want.SourceID, want.ArchivePath, want.ContentHash,
		want.ContentBytes, want.Status, want.FetchedAt, recordedAt); err != nil {
		return 0, fmt.Errorf("archive: write state row: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("archive: commit state row: %w", err)
	}
	return outcome, nil
}
