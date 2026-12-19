package sources

import (
	"testing"

	"msearch/internal/config"
)

const (
	realConfigPath        = "../../config/sources.json"
	realUserAgent         = "msearch/0.1"
	truongcaID            = "truongca"
	dieucaID              = "dieuca"
	thanhcavietID         = "thanhcaviet"
	truongcaOrigin        = "https://truongca.com"
	dieucaOrigin          = "https://www.dieuca.net"
	thanhcavietOrigin     = "https://thanhcaviet.com"
	dieucaSitemapURL      = "https://www.dieuca.net/sitemap.xml"
	thanhcavietSitemapURL = "https://thanhcaviet.com/sitemap_index.xml"
	thanhcavietScoreURL   = "https://thanhcaviet.com/wp-content/uploads/2026/10/den-voi-long-chua-thuong-xot-2.jpg"
	thanhcaID             = "thanhcaidvn"
	thanhcaOrigin         = "https://thanhca.id.vn"
	thanhcaSitemapURL     = "https://thanhca.id.vn/sitemap.xml"
	mthienID              = "mthien"
	mthienOrigin          = "https://www.mthien.com"
	mthienSitemapURL      = "https://www.mthien.com/sitemap.xml"
	mthienPDFURL          = "https://www.mthien.com/music_sheets/church/pdf/Yesu_Yesu.pdf"
	thanhnhachnID         = "thanhnhachn"
	thanhnhachnOrigin     = "https://thanhnhactgphanoi.org"
	thanhnhachnSitemapURL = "https://thanhnhactgphanoi.org/sitemap.xml"
)

func TestRealSourcesConfig(t *testing.T) {
	cfg, err := LoadConfig(realConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sources) != 6 || cfg.Sources[0].ID != truongcaID || cfg.Sources[1].ID != dieucaID || cfg.Sources[2].ID != thanhcavietID || cfg.Sources[3].ID != thanhcaID || cfg.Sources[4].ID != mthienID || cfg.Sources[5].ID != thanhnhachnID {
		t.Fatalf("sources = %+v, want [%s, %s, %s, %s, %s, %s]", cfg.Sources, truongcaID, dieucaID, thanhcavietID, thanhcaID, mthienID, thanhnhachnID)
	}
	tc, dc, th, tv, mt, tn := cfg.Sources[0], cfg.Sources[1], cfg.Sources[2], cfg.Sources[3], cfg.Sources[4], cfg.Sources[5]
	for _, src := range []config.Source{tc, dc, th, tv, mt, tn} {
		if src.LyricMode != config.LyricModeText || src.UserAgent != realUserAgent {
			t.Fatalf("source %s: lyric mode %q, user agent %q", src.ID, src.LyricMode, src.UserAgent)
		}
	}
	if tc.Origin != truongcaOrigin || dc.Origin != dieucaOrigin || th.Origin != thanhcavietOrigin || tv.Origin != thanhcaOrigin || mt.Origin != mthienOrigin || tn.Origin != thanhnhachnOrigin {
		t.Fatalf("origins = %q, %q, %q, %q, %q, %q", tc.Origin, dc.Origin, th.Origin, tv.Origin, mt.Origin, tn.Origin)
	}
	if len(tv.SitemapURLs) != 1 || tv.SitemapURLs[0] != thanhcaSitemapURL || !tv.JSONLD {
		t.Fatalf("thanhcaidvn sitemap_urls = %v, json_ld = %v", tv.SitemapURLs, tv.JSONLD)
	}
	for _, src := range []config.Source{tc, dc, th, tv, mt, tn} {
		if src.MaxPages != 0 {
			t.Fatalf("source %s: max_pages %d; want no cap", src.ID, src.MaxPages)
		}
	}
	for _, src := range []config.Source{tc, dc, tv, mt, tn} {
		if src.Skip != nil {
			t.Fatalf("source %s: skip %v; want none", src.ID, src.Skip)
		}
	}
	for _, src := range []config.Source{tc, dc, th, tv, mt} {
		if src.StreamedSegments {
			t.Fatalf("source %s: streamed_segments = true; want false", src.ID)
		}
	}
	if !tn.StreamedSegments || tn.JSONLD {
		t.Fatalf("thanhnhachn streamed_segments = %v, json_ld = %v; want true and false", tn.StreamedSegments, tn.JSONLD)
	}
	if len(tn.SitemapURLs) != 1 || tn.SitemapURLs[0] != thanhnhachnSitemapURL || tn.Sitemaps != "" {
		t.Fatalf("thanhnhachn sitemap_urls = %v, sitemaps = %q", tn.SitemapURLs, tn.Sitemaps)
	}
	assertSelectors(t, "thanhnhachn content", tn.Content, ".tn-song-meta-line", ".tn-song-lyrics")
	assertSelectors(t, "thanhnhachn exclude", tn.Exclude, "h2")
	if len(tn.Title) != 1 || tn.Title[0].String() != ".tn-song-heading h1" {
		t.Fatalf("thanhnhachn title rules = %v; want [.tn-song-heading h1]", tn.Title)
	}
	if len(tn.Assets) != 1 || len(tn.AssetHosts) != 1 || tn.AssetHosts[0] != config.DriveOrigin {
		t.Fatalf("thanhnhachn assets = %d, hosts = %v; want 1 rule and the Drive host", len(tn.Assets), tn.AssetHosts)
	}
	score := tn.Assets[0]
	if score.Type != config.AssetTypePDF || score.Tag != "iframe" || !score.Drive || len(score.Within) != 1 || score.Within[0].String() != ".tn-song-score" {
		t.Fatalf("thanhnhachn asset rule = %+v; want pdf iframe drive within .tn-song-score", score)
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

	if len(th.SitemapURLs) != 1 || th.SitemapURLs[0] != thanhcavietSitemapURL || th.Sitemaps != "" {
		t.Fatalf("thanhcaviet sitemap_urls = %v, sitemaps = %q", th.SitemapURLs, th.Sitemaps)
	}
	if th.Skip == nil {
		t.Fatalf("thanhcaviet skip = %v; want a skip pattern", th.Skip)
	}
	assertSelectors(t, "thanhcaviet content", th.Content, ".tcv-song-opening", ".tcv-song-facts")
	assertSelectors(t, "thanhcaviet exclude", th.Exclude, "small")
	if len(th.Title) != 1 || th.Title[0].String() != ".tcv-song-heading h1" {
		t.Fatalf("thanhcaviet title rules = %v; want [.tcv-song-heading h1]", th.Title)
	}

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
	if len(th.Assets) != 1 || len(th.AssetHosts) != 0 {
		t.Fatalf("thanhcaviet assets = %d, hosts = %v; want 1 rule and no hosts", len(th.Assets), th.AssetHosts)
	}
	image := th.Assets[0]
	if image.Type != config.AssetTypeImage || image.Tag != "img" || image.Drive || len(image.Within) != 1 || image.Within[0].String() != ".tcv-score-pages" {
		t.Fatalf("thanhcaviet asset rule = %+v; want image img within .tcv-score-pages", image)
	}
	if !image.URL.MatchString(thanhcavietScoreURL) || image.URL.MatchString(thanhcavietOrigin+"/tai-sheet/?post_id=1&type=pdf") {
		t.Fatalf("thanhcaviet asset url pattern %q matches the wrong links", image.URL)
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

	thanhcavietCases := []struct {
		path string
		want LinkClass
	}{
		{"/den-voi-me-3/", LinkPage},
		{"/den-voi-long-chua-thuong-xot-2/", LinkPage},
		{"/", LinkNone},
		{"/lien-he/", LinkNone},
		{"/tai-sheet/", LinkNone},
		{"/tai-sheet/?post_id=1&type=pdf", LinkNone},
		{"/trang-mau-2/", LinkNone},
		{"/chinh-sach-bao-mat-2/", LinkNone},
		{"/tac-gia/lm-kim-long/", LinkNone},
		{"/the-loai/duc-me/", LinkNone},
		{"/den-voi-me-3", LinkNone},
		{"/post-sitemap1.xml", LinkNone},
		{"/dmca-songs/", LinkPage},
		{"/tac-gia-va-tac-pham/", LinkPage},
	}
	for _, c := range thanhcavietCases {
		if got := linkRules(th).Classify(thanhcavietOrigin + c.path); got != c.want {
			t.Errorf("thanhcaviet %s classified as %v, want %v", c.path, got, c.want)
		}
	}

	thanhcaCases := []struct {
		path string
		want LinkClass
	}{
		{"/bai-hat/chua-chan-nuoi-toi-x", LinkPage},
		{"/tac-gia/x", LinkNone},
		{"/sitemaps/thanhca/1", LinkNone},
	}
	for _, c := range thanhcaCases {
		if got := linkRules(tv).Classify(thanhcaOrigin + c.path); got != c.want {
			t.Errorf("thanhcaidvn %s classified as %v, want %v", c.path, got, c.want)
		}
	}

	if len(mt.SitemapURLs) != 1 || mt.SitemapURLs[0] != mthienSitemapURL || mt.Sitemaps != "" {
		t.Fatalf("mthien sitemap_urls = %v, sitemaps = %q", mt.SitemapURLs, mt.Sitemaps)
	}
	if len(mt.Seeds) != 0 || mt.Follow != nil {
		t.Fatalf("mthien seeds = %v, follow = %v; want neither", mt.Seeds, mt.Follow)
	}
	assertSelectors(t, "mthien content", mt.Content, ".album-facts")
	assertSelectors(t, "mthien exclude", mt.Exclude, "dt")
	if len(mt.Title) != 1 || mt.Title[0].String() != ".hymn-hero h1" {
		t.Fatalf("mthien title rules = %v; want [.hymn-hero h1]", mt.Title)
	}
	if len(mt.Assets) != 1 || len(mt.AssetHosts) != 0 {
		t.Fatalf("mthien assets = %d, hosts = %v; want 1 rule and no hosts", len(mt.Assets), mt.AssetHosts)
	}
	pdf := mt.Assets[0]
	if pdf.Type != config.AssetTypePDF || pdf.Tag != "a" || pdf.Drive || len(pdf.Within) != 1 || pdf.Within[0].String() != ".hymn-actions" {
		t.Fatalf("mthien asset rule = %+v; want pdf a within .hymn-actions", pdf)
	}
	if !pdf.URL.MatchString(mthienPDFURL) {
		t.Fatalf("mthien asset url pattern %q does not match %q", pdf.URL, mthienPDFURL)
	}
	for _, link := range []string{"https://mthien.com/music_sheets/church/pdf/Yesu_Yesu.pdf", mthienPDFURL + "?x=1"} {
		if pdf.URL.MatchString(link) {
			t.Errorf("mthien asset url pattern %q matches %q; want no match", pdf.URL, link)
		}
	}

	mthienCases := []struct {
		path string
		want LinkClass
	}{
		{"/thanhca/bai/yesu-yesu.html", LinkPage},
		{"/thanhca/bai/ben-mang-co-3.html", LinkPage},
		{"/thanhca/", LinkNone},
		{"/thanhca/bai/yesu-yesu.html?x=1", LinkNone},
		{"/hopammau/songs/ao_anh.html", LinkNone},
		{"/music_sheets/church/pdf/Yesu_Yesu.pdf", LinkNone},
		{"/", LinkNone},
	}
	for _, c := range mthienCases {
		if got := linkRules(mt).Classify(mthienOrigin + c.path); got != c.want {
			t.Errorf("mthien %s classified as %v, want %v", c.path, got, c.want)
		}
	}

	thanhnhachnCases := []struct {
		path string
		want LinkClass
	}{
		{"/thu-vien/thanhca/vui-vao-nha-chua", LinkPage},
		{"/thu-vien/dapca/thanh-vinh-115-chen-chuc-tung-2", LinkPage},
		{"/thu-vien/alleluia/alleluia-chua-nhat-3-mua-vong", LinkPage},
		{"/thu-vien/goiytc/le-thanh-hoa-cong-an-viec-lam-mung-3-tet", LinkNone},
		{"/thu-vien/post/chua-nhat-iii-thuong-nien-nam-c-giai-nghia-va-hat-mau-thanh-vinh-18-19", LinkNone},
		{"/thu-vien/tailieu/sach-le-roma", LinkNone},
		{"/thu-vien/trongken/offertoire-o-sanctissima", LinkNone},
		{"/tac-gia/the-thong", LinkNone},
		{"/chuyen-muc/thanhca", LinkNone},
		{"/thu-vien", LinkNone},
	}
	for _, c := range thanhnhachnCases {
		if got := linkRules(tn).Classify(thanhnhachnOrigin + c.path); got != c.want {
			t.Errorf("thanhnhachn %s classified as %v, want %v", c.path, got, c.want)
		}
	}
}

func linkRules(src config.Source) LinkRules {
	return LinkRules{Follow: src.Follow, Pages: src.Pages, Skip: src.Skip}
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
