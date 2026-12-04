package state

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"msearch/internal/config"
)

var syntheticSource = Source{
	ID: "synthetic", Origin: "https://offline.invalid", Enabled: true, ConfigHash: "fixture-config-v1",
}

func fixtureHymn() Hymn {
	return Hymn{
		SourceID: "synthetic", URL: "https://offline.invalid/hymn?edition=2",
		Title: "Đèn Sao", AlternateTitles: "Ánh sáng đêm", Composer: "An", Lyricist: "Bình",
		OpeningLine: "Ánh sáng qua đồi", Lyrics: "Ánh sáng qua đồi\nTiếng hát gọi mời",
		Categories: []string{"Mùa Vọng", "Thiếu nhi"},
		Assets: []Asset{
			{URL: "https://offline.invalid/score.pdf#page=2", Type: "pdf", Label: "Bản nhạc"},
			{URL: "https://offline.invalid/song.mp3", Type: "audio"},
		},
		Language: "vi", ParserVersion: "test-v1",
	}
}

func TestUpsertHymnRoundTrip(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	h := fixtureHymn()
	if err := s.UpsertHymn(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	first := oneHymn(t, s)
	if !reflect.DeepEqual(first.Hymn, h) || first.ID <= 0 || first.URLID <= 0 || first.Origin != syntheticSource.Origin ||
		len(first.ContentHash) != 64 || first.ExtractedAt <= 0 || first.ExtractedAt != first.UpdatedAt {
		t.Fatalf("round trip returned %+v", first)
	}
	if n := integer(t, s.db, `SELECT count(*) FROM urls JOIN hymns ON urls.id = hymns.url_id
		WHERE urls.content_hash = hymns.content_hash`); n != 1 {
		t.Fatalf("URL and hymn content hashes agreed for %d rows", n)
	}

	// Separate the timestamps without relying on the pace of the wall clock.
	exec(t, s.db, `UPDATE hymns SET extracted_at = 5, updated_at = 5`)
	first.ExtractedAt, first.UpdatedAt = 5, 5
	if err := s.UpsertHymn(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	assertHymnEqual(t, oneHymn(t, s), first)
	if n := integer(t, s.db, `SELECT count(*) FROM urls`); n != 1 {
		t.Fatalf("repeat imported %d URL rows", n)
	}

	h.ParserVersion = "test-v2"
	if err := s.UpsertHymn(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	reparsed := oneHymn(t, s)
	if reparsed.ExtractedAt <= first.ExtractedAt {
		t.Fatalf("reparse did not advance extracted time: %+v", reparsed)
	}
	first.ParserVersion, first.ExtractedAt = h.ParserVersion, reparsed.ExtractedAt
	assertHymnEqual(t, reparsed, first)

	h.OpeningLine = "Đổi câu mở đầu"
	if err := s.UpsertHymn(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	changed := oneHymn(t, s)
	if changed.ContentHash == first.ContentHash || changed.UpdatedAt <= first.UpdatedAt || changed.UpdatedAt != changed.ExtractedAt {
		t.Fatalf("revised content did not update its hash and timestamps: %+v", changed)
	}
	first.OpeningLine, first.ContentHash = h.OpeningLine, changed.ContentHash
	first.ExtractedAt, first.UpdatedAt = changed.ExtractedAt, changed.UpdatedAt
	assertHymnEqual(t, changed, first)
}

func TestMetadataOnlyStripsBeforeValidationAndHash(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	s := openTestStore(t, path)
	src := syntheticSource
	src.LyricMode = config.LyricModeMetadataOnly
	addSource(t, s, src)
	h := fixtureHymn()
	h.OpeningLine, h.Lyrics = "opening\x00", "lyrics\xff"
	h.Assets = []Asset{{URL: "javascript:invalid", Type: "invalid-audio"}}
	if err := s.UpsertHymn(ctx, h); err != nil {
		t.Fatalf("discarded fields must not affect validation: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	row := oneHymn(t, s)
	clean := h
	clean.OpeningLine, clean.Lyrics, clean.Assets = "", "", []Asset{}
	_, _, hash, err := encodeContent(clean)
	if err != nil || row.ContentHash != hash || row.LyricMode != src.LyricMode || !reflect.DeepEqual(row.Hymn, clean) {
		t.Fatalf("metadata-only round trip has wrong policy, content, or hash: %+v, %v", row, err)
	}
	if n := integer(t, s.db, `SELECT count(*) FROM hymns AS h JOIN urls AS u ON h.url_id = u.id
		WHERE h.opening_line = '' AND h.lyrics = '' AND h.assets_json = '[]' AND h.content_hash = u.content_hash`); n != 1 {
		t.Fatal("excluded fields or inconsistent hashes in persisted state")
	}
	exec(t, s.db, `UPDATE hymns SET extracted_at = 1, updated_at = 2`)
	row.ExtractedAt, row.UpdatedAt = 1, 2
	h.OpeningLine, h.Lyrics, h.Assets = "new opening", "new lyrics", fixtureHymn().Assets
	if err := s.UpsertHymn(ctx, h); err != nil {
		t.Fatal(err)
	}
	assertHymnEqual(t, oneHymn(t, s), row)
}

func TestSourceLyricModeIsImmutable(t *testing.T) {
	for _, mode := range []config.LyricMode{config.LyricModeSynthetic, config.LyricModeMetadataOnly, config.LyricModeText} {
		t.Run(string(mode), func(t *testing.T) {
			ctx := t.Context()
			s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
			src := syntheticSource
			src.LyricMode = mode
			addSource(t, s, src)
			if err := s.UpsertHymn(ctx, fixtureHymn()); err != nil {
				t.Fatal(err)
			}
			before := oneHymn(t, s)
			src.Enabled = false // Inactive data must not be reclassified either.
			addSource(t, s, src)
			changed := src
			changed.Enabled = true
			changed.ConfigHash = "new-hash"
			for _, target := range []config.LyricMode{config.LyricModeSynthetic, config.LyricModeMetadataOnly, ""} {
				if target == mode || target == "" && mode == config.LyricModeSynthetic {
					continue
				}
				changed.LyricMode = target
				if err := s.UpsertSource(ctx, changed); err == nil || !strings.Contains(err.Error(), "use a new state database and snapshot") {
					t.Fatalf("changing source mode to %q: %v", target, err)
				}
			}
			target := config.LyricModeSynthetic
			if mode == target {
				target = config.LyricModeMetadataOnly
			}
			for _, stmt := range []string{
				`UPDATE sources SET lyric_mode = ? WHERE id = 'synthetic'`,
				`INSERT OR REPLACE INTO sources (id, origin, enabled, config_hash, lyric_mode)
				VALUES ('synthetic', 'https://offline.invalid', 1, 'new-hash', ?)`,
			} {
				if _, err := s.db.ExecContext(ctx, stmt, target); err == nil || !strings.Contains(err.Error(), "source lyric_mode is immutable") {
					t.Fatalf("direct SQL changed mode: %v", err)
				}
			}
			if n := integer(t, s.db, `SELECT count(*) FROM sources WHERE enabled = 0 AND config_hash = 'fixture-config-v1'`); n != 1 {
				t.Fatal("failed mode change modified the source")
			}
			src.Enabled = true
			addSource(t, s, src)
			assertHymnEqual(t, oneHymn(t, s), before)
		})
	}
}

func TestHymnUpsertRollsBackURLAndPreservesValidContent(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	addSource(t, s, syntheticSource)
	h := fixtureHymn()
	if err := s.UpsertHymn(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	before := oneHymn(t, s)

	// Reject the hymn write inside SQLite, after the URL write has succeeded.
	// RAISE(ABORT) rolls back only the failed statement, not the transaction.
	exec(t, s.db, `CREATE TRIGGER reject_hymn BEFORE INSERT ON hymns
		BEGIN SELECT RAISE(ABORT, 'test hymn write failure'); END`)
	h.Title = "Changed title"
	if err := s.UpsertHymn(t.Context(), h); err == nil {
		t.Fatal("update unexpectedly succeeded")
	}
	assertHymnEqual(t, oneHymn(t, s), before)
	if n := integer(t, s.db, `SELECT count(*) FROM urls JOIN hymns ON urls.id = hymns.url_id
		WHERE urls.content_hash = hymns.content_hash`); n != 1 {
		t.Fatalf("URL hash was not rolled back; matching rows = %d", n)
	}

	h.URL += "&other=1"
	if err := s.UpsertHymn(t.Context(), h); err == nil {
		t.Fatal("insertion unexpectedly succeeded")
	}
	if n := integer(t, s.db, "SELECT count(*) FROM urls"); n != 1 {
		t.Fatalf("orphan URL committed: count = %d, want 1", n)
	}

	exec(t, s.db, `DROP TRIGGER reject_hymn`)
	h.URL = before.URL
	h.Title = "\u00a0"
	if err := s.UpsertHymn(t.Context(), h); err == nil {
		t.Fatal("blank title accepted")
	}
	h.Title = "Valid"
	h.Assets = []Asset{{URL: "javascript:alert(1)", Type: "pdf"}}
	if err := s.UpsertHymn(t.Context(), h); err == nil {
		t.Fatal("invalid asset URL accepted")
	}
	h.Assets = nil
	h.SourceID = "other"
	addSource(t, s, Source{ID: "other", Origin: "https://other.invalid", Enabled: true, ConfigHash: "other-config"})
	if err := s.UpsertHymn(t.Context(), h); err == nil {
		t.Fatal("transfer of page to another source accepted")
	}
	assertHymnEqual(t, oneHymn(t, s), before)
}

func TestReadActiveHymns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.sqlite")
	s := openTestStore(t, path)
	addSource(t, s, syntheticSource)
	h := fixtureHymn()
	h.Language, h.Categories, h.Assets = "", nil, nil
	for _, suffix := range []string{"", "&page=2", "&page=3"} {
		h.URL = fixtureHymn().URL + suffix
		if err := s.UpsertHymn(t.Context(), h); err != nil {
			t.Fatal(err)
		}
	}
	initial, err := s.ReadActiveHymns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(initial) != 3 || initial[0].ID >= initial[1].ID || initial[1].ID >= initial[2].ID {
		t.Fatalf("expected three separate, ordered hymn rows: %+v", initial)
	}
	for _, row := range initial {
		if row.Language != "vi" || row.Categories == nil || len(row.Categories) != 0 || row.Assets == nil || len(row.Assets) != 0 ||
			row.ContentHash != initial[0].ContentHash {
			t.Fatalf("invalid defaults or content hash (URL must not affect it): %+v", row)
		}
	}

	// An independently connected writer can have uncommitted status changes.
	writer, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	tx, err := writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), `UPDATE urls SET status = CASE id WHEN ? THEN 'disabled' ELSE 'missing' END
		WHERE id IN (?, ?)`, initial[1].URLID, initial[1].URLID, initial[2].URLID); err != nil {
		t.Fatal(err)
	}
	uncommitted, err := s.ReadActiveHymns(t.Context())
	if err != nil || !reflect.DeepEqual(uncommitted, initial) {
		t.Fatalf("read during another writer's transaction = %+v, %v; expected original committed rows", uncommitted, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	assertHymnEqual(t, oneHymn(t, s), initial[0])

	exec(t, s.db, `UPDATE sources SET next_allowed_at = 42, paused_until = 43, last_success_at = 44`)
	disabled := syntheticSource
	disabled.Enabled = false
	disabled.ConfigHash = "updated-config"
	addSource(t, s, disabled)
	if rows, err := s.ReadActiveHymns(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("disabled source returned %+v, %v", rows, err)
	}
	if n := integer(t, s.db, `SELECT count(*) FROM sources WHERE enabled = 0 AND config_hash = 'updated-config'
		AND next_allowed_at = 42 AND paused_until = 43 AND last_success_at = 44`); n != 1 {
		t.Fatal("source config upsert did not preserve scheduling state")
	}
}

func addSource(t *testing.T, s *Store, src Source) {
	t.Helper()
	if err := s.UpsertSource(t.Context(), src); err != nil {
		t.Fatal(err)
	}
}

func oneHymn(t *testing.T, s *Store) ActiveHymn {
	t.Helper()
	rows, err := s.ReadActiveHymns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d active hymns, want 1", len(rows))
	}
	return rows[0]
}

func assertHymnEqual(t *testing.T, got, want ActiveHymn) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got hymn %+v, want %+v", got, want)
	}
}

func TestTextModeKeepsLyricsAndAssets(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	src := Source{ID: "text-src", Origin: "https://text.example", Enabled: true, ConfigHash: "text-config", LyricMode: config.LyricModeText}
	addSource(t, s, src)
	h := Hymn{
		SourceID: src.ID, URL: src.Origin + "/hymns/text-one", Title: "Bản Văn Thử", AlternateTitles: "Bản thử",
		Composer: "Cường", Lyricist: "Dũng", OpeningLine: "Gió qua hiên nhỏ",
		Lyrics: "Gió qua hiên nhỏ\nRừng xanh gọi về", Categories: []string{"Thử nghiệm"},
		Assets:   []Asset{{URL: src.Origin + "/score.pdf", Type: "pdf", Label: "Bản nhạc"}},
		Language: "vi", ParserVersion: "test-v1",
	}
	if err := s.UpsertHymn(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	row := oneHymn(t, s)
	if row.LyricMode != config.LyricModeText || row.Origin != src.Origin || !reflect.DeepEqual(row.Hymn, h) {
		t.Fatalf("text-mode round trip returned %+v", row)
	}
}

const driveAssetHost = "https://drive.google.com"

// assetTextHymn returns a text-mode hymn on src with the given assets.
func assetTextHymn(src Source, url string, assets ...Asset) Hymn {
	return Hymn{SourceID: src.ID, URL: url, Title: "Bản Có Tệp", OpeningLine: "Gió qua hiên nhỏ",
		Lyrics: "Gió qua hiên nhỏ\nRừng xanh gọi về", Language: "vi", ParserVersion: "test-v1", Assets: assets}
}

func TestSourceAssetHostsRoundTrip(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	src := Source{ID: "text-src", Origin: "https://text.example", Enabled: true, ConfigHash: "text-config",
		LyricMode: config.LyricModeText, AssetHosts: []string{driveAssetHost, "https://files.text.example:8443"}}
	addSource(t, s, src)
	h := assetTextHymn(src, src.Origin+"/hymns/hosts", Asset{URL: driveAssetHost + "/uc?export=download&id=X", Type: "pdf", Label: "PDF"})
	if err := s.UpsertHymn(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	if row := oneHymn(t, s); !reflect.DeepEqual(row.AssetHosts, src.AssetHosts) {
		t.Fatalf("asset hosts = %q; want %q", row.AssetHosts, src.AssetHosts)
	}
}

func TestUpsertSourceRejectsInvalidAssetHost(t *testing.T) {
	for _, host := range []string{"http://x.example", "https://x.example/path", "https://X.example"} {
		t.Run(host, func(t *testing.T) {
			s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
			src := Source{ID: "text-src", Origin: "https://text.example", Enabled: true, ConfigHash: "text-config",
				LyricMode: config.LyricModeText, AssetHosts: []string{host}}
			if err := s.UpsertSource(t.Context(), src); err == nil {
				t.Fatalf("UpsertSource accepted asset host %q", host)
			}
		})
	}
}

func TestUpsertHymnChecksAssetHostAllowlist(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	src := Source{ID: "text-src", Origin: "https://text.example", Enabled: true, ConfigHash: "text-config",
		LyricMode: config.LyricModeText, AssetHosts: []string{driveAssetHost}}
	addSource(t, s, src)
	accepted := assetTextHymn(src, src.Origin+"/hymns/ok", Asset{URL: driveAssetHost + "/uc?export=download&id=X", Type: "pdf", Label: "PDF"})
	if err := s.UpsertHymn(t.Context(), accepted); err != nil {
		t.Fatalf("allowlisted asset rejected: %v", err)
	}
	before := oneHymn(t, s)

	rejected := assetTextHymn(src, src.Origin+"/hymns/rejected", Asset{URL: "https://evil.example/x.pdf", Type: "pdf", Label: "Bad"})
	if err := s.UpsertHymn(t.Context(), rejected); err == nil {
		t.Fatal("asset on a host outside the allowlist accepted")
	}
	if n := integer(t, s.db, `SELECT count(*) FROM urls WHERE url = 'https://text.example/hymns/rejected'`); n != 0 {
		t.Fatalf("rejected hymn left %d URL rows; want the transaction rolled back", n)
	}
	assertHymnEqual(t, oneHymn(t, s), before)
}
