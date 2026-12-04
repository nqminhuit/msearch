package state

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mattn/go-sqlite3"

	"msearch/internal/config"
	statemigrations "msearch/migrations/state"
)

func TestOpenReadOnlyRequiresExistingCurrentSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.sqlite")
	if s, err := OpenReadOnly(t.Context(), path); err == nil {
		s.Close()
		t.Fatal("opened missing database")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing database path was changed: %v", err)
	}
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, version := range []string{"0", "2000"} {
		exec(t, db, `PRAGMA user_version = `+version)
		if s, err := OpenReadOnly(t.Context(), path); err == nil {
			s.Close()
			t.Fatalf("opened database with schema version %s", version)
		}
		if n := integer(t, db, `SELECT count(*) FROM sqlite_master`); n != 0 {
			t.Fatalf("read-only open created %d schema objects", n)
		}
	}
}

func TestReadOnlyVersionTwoBeforeAndAfterUpgrade(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "v2.sqlite")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, statemigrations.Scripts()[:2]); err != nil {
		t.Fatal(err)
	}
	// Schema 2 has no sources.asset_hosts_json, so the rows are inserted directly.
	exec(t, db, `INSERT INTO sources (id, origin, enabled, config_hash, lyric_mode)
		VALUES ('synthetic', 'https://offline.invalid', 1, 'fixture-config-v1', 'metadata-only');
		INSERT INTO urls (id, source_id, url, kind, discovered_at, next_fetch_at, status, content_hash)
		VALUES (17, 'synthetic', 'https://offline.invalid/hymn?edition=2', 'hymn', 0, 0, 'active', 'legacy-hash');
		INSERT INTO hymns (id, url_id, title, opening_line, lyrics, assets_json, content_hash, parser_version, extracted_at, updated_at)
		VALUES (29, 17, 'Đèn Sao', 'Ánh sáng qua đồi', 'Tiếng hát gọi mời', '[]', 'legacy-hash', 'test-v1', 1, 2);`)
	h := fixtureHymn()
	exec(t, db, `UPDATE urls SET last_fetch_at = 100, last_success_at = 100,
		next_fetch_at = 200, http_status = 200, etag = '"v2"';`)
	exec(t, db, `UPDATE hymns SET opening_line = 'out-of-band fixture'`)
	r, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	before := oneHymn(t, r)
	if before.LyricMode != config.LyricModeMetadataOnly || before.OpeningLine != "" || before.Lyrics != "" || len(before.Assets) != 0 {
		t.Fatalf("v2 metadata-only read leaked excluded content: %+v", before)
	}
	if len(before.AssetHosts) != 0 {
		t.Fatalf("v2 asset hosts = %v; want none", before.AssetHosts)
	}
	if got := integer(t, db, `PRAGMA user_version`); got != 2 {
		t.Fatalf("read-only open changed schema to %d", got)
	}
	writer := openTestStore(t, path)
	assertHymnEqual(t, oneHymn(t, r), before)
	u := mustURL(t, writer, h.URL)
	if u.ETag != `"v2"` || u.LastFetchAt.Unix() != 100 || u.LastSuccessAt.Unix() != 100 || u.NextFetchAt.Unix() != 200 ||
		u.LastFetchKind != "" || u.HTTPStatus != 200 {
		t.Fatalf("v2 URL state did not survive migration: %+v", u)
	}
}

func TestOpenReadOnlyReadsCommittedWAL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("filenames cannot contain '?' on Windows")
	}
	path := filepath.Join(t.TempDir(), "đ # ?mode=rw.sqlite")
	writer := openTestStore(t, path)
	var journalMode string
	if err := writer.db.QueryRowContext(t.Context(), `PRAGMA journal_mode = WAL`).Scan(&journalMode); err != nil || journalMode != "wal" {
		t.Fatalf("set WAL mode: %q, %v", journalMode, err)
	}
	addSource(t, writer, syntheticSource)
	if err := writer.UpsertHymn(t.Context(), fixtureHymn()); err != nil {
		t.Fatal(err)
	}
	tx, err := writer.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), `UPDATE hymns SET title = 'uncommitted'`); err != nil {
		t.Fatal(err)
	}
	r, err := OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := oneHymn(t, r).Title; got != fixtureHymn().Title {
		t.Fatalf("read title %q instead of the committed WAL title", got)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var sqliteErr sqlite3.Error
	err = r.UpsertSource(t.Context(), syntheticSource)
	if !errors.As(err, &sqliteErr) || sqliteErr.Code != sqlite3.ErrReadonly {
		t.Fatalf("writing through read-only state: %v", err)
	}
}
