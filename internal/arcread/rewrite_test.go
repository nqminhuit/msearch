package arcread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"msearch/internal/archive"
)

const (
	testCollection = "docs"
	testSource     = "local-docs"
	testVersion    = "v1"
	testVersionTwo = "v2"
	testIndexKey   = "index.html"
	testGuideKey   = "guide/a.html"
	testExternal   = "https://example.org/ext"
	testShaFill    = "ab"
	testShaLen     = 64
)

var (
	rootDoc  = Doc{Collection: testCollection, SourceID: testSource, Version: testVersion, SourceDocumentID: testIndexKey}
	guideDoc = Doc{Collection: testCollection, SourceID: testSource, Version: testVersion, SourceDocumentID: testGuideKey}
	errBoom  = errors.New("lookup failed")
)

// fakeLookup reports only the requested IDs that are in have, and records each call.
type fakeLookup struct {
	have  map[string]bool
	calls int
	asked []string
	err   error
}

func (f *fakeLookup) lookup(_ context.Context, ids []string) (map[string]bool, error) {
	f.calls++
	f.asked = append(f.asked, ids...)
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]bool{}
	for _, id := range ids {
		if f.have[id] {
			out[id] = true
		}
	}
	return out, nil
}

func idOf(key string) string { return archive.DocumentID(testCollection, testSource, testVersion, key) }

func localHref(key string) string { return readerPrefix + idOf(key) }

func external(href string) map[string]string {
	return map[string]string{"href": href, "class": classExternal, "title": titleExternal, "rel": relExternal}
}

func unarchived() map[string]string {
	return map[string]string{"class": classUnarchived, "title": titleUnarchived}
}

func rewrite(t *testing.T, content string, doc Doc, have ...string) ([]byte, *fakeLookup) {
	t.Helper()
	lk := &fakeLookup{have: map[string]bool{}}
	for _, id := range have {
		lk.have[id] = true
	}
	out, err := Rewrite(t.Context(), []byte(content), doc, lk.lookup)
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	return out, lk
}

// elements returns the attributes of every element with the tag, in document order.
func elements(t *testing.T, out []byte, tag string) []map[string]string {
	t.Helper()
	root, err := html.Parse(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("html.Parse: %v", err)
	}
	var found []map[string]string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == tag {
			attrs := map[string]string{}
			for _, a := range n.Attr {
				attrs[a.Key] = a.Val
			}
			found = append(found, attrs)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return found
}

func onlyElement(t *testing.T, out []byte, tag string) map[string]string {
	t.Helper()
	got := elements(t, out, tag)
	if len(got) != 1 {
		t.Fatalf("%s elements = %d, want 1; output: %s", tag, len(got), out)
	}
	return got[0]
}

// wantLinkAttrs checks href, class, title and rel: each key in want must match, and each absent key must be missing.
func wantLinkAttrs(t *testing.T, got, want map[string]string) {
	t.Helper()
	for _, k := range []string{"href", "class", "title", "rel"} {
		gv, gok := got[k]
		wv, wok := want[k]
		if gok != wok || gv != wv {
			t.Errorf("attribute %s = %q (present %v), want %q (present %v); all: %v", k, gv, gok, wv, wok, got)
		}
	}
}

func TestRewriteAnchors(t *testing.T) {
	v2Doc := rootDoc
	v2Doc.Version = testVersionTwo
	v2ID := archive.DocumentID(testCollection, testSource, testVersionTwo, testGuideKey)
	tests := []struct {
		name string
		doc  Doc
		href string
		have []string
		want map[string]string
	}{
		{"fragment only is unchanged", rootDoc, "#top", nil, map[string]string{"href": "#top"}},
		{"empty href is unchanged", rootDoc, "", nil, map[string]string{"href": ""}},
		{"https is external", rootDoc, testExternal, nil, external(testExternal)},
		{"http is external", rootDoc, "http://example.org/a", nil, external("http://example.org/a")},
		{"mailto is external", rootDoc, "mailto:someone@example.org", nil, external("mailto:someone@example.org")},
		{"relative found keeps fragment", rootDoc, "guide/a.html#part", []string{idOf(testGuideKey)},
			map[string]string{"href": localHref(testGuideKey) + "#part"}},
		{"directory link resolves index.html", rootDoc, "guide/", []string{idOf("guide/index.html")},
			map[string]string{"href": localHref("guide/index.html")}},
		{"directory link falls through to index.htm", rootDoc, "guide/", []string{idOf("guide/index.htm")},
			map[string]string{"href": localHref("guide/index.htm")}},
		{"directory link falls through to index.md", rootDoc, "guide/", []string{idOf("guide/index.md")},
			map[string]string{"href": localHref("guide/index.md")}},
		{"directory link prefers index.html over index.md", rootDoc, "guide/", []string{idOf("guide/index.md"), idOf("guide/index.html")},
			map[string]string{"href": localHref("guide/index.html")}},
		{"directory link falls through to README.md", rootDoc, "guide/", []string{idOf("guide/README.md")},
			map[string]string{"href": localHref("guide/README.md")}},
		{"root slash resolves root index.html", rootDoc, "/", []string{idOf("index.html")},
			map[string]string{"href": localHref("index.html")}},
		{"dot slash resolves root index.html", rootDoc, "./", []string{idOf("index.html")},
			map[string]string{"href": localHref("index.html")}},
		{"root link falls through to README.md", rootDoc, "/", []string{idOf("README.md")},
			map[string]string{"href": localHref("README.md")}},
		{"query-only link is the current document", guideDoc, "?x#f", []string{idOf(testGuideKey)},
			map[string]string{"href": localHref(testGuideKey) + "#f"}},
		{"percent-encoded path is decoded", rootDoc, "my%20page.html", []string{idOf("my page.html")},
			map[string]string{"href": localHref("my page.html")}},
		{"escaping the root is unarchived", rootDoc, "../x.html", []string{idOf("x.html")}, unarchived()},
		{"root-relative from a subdirectory", guideDoc, "/guide/a.html", []string{idOf(testGuideKey)},
			map[string]string{"href": localHref(testGuideKey)}},
		{"query is dropped before resolving", rootDoc, "guide/a.html?q=1", []string{idOf(testGuideKey)},
			map[string]string{"href": localHref(testGuideKey)}},
		{"not found is unarchived", rootDoc, "missing.html", nil, unarchived()},
		{"bad percent escape is unarchived", rootDoc, "%zz.html", nil, unarchived()},
		{"ftp scheme is unarchived", rootDoc, "ftp://example.org/x", nil, unarchived()},
		{"protocol-relative host is unarchived", rootDoc, "//example.org/x", nil, unarchived()},
		{"other version is not archived", v2Doc, "guide/a.html", []string{idOf(testGuideKey)}, unarchived()},
		{"link uses the document version", v2Doc, "guide/a.html", []string{v2ID},
			map[string]string{"href": readerPrefix + v2ID}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, _ := rewrite(t, `<a href="`+tt.href+`">link</a>`, tt.doc, tt.have...)
			wantLinkAttrs(t, onlyElement(t, out, "a"), tt.want)
		})
	}
}

func TestRewriteAnchorKeepsIDAndDropsSourceAttrs(t *testing.T) {
	out, _ := rewrite(t, `<a id="x" name="y" class="c" href="missing.html" target="_blank" rel="opener">m</a>`, rootDoc)
	want := map[string]string{"id": "x", "name": "y", "class": "c " + classUnarchived, "title": titleUnarchived}
	if got := onlyElement(t, out, "a"); !equalAttrs(got, want) {
		t.Fatalf("attributes = %v, want %v", got, want)
	}
}

func TestRewriteExternalKeepsTitleAndDropsTarget(t *testing.T) {
	out, _ := rewrite(t, `<a href="`+testExternal+`" target="_blank" title="Mine">x</a>`, rootDoc)
	want := external(testExternal)
	want["title"] = "Mine"
	if got := onlyElement(t, out, "a"); !equalAttrs(got, want) {
		t.Fatalf("attributes = %v, want %v", got, want)
	}
}

func equalAttrs(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if gv, ok := got[k]; !ok || gv != v {
			return false
		}
	}
	return true
}

func TestRewriteCanonicalURLResolvesRelativeLinks(t *testing.T) {
	canonical := Doc{Collection: testCollection, SourceID: testSource, Version: testVersion,
		CanonicalURL: "https://example.org/docs/p.html"}
	out, lk := rewrite(t, `<a href="q.html">q</a>`, canonical)
	wantLinkAttrs(t, onlyElement(t, out, "a"), external("https://example.org/docs/q.html"))
	if lk.calls != 0 {
		t.Errorf("Lookup calls = %d, want 0 for canonical-only links", lk.calls)
	}
	noBase := canonical
	noBase.CanonicalURL = ""
	out, _ = rewrite(t, `<a href="q.html">q</a>`, noBase)
	wantLinkAttrs(t, onlyElement(t, out, "a"), unarchived())
}

func TestRewriteImages(t *testing.T) {
	sha := strings.Repeat(testShaFill, testShaLen/2)
	t.Run("asset image is kept with lazy loading", func(t *testing.T) {
		src := archive.AssetURLPrefix + sha
		out, _ := rewrite(t, `<img src="`+src+`" alt="A" width="4" height="4" title="T" srcset="x 2x" sizes="4px" data-src="y" loading="eager">`, rootDoc)
		want := map[string]string{"src": src, "alt": "A", "width": "4", "height": "4", "title": "T", "loading": "lazy"}
		if got := onlyElement(t, out, "img"); !equalAttrs(got, want) {
			t.Fatalf("img attributes = %v, want %v", got, want)
		}
	})
	for name, src := range map[string]string{
		"relative":        "images/dot.png",
		"remote":          "https://example.org/a.png",
		"uppercase hex":   archive.AssetURLPrefix + strings.ToUpper(strings.Repeat(testShaFill, testShaLen/2)),
		"63 hex digits":   archive.AssetURLPrefix + strings.Repeat(testShaFill, testShaLen/2)[1:],
		"trailing suffix": archive.AssetURLPrefix + sha + "/x",
	} {
		t.Run("dropped "+name, func(t *testing.T) {
			out, _ := rewrite(t, `<p>a<img src="`+src+`" alt="A">b</p>`, rootDoc)
			if got := elements(t, out, "img"); len(got) != 0 {
				t.Fatalf("img kept: %v; output: %s", got, out)
			}
			if !strings.Contains(string(out), "<p>a") || !strings.Contains(string(out), "b</p>") {
				t.Errorf("surrounding text lost: %s", out)
			}
		})
	}
}

func TestRewriteTextStaysEscaped(t *testing.T) {
	out, _ := rewrite(t, `<p>&lt;script&gt;alert(1)&lt;/script&gt; &amp; more</p>`, rootDoc)
	if !bytes.Contains(out, []byte("&lt;script&gt;")) || !bytes.Contains(out, []byte("&amp; more")) {
		t.Fatalf("text not escaped: %s", out)
	}
	if bytes.Contains(out, []byte("<script>")) {
		t.Fatalf("raw script tag in output: %s", out)
	}
}

func TestRewriteDropsCommentsAndDoctype(t *testing.T) {
	out, _ := rewrite(t, `<!DOCTYPE html><!-- SECRET note --><p>kept</p>`, rootDoc)
	for _, banned := range []string{"SECRET", "<!--", "DOCTYPE"} {
		if strings.Contains(string(out), banned) {
			t.Errorf("output contains %q: %s", banned, out)
		}
	}
	if !strings.Contains(string(out), "kept") {
		t.Errorf("text lost: %s", out)
	}
}

func TestRewriteSkipsLookupWithoutCandidates(t *testing.T) {
	_, lk := rewrite(t, `<p>no links</p><a href="#x">f</a><a href="https://example.org/">e</a>`, rootDoc)
	if lk.calls != 0 {
		t.Fatalf("Lookup calls = %d, want 0", lk.calls)
	}
}

func TestRewriteReturnsLookupError(t *testing.T) {
	lk := &fakeLookup{err: errBoom}
	_, err := Rewrite(t.Context(), []byte(`<a href="guide/a.html">g</a>`), rootDoc, lk.lookup)
	if !errors.Is(err, errBoom) {
		t.Fatalf("Rewrite error = %v, want %v", err, errBoom)
	}
}

func TestRewriteCapsCandidates(t *testing.T) {
	var content strings.Builder
	have := []string{}
	total := MaxCandidates + 1
	for i := range total {
		key := fmt.Sprintf("p%d.html", i)
		fmt.Fprintf(&content, `<a href="%s">p</a>`, key)
		have = append(have, idOf(key))
	}
	out, lk := rewrite(t, content.String(), rootDoc, have...)
	if len(lk.asked) != MaxCandidates {
		t.Fatalf("Lookup received %d ids, want %d", len(lk.asked), MaxCandidates)
	}
	anchors := elements(t, out, "a")
	if len(anchors) != total {
		t.Fatalf("anchors = %d, want %d", len(anchors), total)
	}
	wantLinkAttrs(t, anchors[0], map[string]string{"href": localHref("p0.html")})
	wantLinkAttrs(t, anchors[total-1], unarchived())
}
