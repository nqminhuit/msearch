package sources

import (
	"testing"

	"msearch/internal/config"
)

const (
	realConfigPath   = "../../config/sources.json"
	realUserAgent    = "msearch/0.1"
	truongcaID       = "truongca"
	dieucaID         = "dieuca"
	truongcaOrigin   = "https://truongca.com"
	dieucaOrigin     = "https://www.dieuca.net"
	dieucaSitemapURL = "https://www.dieuca.net/sitemap.xml"
)

func TestRealSourcesConfig(t *testing.T) {
	cfg, err := LoadConfig(realConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sources) != 2 || cfg.Sources[0].ID != truongcaID || cfg.Sources[1].ID != dieucaID {
		t.Fatalf("sources = %+v, want [%s, %s]", cfg.Sources, truongcaID, dieucaID)
	}
	tc, dc := cfg.Sources[0], cfg.Sources[1]
	for _, src := range []config.Source{tc, dc} {
		if src.LyricMode != config.LyricModeText || src.UserAgent != realUserAgent {
			t.Fatalf("source %s: lyric mode %q, user agent %q", src.ID, src.LyricMode, src.UserAgent)
		}
	}
	if tc.Origin != truongcaOrigin || dc.Origin != dieucaOrigin {
		t.Fatalf("origins = %q, %q", tc.Origin, dc.Origin)
	}

	if len(tc.Seeds) != 7 {
		t.Fatalf("truongca seeds = %d, want 7", len(tc.Seeds))
	}
	assertSelectors(t, "truongca content", tc.Content, ".mb-3")
	assertSelectors(t, "truongca exclude", tc.Exclude, ".col-md-4")
	if len(tc.Title) != 1 || tc.Title[0].String() != "h1 strong" || len(dc.Title) != 0 {
		t.Fatalf("title rules: truongca %v, dieuca %v; want [h1 strong] and none", tc.Title, dc.Title)
	}

	if len(dc.SitemapURLs) != 1 || dc.SitemapURLs[0] != dieucaSitemapURL || dc.Sitemaps != "" {
		t.Fatalf("dieuca sitemap_urls = %v, sitemaps = %q", dc.SitemapURLs, dc.Sitemaps)
	}
	assertSelectors(t, "dieuca content", dc.Content, ".post-body")
	assertSelectors(t, "dieuca exclude", dc.Exclude, "header")

	if len(tc.Assets) != 2 || len(tc.AssetHosts) != 0 {
		t.Fatalf("truongca assets = %d, hosts = %v; want 2 rules and no hosts", len(tc.Assets), tc.AssetHosts)
	}
	if len(dc.Assets) != 2 || len(dc.AssetHosts) != 1 || dc.AssetHosts[0] != config.DriveOrigin {
		t.Fatalf("dieuca assets = %d, hosts = %v; want 2 rules and the Drive host", len(dc.Assets), dc.AssetHosts)
	}
	for _, r := range dc.Assets {
		if !r.Drive {
			t.Fatalf("dieuca asset rule %+v; want drive", r)
		}
	}

	for _, seed := range tc.Seeds {
		if got := linkRules(tc).Classify(seed); got != LinkFollow {
			t.Fatalf("truongca seed %s classified as %v, want LinkFollow", seed, got)
		}
	}

	truongcaCases := []struct {
		path string
		want LinkClass
	}{
		{"/theloai/nhac-thanh-ca", LinkFollow},
		{"/theloai/nhac-thanh-ca?p=12", LinkFollow},
		{"/theloai/hymns?p=3", LinkFollow},
		{"/theloai/nhac-vang", LinkNone},
		{"/theloai/thanh-vinh-62", LinkNone},
		{"/nhac/10458-hay-sua-duong", LinkPage},
		{"/download/10458", LinkNone},
		{"/", LinkNone},
	}
	for _, c := range truongcaCases {
		if got := linkRules(tc).Classify(truongcaOrigin + c.path); got != c.want {
			t.Errorf("truongca %s classified as %v, want %v", c.path, got, c.want)
		}
	}

	dieucaCases := []struct {
		path string
		want LinkClass
	}{
		{"/2026/12/thanh-vinh-95.html", LinkPage},
		{"/2026/12/thanh-vinh-95.html?m=1", LinkNone},
		{"/p/about.html", LinkNone},
		{"/search/label/X", LinkNone},
		{"/feeds/posts/default", LinkNone},
	}
	for _, c := range dieucaCases {
		if got := linkRules(dc).Classify(dieucaOrigin + c.path); got != c.want {
			t.Errorf("dieuca %s classified as %v, want %v", c.path, got, c.want)
		}
	}
}

func linkRules(src config.Source) LinkRules {
	return LinkRules{Follow: src.Follow, Pages: src.Pages}
}

func assertSelectors(t *testing.T, name string, got []config.Selector, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Fatalf("%s[%d] = %q, want %q", name, i, got[i].String(), want[i])
		}
	}
}
