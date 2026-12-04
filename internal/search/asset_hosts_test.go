package search_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"msearch/internal/config"
	"msearch/internal/index"
	"msearch/internal/index/snapshot"
	"msearch/internal/search"
	"msearch/internal/state"
)

const (
	assetSourceID = "text-src"
	assetOrigin   = "https://text.example"
	assetHost     = "https://drive.google.com"
)

func TestQueryFailsWhenAssetHostIsMissingFromSnapshot(t *testing.T) {
	dir := t.TempDir()
	statePath, outPath := filepath.Join(dir, "state.sqlite"), filepath.Join(dir, "index.sqlite")
	store, err := state.Open(t.Context(), statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertSource(t.Context(), state.Source{ID: assetSourceID, Origin: assetOrigin, Enabled: true,
		ConfigHash: "search-config", LyricMode: config.LyricModeText, AssetHosts: []string{assetHost}}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertHymn(t.Context(), state.Hymn{SourceID: assetSourceID, URL: assetOrigin + "/hymns/co-tep",
		Title: "Bản Có Tệp", OpeningLine: "Gió qua hiên nhỏ", Lyrics: "Gió qua hiên nhỏ, rừng xanh gọi về", ParserVersion: "test-v1",
		Assets: []state.Asset{{URL: assetHost + "/uc?export=download&id=AbC123", Type: "pdf", Label: "Bản PDF"}}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := index.Build(t.Context(), statePath, outPath); err != nil {
		t.Fatal(err)
	}

	dsn, err := snapshot.FileURI(outPath, "mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE metadata SET value = '{"`+assetSourceID+`":[]}' WHERE key = 'source_asset_hosts'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Open may already reject the asset; either the open or the query must fail.
	reader, err := search.Open(t.Context(), outPath)
	if err == nil {
		defer reader.Close()
		_, err = reader.Search(t.Context(), search.Query{Text: "gió qua"})
	}
	if err == nil {
		t.Fatal("query served an asset on a host missing from source_asset_hosts")
	}
}
