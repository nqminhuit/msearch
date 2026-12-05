package config_test

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"msearch/internal/config"
)

const syntheticSource = `{"id":"synthetic","origin":"https://synthetic.invalid","lyric_mode":"synthetic"}`

const (
	wUserAgent = `"user_agent":"msearch/0.1 (+local)"`
	wSeeds     = `"seeds":["https://dieuca.net/","https://dieuca.net/search/label/x?max-results=20"]`
	wSitemaps  = `"sitemaps":"robots"`
	wFollow    = `"follow":"^/theloai/"`
	wPages     = `"pages":"^/nhac/\\d+-"`
	wContent   = `"content":["#post-body",".entry-content","article"]`
	wExclude   = `"exclude":[".share","nav"]`
)

const webSource = `{"id":"dieuca","origin":"https://dieuca.net","lyric_mode":"metadata-only",` +
	wUserAgent + "," + wSeeds + "," + wSitemaps + "," + wFollow + "," + wPages + "," + wContent + "," + wExclude + "}"

func TestLoadMetadataOnly(t *testing.T) {
	input := withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":"metadata-only"`, 1))
	cfg, err := config.Load(strings.NewReader(input))
	want := config.Source{ID: config.SyntheticSourceID, Origin: "https://synthetic.invalid", LyricMode: config.LyricModeMetadataOnly}
	if err != nil || len(cfg.Sources) != 1 || !reflect.DeepEqual(cfg.Sources[0], want) {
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
	if len(cfg.Sources) != 1 || !reflect.DeepEqual(cfg.Sources[0], want) {
		t.Fatalf("sources = %+v, want [%+v]", cfg.Sources, want)
	}
}

func TestLoadRejectsInvalidConfigs(t *testing.T) {
	valid := withSources(syntheticSource)
	cases := map[string]string{
		"empty input":                     "",
		"null root":                       `null`,
		"non-object root":                 `[]`,
		"unknown root field":              `{"sources":[` + syntheticSource + `],"extra":true}`,
		"case alias root field":           `{"Sources":[` + syntheticSource + `]}`,
		"duplicate root field":            `{"sources":[],"sources":[` + syntheticSource + `]}`,
		"missing sources":                 `{}`,
		"null sources":                    `{"sources":null}`,
		"wrong sources type":              `{"sources":{}}`,
		"empty sources":                   withSources(""),
		"null source":                     withSources(`null`),
		"unknown source field":            withSources(strings.Replace(syntheticSource, `{`, `{"extra":true,`, 1)),
		"case alias ID":                   withSources(strings.Replace(syntheticSource, `"id"`, `"ID"`, 1)),
		"duplicate origin":                withSources(strings.Replace(syntheticSource, `{`, `{"origin":"https://example.com",`, 1)),
		"non-synthetic ID":                withSources(strings.Replace(syntheticSource, `"id":"synthetic"`, `"id":"other"`, 1)),
		"missing mode":                    withSources(strings.Replace(syntheticSource, `,"lyric_mode":"synthetic"`, ``, 1)),
		"wrong mode type":                 withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":true`, 1)),
		"unknown mode":                    withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":"live"`, 1)),
		"null mode":                       withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":null`, 1)),
		"empty mode":                      withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":""`, 1)),
		"mode case alias":                 withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":"Metadata-only"`, 1)),
		"duplicate mode":                  withSources(strings.Replace(syntheticSource, `{`, `{"lyric_mode":"metadata-only",`, 1)),
		"metadata-only real ID":           withSources(`{"id":"live","origin":"https://synthetic.invalid","lyric_mode":"metadata-only"}`),
		"duplicate id":                    withSources(webSource + `,` + strings.ReplaceAll(webSource, "https://dieuca.net", "https://other.example.com")),
		"duplicate origin across sources": withSources(webSource + `,` + strings.Replace(webSource, `"id":"dieuca"`, `"id":"dieuca2"`, 1)),
		"duplicate synthetic":             withSources(syntheticSource + `,` + syntheticSource),
		"trailing value":                  valid + ` {}`,
		"trailing garbage":                valid + `!`,
		"trailing delimiter":              valid + `,`,
		"truncated object":                strings.TrimSuffix(valid, "}"),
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

func TestLoadMultipleSources(t *testing.T) {
	cfg, err := config.Load(strings.NewReader(withSources(syntheticSource + `,` + webSource)))
	if err != nil {
		t.Fatal(err)
	}
	want := config.Source{ID: config.SyntheticSourceID, Origin: "https://synthetic.invalid", LyricMode: config.LyricModeSynthetic}
	if len(cfg.Sources) != 2 || !reflect.DeepEqual(cfg.Sources[0], want) || cfg.Sources[1].ID != "dieuca" {
		t.Fatalf("sources = %+v; want synthetic then dieuca", cfg.Sources)
	}
}

func TestLoadWebSource(t *testing.T) {
	cfg, err := config.Load(strings.NewReader(withSources(webSource)))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sources) != 1 {
		t.Fatalf("sources = %+v; want one", cfg.Sources)
	}
	src := cfg.Sources[0]
	if src.ID != "dieuca" || src.Origin != "https://dieuca.net" || src.LyricMode != config.LyricModeMetadataOnly {
		t.Fatalf("identity = %+v", src)
	}
	if src.UserAgent != "msearch/0.1 (+local)" {
		t.Fatalf("user agent = %q", src.UserAgent)
	}
	if want := []string{"https://dieuca.net/", "https://dieuca.net/search/label/x?max-results=20"}; !reflect.DeepEqual(src.Seeds, want) {
		t.Fatalf("seeds = %q; want %q", src.Seeds, want)
	}
	if src.Sitemaps != config.SitemapsRobots {
		t.Fatalf("sitemaps = %q", src.Sitemaps)
	}
	if src.Follow == nil || src.Follow.String() != "^/theloai/" {
		t.Fatalf("follow = %v", src.Follow)
	}
	if src.Pages == nil || src.Pages.String() != `^/nhac/\d+-` {
		t.Fatalf("pages = %v", src.Pages)
	}
	if !src.Pages.MatchString("/nhac/12-ave-maria") || src.Pages.MatchString("/theloai/x?p=2") {
		t.Fatal("pages pattern does not select only hymn pages")
	}
	if !src.Follow.MatchString("/theloai/x?p=2") {
		t.Fatal("follow pattern does not select listing pages")
	}
	wantContent := []config.Selector{{Kind: config.SelectID, Name: "post-body"}, {Kind: config.SelectClass, Name: "entry-content"}, {Kind: config.SelectTag, Name: "article"}}
	if !reflect.DeepEqual(src.Content, wantContent) {
		t.Fatalf("content = %+v; want %+v", src.Content, wantContent)
	}
	wantExclude := []config.Selector{{Kind: config.SelectClass, Name: "share"}, {Kind: config.SelectTag, Name: "nav"}}
	if !reflect.DeepEqual(src.Exclude, wantExclude) {
		t.Fatalf("exclude = %+v; want %+v", src.Exclude, wantExclude)
	}
}

// editWeb applies old/new pairs to webSource; each old text must be present.
func editWeb(t *testing.T, pairs ...string) string {
	t.Helper()
	s := webSource
	for i := 0; i+1 < len(pairs); i += 2 {
		if !strings.Contains(s, pairs[i]) {
			t.Fatalf("webSource lacks %q", pairs[i])
		}
		s = strings.Replace(s, pairs[i], pairs[i+1], 1)
	}
	return s
}

// numbered joins n formatted items, each formatted with its index.
func numbered(format string, n int) string {
	items := make([]string, n)
	for i := range items {
		items[i] = fmt.Sprintf(format, i)
	}
	return strings.Join(items, ",")
}

func TestLoadWebSourceOptionalFields(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		checks func(t *testing.T, src config.Source)
	}{
		{"no follow", editWeb(t, ","+wFollow, ""), func(t *testing.T, src config.Source) {
			if src.Follow != nil {
				t.Fatalf("follow = %v; want nil", src.Follow)
			}
		}},
		{"no seeds", editWeb(t, wSeeds+",", ""), nil},
		{"no sitemaps", editWeb(t, wSitemaps+",", ""), nil},
		{"no content", editWeb(t, ","+wContent, ""), nil},
		{"no exclude", editWeb(t, ","+wExclude, ""), nil},
		{"no content or exclude", editWeb(t, ","+wContent, "", ","+wExclude, ""), nil},
		{"www origin with matching seed", editWeb(t, `"origin":"https://dieuca.net"`, `"origin":"https://www.dieuca.net"`, wSeeds, `"seeds":["https://www.dieuca.net/"]`), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(strings.NewReader(withSources(tc.input)))
			if err != nil {
				t.Fatalf("Load(%q) error = %v", tc.input, err)
			}
			if tc.checks != nil {
				tc.checks(t, cfg.Sources[0])
			}
		})
	}
}

func TestLoadRejectsInvalidWebSources(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"id uppercase", editWeb(t, `"id":"dieuca"`, `"id":"Dieuca"`)},
		{"id leading digit", editWeb(t, `"id":"dieuca"`, `"id":"1dieuca"`)},
		{"id underscore", editWeb(t, `"id":"dieuca"`, `"id":"die_uca"`)},
		{"id empty", editWeb(t, `"id":"dieuca"`, `"id":""`)},
		{"id too long", editWeb(t, `"id":"dieuca"`, `"id":"a`+strings.Repeat("b", 33)+`"`)},

		{"origin IP literal", editWeb(t, `"origin":"https://dieuca.net"`, `"origin":"https://127.0.0.1"`)},
		{"origin single label", editWeb(t, `"origin":"https://dieuca.net"`, `"origin":"https://dieuca"`)},
		{"origin invalid TLD", editWeb(t, `"origin":"https://dieuca.net"`, `"origin":"https://dieuca.invalid"`)},
		{"origin with port", editWeb(t, `"origin":"https://dieuca.net"`, `"origin":"https://dieuca.net:443"`)},
		{"origin with path", editWeb(t, `"origin":"https://dieuca.net"`, `"origin":"https://dieuca.net/"`)},
		{"origin uppercase", editWeb(t, `"origin":"https://dieuca.net"`, `"origin":"https://Dieuca.net"`)},
		{"origin http", editWeb(t, `"origin":"https://dieuca.net"`, `"origin":"http://dieuca.net"`)},
		{"origin userinfo", editWeb(t, `"origin":"https://dieuca.net"`, `"origin":"https://u@dieuca.net"`)},
		{"origin trailing dot", editWeb(t, `"origin":"https://dieuca.net"`, `"origin":"https://dieuca.net."`)},

		{"lyric_mode synthetic", editWeb(t, `"lyric_mode":"metadata-only"`, `"lyric_mode":"synthetic"`)},
		{"lyric_mode missing", editWeb(t, `"lyric_mode":"metadata-only",`, ``)},

		{"user_agent missing", editWeb(t, wUserAgent+",", ``)},
		{"user_agent empty", editWeb(t, wUserAgent, `"user_agent":""`)},
		{"user_agent leading space", editWeb(t, wUserAgent, `"user_agent":" msearch/0.1"`)},
		{"user_agent trailing space", editWeb(t, wUserAgent, `"user_agent":"msearch/0.1 "`)},
		{"user_agent non-ASCII", editWeb(t, wUserAgent, `"user_agent":"msëarch/0.1"`)},
		{"user_agent control character", editWeb(t, wUserAgent, `"user_agent":"msearch/0.1\u0007"`)},
		{"user_agent digit in token", editWeb(t, wUserAgent, `"user_agent":"ms4/0.1"`)},
		{"user_agent empty token", editWeb(t, wUserAgent, `"user_agent":"/0.1"`)},
		{"user_agent too long", editWeb(t, wUserAgent, `"user_agent":"msearch/`+strings.Repeat("a", 505)+`"`)},
		{"user_agent number", editWeb(t, wUserAgent, `"user_agent":1`)},

		{"seeds other host", editWeb(t, wSeeds, `"seeds":["https://other.net/"]`)},
		{"seeds http scheme", editWeb(t, wSeeds, `"seeds":["http://dieuca.net/"]`)},
		{"seeds fragment", editWeb(t, wSeeds, `"seeds":["https://dieuca.net/#x"]`)},
		{"seeds empty path", editWeb(t, wSeeds, `"seeds":["https://dieuca.net"]`)},
		{"seeds port", editWeb(t, wSeeds, `"seeds":["https://dieuca.net:443/"]`)},
		{"seeds userinfo", editWeb(t, wSeeds, `"seeds":["https://u@dieuca.net/"]`)},
		{"seeds space", editWeb(t, wSeeds, `"seeds":["https://dieuca.net/a b"]`)},
		{"seeds backslash", editWeb(t, wSeeds, `"seeds":["https://dieuca.net/a\\b"]`)},
		{"seeds uppercase host", editWeb(t, wSeeds, `"seeds":["https://DIEUCA.net/"]`)},
		{"seeds relative", editWeb(t, wSeeds, `"seeds":["/relative"]`)},
		{"seeds duplicate", editWeb(t, wSeeds, `"seeds":["https://dieuca.net/","https://dieuca.net/"]`)},
		{"seeds over limit", editWeb(t, wSeeds, `"seeds":[`+numbered(`"https://dieuca.net/p%d"`, 65)+`]`)},
		{"seeds wrong type", editWeb(t, wSeeds, `"seeds":"x"`)},

		{"sitemaps unknown", editWeb(t, wSitemaps, `"sitemaps":"sitemap.xml"`)},
		{"sitemaps empty without seeds", editWeb(t, wSeeds+",", ``, wSitemaps, `"sitemaps":""`)},
		{"neither seeds nor sitemaps", editWeb(t, wSeeds+",", ``, wSitemaps+",", ``)},

		{"pages missing", editWeb(t, wPages+",", ``)},
		{"pages invalid regexp", editWeb(t, wPages, `"pages":"("`)},
		{"pages empty", editWeb(t, wPages, `"pages":""`)},
		{"pages too long", editWeb(t, wPages, `"pages":"/`+strings.Repeat("a", 512)+`"`)},
		{"pages number", editWeb(t, wPages, `"pages":1`)},

		{"follow invalid regexp", editWeb(t, wFollow, `"follow":"["`)},
		{"follow empty", editWeb(t, wFollow, `"follow":""`)},

		{"skip null", editWeb(t, wPages, wPages+`,"skip":null`)},
		{"skip empty", editWeb(t, wPages, wPages+`,"skip":""`)},
		{"skip invalid regexp", editWeb(t, wPages, wPages+`,"skip":"("`)},
		{"skip too long", editWeb(t, wPages, wPages+`,"skip":"/`+strings.Repeat("a", 512)+`"`)},
		{"skip number", editWeb(t, wPages, wPages+`,"skip":1`)},

		{"max_pages zero", editWeb(t, wPages, wPages+`,"max_pages":0`)},
		{"max_pages negative", editWeb(t, wPages, wPages+`,"max_pages":-1`)},
		{"max_pages over limit", editWeb(t, wPages, wPages+`,"max_pages":1000001`)},
		{"max_pages fraction", editWeb(t, wPages, wPages+`,"max_pages":1.5`)},
		{"max_pages string", editWeb(t, wPages, wPages+`,"max_pages":"5"`)},
		{"max_pages null", editWeb(t, wPages, wPages+`,"max_pages":null`)},

		{"exclude uppercase tag", editWeb(t, wExclude, `"exclude":["H1"]`)},
		{"content class with tag", editWeb(t, wContent, `"content":["h1.entry-title"]`)},
		{"content duplicate", editWeb(t, wContent, `"content":["#post-body","#post-body"]`)},
		{"content not an array", editWeb(t, wContent, `"content":"#x"`)},
		{"content over limit", editWeb(t, wContent, `"content":[`+numbered(`".c%d"`, 33)+`]`)},

		{"user_agent null", editWeb(t, wUserAgent, `"user_agent":null`)},
		{"seeds null", editWeb(t, wSeeds, `"seeds":null`)},
		{"sitemaps null", editWeb(t, wSitemaps, `"sitemaps":null`)},
		{"follow null", editWeb(t, wFollow, `"follow":null`)},
		{"pages null", editWeb(t, wPages, `"pages":null`)},
		{"content null", editWeb(t, wContent, `"content":null`)},
		{"exclude null", editWeb(t, wExclude, `"exclude":null`)},
		{"title null", editWeb(t, wExclude, wExclude+`,"title":null`)},
		{"title bad step", editWeb(t, wExclude, wExclude+`,"title":["h1 >strong"]`)},
		{"title repeated", editWeb(t, wExclude, wExclude+`,"title":["h1 strong","h1 strong"]`)},
		{"title over limit", editWeb(t, wExclude, wExclude+`,"title":[`+numbered(`".c%d"`, 33)+`]`)},

		{"unknown field", editWeb(t, `"id":"dieuca"`, `"extra":1,"id":"dieuca"`)},
		{"case alias field", editWeb(t, `"user_agent"`, `"User_agent"`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(strings.NewReader(withSources(tc.input)))
			if err == nil || cfg.Sources != nil {
				t.Fatalf("Load(%q) = %+v, %v; want zero config and error", tc.input, cfg, err)
			}
		})
	}
}

func TestLoadWebSourceWithOnlySitemapURLs(t *testing.T) {
	input := editWeb(t, wSeeds+",", ``, wSitemaps+",", `"sitemap_urls":["https://dieuca.net/sitemap.xml"],`)
	cfg, err := config.Load(strings.NewReader(withSources(input)))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://dieuca.net/sitemap.xml"}
	if got := cfg.Sources[0].SitemapURLs; !reflect.DeepEqual(got, want) {
		t.Fatalf("sitemap_urls = %q; want %q", got, want)
	}
}

func TestLoadRejectsInvalidSitemapURLs(t *testing.T) {
	withSitemapURLs := func(value string) string {
		return editWeb(t, wUserAgent+",", wUserAgent+`,"sitemap_urls":`+value+",")
	}
	cases := []struct {
		name  string
		input string
	}{
		{"null", withSitemapURLs("null")},
		{"other host", withSitemapURLs(`["https://other.net/sitemap.xml"]`)},
		{"http scheme", withSitemapURLs(`["http://dieuca.net/sitemap.xml"]`)},
		{"fragment", withSitemapURLs(`["https://dieuca.net/sitemap.xml#x"]`)},
		{"uppercase host", withSitemapURLs(`["https://DIEUCA.net/sitemap.xml"]`)},
		{"repeated", withSitemapURLs(`["https://dieuca.net/sitemap.xml","https://dieuca.net/sitemap.xml"]`)},
		{"over limit", withSitemapURLs("[" + numbered(`"https://dieuca.net/sitemap%d.xml"`, 65) + "]")},
		{"same as seed", editWeb(t, wUserAgent+",", wUserAgent+`,"sitemap_urls":["https://dieuca.net/"],`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(strings.NewReader(withSources(tc.input)))
			if err == nil || cfg.Sources != nil {
				t.Fatalf("Load(%q) = %+v, %v; want zero config and error", tc.input, cfg, err)
			}
		})
	}
}

func TestLoadRequiresSeedsSitemapsOrSitemapURLs(t *testing.T) {
	input := editWeb(t, wSeeds+",", ``, wSitemaps+",", ``)
	_, err := config.Load(strings.NewReader(withSources(input)))
	if err == nil || !strings.Contains(err.Error(), "sitemap_urls") {
		t.Fatalf("error = %v; want one naming sitemap_urls", err)
	}
}

func TestLoadRejectsSyntheticWithWebFields(t *testing.T) {
	for _, field := range []string{
		`"user_agent":"msearch/0.1"`,
		`"seeds":["https://synthetic.invalid/"]`,
		`"sitemaps":"robots"`,
		`"sitemap_urls":["https://synthetic.invalid/sitemap.xml"]`,
		`"follow":"^/a"`,
		`"pages":"^/a"`,
		`"content":["#x"]`,
		`"exclude":["nav"]`,
		`"title":["h1 strong"]`,
		`"skip":"^/a"`,
		`"max_pages":5`,
	} {
		t.Run(field, func(t *testing.T) {
			input := withSources(strings.Replace(syntheticSource, "}", ","+field+"}", 1))
			cfg, err := config.Load(strings.NewReader(input))
			if err == nil || cfg.Sources != nil {
				t.Fatalf("Load(%q) = %+v, %v; want zero config and error", input, cfg, err)
			}
		})
	}
}

func TestSourceJSONStable(t *testing.T) {
	data, err := os.ReadFile("../../config/sources.example.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(cfg.Sources[0])
	if err != nil {
		t.Fatal(err)
	}
	const wantJSON = `{"id":"synthetic","origin":"https://synthetic.invalid","lyric_mode":"synthetic"}`
	if string(got) != wantJSON {
		t.Fatalf("synthetic JSON = %s; want %s", got, wantJSON)
	}

	web, err := config.Load(strings.NewReader(withSources(webSource)))
	if err != nil {
		t.Fatal(err)
	}
	marshaled, err := json.Marshal(web.Sources[0])
	if err != nil {
		t.Fatal(err)
	}
	again, err := config.Load(strings.NewReader(withSources(string(marshaled))))
	if err != nil {
		t.Fatalf("reload of marshaled web source: %v", err)
	}
	orig, reloaded := web.Sources[0], again.Sources[0]
	if orig.Follow.String() != reloaded.Follow.String() || orig.Pages.String() != reloaded.Pages.String() ||
		!reflect.DeepEqual(orig.Seeds, reloaded.Seeds) || !reflect.DeepEqual(orig.Content, reloaded.Content) ||
		!reflect.DeepEqual(orig.Exclude, reloaded.Exclude) {
		t.Fatalf("round trip changed source:\n got %+v\nwant %+v", reloaded, orig)
	}
}

func TestSourceJSONSitemapURLs(t *testing.T) {
	const wantKey = `"sitemap_urls":["https://dieuca.net/sitemap.xml"]`
	input := editWeb(t, wUserAgent+",", wUserAgent+`,"sitemap_urls":["https://dieuca.net/sitemap.xml"],`)
	cfg, err := config.Load(strings.NewReader(withSources(input)))
	if err != nil {
		t.Fatal(err)
	}
	marshaled, err := json.Marshal(cfg.Sources[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(marshaled), wantKey) {
		t.Fatalf("marshaled source %s lacks %s", marshaled, wantKey)
	}
	again, err := config.Load(strings.NewReader(withSources(string(marshaled))))
	if err != nil {
		t.Fatalf("reload of marshaled source: %v", err)
	}
	if got, want := again.Sources[0].SitemapURLs, cfg.Sources[0].SitemapURLs; !reflect.DeepEqual(got, want) {
		t.Fatalf("reloaded sitemap_urls = %q; want %q", got, want)
	}

	plain, err := config.Load(strings.NewReader(withSources(webSource)))
	if err != nil {
		t.Fatal(err)
	}
	marshaled, err = json.Marshal(plain.Sources[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(marshaled), "sitemap_urls") {
		t.Fatalf("source without sitemap_urls marshaled %s; want no key", marshaled)
	}
}

func TestValidateProgrammaticWebSource(t *testing.T) {
	cfg, err := config.Load(strings.NewReader(withSources(webSource)))
	if err != nil {
		t.Fatal(err)
	}
	base := cfg.Sources[0]
	if err := base.Validate(); err != nil {
		t.Fatalf("unmodified copy: %v", err)
	}
	mutations := map[string]func(*config.Source){
		"nil pages":         func(s *config.Source) { s.Pages = nil },
		"zero selector":     func(s *config.Source) { s.Content = []config.Selector{{}} },
		"uppercase tag":     func(s *config.Source) { s.Content = []config.Selector{{Kind: config.SelectTag, Name: "H1"}} },
		"empty pages regex": func(s *config.Source) { s.Pages = regexp.MustCompile("") },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			src := base
			mutate(&src)
			if err := src.Validate(); err == nil {
				t.Fatalf("Validate(%s) = nil; want error", name)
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

func TestLoadWebSourceTextMode(t *testing.T) {
	input := withSources(strings.NewReplacer(
		`"id":"dieuca"`, `"id":"text-src"`, `"lyric_mode":"metadata-only"`, `"lyric_mode":"text"`,
		"dieuca.net", "text.example").Replace(webSource))
	cfg, err := config.Load(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sources) != 1 || cfg.Sources[0].ID != "text-src" || cfg.Sources[0].LyricMode != config.LyricModeText {
		t.Fatalf("sources = %+v; want one text-mode web source", cfg.Sources)
	}
}

func TestLoadRejectsModeOutsideMatrix(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"synthetic ID with text", withSources(strings.Replace(syntheticSource, `"lyric_mode":"synthetic"`, `"lyric_mode":"text"`, 1))},
		{"web ID with synthetic", editWeb(t, `"lyric_mode":"metadata-only"`, `"lyric_mode":"synthetic"`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(strings.NewReader(tc.input))
			if err == nil || cfg.Sources != nil {
				t.Fatalf("Load(%q) = %+v, %v; want zero config and error", tc.input, cfg, err)
			}
		})
	}
}

func TestAllowsMode(t *testing.T) {
	for _, id := range []string{config.SyntheticSourceID, "text-src"} {
		for _, tc := range []struct {
			mode config.LyricMode
			want bool
		}{
			{config.LyricModeSynthetic, id == config.SyntheticSourceID},
			{config.LyricModeMetadataOnly, true},
			{config.LyricModeText, id != config.SyntheticSourceID},
			{"", false},
			{"bogus", false},
		} {
			if got := config.AllowsMode(id, tc.mode); got != tc.want {
				t.Errorf("AllowsMode(%q, %q) = %t, want %t", id, tc.mode, got, tc.want)
			}
		}
	}
}

func TestValidSourceOrigin(t *testing.T) {
	for _, tc := range []struct {
		id, origin string
		want       bool
	}{
		{config.SyntheticSourceID, "https://a.invalid", true},
		{config.SyntheticSourceID, "https://a.example", false},
		{"text-src", "https://text.example", true},
		{"text-src", "https://a.invalid", false},
		{"text-src", "http://text.example", false},
		{"text-src", "https://text.example:8443", false},
		{"text-src", "https://text.example/", false},
		{"Bad_ID", "https://text.example", false},
	} {
		if got := config.ValidSourceOrigin(tc.id, tc.origin); got != tc.want {
			t.Errorf("ValidSourceOrigin(%q, %q) = %t, want %t", tc.id, tc.origin, got, tc.want)
		}
	}
}

func TestLoadWebSourceTitle(t *testing.T) {
	cfg, err := config.Load(strings.NewReader(withSources(editWeb(t, wExclude, wExclude+`,"title":["h1 strong",".downloadtitle strong"]`))))
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Sources[0].Title
	if len(got) != 2 || got[0].String() != titleRule || got[1].String() != ".downloadtitle strong" {
		t.Fatalf("title = %v; want [%q, \".downloadtitle strong\"]", got, titleRule)
	}
}

func TestLoadTitleErrorsNameField(t *testing.T) {
	cases := map[string]struct{ input, want string }{
		"null":       {editWeb(t, wExclude, wExclude+`,"title":null`), `"title"`},
		"bad step":   {editWeb(t, wExclude, wExclude+`,"title":["h1 >strong"]`), `field "title"`},
		"repeated":   {editWeb(t, wExclude, wExclude+`,"title":["h1 strong","h1 strong"]`), `title repeats selector "h1 strong"`},
		"over limit": {editWeb(t, wExclude, wExclude+`,"title":[`+numbered(`".c%d"`, 33)+`]`), "title has more than 32 selectors"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := config.Load(strings.NewReader(withSources(tc.input)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load error = %v; want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestSourceJSONOmitsTitleWhenUnset(t *testing.T) {
	cfg, err := config.Load(strings.NewReader(withSources(webSource)))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(cfg.Sources[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"title"`) {
		t.Fatalf("JSON = %s; want no title key when no title rules are set", data)
	}
}

const (
	assetPDFAnchor  = `{"type":"pdf","tag":"a","within":[".reserve-description"],"url":"^https://text\\.example/files/[^?#]+\\.pdf$"}`
	assetImage      = `{"type":"image","tag":"img","within":["#sheet"],"url":"^https://text\\.example/images/[0-9]+-[a-z0-9-]+\\.jpg$"}`
	assetDrivePDF   = `{"type":"pdf","tag":"a","within":[".post-body"],"url":"^https://drive\\.google\\.com/file/d/[A-Za-z0-9_-]+/view","drive":true}`
	assetDriveFrame = `{"type":"pdf","tag":"iframe","within":[".post-body .pdf-container"],"url":"^https://drive\\.google\\.com/file/d/[A-Za-z0-9_-]+/preview","drive":true}`
	driveHost       = `"https://drive.google.com"`
)

// assetsJSON returns an "assets" member holding the given rules.
func assetsJSON(rules ...string) string {
	return `"assets":[` + strings.Join(rules, ",") + `]`
}

// repeated returns n copies of s.
func repeated(s string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = s
	}
	return out
}

// textSource returns a text-mode web source at origin, with extra members added after exclude.
func textSource(t *testing.T, id, origin, extra string) string {
	return editWeb(t,
		`"id":"dieuca"`, `"id":"`+id+`"`,
		`"origin":"https://dieuca.net"`, `"origin":"`+origin+`"`,
		`"lyric_mode":"metadata-only"`, `"lyric_mode":"text"`,
		wSeeds, `"seeds":["`+origin+`/"]`,
		wExclude, wExclude+","+extra)
}

func TestLoadWebSourceAssetRulesWithoutHosts(t *testing.T) {
	input := textSource(t, "text-src", "https://text.example", assetsJSON(assetPDFAnchor, assetImage))
	cfg, err := config.Load(strings.NewReader(withSources(input)))
	if err != nil {
		t.Fatal(err)
	}
	src := cfg.Sources[0]
	if len(src.AssetHosts) != 0 || len(src.Assets) != 2 {
		t.Fatalf("assets = %+v, hosts = %v; want two rules and no hosts", src.Assets, src.AssetHosts)
	}
	pdf, img := src.Assets[0], src.Assets[1]
	if pdf.Type != config.AssetTypePDF || pdf.Tag != "a" || pdf.Drive || len(pdf.Within) != 1 || pdf.Within[0].String() != ".reserve-description" {
		t.Fatalf("pdf rule = %+v", pdf)
	}
	if !pdf.URL.MatchString("https://text.example/files/a-b.pdf") || pdf.URL.MatchString("https://text.example/files/a.pdf?x=1") {
		t.Fatalf("pdf url pattern = %q", pdf.URL)
	}
	if img.Type != config.AssetTypeImage || img.Tag != "img" || img.Drive || len(img.Within) != 1 || img.Within[0].String() != "#sheet" {
		t.Fatalf("image rule = %+v", img)
	}
	if !img.URL.MatchString("https://text.example/images/12-abc-3.jpg") {
		t.Fatalf("image url pattern = %q", img.URL)
	}
}

func TestLoadWebSourceDriveRulesWithHost(t *testing.T) {
	input := textSource(t, "text-src", "https://text.example",
		assetsJSON(assetDrivePDF, assetDriveFrame)+`,"asset_hosts":[`+driveHost+`]`)
	cfg, err := config.Load(strings.NewReader(withSources(input)))
	if err != nil {
		t.Fatal(err)
	}
	src := cfg.Sources[0]
	if len(src.Assets) != 2 || !src.Assets[0].Drive || !src.Assets[1].Drive {
		t.Fatalf("assets = %+v; want two drive rules", src.Assets)
	}
	if src.Assets[1].Tag != "iframe" || src.Assets[1].Within[0].String() != ".post-body .pdf-container" {
		t.Fatalf("iframe rule = %+v", src.Assets[1])
	}
	if want := []string{"https://drive.google.com"}; !reflect.DeepEqual(src.AssetHosts, want) {
		t.Fatalf("asset hosts = %q; want %q", src.AssetHosts, want)
	}
}

func TestLoadRejectsInvalidAssets(t *testing.T) {
	hosts := func(h ...string) string { return `"asset_hosts":[` + strings.Join(h, ",") + `]` }
	cases := []struct {
		name  string
		input string
	}{
		{"nine rules", textSource(t, "text-src", "https://text.example", assetsJSON(repeated(assetPDFAnchor, config.MaxAssetRules+1)...))},
		{"type audio", textSource(t, "text-src", "https://text.example", assetsJSON(strings.Replace(assetPDFAnchor, `"pdf"`, `"audio"`, 1)))},
		{"tag div", textSource(t, "text-src", "https://text.example", assetsJSON(strings.Replace(assetPDFAnchor, `"tag":"a"`, `"tag":"div"`, 1)))},
		{"missing url", textSource(t, "text-src", "https://text.example", assetsJSON(`{"type":"pdf","tag":"a"}`))},
		{"invalid url regexp", textSource(t, "text-src", "https://text.example", assetsJSON(strings.Replace(assetPDFAnchor, `"url":"^https://text\\.example/files/[^?#]+\\.pdf$"`, `"url":"("`, 1)))},
		{"drive with image type", textSource(t, "text-src", "https://text.example",
			assetsJSON(`{"type":"image","tag":"a","url":"^https://drive\\.google\\.com/.*","drive":true}`)+","+hosts(driveHost))},
		{"drive without drive host", textSource(t, "text-src", "https://text.example", assetsJSON(assetDrivePDF))},
		{"asset host http", textSource(t, "text-src", "https://text.example", hosts(`"http://drive.google.com"`))},
		{"asset host with path", textSource(t, "text-src", "https://text.example", hosts(`"https://drive.google.com/x"`))},
		{"asset host uppercase", textSource(t, "text-src", "https://text.example", hosts(`"https://Drive.google.com"`))},
		{"asset host duplicate", textSource(t, "text-src", "https://text.example", hosts(driveHost, driveHost))},
		{"asset host equals origin", textSource(t, "text-src", "https://text.example", hosts(`"https://text.example"`))},
		{"too many asset hosts", textSource(t, "text-src", "https://text.example", hosts(numbered(`"https://h%d.example"`, config.MaxAssetHosts+1)))},
		{"assets on synthetic source", `{"id":"synthetic","origin":"https://synthetic.invalid","lyric_mode":"synthetic",` + assetsJSON(assetPDFAnchor) + `}`},
		{"assets on metadata-only source", editWeb(t, wExclude, wExclude+","+assetsJSON(assetPDFAnchor))},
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

func TestLoadWebSourceSkipAndMaxPages(t *testing.T) {
	input := editWeb(t, wPages, wPages+`,"skip":"^/(lien-he|dmca)/","max_pages":5`)
	cfg, err := config.Load(strings.NewReader(withSources(input)))
	if err != nil {
		t.Fatal(err)
	}
	src := cfg.Sources[0]
	if src.Skip == nil || src.Skip.String() != "^/(lien-he|dmca)/" || src.MaxPages != 5 {
		t.Fatalf("skip = %v, max_pages = %d; want the skip pattern and 5", src.Skip, src.MaxPages)
	}
	if !src.Skip.MatchString("/dmca/") || src.Skip.MatchString("/dmca-songs/") {
		t.Fatal("skip pattern does not select only the skipped path")
	}

	input = editWeb(t, wPages, wPages+`,"max_pages":1000000`)
	cfg, err = config.Load(strings.NewReader(withSources(input)))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Sources[0].MaxPages; got != config.MaxMaxPages {
		t.Fatalf("max_pages = %d; want %d", got, config.MaxMaxPages)
	}
}

func TestSourceJSONKeepsSkipAndMaxPages(t *testing.T) {
	input := editWeb(t, wPages, wPages+`,"skip":"^/dmca/","max_pages":5`)
	cfg, err := config.Load(strings.NewReader(withSources(input)))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(cfg.Sources[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"skip":"^/dmca/"`) || !strings.Contains(string(data), `"max_pages":5`) {
		t.Fatalf("JSON = %s; want skip and max_pages keys", data)
	}
	again, err := config.Load(strings.NewReader(withSources(string(data))))
	if err != nil {
		t.Fatalf("reload of marshaled web source: %v", err)
	}
	if got := again.Sources[0]; got.Skip.String() != "^/dmca/" || got.MaxPages != 5 {
		t.Fatalf("reloaded skip = %v, max_pages = %d", got.Skip, got.MaxPages)
	}
}

func TestSourceJSONOmitsSkipAndMaxPagesWhenUnset(t *testing.T) {
	cfg, err := config.Load(strings.NewReader(withSources(webSource)))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(cfg.Sources[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"skip"`) || strings.Contains(string(data), `"max_pages"`) {
		t.Fatalf("JSON = %s; want no skip or max_pages keys so existing config hashes hold", data)
	}
}
