package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"msearch/internal/config"
	"msearch/internal/crawl"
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

// stubRunLive replaces the live crawl seam and returns the configs it was given.
func stubRunLive(t *testing.T) *[]crawl.LiveConfig {
	t.Helper()
	var got []crawl.LiveConfig
	prev := runLive
	runLive = func(_ context.Context, _ *state.Store, cfg crawl.LiveConfig, _ *slog.Logger) (crawl.LiveSummary, error) {
		got = append(got, cfg)
		return crawl.LiveSummary{}, nil
	}
	t.Cleanup(func() { runLive = prev })
	return &got
}

const otherWebSourceJSON = `{"id":"otherweb","origin":"https://other.example","lyric_mode":"metadata-only","user_agent":"otherbot/1.0 (+local)","seeds":["https://other.example/"],"pages":"^/x/"}`

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sources.json")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSyntheticAndWebSourcesCannotMix(t *testing.T) {
	calls := stubRunLive(t)
	const syntheticJSON = `{"id":"synthetic","origin":"https://synthetic.invalid","lyric_mode":"synthetic"}`
	cfg := writeConfig(t, `{"sources":[`+syntheticJSON+`,`+webSourceJSON+`]}`)
	args := []string{"-config", cfg, "-state", filepath.Join(t.TempDir(), "state.sqlite")}
	err := run(t.Context(), args, io.Discard, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil || !strings.Contains(err.Error(), "cannot be combined") || len(*calls) != 0 {
		t.Fatalf("error = %v, live calls = %d", err, len(*calls))
	}
}

func TestWebConfigMapsToLiveRun(t *testing.T) {
	calls := stubRunLive(t)
	dir := t.TempDir()
	capped := strings.TrimSuffix(webSourceJSON, "}") + `,"skip":"^/p/","max_pages":5}`
	cfg := writeConfig(t, `{"sources":[`+capped+`]}`)
	args := []string{"-config", cfg, "-state", filepath.Join(dir, "state.sqlite"), "-max-requests", "7", "-max-duration", "2m"}
	if err := run(t.Context(), args, io.Discard, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 {
		t.Fatalf("live calls = %d, want 1", len(*calls))
	}
	got := (*calls)[0]
	if got.MaxRequests != 7 || got.MaxDuration != 2*time.Minute || got.MinSpacing != 5*time.Second || got.UserAgent != "msearch/0.1 (+local)" || got.ConfigHash == "" {
		t.Fatalf("live config = %+v", got)
	}
	if len(got.Sources) != 1 {
		t.Fatalf("sources = %+v", got.Sources)
	}
	src := got.Sources[0]
	if src.ID != "dieuca" || src.Origin != "https://dieuca.net" || src.LyricMode != config.LyricModeMetadataOnly ||
		!reflect.DeepEqual(src.Seeds, []string{"https://dieuca.net/"}) || !src.RobotsSitemaps ||
		src.Rules.Pages == nil || src.Rules.Pages.String() != `^/nhac/\d+-` || src.Rules.Follow != nil ||
		src.Rules.Skip == nil || src.Rules.Skip.String() != `^/p/` || src.MaxPages != 5 ||
		len(src.Content) != 0 || len(src.Exclude) != 0 || src.ConfigHash == "" {
		t.Fatalf("mapped source = %+v", src)
	}
}

func TestWebConfigPassesMinSpacing(t *testing.T) {
	calls := stubRunLive(t)
	cfg := writeConfig(t, `{"sources":[`+webSourceJSON+`]}`)
	args := []string{"-config", cfg, "-state", filepath.Join(t.TempDir(), "state.sqlite"), "-min-spacing", "1s"}
	if err := run(t.Context(), args, io.Discard, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0].MinSpacing != time.Second {
		t.Fatalf("live calls = %+v, want one call with MinSpacing 1s", *calls)
	}
}

func TestWebConfigPassesSitemapURLs(t *testing.T) {
	calls := stubRunLive(t)
	const sitemapURL = "https://dieuca.net/sitemap.xml"
	cfg := writeConfig(t, `{"sources":[{"id":"dieuca","origin":"https://dieuca.net","lyric_mode":"metadata-only",`+
		`"user_agent":"msearch/0.1 (+local)","sitemap_urls":["`+sitemapURL+`"],"pages":"^/nhac/\\d+-"}]}`)
	args := []string{"-config", cfg, "-state", filepath.Join(t.TempDir(), "state.sqlite")}
	if err := run(t.Context(), args, io.Discard, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || len((*calls)[0].Sources) != 1 {
		t.Fatalf("live calls = %+v, want one call with one source", *calls)
	}
	if got, want := (*calls)[0].Sources[0].SitemapURLs, []string{sitemapURL}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sitemap urls = %q; want %q", got, want)
	}
}

func TestLiveModeRejectsInvalidFlagsAndSources(t *testing.T) {
	calls := stubRunLive(t)
	dir := t.TempDir()
	web := writeConfig(t, `{"sources":[`+webSourceJSON+`]}`)
	mixedAgents := writeConfig(t, `{"sources":[`+webSourceJSON+`,`+otherWebSourceJSON+`]}`)
	synthetic := writeConfig(t, `{"sources":[{"id":"synthetic","origin":"https://synthetic.invalid","lyric_mode":"synthetic"}]}`)
	statePath := filepath.Join(dir, "state.sqlite")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"different user agents", []string{"-config", mixedAgents, "-state", statePath}, "otherweb"},
		{"explicit fixtures in live mode", []string{"-config", web, "-fixtures", validFixtures, "-state", statePath}, "-fixtures"},
		{"max-requests in fixture mode", []string{"-config", synthetic, "-fixtures", validFixtures, "-state", statePath, "-max-requests", "5"}, "fixture mode makes no requests"},
		{"zero max-requests", []string{"-config", web, "-state", statePath, "-max-requests", "0"}, "must be positive"},
		{"zero max-duration", []string{"-config", web, "-state", statePath, "-max-duration", "0"}, "must be positive"},
		{"min-spacing below floor", []string{"-config", web, "-state", statePath, "-min-spacing", "999ms"}, "at least 1s"},
		{"zero min-spacing", []string{"-config", web, "-state", statePath, "-min-spacing", "0"}, "at least 1s"},
		{"min-spacing in fixture mode", []string{"-config", synthetic, "-fixtures", validFixtures, "-state", statePath, "-min-spacing", "2s"}, "fixture mode makes no requests"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := run(t.Context(), tc.args, io.Discard, logger)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want mention of %q", err, tc.want)
			}
		})
	}
	if len(*calls) != 0 {
		t.Fatalf("rejected invocations reached the live crawl: %d", len(*calls))
	}
}
