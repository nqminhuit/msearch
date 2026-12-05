package main

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
)

const (
	realSourcesConfig  = "../../config/sources.json"
	truongcaConfigHash = "828536c66c27f82f2a62a43f8c812290e552ad4c455b97b38430a7bc3e5acd83"
	dieucaConfigHash   = "699eb432f065dda17860390377ad8865319738e10bec8e016902b31bc0c88f5f"
)

func TestRealSourcesKeepConfigHashes(t *testing.T) {
	calls := stubRunLive(t)
	args := []string{"-config", realSourcesConfig, "-state", filepath.Join(t.TempDir(), "state.sqlite")}
	if err := run(t.Context(), args, io.Discard, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 {
		t.Fatalf("live calls = %d, want 1", len(*calls))
	}
	hashes := map[string]string{}
	for _, src := range (*calls)[0].Sources {
		hashes[src.ID] = src.ConfigHash
	}
	for id, want := range map[string]string{"truongca": truongcaConfigHash, "dieuca": dieucaConfigHash} {
		if got := hashes[id]; got != want {
			t.Errorf("ConfigHash(%s) = %s; want pinned %s", id, got, want)
		}
	}
	if hashes["thanhcaidvn"] == "" {
		t.Errorf("thanhcaidvn has no ConfigHash in %v", hashes)
	}
}
