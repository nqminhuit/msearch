// Package web renders the local hymn search.
package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"msearch/internal/index/snapshot"
	"msearch/internal/search"
)

const (
	maxRawQuery   = 4 << 10
	maxSearches   = 4
	searchTimeout = time.Second
)

//go:embed templates/*.html static/style.css
var files embed.FS

var (
	pages    = template.Must(template.ParseFS(files, "templates/*.html"))
	style, _ = files.ReadFile("static/style.css") // The embed directive requires this file.
)

type searchFunc func(context.Context, search.Query) (search.Page, error)

type handler struct {
	find  searchFunc
	meta  snapshot.Metadata
	slots chan struct{}
}

// New serves one already-open immutable index, or reports unavailability if
// index is nil. The caller owns the index and closes it after the server stops.
func New(index *search.Index) http.Handler {
	if index == nil {
		return newHandler(nil, snapshot.Metadata{})
	}
	return newHandler(index.Search, index.Metadata())
}

func newHandler(find searchFunc, meta snapshot.Metadata) *handler {
	return &handler{find: find, meta: meta, slots: make(chan struct{}, maxSearches)}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "Chỉ hỗ trợ GET.", http.StatusMethodNotAllowed)
		return
	}
	if len(r.URL.RawQuery) > maxRawQuery {
		http.Error(w, "Tham số tìm kiếm quá dài.", http.StatusBadRequest)
		return
	}
	switch r.URL.Path {
	case "/":
		h.serveSearch(w, r)
	case "/healthz":
		text(w, "ok\n")
	case "/readyz":
		if h.find == nil {
			http.Error(w, "search index unavailable", http.StatusServiceUnavailable)
			return
		}
		text(w, "ready\n")
	case "/about":
		data := aboutView{Ready: h.find != nil, Meta: h.meta}
		if data.Ready {
			for id, origin := range h.meta.SourceOrigins {
				data.Sources = append(data.Sources, aboutSource{ID: id, Origin: origin, Count: h.meta.SourceCounts[id]})
			}
			sort.Slice(data.Sources, func(i, j int) bool { return data.Sources[i].ID < data.Sources[j].ID })
			data.BuiltAt = h.meta.BuiltAt.UTC().Format(time.RFC3339)
		}
		render(w, http.StatusOK, "about", data)
	case "/static/style.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(style)
	default:
		http.NotFound(w, r)
	}
}

func text(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(body))
}

type searchView struct {
	Query      search.Query
	Page       search.Page
	Searched   bool
	Notice     string
	Prev, Next string
}

type aboutView struct {
	Ready   bool
	Meta    snapshot.Metadata
	BuiltAt string
	Sources []aboutSource
}

type aboutSource struct {
	ID, Origin string
	Count      int
}

func (h *handler) serveSearch(w http.ResponseWriter, r *http.Request) {
	q, ok := parseQuery(r.URL.RawQuery)
	if !ok {
		render(w, http.StatusBadRequest, "search", searchView{Notice: "Tham số tìm kiếm không hợp lệ. Số trang phải từ 1 đến 50."})
		return
	}
	view := searchView{Query: q}
	if h.find == nil {
		view.Notice = "Chưa có chỉ mục tìm kiếm hợp lệ. Hãy tạo chỉ mục và khởi động lại máy chủ."
		render(w, http.StatusServiceUnavailable, "search", view)
		return
	}
	if strings.TrimSpace(q.Text) == "" {
		render(w, http.StatusOK, "search", view)
		return
	}

	select {
	case h.slots <- struct{}{}:
	default:
		view.Notice = "Đang có quá nhiều lượt tìm kiếm. Vui lòng thử lại sau."
		w.Header().Set("Retry-After", "1")
		render(w, http.StatusServiceUnavailable, "search", view)
		return
	}
	page, err := h.runSearch(r.Context(), q)
	if r.Context().Err() != nil {
		return
	}
	status := http.StatusOK
	switch {
	case errors.Is(err, search.ErrInvalidQuery), errors.Is(err, search.ErrInvalidPage):
		status = http.StatusBadRequest
		view.Notice = "Hãy nhập từ khóa có nghĩa, tối đa 200 ký tự và 12 từ, và chọn trang từ 1 đến 50."
	case errors.Is(err, context.DeadlineExceeded):
		status = http.StatusGatewayTimeout
		view.Notice = "Tìm kiếm đã hết thời gian chờ. Vui lòng thử lại."
	case err != nil:
		status = http.StatusServiceUnavailable
		view.Notice = "Hiện không thể tìm kiếm. Vui lòng thử lại sau."
	default:
		view.Page = page
		view.Searched = true
		if page.Page > 1 {
			view.Prev = pageURL(q, page.Page-1)
		}
		if page.HasNext {
			view.Next = pageURL(q, page.Page+1)
		}
	}
	render(w, status, "search", view)
}

// The deadline is applied before entering the reader, including time spent
// waiting for a SQLite connection. There is no search queue or detached work.
func (h *handler) runSearch(parent context.Context, q search.Query) (search.Page, error) {
	defer func() { <-h.slots }()
	ctx, cancel := context.WithTimeout(parent, searchTimeout)
	defer cancel()
	p, err := h.find(ctx, q)
	if ctx.Err() != nil {
		return search.Page{}, ctx.Err()
	}
	return p, err
}

func parseQuery(raw string) (search.Query, bool) {
	v, err := url.ParseQuery(raw)
	if err != nil {
		return search.Query{}, false
	}
	q := search.Query{Page: 1}
	for _, key := range []string{"q", "source", "category", "page"} {
		values := v[key]
		if len(values) == 0 {
			continue
		}
		if len(values) != 1 {
			return search.Query{}, false
		}
		s := values[0]
		if !utf8.ValidString(s) || utf8.RuneCountInString(s) > search.MaxQueryRunes || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return search.Query{}, false
		}
		switch key {
		case "q":
			q.Text = s
		case "source":
			q.Source = s
		case "category":
			q.Category = s
		case "page":
			if strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
				return search.Query{}, false
			}
			page, err := strconv.Atoi(s)
			if err != nil || page < 1 || page > search.MaxPage {
				return search.Query{}, false
			}
			q.Page = page
		}
	}
	return q, true
}

func pageURL(q search.Query, page int) string {
	v := url.Values{"q": {q.Text}, "page": {strconv.Itoa(page)}}
	if q.Source != "" {
		v.Set("source", q.Source)
	}
	if q.Category != "" {
		v.Set("category", q.Category)
	}
	return "/?" + v.Encode()
}

func render(w http.ResponseWriter, status int, name string, data any) {
	var body bytes.Buffer
	if err := pages.ExecuteTemplate(&body, name, data); err != nil {
		http.Error(w, "Không thể hiển thị trang.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body.Bytes())
}
