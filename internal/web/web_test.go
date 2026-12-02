package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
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
	h := New(nil)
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

func fixtureHandler(t *testing.T, extra func(sourceID, origin string) state.Hymn) (*search.Index, http.Handler) {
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
	if extra != nil {
		hymns = append(hymns, extra(src.ID, src.Origin))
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
	return reader, New(reader)
}

func TestFixtureToIndexToWeb(t *testing.T) {
	reader, h := fixtureHandler(t, nil)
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
