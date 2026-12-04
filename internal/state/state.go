// Package state stores local crawler state. It neither fetches nor extracts
// content. Callers validate provenance, and state enforces the persisted
// source policy on extracted fields.
package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	_ "github.com/mattn/go-sqlite3"

	statemigrations "msearch/migrations/state"
)

// Store is a local SQLite crawler-state database, with one pooled connection
// and one writer. It is safe to use concurrently.
type Store struct {
	db       *sql.DB
	readOnly bool
}

const (
	legacySyntheticVersion = 1
	assetHostsVersion      = 6 // first schema with sources.asset_hosts_json
)

// Open opens or creates the SQLite file at path, applies pending migrations,
// and refuses schemas newer than this binary supports. Path is always a
// filename, not a SQLite DSN. Call Close when finished.
func Open(ctx context.Context, path string) (*Store, error) {
	db, err := openDB(path)
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, db, statemigrations.Scripts()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// OpenReadOnly opens an existing state database without creating or migrating
// it. It supports the hymn index view of all supported schema versions and
// reads committed state even if another process is still writing.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	db, err := openDBWithOptions(path, "mode=ro&_foreign_keys=on&_busy_timeout=5000")
	if err != nil {
		return nil, err
	}
	if _, err := readOnlyVersion(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("state: open read-only database: %w", err)
	}
	return &Store{db: db, readOnly: true}, nil
}

func readOnlyVersion(ctx context.Context, reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (int, error) {
	var version int
	if err := reader.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, err
	}
	if version < legacySyntheticVersion || version > len(statemigrations.Scripts()) {
		return 0, fmt.Errorf("unsupported schema version %d", version)
	}
	return version, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func openDB(path string) (*sql.DB, error) {
	return openDBWithOptions(path, "_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
}

func openDBWithOptions(path, options string) (*sql.DB, error) {
	if path == "" || strings.ContainsRune(path, 0) {
		return nil, errors.New("state: invalid database filename")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("state: resolve database filename: %w", err)
	}
	uriPath := filepath.ToSlash(abs)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath // Local Windows drive path.
	}
	dsn := url.URL{Scheme: "file", Path: uriPath, RawQuery: options}
	db, err := sql.Open("sqlite3", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("state: open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func migrate(ctx context.Context, db *sql.DB, scripts []string) error {
	// BEGIN IMMEDIATE serializes the schema-version check with migrations,
	// including when another process opens the same file.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: begin schema transaction: %w", err)
	}
	defer tx.Rollback()

	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("state: read schema version: %w", err)
	}
	if version < 0 || version > len(scripts) {
		return fmt.Errorf("state: unsupported schema version %d (supports 0 through %d)", version, len(scripts))
	}
	for i, script := range scripts[version:] {
		if _, err := tx.ExecContext(ctx, script); err != nil {
			return fmt.Errorf("state: apply migration %d: %w", version+i+1, err)
		}
	}
	if version < len(scripts) {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(scripts))); err != nil {
			return fmt.Errorf("state: set schema version: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: commit schema migrations: %w", err)
	}
	return nil
}
