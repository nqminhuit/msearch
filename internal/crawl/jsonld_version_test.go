package crawl

import (
	"os"
	"testing"

	"msearch/internal/config"
)

const (
	truongcaID            = "truongca"
	dieucaID              = "dieuca"
	thanhcaID             = "thanhcaidvn"
	truongcaPinnedVersion = "generic-v1+33755de68916"
	dieucaPinnedVersion   = "generic-v1+8db90f4880c0"
	realSourcesPath       = "../../config/sources.json"
)

// liveSourcesFromConfig maps the real sources the way the web run does.
func liveSourcesFromConfig(t *testing.T) map[string]LiveSource {
	t.Helper()
	f, err := os.Open(realSourcesPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, err := config.Load(f)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]LiveSource{}
	for _, s := range cfg.Sources {
		out[s.ID] = LiveSource{Content: s.Content, Exclude: s.Exclude, Title: s.Title,
			Assets: s.Assets, AssetHosts: s.AssetHosts, JSONLD: s.JSONLD}
	}
	return out
}

func TestSourceVersionPinnedForExistingSources(t *testing.T) {
	srcs := liveSourcesFromConfig(t)
	for id, want := range map[string]string{truongcaID: truongcaPinnedVersion, dieucaID: dieucaPinnedVersion} {
		src, ok := srcs[id]
		if !ok {
			t.Fatalf("source %s missing from config", id)
		}
		src.JSONLD = false
		if got := sourceVersion(src); got != want {
			t.Errorf("sourceVersion(%s) = %q; want pinned %q", id, got, want)
		}
	}
}

func TestSourceVersionChangesWithJSONLD(t *testing.T) {
	srcs := liveSourcesFromConfig(t)
	if !srcs[thanhcaID].JSONLD {
		t.Fatalf("source %s should read JSON-LD", thanhcaID)
	}
	for _, id := range []string{truongcaID, thanhcaID} {
		src := srcs[id]
		on := sourceVersion(src)
		src.JSONLD = !src.JSONLD
		if off := sourceVersion(src); off == on {
			t.Errorf("sourceVersion(%s) = %q with and without JSONLD; want distinct", id, on)
		}
	}
}
