package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"msearch/internal/config"
)

const (
	jsonLDPDFRule   = `{"type":"pdf","tag":"json-ld","url":"^https://text\\.example/files/[^?#]+\\.pdf$"}`
	jsonLDImageRule = `{"type":"image","tag":"json-ld","url":"^https://text\\.example/img/[^?#]+\\.webp$"}`
)

func TestLoadRejectsInvalidJSONLD(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"json_ld with metadata-only", editWeb(t, wExclude, wExclude+`,"json_ld":true`)},
		{"json-ld tag without json_ld", textSource(t, "text-src", "https://text.example", assetsJSON(jsonLDPDFRule))},
		{"json-ld tag with within", textSource(t, "text-src", "https://text.example",
			`"json_ld":true,`+assetsJSON(strings.Replace(jsonLDPDFRule, `"tag":"json-ld"`, `"tag":"json-ld","within":[".reserve-description"]`, 1)))},
		{"unknown tag link", textSource(t, "text-src", "https://text.example",
			`"json_ld":true,`+assetsJSON(strings.Replace(jsonLDPDFRule, `"tag":"json-ld"`, `"tag":"link"`, 1)))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(strings.NewReader(withSources(tc.input)))
			if err == nil || cfg.Sources != nil {
				t.Fatalf("Load = %+v, %v; want zero config and error", cfg, err)
			}
		})
	}
}

func TestJSONLDSourceRoundTrip(t *testing.T) {
	input := textSource(t, "text-src", "https://text.example", `"json_ld":true,`+assetsJSON(jsonLDPDFRule, jsonLDImageRule))
	cfg, err := config.Load(strings.NewReader(withSources(input)))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Sources[0].JSONLD || len(cfg.Sources[0].Assets) != 2 {
		t.Fatalf("sources = %+v; want json_ld with two asset rules", cfg.Sources)
	}
	data, err := json.Marshal(cfg.Sources[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"json_ld":true`) || strings.Count(string(data), `"tag":"json-ld"`) != 2 {
		t.Fatalf("marshaled source = %s; want json_ld and both json-ld tags", data)
	}
	again, err := config.Load(strings.NewReader(withSources(string(data))))
	if err != nil {
		t.Fatalf("reload of marshaled source: %v", err)
	}
	reloaded := again.Sources[0]
	if !reloaded.JSONLD || len(reloaded.Assets) != 2 {
		t.Fatalf("reloaded source = %+v; want json_ld and two asset rules", reloaded)
	}
	for i, r := range reloaded.Assets {
		if r.Tag != config.AssetTagJSONLD || len(r.Within) != 0 {
			t.Errorf("reloaded asset %d = %+v; want json-ld tag without within", i, r)
		}
	}
}
