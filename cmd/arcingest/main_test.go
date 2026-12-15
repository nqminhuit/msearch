package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"msearch/internal/archive"
)

const (
	fixtureHTML   = "../../testdata/archive/html"
	cfgLimits     = `{"max_total_bytes":1073741824,"max_response_bytes":1048576,"max_asset_bytes":1048576,"min_free_disk_bytes":1}`
	localID       = "local-docs"
	disabledID    = "off-docs"
	webID         = "web-docs"
	statusFailed  = "last_status=failed"
	statusNever   = "last_success=never"
	emptyStatus   = "no documents or runs"
	importCommand = "import"
	statusCommand = "status"
	warnRemote    = "warning index.html: remote image omitted"
	reportPrefix  = "source=local-docs status=completed fetched=2 archived=2 unchanged=0 partial=2 skipped=0 failed=0 assets_stored=0 assets_reused=0 assets_failed=5 bytes="
)

// runCLI runs the command with captured output.
func runCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := run(t.Context(), args, &out, &errOut)
	return out.String(), errOut.String(), err
}

// copyFiles copies the named fixture files into root, keeping their relative paths.
func copyFiles(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(fixtureHTML, name))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, raw, 0o640); err != nil {
			t.Fatal(err)
		}
	}
}

func localSource(id, root string, enabled bool) string {
	return fmt.Sprintf(`{"id":%q,"collection":"docs","type":"local_html","enabled":%t,"root":%q,"version":"v1",`+
		`"license":"CC-BY-4.0","attribution":"Synthetic contributors","content":["main"]}`, id, enabled, root)
}

const webSource = `{"id":"web-docs","collection":"docs","type":"http","enabled":true,"origin":"https://example.org",` +
	`"user_agent":"msearch/0.1","seeds":["https://example.org/docs/"],"pages":"^/docs/.+","max_depth":3}`

// writeConfig writes an archive configuration with the given sources and returns its path.
func writeConfig(t *testing.T, sources ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.json")
	doc := `{"archive":` + cfgLimits + `,"sources":[` + strings.Join(sources, ",") + `]}`
	if err := os.WriteFile(path, []byte(doc), 0o640); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImportThenStatusReportsTheRun(t *testing.T) {
	root := t.TempDir()
	copyFiles(t, root, "index.html", "guide/setup.html")
	cfg := writeConfig(t, localSource(localID, root, true))
	dir := t.TempDir()

	out, errOut, err := runCLI(t, importCommand, "-config", cfg, "-dir", dir, "-source", localID)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if !strings.HasPrefix(out, reportPrefix) || !strings.Contains(out, " run=1\n") {
		t.Fatalf("import stdout = %q, want the report line for run 1", out)
	}
	if !strings.Contains(errOut, warnRemote) {
		t.Fatalf("import stderr = %q, want the remote image warning", errOut)
	}

	status, _, err := runCLI(t, statusCommand, "-dir", dir)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{"collection=docs source=local-docs complete=0 partial=2", "last_status=completed", "last_failed=0",
		"last_assets_stored=0 last_assets_reused=0 last_assets_failed=5"} {
		if !strings.Contains(status, want) {
			t.Errorf("status = %q, want it to contain %q", status, want)
		}
	}
}

func TestImportRejectsUnknownDisabledAndHTTPSources(t *testing.T) {
	root := t.TempDir()
	copyFiles(t, root, "index.html")
	cfg := writeConfig(t, localSource(localID, root, true), localSource(disabledID, root, false), webSource)
	dir := t.TempDir()

	for _, source := range []string{"missing-docs", disabledID, webID} {
		t.Run(source, func(t *testing.T) {
			if _, _, err := runCLI(t, importCommand, "-config", cfg, "-dir", dir, "-source", source); err == nil {
				t.Fatalf("import of %s succeeded, want an error", source)
			}
		})
	}
	status, _, err := runCLI(t, statusCommand, "-dir", dir)
	if err != nil || !strings.Contains(status, emptyStatus) {
		t.Fatalf("status after rejected imports = %q, %v; want no runs recorded", status, err)
	}
}

func TestImportPathOutsideRootRecordsFailedRun(t *testing.T) {
	root := t.TempDir()
	copyFiles(t, root, "index.html")
	cfg := writeConfig(t, localSource(localID, root, true))
	dir := t.TempDir()

	_, _, err := runCLI(t, importCommand, "-config", cfg, "-dir", dir, "-source", localID, "-path", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "import failed") {
		t.Fatalf("import error = %v, want a failed import", err)
	}
	status, _, err := runCLI(t, statusCommand, "-dir", dir)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(status, statusFailed) || !strings.Contains(status, statusNever) {
		t.Fatalf("status = %q, want the failed run recorded", status)
	}
}

func TestImportWhileArchiveLockedSaysInUse(t *testing.T) {
	root := t.TempDir()
	copyFiles(t, root, "index.html")
	cfg := writeConfig(t, localSource(localID, root, true))
	dir := t.TempDir()
	lock, err := archive.AcquireLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()

	_, _, err = runCLI(t, importCommand, "-config", cfg, "-dir", dir, "-source", localID)
	if err == nil || !strings.Contains(err.Error(), "is in use") {
		t.Fatalf("import error = %v, want an in-use message", err)
	}
}

func TestImportWithAnyFailedFileExitsNonZero(t *testing.T) {
	root := t.TempDir()
	copyFiles(t, root, "index.html", "nomain.html")
	cfg := writeConfig(t, localSource(localID, root, true))
	dir := t.TempDir()

	out, _, err := runCLI(t, importCommand, "-config", cfg, "-dir", dir, "-source", localID)
	if err == nil || !strings.Contains(err.Error(), "1 files failed") {
		t.Fatalf("import error = %v, want one failed file", err)
	}
	if !strings.Contains(out, "status=completed") || !strings.Contains(out, "failed=1 ") {
		t.Fatalf("import stdout = %q, want the report with failed=1", out)
	}
}
