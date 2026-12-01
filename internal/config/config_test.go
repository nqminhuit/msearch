package config_test

import (
	"os"
	"strings"
	"testing"

	"msearch/internal/config"
)

const syntheticSource = `{"id":"synthetic","origin":"https://synthetic.invalid","lyric_mode":"synthetic"}`

func TestLoadMetadataOnly(t *testing.T) {
	input := withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":"metadata-only"`, 1))
	cfg, err := config.Load(strings.NewReader(input))
	want := config.Source{ID: config.SyntheticSourceID, Origin: "https://synthetic.invalid", LyricMode: config.LyricModeMetadataOnly}
	if err != nil || len(cfg.Sources) != 1 || cfg.Sources[0] != want {
		t.Fatalf("Load = %+v, %v; want [%+v]", cfg, err, want)
	}
}

func TestLoadExample(t *testing.T) {
	file, err := os.Open("../../config/sources.example.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	cfg, err := config.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	want := config.Source{ID: config.SyntheticSourceID, Origin: "https://synthetic.invalid", LyricMode: config.LyricModeSynthetic}
	if len(cfg.Sources) != 1 || cfg.Sources[0] != want {
		t.Fatalf("sources = %+v, want [%+v]", cfg.Sources, want)
	}
}

func TestLoadRejectsInvalidConfigs(t *testing.T) {
	valid := withSources(syntheticSource)
	cases := map[string]string{
		"empty input":           "",
		"null root":             `null`,
		"non-object root":       `[]`,
		"unknown root field":    `{"sources":[` + syntheticSource + `],"extra":true}`,
		"case alias root field": `{"Sources":[` + syntheticSource + `]}`,
		"duplicate root field":  `{"sources":[],"sources":[` + syntheticSource + `]}`,
		"missing sources":       `{}`,
		"null sources":          `{"sources":null}`,
		"wrong sources type":    `{"sources":{}}`,
		"empty sources":         withSources(""),
		"multiple sources":      withSources(syntheticSource + `,` + syntheticSource),
		"null source":           withSources(`null`),
		"unknown source field":  withSources(strings.Replace(syntheticSource, `{`, `{"extra":true,`, 1)),
		"case alias ID":         withSources(strings.Replace(syntheticSource, `"id"`, `"ID"`, 1)),
		"duplicate origin":      withSources(strings.Replace(syntheticSource, `{`, `{"origin":"https://example.com",`, 1)),
		"non-synthetic ID":      withSources(strings.Replace(syntheticSource, `"id":"synthetic"`, `"id":"other"`, 1)),
		"missing mode":          withSources(strings.Replace(syntheticSource, `,"lyric_mode":"synthetic"`, ``, 1)),
		"wrong mode type":       withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":true`, 1)),
		"unknown mode":          withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":"live"`, 1)),
		"null mode":             withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":null`, 1)),
		"empty mode":            withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":""`, 1)),
		"mode case alias":       withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":"Metadata-only"`, 1)),
		"duplicate mode":        withSources(strings.Replace(syntheticSource, `{`, `{"lyric_mode":"metadata-only",`, 1)),
		"metadata-only real ID": withSources(`{"id":"live","origin":"https://synthetic.invalid","lyric_mode":"metadata-only"}`),
		"trailing value":        valid + ` {}`,
		"trailing garbage":      valid + `!`,
		"trailing delimiter":    valid + `,`,
		"truncated object":      strings.TrimSuffix(valid, "}"),
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, err := config.Load(strings.NewReader(input))
			if err == nil || cfg.Sources != nil {
				t.Fatalf("Load(%q) = %+v, %v; want zero config and error", input, cfg, err)
			}
		})
	}
}

func TestLoadOrigins(t *testing.T) {
	for _, tc := range []struct {
		origin string
		valid  bool
	}{
		{"https://synthetic.invalid", true},
		{"https://nested.my-source.invalid", true},
		{"https://example.com", false},
		{"https://synthetic.invalid.example.com", false},
		{"https://invalid", false},
		{"https://.invalid", false},
		{"https://example..invalid", false},
		{"https://synthetic.invalid.", false},
		{"https://-synthetic.invalid", false},
		{"https://" + strings.Repeat("a", 64) + ".invalid", false},
		{"https://Synthetic.invalid", false},
		{"https://127.0.0.1", false},
		{"http://synthetic.invalid", false},
		{"https://u@synthetic.invalid", false},
		{"https://synthetic.invalid:443", false},
		{"https://synthetic.invalid/", false},
		{"https://synthetic.invalid?", false},
		{"https://synthetic.invalid#", false},
		{"https://synthetic%2einvalid", false},
	} {
		t.Run(tc.origin, func(t *testing.T) {
			for _, mode := range []config.LyricMode{config.LyricModeSynthetic, config.LyricModeMetadataOnly} {
				src := strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":"`+string(mode)+`"`, 1)
				input := withSources(strings.Replace(src, "https://synthetic.invalid", tc.origin, 1))
				_, err := config.Load(strings.NewReader(input))
				if (err == nil) != tc.valid {
					t.Errorf("Load(%q) error = %v; want valid=%t", input, err, tc.valid)
				}
			}
		})
	}
}

func withSources(sources string) string {
	return `{"sources":[` + sources + `]}`
}
