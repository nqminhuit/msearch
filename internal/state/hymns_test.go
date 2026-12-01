package state

import (
	"path/filepath"
	"reflect"
	"testing"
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
			{URL: "https://files.offline.invalid/song.mp3", Type: "audio"},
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
