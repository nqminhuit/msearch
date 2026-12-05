package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"msearch/internal/config"
	"msearch/internal/index"
	"msearch/internal/index/snapshot"
	"msearch/internal/search"
	"msearch/internal/sources"
	"msearch/internal/state"
)

func get(h http.Handler, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	return w
}

func wantStatus(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, status, w.Body)
	}
}

func TestRoutesWithoutIndex(t *testing.T) {
	h := New(nil, nil)
	for _, tt := range []struct {
		path     string
		status   int
		contains string
	}{
		{"/healthz", 200, "ok\n"},
		{"/readyz", 503, "unavailable"},
		{"/", 503, "Chưa có chỉ mục tìm kiếm hợp lệ"},
		{"/?q=duc+me", 503, "Chưa có chỉ mục tìm kiếm hợp lệ"},
		{"/about", 200, "Đây là chỉ mục cục bộ, chỉ dùng cá nhân"},
		{"/static/style.css", 200, "color-scheme"},
		{"/api/search", 404, "404"},
		{"//external.invalid/about", 404, "404"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			w := get(h, tt.path)
			wantStatus(t, w, tt.status)
			if !strings.Contains(w.Body.String(), tt.contains) || w.Header().Get("Location") != "" {
				t.Fatalf("unexpected response: %v %s", w.Header(), w.Body)
			}
		})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
	wantStatus(t, w, http.StatusMethodNotAllowed)
	if w.Header().Get("Allow") != "GET" {
		t.Error("missing Allow: GET")
	}
}

func TestQueryBoundsAndNoDiagnostics(t *testing.T) {
	var calls int
	h := newHandler(func(_ context.Context, q search.Query) (search.Page, error) {
		calls++
		if q.Page != search.MaxPage || q.Text != strings.Repeat("é", search.MaxQueryRunes) {
			t.Fatalf("unexpected query passed to backend: %+v", q)
		}
		return search.Page{}, errors.New("SELECT private_field FROM private_table: /private/path")
	}, snapshot.Metadata{})
	for _, raw := range []string{
		"q=x&q=y", "source=x&%73ource=y", "category=y&category=", "page=1&page=2",
		"q=x%", "q=%FF", "q=%00", "q=x;y", "q=x&unknown=%GG", "q=x&source=%0A",
		"q=x&page=", "q=x&page=0", "q=x&page=-1", "q=x&page=%2B1", "q=x&page=51", "q=x&page=1.0",
		"q=x&page=9999999999999999999999999", "q=" + url.QueryEscape(strings.Repeat("é", search.MaxQueryRunes+1)),
		"source=" + strings.Repeat("a", search.MaxQueryRunes+1), "category=" + strings.Repeat("a", search.MaxQueryRunes+1),
		"q=x&ignored=" + strings.Repeat("a", maxRawQuery),
	} {
		w := get(h, "/?"+raw)
		if w.Code != http.StatusBadRequest {
			t.Errorf("malformed query (length %d): status %d, want 400", len(raw), w.Code)
		}
	}
	wantStatus(t, get(h, "/?q=+"), http.StatusOK)
	if calls != 0 {
		t.Fatalf("backend called %d times for malformed or empty queries", calls)
	}
	w := get(h, "/?page=50&q="+url.QueryEscape(strings.Repeat("é", search.MaxQueryRunes)))
	wantStatus(t, w, http.StatusServiceUnavailable)
	if calls != 1 || strings.Contains(w.Body.String(), "private") || !strings.Contains(w.Body.String(), "Hiện không thể tìm kiếm") {
		t.Fatalf("unexpected backend failure response: %s", w.Body)
	}
}

func TestSearchTimeout(t *testing.T) {
	var deadlineLength time.Duration
	h := newHandler(func(ctx context.Context, _ search.Query) (search.Page, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("no deadline passed to reader")
		}
		deadlineLength = time.Until(deadline)
		<-ctx.Done()
		return search.Page{}, ctx.Err()
	}, snapshot.Metadata{})
	w := get(h, "/?q=duc+me")
	wantStatus(t, w, http.StatusGatewayTimeout)
	if deadlineLength <= 0 || deadlineLength > time.Second || !strings.Contains(w.Body.String(), "hết thời gian chờ") || len(h.slots) != 0 {
		t.Fatalf("timeout not enforced/released: %s, body: %s", deadlineLength, w.Body)
	}
}

func TestSearchUsesRequestContext(t *testing.T) {
	key := struct{}{}
	parent, cancel := context.WithCancel(context.WithValue(t.Context(), key, "request"))
	defer cancel()
	h := newHandler(func(ctx context.Context, _ search.Query) (search.Page, error) {
		if ctx.Value(key) != "request" {
			t.Fatal("reader did not receive request context")
		}
		cancel()
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatal("reader did not observe request cancellation")
		}
		return search.Page{}, ctx.Err()
	}, snapshot.Metadata{})
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(parent, http.MethodGet, "/?q=duc+me", nil))
	if len(h.slots) != 0 {
		t.Fatal("admission slot not released after cancellation")
	}
}

func TestSearchOverloadDoesNotQueue(t *testing.T) {
	entered := make(chan struct{}, 5)
	release := make(chan struct{})
	h := newHandler(func(_ context.Context, _ search.Query) (search.Page, error) {
		entered <- struct{}{}
		<-release
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	var workers [4]chan struct{}
	for i := range workers {
		workers[i] = make(chan struct{})
		go func() {
			defer close(workers[i])
			get(h, "/?q=duc+me")
		}()
	}
	defer func() {
		// Release and join workers even if an assertion fails.
		close(release)
		for _, done := range workers {
			<-done
		}
	}()
	for range workers {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("four search requests did not reach the backend")
		}
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- get(h, "/?q=fifth") }()
	select {
	case w := <-done:
		wantStatus(t, w, http.StatusServiceUnavailable)
		if w.Header().Get("Retry-After") != "1" || !strings.Contains(w.Body.String(), "quá nhiều lượt") {
			t.Fatalf("missing overload notice: %v %s", w.Header(), w.Body)
		}
	case <-entered:
		t.Fatal("fifth request reached the backend")
	case <-time.After(500 * time.Millisecond):
		t.Fatal("fifth request waited instead of being rejected promptly")
	}
	wantStatus(t, get(h, "/healthz"), http.StatusOK)
	wantStatus(t, get(h, "/readyz"), http.StatusOK)
}

func fixtureHandler(t *testing.T, extra ...func(sourceID, origin string) state.Hymn) (*search.Index, http.Handler) {
	t.Helper()
	cfg, err := sources.LoadConfig(filepath.Join("..", "..", "config", "sources.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	src := cfg.Sources[0]
	hymns, err := sources.LoadFixtures(t.Context(), src, filepath.Join("..", "..", "testdata", "sources", "synthetic"))
	if err != nil {
		t.Fatal(err)
	}
	for _, add := range extra {
		hymns = append(hymns, add(src.ID, src.Origin))
	}
	dir := t.TempDir()
	statePath, indexPath := filepath.Join(dir, "state.sqlite"), filepath.Join(dir, "search.sqlite")
	store, err := state.Open(t.Context(), statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertSource(t.Context(), state.Source{ID: src.ID, Origin: src.Origin, Enabled: true, ConfigHash: "web-test"}); err != nil {
		t.Fatal(err)
	}
	for _, h := range hymns {
		if err := store.UpsertHymn(t.Context(), h); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := index.Build(t.Context(), statePath, indexPath); err != nil {
		t.Fatal(err)
	}
	reader, err := search.Open(t.Context(), indexPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	return reader, New(reader, nil)
}

func TestFixtureToIndexToWeb(t *testing.T) {
	reader, h := fixtureHandler(t)
	wantStatus(t, get(h, "/readyz"), http.StatusOK)
	meta := reader.Metadata()
	hostURL, err := url.Parse(meta.SourceOrigins[config.SyntheticSourceID])
	if err != nil {
		t.Fatal(err)
	}
	const fullLyrics = "Khổ 1 Con treo mảnh trăng nhỏ Trên nhánh lá vừa mưa Điệp khúc Xin Mẹ hong giùm ánh bạc Cho khu vườn bớt thưa"
	manhTrang := meta.SourceOrigins[config.SyntheticSourceID] + "/hymns/manh-trang"
	for _, q := range []string{"duc me", "Đức Mẹ"} {
		w := get(h, "/?"+url.Values{"q": {q}, "source": {"synthetic"}, "category": {"Đức Mẹ"}}.Encode())
		wantStatus(t, w, http.StatusOK)
		if ct := w.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Fatalf("unexpected HTML Content-Type: %s", ct)
		}
		for _, want := range []string{"Mảnh Trăng Dành Đức Mẹ", "Bút Lam Mơ", "Mực Khói", "Con treo mảnh trăng nhỏ", "<html lang=\"vi\">", `<p class="domain">` + hostURL.Hostname() + `</p>`} {
			if !strings.Contains(w.Body.String(), want) {
				t.Errorf("query %q: missing %q", q, want)
			}
		}
		if strings.Contains(w.Body.String(), fullLyrics) {
			t.Error("full lyrics leaked into a search result")
		}
		var links, marks int
		inspectHTML(t, w, meta.SourceOrigins[config.SyntheticSourceID], func(n *html.Node) {
			switch {
			case n.Data == "a" && attr(n, "href") == manhTrang && attr(n, "rel") == "noopener noreferrer":
				links++
			case n.Data == "mark":
				marks++
			case n.Data == "p" && attr(n, "class") == "snippet":
				if words := len(strings.Fields(textContent(n))); words > search.SnippetTokens+2 {
					t.Errorf("query %q: snippet has %d words, want at most %d", q, words, search.SnippetTokens+2)
				}
			}
		})
		if links == 0 || marks == 0 {
			t.Errorf("query %q: source links = %d, highlights = %d; want both", q, links, marks)
		}
	}
	w := get(h, "/about")
	wantStatus(t, w, http.StatusOK)
	for _, want := range []string{meta.ContentID, meta.BuiltAt.Format(time.RFC3339), "synthetic: " + meta.SourceOrigins[config.SyntheticSourceID] + " (14 bài)", "<dd>14</dd>"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("/about missing metadata %q", want)
		}
	}
	inspectHTML(t, w, "", nil)
	w = get(h, "/?q="+url.QueryEscape(strings.Repeat("x ", 13)))
	wantStatus(t, w, http.StatusBadRequest)
	if !strings.Contains(w.Body.String(), "12 từ") {
		t.Error("missing query validation message")
	}
}

func TestHostileStoredTextAndQuery(t *testing.T) {
	const hostile = `"><img src=x onerror=alert(7)>`
	const opening = `<script>alert('stored')</script>`
	reader, h := fixtureHandler(t, func(id, origin string) state.Hymn {
		return state.Hymn{
			SourceID: id, URL: origin + `/hymns/hostile?a=1&x=%22%3E%3Csvg%3E`, Title: "Bài thử " + hostile,
			Composer: `<svg onload=alert(9)>`, OpeningLine: opening, Lyrics: "<b>lời</b> " + hostile,
			Categories: []string{hostile}, Assets: []state.Asset{{URL: origin + `/asset?x=%22%3E%3Csvg%3E`, Type: "score", Label: hostile}},
			ParserVersion: "test",
		}
	})
	w := get(h, "/?"+url.Values{"q": {hostile}, "category": {hostile}}.Encode())
	wantStatus(t, w, http.StatusOK)
	if w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing security headers: %v", w.Header())
	}
	for _, want := range []string{"Bài thử &#34;&gt;&lt;img", "&lt;script&gt;", "&lt;svg onload=", reader.Metadata().SourceOrigins[config.SyntheticSourceID] + "/asset?x=", "a=1&amp;x=", "&lt;b&gt;lời&lt;/b&gt;"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("missing escaped or inert text %q\n%s", want, w.Body)
		}
	}
	var found bool
	inspectHTML(t, w, reader.Metadata().SourceOrigins[config.SyntheticSourceID], func(n *html.Node) {
		switch {
		case n.Data == "input" && attr(n, "name") == "q":
			found = attr(n, "value") == hostile
		case n.Data == "b":
			t.Error("stored lyric markup rendered as an element")
		case n.Data == "p" && attr(n, "class") == "snippet":
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && c.Data != "mark" {
					t.Errorf("unexpected %s element inside snippet", c.Data)
				}
			}
		}
	})
	if !found {
		t.Error("hostile query did not remain a literal input value")
	}
}

func TestPaginationUsesLocalURLAndPreservesFilters(t *testing.T) {
	const category = `//foreign.invalid"><img src=x>`
	h := newHandler(func(_ context.Context, q search.Query) (search.Page, error) {
		if q.Category != category || q.Source != "synthetic" || q.Text != "Đức Mẹ" || q.Page != 2 {
			t.Fatalf("incorrect search query: %+v", q)
		}
		return search.Page{Page: 2, HasNext: true}, nil
	}, snapshot.Metadata{})
	w := get(h, "/?"+url.Values{"q": {"Đức Mẹ"}, "source": {"synthetic"}, "category": {category}, "page": {"2"}}.Encode())
	wantStatus(t, w, http.StatusOK)
	links := map[string]string{}
	inspectHTML(t, w, "", func(n *html.Node) {
		rel := attr(n, "rel")
		if n.Data == "a" && (rel == "prev" || rel == "next") {
			u, err := url.Parse(attr(n, "href"))
			if err != nil {
				t.Fatal(err)
			}
			q := u.Query()
			if q.Get("q") != "Đức Mẹ" || q.Get("source") != "synthetic" || q.Get("category") != category {
				t.Errorf("pagination lost filters: %v", q)
			}
			links[rel] = q.Get("page")
		}
	})
	if links["prev"] != "1" || links["next"] != "3" {
		t.Fatalf("unexpected page links: %v", links)
	}
}

// inspectHTML checks the page is local except source links under origin, which may be empty.
func inspectHTML(t *testing.T, w *httptest.ResponseRecorder, origin string, check func(*html.Node)) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(w.Body.String()))
	if err != nil {
		t.Fatal(err)
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "img", "svg", "iframe", "base", "object":
				t.Errorf("unexpected element %s", n.Data)
			}
			for _, a := range n.Attr {
				if a.Key == "href" && isSourceLink(n, a.Val, origin) {
					continue
				}
				switch a.Key {
				case "href", "src", "action", "formaction", "srcset":
					u, err := url.Parse(a.Val)
					if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" ||
						(u.Path != "/" && u.Path != "/about" && u.Path != "/static/style.css") {
						t.Errorf("non-local page resource or link: %q", a.Val)
					}
				}
				if strings.HasPrefix(a.Key, "on") {
					t.Errorf("unexpected event handler attribute %s", a.Key)
				}
			}
			if check != nil {
				check(n)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func isSourceLink(n *html.Node, href, origin string) bool {
	if origin == "" || n.Data != "a" || attr(n, "rel") != "noopener noreferrer" || !strings.HasPrefix(href, origin+"/") {
		return false
	}
	u, err := url.Parse(href)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

func textContent(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(textContent(c))
	}
	return b.String()
}

const (
	searchDucJSON = "/search?q=duc+me&format=json"
	searchXJSON   = "/search?q=x&format=json"
	formMediaType = "application/x-www-form-urlencoded"
)

// wantJSON checks status and JSON content type, then decodes the body.
func wantJSON(t *testing.T, w *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	wantStatus(t, w, status)
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", w.Header().Get("Content-Type"))
	}
	var body map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &body)
	if err != nil {
		t.Fatalf("invalid JSON body: %v: %s", err, w.Body)
	}
	return body
}

func wantJSONError(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	body := wantJSON(t, w, status)
	if msg, _ := body["error"].(string); msg == "" {
		t.Fatalf("missing error message: %s", w.Body)
	}
}

func resultList(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	raw, _ := body["results"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			t.Fatalf("result is %T, want object", r)
		}
		out = append(out, m)
	}
	return out
}

func wantField(t *testing.T, obj map[string]any, key string, want any) {
	t.Helper()
	if got := obj[key]; !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", key, got, want)
	}
}

func hasKey(obj map[string]any, key string) bool {
	_, ok := obj[key]
	return ok
}

func postSearch(h http.Handler, target, body, contentType string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	h.ServeHTTP(w, r)
	return w
}

func TestSearchJSONShape(t *testing.T) {
	h := newHandler(func(context.Context, search.Query) (search.Page, error) {
		return search.Page{Page: 1, Results: []search.Result{
			{
				SourceID: "dieuca", URL: "https://dieuca.example/2024/01/a.html?x=1", Title: "Bài một",
				Snippet: []search.SnippetPart{{Text: "Con "}, {Text: "duc", Match: true}, {Text: " mẹ"}},
			},
			{SourceID: "dieuca", URL: "https://dieuca.example/b", Title: "Bài hai", Snippet: []search.SnippetPart{{Text: "Lời ca"}}},
		}}, nil
	}, snapshot.Metadata{})
	w := get(h, searchDucJSON)
	body := wantJSON(t, w, http.StatusOK)
	for _, raw := range []string{`"answers":[]`, `"corrections":[]`, `"infoboxes":[]`, `"suggestions":[]`, `"unresponsive_engines":[]`} {
		if !strings.Contains(w.Body.String(), raw) {
			t.Errorf("body missing %s", raw)
		}
	}
	wantField(t, body, "query", "duc me")
	wantField(t, body, "number_of_results", 2.0)
	results := resultList(t, body)
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}
	r0 := results[0]
	wantField(t, r0, "url", "https://dieuca.example/2024/01/a.html?x=1")
	wantField(t, r0, "title", "Bài một")
	wantField(t, r0, "content", "Con duc mẹ")
	wantField(t, r0, "engine", "dieuca")
	wantField(t, r0, "engines", []any{"dieuca"})
	wantField(t, r0, "category", "general")
	wantField(t, r0, "score", 1.0)
	wantField(t, r0, "positions", []any{1.0})
	wantField(t, r0, "parsed_url", []any{"https", "dieuca.example", "/2024/01/a.html", "", "x=1", ""})
	if !hasKey(r0, "publishedDate") {
		t.Error("missing publishedDate key")
	}
	wantField(t, r0, "publishedDate", nil)
	wantField(t, results[1], "score", 0.5)
	wantField(t, results[1], "positions", []any{2.0})
}

func TestSearchJSONPageNumberGivesAbsolutePositions(t *testing.T) {
	var got search.Query
	h := newHandler(func(_ context.Context, q search.Query) (search.Page, error) {
		got = q
		return search.Page{Page: 3, Results: []search.Result{{SourceID: "dieuca", URL: "https://dieuca.example/c", Title: "Bài ba"}}}, nil
	}, snapshot.Metadata{})
	body := wantJSON(t, get(h, "/search?q=x&pageno=3&format=json"), http.StatusOK)
	if got != (search.Query{Text: "x", Page: 3}) {
		t.Fatalf("backend got %+v", got)
	}
	results := resultList(t, body)
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}
	wantField(t, results[0], "positions", []any{41.0})
	wantField(t, results[0], "score", 1/41.0)
}

func TestSearchJSONIgnoresUnknownParams(t *testing.T) {
	var got search.Query
	h := newHandler(func(_ context.Context, q search.Query) (search.Page, error) {
		got = q
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	wantJSON(t, get(h, "/search?q=x&format=json&source=a&category=b&page=7&language=vi&engines=foo"), http.StatusOK)
	if got != (search.Query{Text: "x", Page: 1}) {
		t.Fatalf("backend got %+v, want only text and page", got)
	}
}

func TestSearchJSONNoResults(t *testing.T) {
	h := newHandler(func(context.Context, search.Query) (search.Page, error) {
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	w := get(h, searchXJSON)
	wantJSON(t, w, http.StatusOK)
	for _, raw := range []string{`"results":[]`, `"number_of_results":0`} {
		if !strings.Contains(w.Body.String(), raw) {
			t.Errorf("body missing %s: %s", raw, w.Body)
		}
	}
}

func TestSearchPOSTForm(t *testing.T) {
	var got search.Query
	h := newHandler(func(_ context.Context, q search.Query) (search.Page, error) {
		got = q
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	wantJSON(t, postSearch(h, searchPath+"?format=json", "q=duc+me&pageno=2&format=json", formMediaType+"; charset=utf-8"), http.StatusOK)
	if got != (search.Query{Text: "duc me", Page: 2}) {
		t.Fatalf("backend got %+v", got)
	}
	got = search.Query{}
	wantJSON(t, postSearch(h, "/search?q=url&format=json", "q=body", formMediaType), http.StatusOK)
	if got.Text != "body" {
		t.Fatalf("body did not win over URL: backend got %+v", got)
	}
}

func TestSearchPOSTRejectsBadBody(t *testing.T) {
	var calls int
	h := newHandler(func(context.Context, search.Query) (search.Page, error) {
		calls++
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	for _, tt := range []struct {
		name, contentType, body string
		status                  int
	}{
		{"json content type", "application/json", `{"q":"x"}`, http.StatusUnsupportedMediaType},
		{"no content type", "", "q=x", http.StatusUnsupportedMediaType},
		{"oversized form", formMediaType, "q=" + strings.Repeat("a", 5000), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wantStatus(t, postSearch(h, searchPath+"?format=json", tt.body, tt.contentType), tt.status)
		})
	}
	if calls != 0 {
		t.Fatalf("backend called %d times for rejected bodies", calls)
	}
}

func TestSearchRejectsOtherMethods(t *testing.T) {
	h := newHandler(func(context.Context, search.Query) (search.Page, error) {
		t.Error("backend called for PUT")
		return search.Page{}, nil
	}, snapshot.Metadata{})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, searchXJSON, nil))
	wantStatus(t, w, http.StatusMethodNotAllowed)
	if w.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("Allow = %q, want GET, POST", w.Header().Get("Allow"))
	}
}

func TestSearchHTMLFallback(t *testing.T) {
	var got search.Query
	h := newHandler(func(_ context.Context, q search.Query) (search.Page, error) {
		got = q
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	for _, target := range []string{"/search?q=duc+me", "/search?q=duc+me&format=html"} {
		t.Run(target, func(t *testing.T) {
			got = search.Query{}
			w := get(h, target)
			wantStatus(t, w, http.StatusOK)
			if w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
				t.Fatalf("Content-Type = %q", w.Header().Get("Content-Type"))
			}
			if got != (search.Query{Text: "duc me", Page: 1}) {
				t.Fatalf("backend got %+v", got)
			}
		})
	}

	h2 := newHandler(func(_ context.Context, q search.Query) (search.Page, error) {
		got = q
		return search.Page{Page: 2}, nil
	}, snapshot.Metadata{})
	w := get(h2, "/search?q=duc+me&pageno=2")
	wantStatus(t, w, http.StatusOK)
	if got != (search.Query{Text: "duc me", Page: 2}) {
		t.Fatalf("backend got %+v", got)
	}
	var found bool
	inspectHTML(t, w, "", func(n *html.Node) {
		if n.Data != "a" || attr(n, "rel") != "prev" {
			return
		}
		found = true
		u, err := url.Parse(attr(n, "href"))
		if err != nil {
			t.Fatal(err)
		}
		if u.Path != "/" || u.Query().Get("q") != "duc me" || u.Query().Get("page") != "1" {
			t.Errorf("prev link = %q, want local / with q and page=1", attr(n, "href"))
		}
	})
	if !found {
		t.Error("missing prev link")
	}
}

func TestSearchJSONRejectsBadParams(t *testing.T) {
	var calls int
	h := newHandler(func(context.Context, search.Query) (search.Page, error) {
		calls++
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	for _, target := range []string{
		"/search?format=json",
		"/search?q=+++&format=json",
		"/search?q=x&pageno=0&format=json",
		"/search?q=x&pageno=51&format=json",
		"/search?q=x&pageno=-1&format=json",
		"/search?q=x&pageno=1a&format=json",
		"/search?q=a&q=b&format=json",
		"/search?q=x&pageno=1&pageno=2&format=json",
		"/search?q=%01&format=json",
	} {
		t.Run(target, func(t *testing.T) {
			wantJSONError(t, get(h, target), http.StatusBadRequest)
		})
	}
	for _, target := range []string{"/search?q=x&format=csv", "/search?q=x&format=json&format=json"} {
		t.Run(target, func(t *testing.T) {
			w := get(h, target)
			wantStatus(t, w, http.StatusBadRequest)
			if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
				t.Fatalf("Content-Type = %q, want text/plain", w.Header().Get("Content-Type"))
			}
		})
	}
	if calls != 0 {
		t.Fatalf("backend called %d times for rejected parameters", calls)
	}
}

func TestSearchJSONBackendOutcomes(t *testing.T) {
	t.Run("invalid query", func(t *testing.T) {
		h := newHandler(func(context.Context, search.Query) (search.Page, error) {
			return search.Page{}, search.ErrInvalidQuery
		}, snapshot.Metadata{})
		wantJSONError(t, get(h, searchDucJSON), http.StatusBadRequest)
	})
	t.Run("backend failure hides error text", func(t *testing.T) {
		h := newHandler(func(context.Context, search.Query) (search.Page, error) {
			return search.Page{}, errors.New("boom")
		}, snapshot.Metadata{})
		w := get(h, searchDucJSON)
		wantJSONError(t, w, http.StatusServiceUnavailable)
		if strings.Contains(w.Body.String(), "boom") {
			t.Fatalf("error text leaked: %s", w.Body)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		h := newHandler(func(ctx context.Context, _ search.Query) (search.Page, error) {
			<-ctx.Done()
			return search.Page{}, ctx.Err()
		}, snapshot.Metadata{})
		wantJSONError(t, get(h, searchDucJSON), http.StatusGatewayTimeout)
	})
	t.Run("nil index", func(t *testing.T) {
		wantJSONError(t, get(New(nil, nil), searchXJSON), http.StatusServiceUnavailable)
	})
}

func TestSearchJSONOverloadDoesNotQueue(t *testing.T) {
	entered := make(chan struct{}, 5)
	release := make(chan struct{})
	h := newHandler(func(_ context.Context, _ search.Query) (search.Page, error) {
		entered <- struct{}{}
		<-release
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	var workers [4]chan struct{}
	for i := range workers {
		workers[i] = make(chan struct{})
		go func() {
			defer close(workers[i])
			get(h, searchDucJSON)
		}()
	}
	defer func() {
		// Release and join workers even if an assertion fails.
		close(release)
		for _, done := range workers {
			<-done
		}
	}()
	for range workers {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("four search requests did not reach the backend")
		}
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- get(h, "/search?q=fifth&format=json") }()
	select {
	case w := <-done:
		wantJSONError(t, w, http.StatusServiceUnavailable)
		if w.Header().Get("Retry-After") != "1" {
			t.Fatalf("missing Retry-After: %v", w.Header())
		}
	case <-entered:
		t.Fatal("fifth request reached the backend")
	case <-time.After(500 * time.Millisecond):
		t.Fatal("fifth request waited instead of being rejected promptly")
	}
}

func TestSearchJSONFixtureIndex(t *testing.T) {
	reader, h := fixtureHandler(t)
	origin := reader.Metadata().SourceOrigins[config.SyntheticSourceID]
	originURL, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}
	const fullLyrics = "Khổ 1 Con treo mảnh trăng nhỏ Trên nhánh lá vừa mưa Điệp khúc Xin Mẹ hong giùm ánh bạc Cho khu vườn bớt thưa"
	w := get(h, searchDucJSON)
	body := wantJSON(t, w, http.StatusOK)
	if strings.Contains(w.Body.String(), fullLyrics) {
		t.Error("full lyrics leaked into JSON result")
	}
	var found bool
	for _, r := range resultList(t, body) {
		if r["title"] != "Mảnh Trăng Dành Đức Mẹ" {
			continue
		}
		found = true
		wantField(t, r, "url", origin+"/hymns/manh-trang")
		wantField(t, r, "engine", config.SyntheticSourceID)
		content, _ := r["content"].(string)
		if !strings.Contains(content, "Con treo mảnh trăng nhỏ") || strings.ContainsAny(content, "\x01\x02") {
			t.Errorf("content = %q", content)
		}
		parsed, _ := r["parsed_url"].([]any)
		if len(parsed) != 6 || parsed[1] != originURL.Host {
			t.Errorf("parsed_url = %v, want host %s", parsed, originURL.Host)
		}
	}
	if !found {
		t.Fatal("no result titled Mảnh Trăng Dành Đức Mẹ")
	}
}

func TestSearchPOSTEmptyBodyWithoutContentType(t *testing.T) {
	var got search.Query
	h := newHandler(func(_ context.Context, q search.Query) (search.Page, error) {
		got = q
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, searchXJSON, nil))
	wantJSON(t, w, http.StatusOK)
	if got != (search.Query{Text: "x", Page: 1}) {
		t.Fatalf("backend got %+v", got)
	}
}

// sheetHymn is a hymn with one image, a PDF, and a PDF whose URL has no .pdf suffix.
func sheetHymn(slug string) func(id, origin string) state.Hymn {
	return func(id, origin string) state.Hymn {
		return state.Hymn{
			SourceID: id, URL: origin + "/hymns/" + slug, Title: "Zelmora " + slug, ParserVersion: "web-test",
			Assets: []state.Asset{
				{URL: origin + "/sheets/" + slug + "-1.jpg", Label: "Ảnh " + slug, Type: "image"},
				{URL: origin + "/sheets/" + slug + "-2.pdf", Label: "Bản " + slug, Type: "pdf"},
				{URL: origin + "/files/sheet?id=" + slug, Label: "Mẫu " + slug, Type: "pdf"},
			},
		}
	}
}

const searchZelmoraJSON = "/search?q=zelmora&format=json"

func TestCategoriesImagesReturnSheetImages(t *testing.T) {
	reader, h := fixtureHandler(t, sheetHymn("alpha"), sheetHymn("beta"))
	origin := reader.Metadata().SourceOrigins[config.SyntheticSourceID]
	originURL, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}
	body := wantJSON(t, get(h, "/search?q=zelmora&categories=images&format=json"), http.StatusOK)
	results := resultList(t, body)
	if len(results) != 2 {
		t.Fatalf("got %d results, want one image per hymn", len(results))
	}
	for _, slug := range []string{"alpha", "beta"} {
		var found bool
		for _, r := range results {
			if r["img_src"] != origin+"/sheets/"+slug+"-1.jpg" {
				continue
			}
			found = true
			wantField(t, r, "url", origin+"/hymns/"+slug)
			wantField(t, r, "category", "images")
			wantField(t, r, "parsed_url", []any{"https", originURL.Host, "/hymns/" + slug, "", "", ""})
		}
		if !found {
			t.Errorf("no image row for hymn %s", slug)
		}
	}
}

func TestCategoriesGeneralReturnsPDFAssets(t *testing.T) {
	reader, h := fixtureHandler(t, sheetHymn("alpha"))
	origin := reader.Metadata().SourceOrigins[config.SyntheticSourceID]
	body := wantJSON(t, get(h, "/search?q=zelmora&categories=general&format=json"), http.StatusOK)
	results := resultList(t, body)
	if len(results) != 2 {
		t.Fatalf("got %d results, want the two PDF assets", len(results))
	}
	var found bool
	for _, r := range results {
		if r["url"] != origin+"/sheets/alpha-2.pdf" {
			continue
		}
		found = true
		content, _ := r["content"].(string)
		if !strings.Contains(content, "PDF") || !strings.Contains(content, "Bản alpha") {
			t.Errorf("content = %q, want PDF and label", content)
		}
		wantField(t, r, "category", "general")
		if hasKey(r, "img_src") {
			t.Error("general row has img_src")
		}
	}
	if !found {
		t.Fatal("no row for the PDF asset URL")
	}
}

func TestCategoriesUnknownNamesGiveEmptyResults(t *testing.T) {
	var searched bool
	h := newHandler(func(context.Context, search.Query) (search.Page, error) {
		searched = true
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	body := wantJSON(t, get(h, "/search?q=zelmora&categories=videos&format=json"), http.StatusOK)
	if searched {
		t.Fatal("unknown category ran a search")
	}
	if len(resultList(t, body)) != 0 {
		t.Fatal("unknown category returned results")
	}
	wantField(t, body, "number_of_results", 0.0)
}

func TestCategoriesListsAndSpacesAreUnion(t *testing.T) {
	_, h := fixtureHandler(t, sheetHymn("alpha"), sheetHymn("beta"))
	images := resultList(t, wantJSON(t, get(h, "/search?q=zelmora&categories=images&format=json"), http.StatusOK))
	union := resultList(t, wantJSON(t, get(h, "/search?q=zelmora&categories=images,general&format=json"), http.StatusOK))
	ignored := resultList(t, wantJSON(t, get(h, "/search?q=zelmora&categories=images,videos&format=json"), http.StatusOK))
	spaced := resultList(t, wantJSON(t, get(h, "/search?"+url.Values{"q": {"zelmora"}, "categories": {" images , general "}, "format": {"json"}}.Encode()), http.StatusOK))
	if !reflect.DeepEqual(ignored, images) {
		t.Errorf("images,videos = %v, want the images results", ignored)
	}
	if !reflect.DeepEqual(spaced, union) {
		t.Errorf("spaced list = %v, want %v", spaced, union)
	}
	if len(union) != 6 {
		t.Errorf("union has %d rows, want 2 images and 4 PDFs", len(union))
	}
}

func TestCategoriesRepeatedParamIsBadRequest(t *testing.T) {
	_, h := fixtureHandler(t, sheetHymn("alpha"))
	wantJSONError(t, get(h, "/search?q=zelmora&categories=images&categories=general&format=json"), http.StatusBadRequest)
}

func TestCategoriesAbsentKeepsPageResults(t *testing.T) {
	_, h := fixtureHandler(t, sheetHymn("alpha"))
	results := resultList(t, wantJSON(t, get(h, "/search?q=zelmora&format=json"), http.StatusOK))
	if len(results) == 0 {
		t.Fatal("no page results for the sheet hymn")
	}
	for _, r := range results {
		if hasKey(r, "img_src") {
			t.Errorf("page result has img_src: %v", r)
		}
	}
}

func TestCategoriesHTMLIgnoresCategories(t *testing.T) {
	var got search.Query
	h := newHandler(func(_ context.Context, q search.Query) (search.Page, error) {
		got = q
		return search.Page{Page: 1}, nil
	}, snapshot.Metadata{})
	wantStatus(t, get(h, "/search?q=zelmora&categories=images"), http.StatusOK)
	if got.Assets != 0 {
		t.Fatalf("HTML search got Assets = %d, want 0", got.Assets)
	}
}

func TestCategoriesPOSTFormOverridesQuery(t *testing.T) {
	_, h := fixtureHandler(t, sheetHymn("alpha"))
	w := postSearch(h, "/search?q=zelmora&categories=images&format=json", "categories=general", formMediaType)
	results := resultList(t, wantJSON(t, w, http.StatusOK))
	if len(results) != 2 {
		t.Fatalf("got %d results, want the two PDF assets", len(results))
	}
	for _, r := range results {
		wantField(t, r, "category", "general")
	}
}

// Sheet-agent acceptance: its own collect runs over the two /search replies.
func TestSheetAgentCollectsEverySheetFile(t *testing.T) {
	reader, h := fixtureHandler(t, sheetHymn("alpha"), sheetHymn("beta"))
	origin := reader.Metadata().SourceOrigins[config.SyntheticSourceID]
	images := sheetAgentResults(t, h, url.Values{"q": {"zelmora sheet nhạc"}, "categories": {"images"}, "format": {"json"}, "language": {"vi"}, "pageno": {"1"}})
	general := sheetAgentResults(t, h, url.Values{"q": {"zelmora pdf"}, "categories": {"general"}, "format": {"json"}, "language": {"vi"}, "pageno": {"1"}})
	got := map[string]int{}
	for _, c := range collect(images, general) {
		got[c.fileURL]++
	}
	want := []string{
		origin + "/sheets/alpha-1.jpg", origin + "/sheets/beta-1.jpg",
		origin + "/sheets/alpha-2.pdf", origin + "/sheets/beta-2.pdf",
		origin + "/files/sheet?id=alpha", origin + "/files/sheet?id=beta",
	}
	if len(got) != len(want) {
		t.Errorf("collect returned %d candidates, want %d", len(got), len(want))
	}
	for _, u := range want {
		if n := got[u]; n != 1 {
			t.Errorf("%s returned %d times, want once", u, n)
		}
	}
}

// textDriveHandler serves a text-mode source whose hymn has a Drive PDF and a same-origin image.
func textDriveHandler(t *testing.T) http.Handler {
	t.Helper()
	src := config.Source{ID: "drive-text-src", Origin: "https://text.example"}
	hymn := state.Hymn{SourceID: src.ID, URL: src.Origin + "/hymns/drive-song", Title: "Marnelith bản Drive", ParserVersion: "web-test",
		Assets: []state.Asset{
			{URL: "https://drive.google.com/uc?export=download&id=Dv7Qz1", Label: "Bản Drive", Type: "pdf"},
			{URL: src.Origin + "/sheets/x.jpg", Label: "Ảnh", Type: "image"},
		}}
	dir := t.TempDir()
	statePath, indexPath := filepath.Join(dir, "state.sqlite"), filepath.Join(dir, "search.sqlite")
	store, err := state.Open(t.Context(), statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertSource(t.Context(), state.Source{ID: src.ID, Origin: src.Origin, Enabled: true, ConfigHash: "web-test",
		LyricMode: config.LyricModeText, AssetHosts: []string{"https://drive.google.com"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertHymn(t.Context(), hymn); err != nil {
		t.Fatal(err)
	}
	if _, err := index.Build(t.Context(), statePath, indexPath); err != nil {
		t.Fatal(err)
	}
	reader, err := search.Open(t.Context(), indexPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	return New(reader, nil)
}

// The Drive PDF URL has no .pdf suffix, so collect must keep it through mentionsPDF.
func TestSheetAgentKeepsDrivePDF(t *testing.T) {
	h := textDriveHandler(t)
	const driveURL = "https://drive.google.com/uc?export=download&id=Dv7Qz1"
	images := sheetAgentResults(t, h, url.Values{"q": {"marnelith sheet nhạc"}, "categories": {"images"}, "format": {"json"}, "language": {"vi"}, "pageno": {"1"}})
	general := sheetAgentResults(t, h, url.Values{"q": {"marnelith pdf"}, "categories": {"general"}, "format": {"json"}, "language": {"vi"}, "pageno": {"1"}})
	if len(general) != 1 || general[0].URL != driveURL {
		t.Fatalf("general results = %+v, want only the Drive PDF", general)
	}
	if !strings.Contains(general[0].Content, "PDF") {
		t.Errorf("content = %q, want PDF marker", general[0].Content)
	}
	var count int
	for _, c := range collect(images, general) {
		if c.fileURL == driveURL {
			count++
		}
	}
	if count != 1 {
		t.Errorf("Drive PDF collected %d times, want once", count)
	}
}

func sheetAgentResults(t *testing.T, h http.Handler, params url.Values) []agentResult {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/search?"+params.Encode(), nil)
	r.Header.Set("Accept", "application/json")
	h.ServeHTTP(w, r)
	wantStatus(t, w, http.StatusOK)
	var body struct {
		Results []agentResult `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Results
}

// Copied verbatim from sheet-agent internal/webui/search.go at commit b27eadf; agentResult is renamed to avoid the package searxResult.
// candidate is one link SearXNG offered, before any download.
type candidate struct{ fileURL, pageURL, title, engine string }

type agentResult struct {
	URL     string `json:"url"`
	ImgSrc  string `json:"img_src"`
	Title   string `json:"title"`
	Content string `json:"content"`
	Engine  string `json:"engine"`
}

func mentionsPDF(r agentResult) bool {
	return strings.Contains(strings.ToLower(r.Content), "pdf") || strings.Contains(strings.ToLower(r.Title), "pdf")
}

// collect merges the image and general answers into unique file links, alternating between the two so neither crowds out the other; each list keeps SearXNG's order.
func collect(images, general []agentResult) []candidate {
	var imgs, pdfs []candidate
	for _, r := range images {
		if r.ImgSrc != "" {
			imgs = append(imgs, candidate{r.ImgSrc, r.URL, r.Title, r.Engine})
		}
	}
	for _, r := range general {
		u, err := url.Parse(r.URL)
		if err == nil && (strings.HasSuffix(strings.ToLower(u.Path), ".pdf") || mentionsPDF(r)) {
			pdfs = append(pdfs, candidate{r.URL, r.URL, r.Title, r.Engine})
		}
	}
	seen := map[string]bool{}
	var out []candidate
	for i := 0; i < len(imgs) || i < len(pdfs); i++ {
		for _, list := range [][]candidate{imgs, pdfs} {
			if i < len(list) && !seen[list[i].fileURL] {
				seen[list[i].fileURL] = true
				out = append(out, list[i])
			}
		}
	}
	return out
}

func TestAssetRowPDFLabels(t *testing.T) {
	const (
		pdfURL    = "https://dieuca.example/files/a.pdf"
		snippet   = "Lời ca"
		pdfPrefix = "PDF · "
	)
	for _, tt := range []struct{ label, want string }{
		{"PDF", pdfPrefix + snippet},
		{"[pdf]", pdfPrefix + snippet},
		{" [PDF] ", pdfPrefix + snippet},
		{"", pdfPrefix + snippet},
		{"Bản Đàn", pdfPrefix + "Bản Đàn · " + snippet},
	} {
		res := search.Result{
			Snippet: []search.SnippetPart{{Text: snippet}},
			Asset:   &search.Asset{URL: pdfURL, Label: tt.label, Type: config.AssetTypePDF},
		}
		link, content, category, imgSrc := assetRow(res)
		if link != pdfURL || content != tt.want || category != catGeneral || imgSrc != "" {
			t.Errorf("label %q: got (%q, %q, %q, %q), want (%q, %q, %q, \"\")", tt.label, link, content, category, imgSrc, pdfURL, tt.want, catGeneral)
		}
	}
}

func TestAssetRowImageUnchanged(t *testing.T) {
	const imgURL = "https://dieuca.example/sheets/a-1.jpg"
	res := search.Result{
		URL:     "https://dieuca.example/hymns/a",
		Snippet: []search.SnippetPart{{Text: "Lời ca"}},
		Asset:   &search.Asset{URL: imgURL, Label: "PDF", Type: config.AssetTypeImage},
	}
	link, content, category, imgSrc := assetRow(res)
	if link != res.URL || content != "Lời ca" || category != catImages || imgSrc != imgURL {
		t.Errorf("got (%q, %q, %q, %q), want (%q, %q, %q, %q)", link, content, category, imgSrc, res.URL, "Lời ca", catImages, imgURL)
	}
}

const aboutJSONPath = "/about?format=json"

func emptyFind(context.Context, search.Query) (search.Page, error) {
	return search.Page{}, nil
}

func aboutMetadata() snapshot.Metadata {
	return snapshot.Metadata{
		SchemaVersion:        7,
		NormalizationVersion: "norm-v2",
		BuilderVersion:       "builder-v3",
		BuiltAt:              time.Date(2026, 12, 5, 10, 30, 15, 123, time.FixedZone("x", 7*3600)),
		ContentID:            "content-abc",
		DocumentCount:        42,
		SourceCounts:         map[string]int{"alpha": 40, "beta": 2},
		SourceOrigins:        map[string]string{"alpha": "https://alpha.example", "beta": "https://beta.example"},
		SourceAssetHosts:     map[string][]string{"alpha": {"cdn.alpha.example"}},
	}
}

// aboutFields checks the /about JSON response and returns its raw top-level fields.
func aboutFields(t *testing.T, w *httptest.ResponseRecorder) map[string]json.RawMessage {
	t.Helper()
	wantStatus(t, w, http.StatusOK)
	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want application/json; charset=utf-8", ct)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil {
		t.Fatalf("invalid JSON body: %v: %s", err, w.Body)
	}
	return fields
}

func aboutField(t *testing.T, fields map[string]json.RawMessage, key string, dst any) {
	t.Helper()
	if err := json.Unmarshal(fields[key], dst); err != nil {
		t.Fatalf("%s: %v: %s", key, err, fields[key])
	}
}

func TestAboutJSONFieldNames(t *testing.T) {
	fields := aboutFields(t, get(newHandler(emptyFind, aboutMetadata()), aboutJSONPath))
	want := []string{"builder_version", "built_at", "content_id", "document_count", "normalization_version", "schema_version", "source_asset_hosts", "source_counts", "source_origins"}
	got := make([]string, 0, len(fields))
	for k := range fields {
		got = append(got, k)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
}

func TestAboutJSONValues(t *testing.T) {
	meta := aboutMetadata()
	fields := aboutFields(t, get(newHandler(emptyFind, meta), aboutJSONPath))

	var builtAt string
	aboutField(t, fields, "built_at", &builtAt)
	if builtAt != "2026-12-05T03:30:15Z" || builtAt != meta.BuiltAt.UTC().Format(time.RFC3339) {
		t.Errorf("built_at = %q, want 2026-12-05T03:30:15Z", builtAt)
	}
	var schema, docs int
	aboutField(t, fields, "schema_version", &schema)
	aboutField(t, fields, "document_count", &docs)
	if schema != meta.SchemaVersion || docs != meta.DocumentCount {
		t.Errorf("schema_version = %d, document_count = %d, want %d, %d", schema, docs, meta.SchemaVersion, meta.DocumentCount)
	}
	for key, want := range map[string]string{
		"builder_version":       meta.BuilderVersion,
		"normalization_version": meta.NormalizationVersion,
		"content_id":            meta.ContentID,
	} {
		var got string
		aboutField(t, fields, key, &got)
		if got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	var counts map[string]int
	aboutField(t, fields, "source_counts", &counts)
	if !reflect.DeepEqual(counts, meta.SourceCounts) {
		t.Errorf("source_counts = %v, want %v", counts, meta.SourceCounts)
	}
	var origins map[string]string
	aboutField(t, fields, "source_origins", &origins)
	if !reflect.DeepEqual(origins, meta.SourceOrigins) {
		t.Errorf("source_origins = %v, want %v", origins, meta.SourceOrigins)
	}
	var hosts map[string][]string
	aboutField(t, fields, "source_asset_hosts", &hosts)
	if !reflect.DeepEqual(hosts, meta.SourceAssetHosts) {
		t.Errorf("source_asset_hosts = %v, want %v", hosts, meta.SourceAssetHosts)
	}
}

func TestAboutJSONFixtureIndex(t *testing.T) {
	reader, h := fixtureHandler(t)
	meta := reader.Metadata()
	if meta.ContentID == "" || meta.DocumentCount == 0 {
		t.Fatalf("fixture index has empty metadata: %+v", meta)
	}
	fields := aboutFields(t, get(h, aboutJSONPath))
	var contentID string
	aboutField(t, fields, "content_id", &contentID)
	if contentID != meta.ContentID {
		t.Errorf("content_id = %q, want %q", contentID, meta.ContentID)
	}
	var docs int
	aboutField(t, fields, "document_count", &docs)
	if docs != meta.DocumentCount {
		t.Errorf("document_count = %d, want %d", docs, meta.DocumentCount)
	}
}

func TestAboutJSONEmptyMaps(t *testing.T) {
	fields := aboutFields(t, get(newHandler(emptyFind, snapshot.Metadata{}), aboutJSONPath))
	for _, key := range []string{"source_counts", "source_origins", "source_asset_hosts"} {
		if got := string(fields[key]); got != "{}" {
			t.Errorf("%s = %s, want {}", key, got)
		}
	}

	meta := snapshot.Metadata{SourceAssetHosts: map[string][]string{"s": nil}}
	fields = aboutFields(t, get(newHandler(emptyFind, meta), aboutJSONPath))
	if got := string(fields["source_asset_hosts"]); got != `{"s":[]}` {
		t.Errorf("source_asset_hosts = %s, want {\"s\":[]}", got)
	}
}

func TestAboutJSONWithoutIndex(t *testing.T) {
	wantJSONError(t, get(New(nil, nil), aboutJSONPath), http.StatusServiceUnavailable)
}

func TestAboutFormatParam(t *testing.T) {
	h := newHandler(emptyFind, aboutMetadata())
	for _, tt := range []struct {
		target string
		status int
		html   bool
	}{
		{"/about", http.StatusOK, true},
		{"/about?format=", http.StatusOK, true},
		{"/about?format=html", http.StatusOK, true},
		{"/about?format=xml", http.StatusBadRequest, false},
		{"/about?format=json&format=json", http.StatusBadRequest, false},
		{"/about?format=JSON", http.StatusBadRequest, false},
	} {
		t.Run(tt.target, func(t *testing.T) {
			w := get(h, tt.target)
			wantStatus(t, w, tt.status)
			if tt.html && !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
				t.Errorf("Content-Type = %q, want text/html", w.Header().Get("Content-Type"))
			}
		})
	}
}

func TestAboutRejectsPOSTJSON(t *testing.T) {
	h := newHandler(emptyFind, aboutMetadata())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, aboutJSONPath, nil))
	wantStatus(t, w, http.StatusMethodNotAllowed)
	if w.Header().Get("Allow") != "GET" {
		t.Errorf("Allow = %q, want GET", w.Header().Get("Allow"))
	}
}
