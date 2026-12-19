package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"msearch/internal/config"
)

const streamedSegmentsKey = `"streamed_segments":true`

func TestStreamedSegmentsSourceRoundTrip(t *testing.T) {
	input := textSource(t, "text-src", "https://text.example", streamedSegmentsKey)
	cfg, err := config.Load(strings.NewReader(withSources(input)))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Sources[0].StreamedSegments {
		t.Fatalf("sources = %+v; want streamed_segments", cfg.Sources)
	}
	data, err := json.Marshal(cfg.Sources[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), streamedSegmentsKey) {
		t.Fatalf("marshaled source = %s; want %s", data, streamedSegmentsKey)
	}
	again, err := config.Load(strings.NewReader(withSources(string(data))))
	if err != nil {
		t.Fatalf("reload of marshaled source: %v", err)
	}
	if !again.Sources[0].StreamedSegments {
		t.Fatalf("reloaded source = %+v; want streamed_segments", again.Sources[0])
	}
}

func TestStreamedSegmentsOmittedWhenUnset(t *testing.T) {
	input := withSources(strings.NewReplacer(
		`"id":"dieuca"`, `"id":"text-src"`, `"lyric_mode":"metadata-only"`, `"lyric_mode":"text"`,
		"dieuca.net", "text.example").Replace(webSource))
	cfg, err := config.Load(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(cfg.Sources[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "streamed_segments") {
		t.Fatalf("marshaled source = %s; want no streamed_segments key", data)
	}
}
