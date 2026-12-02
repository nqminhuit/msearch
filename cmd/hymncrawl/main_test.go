package main

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"msearch/internal/config"
	"msearch/internal/state"
)

const (
	exampleConfig = "../../config/sources.example.json"
	validFixtures = "../../testdata/sources/synthetic"
	badFixtures   = "../../testdata/sources/invalid"
)

func TestImportReimportAndPreserveOnDrift(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "state.sqlite")
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, nil))
	args := []string{"-config", exampleConfig, "-fixtures", validFixtures, "-state", dbPath}
	if err := run(ctx, args, io.Discard, logger); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "upserted=14") || strings.Contains(log.String(), "Con treo mảnh trăng") {
		t.Fatalf("unexpected import summary: %s", &log)
	}

	read := func() []state.ActiveHymn {
		t.Helper()
		store, err := state.Open(ctx, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		hymns, err := store.ReadActiveHymns(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return hymns
	}
	first := read()
	if len(first) != 14 || first[0].Title != "Bản Đồ Mùa Gió" || first[0].Language != "vi" || first[0].ContentHash == "" {
		t.Fatalf("wrong initial snapshot: %+v", first)
	}
	if err := run(ctx, args, io.Discard, logger); err != nil {
		t.Fatal(err)
	}
	if again := read(); !reflect.DeepEqual(first, again) {
		t.Fatal("reimport changed persisted rows")
	}

	// Present a valid update early in filename order and a broken update
	// later. Neither should affect existing content on failed preflight.
	dir := t.TempDir()
	writeFixture := func(filename, from string, change func([]byte) []byte) {
		t.Helper()
		data, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filename), change(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture("ban-do.html", filepath.Join(validFixtures, "ban-do.html"), func(data []byte) []byte {
		return bytes.ReplaceAll(data, []byte("Bản Đồ Mùa Gió"), []byte("Bản Đồ Mùa Gió Mới"))
	})
	writeFixture("manh-trang.html", filepath.Join(badFixtures, "drift.html"), func(data []byte) []byte { return data })
	if err := run(ctx, []string{"-config", exampleConfig, "-fixtures", dir, "-state", dbPath}, io.Discard, logger); err == nil ||
		!strings.Contains(err.Error(), `preflight: fixture "manh-trang.html": lyric block`) {
		t.Fatalf("expected drift error, got %v", err)
	}
	if after := read(); !reflect.DeepEqual(first, after) {
		t.Fatal("failed import changed persisted rows")
	}

	alternateConfig := filepath.Join(dir, "alternate.json")
	conf, err := os.ReadFile(exampleConfig)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alternateConfig, bytes.ReplaceAll(conf, []byte("synthetic.invalid"), []byte("different.invalid")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"-config", alternateConfig, "-fixtures", validFixtures, "-state", dbPath}, io.Discard, logger); err == nil ||
		!strings.Contains(err.Error(), "use a new -state database") {
		t.Fatalf("expected origin mismatch, got %v", err)
	}
	if after := read(); !reflect.DeepEqual(first, after) {
		t.Fatal("mismatched origin changed persisted rows")
	}
}

func TestImporterPersistsConfiguredLyricMode(t *testing.T) {
	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	dir := t.TempDir()
	metadataCfg := filepath.Join(dir, "metadata.json")
	if err := os.WriteFile(metadataCfg, []byte(`{"sources":[{"id":"synthetic","origin":"https://synthetic.invalid","lyric_mode":"metadata-only"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "state.sqlite")
	importWith := func(cfg string) error {
		return run(ctx, []string{"-config", cfg, "-fixtures", validFixtures, "-state", dbPath}, io.Discard, logger)
	}
	if err := importWith(metadataCfg); err != nil {
		t.Fatal(err)
	}
	if err := importWith(exampleConfig); err == nil || !strings.Contains(err.Error(), "use a new state database and snapshot") {
		t.Fatalf("importer permitted an in-place mode change: %v", err)
	}
	store, err := state.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	hymns, err := store.ReadActiveHymns(ctx)
	if err != nil || len(hymns) != 14 {
		t.Fatalf("could not read persisted corpus: %d hymns, %v", len(hymns), err)
	}
	for _, hymn := range hymns {
		if hymn.LyricMode != config.LyricModeMetadataOnly || hymn.OpeningLine != "" || hymn.Lyrics != "" || len(hymn.Assets) != 0 {
			t.Fatalf("wrong stored mode or content: %+v", hymn)
		}
	}
}

func TestImporterOnlyAcceptsLocalSyntheticFixtures(t *testing.T) {
	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "no-state.sqlite")
	for _, args := range [][]string{
		{"-config", exampleConfig, "-fixtures", badFixtures, "-state", dbPath},
		{"-config", "https://other.invalid/config.json", "-fixtures", validFixtures, "-state", dbPath},
		{"-config", exampleConfig, "-fixtures", "https://synthetic.invalid/hymns", "-state", dbPath},
		{"-config", exampleConfig, "-fixtures", validFixtures, "-state", "file://elsewhere/state.sqlite"},
		{"-config", exampleConfig, "-fixtures", validFixtures},
		{"-config", exampleConfig, "-fixtures", validFixtures, "-state", dbPath, "-live"},
	} {
		if err := run(ctx, args, io.Discard, logger); err == nil {
			t.Fatalf("unexpectedly accepted %v", args)
		}
		if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rejected invocation touched state: %v", err)
		}
	}
}

const webSourceJSON = `{"id":"dieuca","origin":"https://dieuca.net","lyric_mode":"metadata-only","user_agent":"msearch/0.1 (+local)","seeds":["https://dieuca.net/"],"sitemaps":"robots","pages":"^/nhac/\\d+-"}`

func TestFixtureModeNeedsSingleSyntheticSource(t *testing.T) {
	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	const syntheticJSON = `{"id":"synthetic","origin":"https://synthetic.invalid","lyric_mode":"synthetic"}`
	dir := t.TempDir()
	twoSources := filepath.Join(dir, "two.json")
	oneWeb := filepath.Join(dir, "web.json")
	if err := os.WriteFile(twoSources, []byte(`{"sources":[`+syntheticJSON+`,`+webSourceJSON+`]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oneWeb, []byte(`{"sources":[`+webSourceJSON+`]}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, cfgPath := range []string{twoSources, oneWeb} {
		args := []string{"-config", cfgPath, "-fixtures", validFixtures, "-state", filepath.Join(dir, "state.sqlite")}
		if err := run(ctx, args, io.Discard, logger); err == nil || !strings.Contains(err.Error(), "fixture mode needs exactly one synthetic source") {
			t.Fatalf("run(%s) error = %v; want fixture-mode guard", cfgPath, err)
		}
	}
}
