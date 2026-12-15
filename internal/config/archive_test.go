package config_test

import (
	"os"
	"strings"
	"testing"

	"msearch/internal/config"
)

const (
	archiveLocalSource = `{"id":"local-docs","collection":"docs","type":"local_markdown","enabled":true,"root":"/data/local-docs","license":"CC-BY-4.0"}`
	archiveHTTPSource  = `{"id":"web-docs","collection":"docs","type":"http","enabled":true,"origin":"https://example.org","user_agent":"msearch/0.1","seeds":["https://example.org/docs/"],"pages":"^/docs/.+","max_depth":3}`
	archiveHTTPOrigin  = `"origin":"https://example.org"`
	archiveHTTPPages   = `"pages":"^/docs/.+"`
	archiveRootField   = `"root":"/data/local-docs"`
)

var archiveDefaultLimits = archiveLimitsJSON("1048576", "65536", "65536", "1024")

func archiveLimitsJSON(total, response, asset, free string) string {
	return `{"max_total_bytes":` + total + `,"max_response_bytes":` + response +
		`,"max_asset_bytes":` + asset + `,"min_free_disk_bytes":` + free + `}`
}

func archiveDoc(limits string, sources ...string) string {
	return `{"archive":` + limits + `,"sources":[` + strings.Join(sources, ",") + `]}`
}

// archiveReplace fails the test when old is missing, so a stale fixture cannot pass silently.
func archiveReplace(t *testing.T, src, old, repl string) string {
	t.Helper()
	if !strings.Contains(src, old) {
		t.Fatalf("fixture %s does not contain %s", src, old)
	}
	return strings.Replace(src, old, repl, 1)
}

// archiveWithField adds one field at the start of a JSON object.
func archiveWithField(src, field string) string {
	return "{" + field + "," + src[1:]
}

func loadArchiveString(s string) (config.ArchiveConfig, error) {
	return config.LoadArchive(strings.NewReader(s))
}

func TestLoadArchiveExample(t *testing.T) {
	file, err := os.Open("../../config/archive.example.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	cfg, err := config.LoadArchive(file)
	if err != nil {
		t.Fatal(err)
	}
	wantLimits := config.ArchiveLimits{MaxTotalBytes: 53687091200, MaxResponseBytes: 8388608, MaxAssetBytes: 10485760, MinFreeDiskBytes: 5368709120}
	if cfg.Limits != wantLimits {
		t.Fatalf("limits = %+v, want %+v", cfg.Limits, wantLimits)
	}
	if len(cfg.Sources) != 3 {
		t.Fatalf("sources = %d, want 3", len(cfg.Sources))
	}
	local, web, notes := cfg.Sources[0], cfg.Sources[1], cfg.Sources[2]
	if local.ID != "local-example-docs" || local.Type != config.ArchiveTypeLocalHTML || !local.Enabled ||
		local.Root != "/data/import/example-docs" || local.License != "CC-BY-4.0" || local.MaxDepth != 0 {
		t.Fatalf("local source = %+v", local)
	}
	if web.ID != "example-http-docs" || web.Type != config.ArchiveTypeHTTP || web.Enabled ||
		web.Origin != "https://example.org" || web.Pages == nil || web.Pages.String() != "^/docs/.+" {
		t.Fatalf("http source = %+v", web)
	}
	if notes.ID != "local-example-notes" || notes.Type != config.ArchiveTypeLocalMarkdown || notes.Collection != config.CollectionNotes ||
		notes.Enabled || notes.Root != "/data/import/example-notes" {
		t.Fatalf("notes source = %+v", notes)
	}
}

func TestLoadArchiveMinimalSources(t *testing.T) {
	cfg, err := loadArchiveString(archiveDoc(archiveDefaultLimits, archiveLocalSource, archiveHTTPSource))
	if err != nil {
		t.Fatal(err)
	}
	wantLimits := config.ArchiveLimits{MaxTotalBytes: 1048576, MaxResponseBytes: 65536, MaxAssetBytes: 65536, MinFreeDiskBytes: 1024}
	if cfg.Limits != wantLimits {
		t.Fatalf("limits = %+v, want %+v", cfg.Limits, wantLimits)
	}
	local, web := cfg.Sources[0], cfg.Sources[1]
	if local.ID != "local-docs" || local.Collection != config.CollectionDocs || local.Type != config.ArchiveTypeLocalMarkdown ||
		!local.Enabled || local.Root != "/data/local-docs" || local.License != "CC-BY-4.0" {
		t.Fatalf("local source = %+v", local)
	}
	if web.ID != "web-docs" || web.Type != config.ArchiveTypeHTTP || !web.Enabled || web.Origin != "https://example.org" ||
		web.UserAgent != "msearch/0.1" || len(web.Seeds) != 1 || web.Seeds[0] != "https://example.org/docs/" ||
		web.Pages == nil || web.Pages.String() != "^/docs/.+" || web.MaxDepth != 3 || web.Root != "" {
		t.Fatalf("http source = %+v", web)
	}
}

func TestLoadArchiveRejectsInvalidConfigs(t *testing.T) {
	local := archiveLocalSource
	valid := archiveDoc(archiveDefaultLimits, local)
	cases := []struct{ name, input string }{
		{"unknown top-level field", strings.TrimSuffix(valid, "}") + `,"extra":true}`},
		{"duplicate top-level field", `{"archive":` + archiveDefaultLimits + `,"archive":` + archiveDefaultLimits + `,"sources":[` + local + `]}`},
		{"trailing data", valid + " {}"},
		{"empty sources", `{"archive":` + archiveDefaultLimits + `,"sources":[]}`},
		{"missing archive", `{"sources":[` + local + `]}`},
		{"max_response_bytes above max_total_bytes", archiveDoc(archiveLimitsJSON("1024", "2048", "1024", "1"), local)},
		{"max_asset_bytes above max_total_bytes", archiveDoc(archiveLimitsJSON("1024", "512", "2048", "1"), local)},
		{"unknown source field", archiveWithField(local, `"extra":true`)},
		{"duplicate source field", archiveWithField(local, `"id":"again"`)},
		{"null source field", archiveReplace(t, local, `"license":"CC-BY-4.0"`, `"license":null`)},
		{"bad id", archiveReplace(t, local, `"id":"local-docs"`, `"id":"Local_Docs"`)},
		{"duplicate id", archiveDoc(archiveDefaultLimits, local, local)},
		{"collection hymns", archiveReplace(t, local, `"collection":"docs"`, `"collection":"hymns"`)},
		{"unknown type", archiveReplace(t, local, `"type":"local_markdown"`, `"type":"ftp"`)},
		{"missing enabled", archiveReplace(t, local, `"enabled":true,`, ``)},
		{"local without root", archiveReplace(t, local, `,`+archiveRootField, ``)},
		{"local relative root", archiveReplace(t, local, archiveRootField, `"root":"data/local-docs"`)},
		{"local uncleaned root", archiveReplace(t, local, archiveRootField, `"root":"/a/../b"`)},
		{"local root /", archiveReplace(t, local, archiveRootField, `"root":"/"`)},
		{"local with origin", archiveWithField(local, archiveHTTPOrigin)},
		{"local with pages", archiveWithField(local, archiveHTTPPages)},
		{"http with root", archiveWithField(archiveHTTPSource, archiveRootField)},
		{"http without pages", archiveReplace(t, archiveHTTPSource, archiveHTTPPages+",", ``)},
		{"http origin without https", archiveReplace(t, archiveHTTPSource, archiveHTTPOrigin, `"origin":"http://example.org"`)},
		{"max_depth 0", archiveReplace(t, archiveHTTPSource, `"max_depth":3`, `"max_depth":0`)},
		{"max_depth 33", archiveReplace(t, archiveHTTPSource, `"max_depth":3`, `"max_depth":33`)},
		{"empty version", archiveWithField(local, `"version":""`)},
		{"license with control character", archiveReplace(t, local, `"license":"CC-BY-4.0"`, `"license":"CC\u0001"`)},
	}
	for _, field := range []string{"max_total_bytes", "max_response_bytes", "max_asset_bytes", "min_free_disk_bytes"} {
		for _, v := range []string{"0", "-1"} {
			limits := map[string]string{"max_total_bytes": "1048576", "max_response_bytes": "65536", "max_asset_bytes": "65536", "min_free_disk_bytes": "1024"}
			limits[field] = v
			cases = append(cases, struct{ name, input string }{
				field + " " + v, archiveDoc(archiveLimitsJSON(limits["max_total_bytes"], limits["max_response_bytes"], limits["max_asset_bytes"], limits["min_free_disk_bytes"]), local),
			})
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := loadArchiveString(c.input); err == nil {
				t.Fatalf("LoadArchive(%s) accepted an invalid config", c.input)
			}
		})
	}
}
