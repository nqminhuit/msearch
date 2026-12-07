package state

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"

	"msearch/internal/config"
	statemigrations "msearch/migrations/state"
)

func TestMigrateRollback(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	first := `CREATE TABLE fixture (id INTEGER PRIMARY KEY); INSERT INTO fixture VALUES (1);`
	failed := `CREATE TABLE incomplete (id INTEGER PRIMARY KEY); INSERT INTO no_such_table VALUES (1);`
	if err := migrate(t.Context(), db, []string{first, failed}); err == nil || !strings.Contains(err.Error(), "migration 2") {
		t.Fatalf("failed migration returned %v", err)
	}
	if got := integer(t, db, `PRAGMA user_version`); got != 0 {
		t.Fatalf("schema version after rollback = %d, want 0", got)
	}
	if got := integer(t, db, `SELECT count(*) FROM sqlite_master WHERE type = 'table'`); got != 0 {
		t.Fatalf("tables after rollback = %d, want 0", got)
	}

	if err := migrate(t.Context(), db, []string{first}); err != nil {
		t.Fatal(err)
	}
	if err := migrate(t.Context(), db, []string{first, failed}); err == nil {
		t.Fatal("bad upgrade succeeded")
	}
	if got := integer(t, db, `PRAGMA user_version`); got != 1 {
		t.Fatalf("schema version after failed upgrade = %d, want 1", got)
	}
	if got := integer(t, db, `SELECT count(*) FROM fixture`); got != 1 {
		t.Fatalf("previously committed rows = %d, want 1", got)
	}
	if got := integer(t, db, `SELECT count(*) FROM sqlite_master WHERE name = 'incomplete'`); got != 0 {
		t.Fatalf("failed migration's table count = %d, want 0", got)
	}
}

func TestMigrateVersionOneKeepsSyntheticContent(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, statemigrations.Scripts()[:1]); err != nil {
		t.Fatal(err)
	}
	exec(t, db, `INSERT INTO sources (id, origin, enabled, config_hash, paused_until)
		VALUES ('synthetic', 'https://offline.invalid', 1, 'legacy-config', 123);
		INSERT INTO urls (id, source_id, url, kind, discovered_at, next_fetch_at, status, content_hash)
		VALUES (17, 'synthetic', 'https://offline.invalid/hymns/paper', 'hymn', 0, 0, 'active', 'legacy-hash');
		INSERT INTO hymns (id, url_id, title, opening_line, lyrics, assets_json, content_hash, parser_version, extracted_at, updated_at)
		VALUES (29, 17, 'Đèn Giấy', 'Câu mở giả', 'Lời giả lập',
			'[{"url":"https://offline.invalid/paper.pdf","type":"score"}]', 'legacy-hash', 'legacy-parser', 1, 2);`)
	legacyReader, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacyReader.Close()
	before := oneHymn(t, legacyReader)
	if before.ID != 29 || before.URLID != 17 || before.LyricMode != config.LyricModeSynthetic ||
		before.OpeningLine != "Câu mở giả" || before.Lyrics != "Lời giả lập" || len(before.Assets) != 1 {
		t.Fatalf("unexpected legacy read: %+v", before)
	}
	if got := integer(t, db, `PRAGMA user_version`); got != 1 {
		t.Fatalf("read-only open migrated legacy database to version %d", got)
	}
	store := openTestStore(t, path)
	assertHymnEqual(t, oneHymn(t, store), before)
	assertHymnEqual(t, oneHymn(t, legacyReader), before)
	if n := integer(t, db, `SELECT count(*) FROM sources WHERE lyric_mode = 'synthetic'
		AND paused_until = 123 AND config_hash = 'legacy-config'`); n != 1 {
		t.Fatal("migration changed legacy source state")
	}
	if got := integer(t, db, `PRAGMA user_version`); got != len(statemigrations.Scripts()) {
		t.Fatalf("legacy database upgraded to version %d", got)
	}
	// The existing reader must discover the new schema, not keep assuming
	// that every row is synthetic because it was opened on a v1 file.
	metadata := Source{ID: "other", Origin: "https://other.invalid", Enabled: true,
		ConfigHash: "new-config", LyricMode: config.LyricModeMetadataOnly}
	addSource(t, store, metadata)
	h := fixtureHymn()
	h.SourceID, h.URL = metadata.ID, metadata.Origin+"/hymns/paper"
	if err := store.UpsertHymn(ctx, h); err != nil {
		t.Fatal(err)
	}
	rows, err := legacyReader.ReadActiveHymns(ctx)
	if err != nil || len(rows) != 2 || rows[1].LyricMode != config.LyricModeMetadataOnly {
		t.Fatalf("legacy reader missed newer schema: %+v, %v", rows, err)
	}
	exec(t, db, `PRAGMA user_version = 1`)
	if rows, err := legacyReader.ReadActiveHymns(ctx); err == nil || rows != nil {
		t.Fatalf("legacy fallback accepted inconsistent version metadata: %+v, %v", rows, err)
	}
}

func TestOpenRejectsNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "future.sqlite")
	s := openTestStore(t, path)
	exec(t, s.db, `PRAGMA user_version = 2000`)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := Open(t.Context(), path); err == nil || !strings.Contains(err.Error(), "unsupported schema version 2000") {
		if got != nil {
			_ = got.Close()
		}
		t.Fatalf("Open newer schema: got %v, %v", got, err)
	}
}

func TestSchemaAndForeignKeysOnFreshConnections(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	if got := integer(t, s.db, `PRAGMA user_version`); got != len(statemigrations.Scripts()) {
		t.Fatalf("user_version = %d", got)
	}
	if got := integer(t, s.db, `SELECT count(*) FROM sqlite_master WHERE type = 'table'
		AND name IN ('sources', 'urls', 'hymns', 'robots_cache', 'crawl_runs',
			'request_hosts', 'run_host_requests', 'day_host_requests')`); got != 8 {
		t.Fatalf("found %d of the 8 state tables", got)
	}
	for name, cols := range map[string]string{
		"urls_next_fetch_at_id":        "next_fetch_at,id",
		"urls_source_id_next_fetch_at": "source_id,next_fetch_at",
	} {
		var got string
		if err := s.db.QueryRowContext(t.Context(), `SELECT coalesce(group_concat(name, ','), '')
			FROM (SELECT name FROM pragma_index_info(?) ORDER BY seqno)`, name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != cols {
			t.Errorf("%s columns = %q, want %q", name, got, cols)
		}
	}

	// Closing every idle connection forces go-sqlite3 to apply the DSN on a
	// new connection for each statement, not just the migration connection.
	s.db.SetMaxIdleConns(0)
	for _, stmt := range []string{
		`INSERT INTO urls (source_id, url, kind, discovered_at, next_fetch_at, status)
		 VALUES ('no-parent', 'https://offline.invalid/fixture', 'hymn', 0, 0, 'active')`,
		`INSERT INTO hymns (url_id, title, content_hash, parser_version, extracted_at, updated_at)
		 VALUES (42, 'Synthetic', 'hash', 'test-v1', 0, 0)`,
		`INSERT INTO run_host_requests (run_id, hostname, request_count)
		 VALUES ('no-run', 'offline.invalid', 1)`,
	} {
		_, err := s.db.ExecContext(t.Context(), stmt)
		var sqliteErr sqlite3.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.ExtendedCode != sqlite3.ErrConstraintForeignKey {
			t.Errorf("expected foreign-key violation, got %v", err)
		}
	}
}

func TestLiteralFilenameAndRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("filenames cannot contain '?' on Windows")
	}
	path := filepath.Join(t.TempDir(), "hát %2F# ?mode=memory&_foreign_keys=off.sqlite")
	s := openTestStore(t, path)
	addSource(t, s, syntheticSource)
	h := fixtureHymn()
	if err := s.UpsertHymn(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	before := oneHymn(t, s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("literal database filename: %v", err)
	}

	s = openTestStore(t, path)
	after := oneHymn(t, s)
	assertHymnEqual(t, after, before)
	if got := integer(t, s.db, `PRAGMA foreign_keys`); got != 1 {
		t.Fatalf("foreign_keys = %d after reopen", got)
	}
}

func openTestStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func exec(t *testing.T, db *sql.DB, stmt string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), stmt, args...); err != nil {
		t.Fatal(err)
	}
}

func integer(t *testing.T, db *sql.DB, stmt string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), stmt).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func sourceRows(t *testing.T, db *sql.DB) string {
	t.Helper()
	var rows string
	if err := db.QueryRowContext(t.Context(), `SELECT coalesce(group_concat(row, ';'), '') FROM (
		SELECT id || '|' || origin || '|' || enabled || '|' || config_hash || '|' || next_allowed_at || '|'
			|| paused_until || '|' || coalesce(last_success_at, 'null') || '|' || lyric_mode AS row
		FROM sources ORDER BY id)`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestMigrateTextLyricModeKeepsSourcesAndEnforcesModes(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, statemigrations.Scripts()[:3]); err != nil {
		t.Fatal(err)
	}
	exec(t, db, `INSERT INTO sources (id, origin, enabled, config_hash, next_allowed_at, paused_until, last_success_at, lyric_mode)
		VALUES ('synthetic', 'https://offline.invalid', 1, 'legacy-config', 3, 123, 7, 'synthetic'),
		('meta-src', 'https://meta.example', 0, 'meta-config', 0, 0, NULL, 'metadata-only');
		INSERT INTO urls (id, source_id, url, kind, discovered_at, next_fetch_at, status, content_hash)
		VALUES (17, 'synthetic', 'https://offline.invalid/hymns/paper', 'hymn', 0, 0, 'active', 'legacy-hash');
		INSERT INTO hymns (id, url_id, title, opening_line, lyrics, assets_json, content_hash, parser_version, extracted_at, updated_at)
		VALUES (29, 17, 'Đèn Giấy', 'Câu mở giả', 'Lời giả lập', '[]', 'legacy-hash', 'legacy-parser', 1, 2);`)
	before := sourceRows(t, db)

	store := openTestStore(t, path)
	if got := integer(t, db, `PRAGMA user_version`); got != len(statemigrations.Scripts()) {
		t.Fatalf("user_version = %d, want %d", got, len(statemigrations.Scripts()))
	}
	if after := sourceRows(t, db); after != before {
		t.Fatalf("migration changed sources:\n%s\nwant:\n%s", after, before)
	}
	if h := oneHymn(t, store); h.ID != 29 || h.Title != "Đèn Giấy" || h.Lyrics != "Lời giả lập" || h.LyricMode != config.LyricModeSynthetic {
		t.Fatalf("hymn after migration: %+v", h)
	}
	if n := integer(t, store.db, `SELECT count(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Fatalf("foreign key violations after migration: %d", n)
	}

	if err := store.UpsertSource(ctx, Source{ID: "text-src", Origin: "https://text.example", Enabled: true,
		ConfigHash: "text-config", LyricMode: config.LyricModeText}); err != nil {
		t.Fatalf("text-mode source rejected: %v", err)
	}
	if n := integer(t, store.db, `SELECT count(*) FROM sources WHERE id = 'text-src' AND lyric_mode = 'text'`); n != 1 {
		t.Fatal("text-mode source was not stored")
	}

	_, err = store.db.ExecContext(ctx, `INSERT INTO sources (id, origin, enabled, config_hash, lyric_mode)
		VALUES ('bogus-src', 'https://bogus.example', 1, 'c', 'bogus')`)
	var sqliteErr sqlite3.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.ExtendedCode != sqlite3.ErrConstraintCheck {
		t.Fatalf("unknown lyric_mode was not rejected by CHECK: %v", err)
	}
	for _, stmt := range []string{
		`UPDATE sources SET lyric_mode = 'text' WHERE id = 'synthetic'`,
		`INSERT OR REPLACE INTO sources (id, origin, enabled, config_hash, lyric_mode)
			VALUES ('meta-src', 'https://meta.example', 1, 'c', 'text')`,
	} {
		if _, err := store.db.ExecContext(ctx, stmt); err == nil || !strings.Contains(err.Error(), "source lyric_mode is immutable") {
			t.Errorf("%s: got %v, want immutable lyric_mode error", stmt, err)
		}
	}
	_, err = store.db.ExecContext(ctx, `INSERT INTO urls (source_id, url, kind, discovered_at, next_fetch_at, status)
		VALUES ('no-such-source', 'https://x.example/hymn', 'hymn', 0, 0, 'active')`)
	if !errors.As(err, &sqliteErr) || sqliteErr.ExtendedCode != sqlite3.ErrConstraintForeignKey {
		t.Fatalf("foreign key not enforced after migration: %v", err)
	}
}

func TestMigrateListedUpdatedKeepsVersionFourURLs(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, statemigrations.Scripts()[:4]); err != nil {
		t.Fatal(err)
	}
	const url = "https://offline.invalid/hymn/1"
	exec(t, db, `INSERT INTO sources (id, origin, enabled, config_hash, lyric_mode)
		VALUES ('synthetic', 'https://offline.invalid', 1, 'fixture-config-v1', 'text');
		INSERT INTO urls (source_id, url, kind, discovered_at, next_fetch_at, status)
		VALUES ('synthetic', '`+url+`', 'hymn', 0, 0, 'pending')`)

	store := openTestStore(t, path)
	if got := integer(t, db, `PRAGMA user_version`); got != len(statemigrations.Scripts()) {
		t.Fatalf("user_version = %d, want %d", got, len(statemigrations.Scripts()))
	}
	got := mustURL(t, store, url)
	if !got.ListedUpdatedAt.IsZero() || !got.ListedSeenAt.IsZero() {
		t.Fatalf("migrated URL has listed hints: %+v", got)
	}
}

func TestMigrateRescheduleRedirectDenials(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, statemigrations.Scripts()[:6]); err != nil {
		t.Fatal(err)
	}
	exec(t, db, `INSERT INTO sources (id, origin, enabled, config_hash, lyric_mode)
		VALUES ('synthetic', 'https://offline.invalid', 1, 'fixture-config-v1', 'text')`)
	now := time.Now()
	in30d := now.Add(30 * 24 * time.Hour).Unix()
	in2h := now.Add(2 * time.Hour).Unix()
	cases := []struct {
		name       string
		status     string
		kind       string
		httpStatus any
		next       int64
		due        bool
	}{
		{"pending rejected redirect is due", "pending", "failure", nil, in30d, true},
		{"active rejected redirect is due", "active", "failure", nil, in30d, true},
		{"short backoff is kept", "pending", "failure", nil, in2h, false},
		{"failure with HTTP status is kept", "pending", "failure", 302, in30d, false},
		{"successful fetch is kept", "active", "success", 200, in30d, false},
		{"blocked URL is kept", "blocked", "failure", nil, in30d, false},
	}
	for i, c := range cases {
		exec(t, db, `INSERT INTO urls (id, source_id, url, kind, discovered_at, next_fetch_at, status, last_fetch_kind, http_status, failure_count)
			VALUES (?, 'synthetic', ?, 'hymn', 0, ?, ?, ?, ?, 2)`,
			i+1, fmt.Sprintf("https://offline.invalid/hymn/%d", i+1), c.next, c.status, c.kind, c.httpStatus)
	}

	before := time.Now().Unix()
	openTestStore(t, path)
	after := time.Now().Unix()
	if got := integer(t, db, `PRAGMA user_version`); got != len(statemigrations.Scripts()) {
		t.Fatalf("user_version = %d, want %d", got, len(statemigrations.Scripts()))
	}
	for i, c := range cases {
		next := int64(integer(t, db, fmt.Sprintf(`SELECT next_fetch_at FROM urls WHERE id = %d`, i+1)))
		if c.due && (next < before || next > after) {
			t.Errorf("%s: next_fetch_at = %d, want due now (%d..%d)", c.name, next, before, after)
		}
		if !c.due && next != c.next {
			t.Errorf("%s: next_fetch_at = %d, want unchanged %d", c.name, next, c.next)
		}
		if failures := integer(t, db, fmt.Sprintf(`SELECT failure_count FROM urls WHERE id = %d`, i+1)); failures != 2 {
			t.Errorf("%s: failure_count = %d, want 2", c.name, failures)
		}
	}
}
