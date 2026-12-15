package arcdoc

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const (
	testAssetPrefix = "/archive/asset/"
	warnMissing     = "image missing: images/gone.png"
	pngDataURI      = "data:image/png;base64,AAAA"
)

var (
	testAssetURL  = testAssetPrefix + strings.Repeat("a", 64)
	errSinkFailed = errors.New("sink failed")
)

// fakeImages records each src it is asked to resolve and answers with reply, or with testAssetURL.
type fakeImages struct {
	calls []string
	reply func(src string) (string, string, error)
}

func (f *fakeImages) resolve(src string) (string, string, error) {
	f.calls = append(f.calls, src)
	if f.reply == nil {
		return testAssetURL, "", nil
	}
	return f.reply(src)
}

func htmlWithBody(body string) []byte {
	return []byte("<html><body><main>" + body + "</main></body></html>")
}

func TestImageResolverRewritesLocalSrc(t *testing.T) {
	fake := &fakeImages{}
	doc, err := FromHTML(htmlWithBody(`<img src="images/a.png" alt="a">`+keepPara), Rules{Fallback: "page", Images: fake.resolve})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	if !slices.Equal(fake.calls, []string{"images/a.png"}) {
		t.Fatalf("resolver calls = %q, want the local src", fake.calls)
	}
	if out := string(doc.HTML); !strings.Contains(out, `src="`+testAssetURL+`"`) || !strings.Contains(out, `alt="a"`) {
		t.Fatalf("output lacks the rewritten src:\n%s", out)
	}
	if doc.Partial {
		t.Fatalf("Partial = true with warnings %q for a resolved image", doc.Warnings)
	}
}

func TestImageResolverDropsImageWithWarning(t *testing.T) {
	fake := &fakeImages{reply: func(string) (string, string, error) { return "", warnMissing, nil }}
	raw := htmlWithBody(`<img src="images/gone.png"><img src="images/gone.png">` + keepPara)
	doc, err := FromHTML(raw, Rules{Fallback: "page", Images: fake.resolve})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("resolver calls = %d, want once per img element", len(fake.calls))
	}
	if out := string(doc.HTML); strings.Contains(out, "<img") || strings.Contains(out, "gone.png") {
		t.Fatalf("dropped image kept:\n%s", out)
	}
	if !doc.Partial || !slices.Equal(doc.Warnings, []string{warnMissing}) {
		t.Fatalf("Partial = %v, Warnings = %q; want partial with one deduplicated warning", doc.Partial, doc.Warnings)
	}
}

func TestImageResolverErrorIsReturned(t *testing.T) {
	cases := []struct {
		name    string
		convert func([]byte, Rules) (Doc, error)
		raw     []byte
	}{
		{"html", FromHTML, htmlWithBody(`<img src="images/a.png">` + keepPara)},
		{"markdown", FromMarkdown, []byte("# T\n\ntext\n\n![a](images/a.png)\n")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := &fakeImages{reply: func(string) (string, string, error) { return "", "", errSinkFailed }}
			_, err := c.convert(c.raw, Rules{Fallback: "page", Images: fake.resolve})
			if !errors.Is(err, errSinkFailed) {
				t.Fatalf("convert error = %v, want it to wrap the resolver error", err)
			}
		})
	}
}

func TestImageResolverNotCalledForInvalidDocuments(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		rule Rules
		want error
	}{
		{"empty", htmlWithBody(`<img src="images/a.png">`), Rules{Fallback: "page"}, ErrEmpty},
		{"no title", []byte(`<html><body><img src="images/a.png">` + keepPara + `</body></html>`), Rules{}, ErrNoTitle},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := &fakeImages{}
			rule := c.rule
			rule.Images = fake.resolve
			if _, err := FromHTML(c.raw, rule); !errors.Is(err, c.want) {
				t.Fatalf("FromHTML error = %v, want %v", err, c.want)
			}
			if len(fake.calls) != 0 {
				t.Fatalf("resolver called %d times for a rejected document", len(fake.calls))
			}
		})
	}
}

func TestImageResolverNotCalledForRemoteOrEmptySrc(t *testing.T) {
	fake := &fakeImages{}
	raw := htmlWithBody(`<img src="https://` + evilHost + `/x.png"><img src=""><img src="   ">` + keepPara)
	doc, err := FromHTML(raw, Rules{Fallback: "page", Images: fake.resolve})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("resolver calls = %q, want none for remote or empty src", fake.calls)
	}
	if strings.Contains(string(doc.HTML), "<img") || !slices.Equal(doc.Warnings, []string{warnRemoteOnly}) {
		t.Fatalf("output = %q, warnings = %q; want no image and the remote warning", doc.HTML, doc.Warnings)
	}
}

func TestLazyImageCandidateChoice(t *testing.T) {
	cases := []struct {
		name, attrs string
		want        []string
	}{
		{"data-src beats data placeholder", `src="data:image/gif;base64,R0lGODlhAQABAAAAACw=" data-src="images/photo.jpg"`,
			[]string{"images/photo.jpg"}},
		{"data-src beats local src", `src="images/small.png" data-src="images/full.png"`, []string{"images/full.png"}},
		{"local srcset beats data src", `src="` + pngDataURI + `" srcset="images/a.png 2x"`, []string{"images/a.png"}},
		{"largest w descriptor wins", `srcset="images/a.png 400w, images/b.png 800w, images/c.png 200w"`, []string{"images/b.png"}},
		{"largest x wins and no descriptor is 1x", `srcset="images/a.png, images/b.png 2x, images/c.png 1.5x"`, []string{"images/b.png"}},
		{"data-srcset used after srcset", `data-srcset="images/d.png 2x"`, []string{"images/d.png"}},
		{"malformed candidates are skipped", `srcset="images/bad.png 0w, images/ok.png 300w, images/two.png 2x 3w, images/frac.png 1.5w"`,
			[]string{"images/ok.png"}},
		{"data uri used when no local candidate", `src="` + pngDataURI + `"`, []string{pngDataURI}},
		{"data-src before src among data uris", `src="data:image/png;base64,SRCA" data-src="data:image/png;base64,DATAB"`,
			[]string{"data:image/png;base64,DATAB"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := &fakeImages{}
			doc, err := FromHTML(htmlWithBody(`<img `+c.attrs+`>`+keepPara), Rules{Fallback: "page", Images: fake.resolve})
			if err != nil {
				t.Fatalf("FromHTML: %v", err)
			}
			if !slices.Equal(fake.calls, c.want) {
				t.Fatalf("resolver calls = %q, want %q", fake.calls, c.want)
			}
			out := string(doc.HTML)
			for _, lazy := range []string{"srcset=", "data-src=", "data-srcset=", "sizes=", "loading="} {
				if strings.Contains(out, lazy) {
					t.Errorf("output keeps %s:\n%s", lazy, out)
				}
			}
			if doc.Partial {
				t.Fatalf("Partial = true with warnings %q for a resolved image", doc.Warnings)
			}
		})
	}
}

func TestLazyRemoteOnlyCandidatesWarn(t *testing.T) {
	fake := &fakeImages{}
	raw := htmlWithBody(`<img srcset="https://` + evilHost + `/a.png 2x">` + keepPara)
	doc, err := FromHTML(raw, Rules{Fallback: "page", Images: fake.resolve})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	if len(fake.calls) != 0 || strings.Contains(string(doc.HTML), "<img") {
		t.Fatalf("calls = %q, output = %q; want the remote-only image dropped unresolved", fake.calls, doc.HTML)
	}
	if !doc.Partial || !slices.Equal(doc.Warnings, []string{warnRemoteOnly}) {
		t.Fatalf("Partial = %v, Warnings = %q; want the remote warning", doc.Partial, doc.Warnings)
	}
}

func TestNilImagesKeepsSrcAsWritten(t *testing.T) {
	raw := htmlWithBody(`<img src="images/a.png" data-src="images/b.png" srcset="images/c.png 2x" sizes="100vw" loading="lazy">` + keepPara)
	doc, err := FromHTML(raw, Rules{Fallback: "page"})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	out := string(doc.HTML)
	if !strings.Contains(out, `src="images/a.png"`) || strings.Contains(out, "images/b.png") || strings.Contains(out, "images/c.png") {
		t.Fatalf("output = %q; want src kept and no candidate choice", out)
	}
	if doc.Partial {
		t.Fatalf("Partial = true with warnings %q", doc.Warnings)
	}
}

func TestRemoteSourceBehindDataPlaceholderWarns(t *testing.T) {
	const placeholder = "data:image/gif;base64,R0lGODlhAQABAAAAACw="
	cases := []struct{ name, attrs string }{
		{"data-src remote", `src="` + placeholder + `" data-src="https://cdn.example.net/real.jpg"`},
		{"srcset remote", `src="` + placeholder + `" srcset="https://cdn.example.net/a.jpg 2x"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := &fakeImages{}
			doc, err := FromHTML(htmlWithBody(`<img `+c.attrs+`>`+keepPara), Rules{Fallback: "page", Images: fake.resolve})
			if err != nil {
				t.Fatalf("FromHTML: %v", err)
			}
			if !slices.Equal(fake.calls, []string{placeholder}) {
				t.Fatalf("resolver calls = %q, want the data: placeholder", fake.calls)
			}
			if !doc.Partial || !slices.Contains(doc.Warnings, warnRemoteOnly) {
				t.Fatalf("Partial = %v, Warnings = %q; want partial with %q", doc.Partial, doc.Warnings, warnRemoteOnly)
			}
		})
	}
}

func TestLocalCandidateSuppressesRemoteWarning(t *testing.T) {
	fake := &fakeImages{}
	doc, err := FromHTML(htmlWithBody(`<img src="https://cdn.example.net/x.jpg" data-src="images/local.png">`+keepPara),
		Rules{Fallback: "page", Images: fake.resolve})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	if !slices.Equal(fake.calls, []string{"images/local.png"}) {
		t.Fatalf("resolver calls = %q, want the local data-src", fake.calls)
	}
	if doc.Partial || len(doc.Warnings) != 0 {
		t.Fatalf("Partial = %v, Warnings = %q; want a complete document", doc.Partial, doc.Warnings)
	}
}
