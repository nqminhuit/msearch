package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"msearch/internal/archive"
	"msearch/internal/config"
)

const (
	testSourceID = "synthetic-docs"
	testVersion  = "v1"
	flagDir      = "-dir"
	summaryRegex = `^documents=2 skipped=0 content_id=[0-9a-f]{64} sha256=[0-9a-f]{64} bytes=\d+ elapsed=\S+\n$`
)

var summaryPattern = regexp.MustCompile(summaryRegex)

// runCLI runs arcindex with captured output.
func runCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := run(t.Context(), args, &out, &errOut)
	return out.String(), errOut.String(), err
}

// writeArchive writes two invented documents and releases the archive lock.
func writeArchive(t *testing.T, dir string) {
	t.Helper()
	store, err := archive.Open(t.Context(), dir, config.ArchiveLimits{MaxTotalBytes: 1 << 30, MaxResponseBytes: 1 << 20,
		MaxAssetBytes: 1 << 20, MinFreeDiskBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"cli-doc-1", "cli-doc-2"} {
		m := archive.Metadata{Collection: config.CollectionDocs, SourceID: testSourceID, Version: testVersion,
			SourceDocumentID: key, Title: "Synthetic " + key, Status: archive.StatusComplete,
			FetchedAt: time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)}
		m.ID = archive.DocumentID(m.Collection, m.SourceID, m.Version, key)
		if _, err := store.WriteDocument(t.Context(), m, []byte("<p>synthetic text</p>")); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRunRejectsBadArguments(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing dir", nil, "-dir is required"},
		{"url dir", []string{flagDir, "https://example.org/archive"}, "must be local paths"},
		{"positional argument", []string{flagDir, t.TempDir(), "extra"}, "unexpected positional arguments"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := runCLI(t, c.args...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want %q", err, c.want)
			}
		})
	}
}

func TestRunHelpReturnsNil(t *testing.T) {
	if _, _, err := runCLI(t, "-h"); err != nil {
		t.Fatalf("-h error = %v, want nil", err)
	}
}

func TestRunBuildsDefaultPathAndRefusesReplacement(t *testing.T) {
	dir := t.TempDir()
	writeArchive(t, dir)
	out, _, err := runCLI(t, flagDir, dir)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if !summaryPattern.MatchString(out) {
		t.Fatalf("stdout = %q, want summary matching %s", out, summaryRegex)
	}
	if _, err := os.Stat(filepath.Join(dir, archive.SnapshotName)); err != nil {
		t.Fatalf("default output missing: %v", err)
	}
	if _, _, err := runCLI(t, flagDir, dir); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second run error = %v, want already exists", err)
	}
}
