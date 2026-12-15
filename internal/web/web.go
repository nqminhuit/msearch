// Package web renders the local hymn search.
package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"msearch/internal/config"
	"msearch/internal/index/snapshot"
	"msearch/internal/search"
)

const (
	maxRawQuery   = 4 << 10
	maxSearches   = 4
	searchTimeout = time.Second
	searchPath    = "/search"

	paramQuery  = "q"
	paramPageno = "pageno"
	paramFormat = "format"
	paramCats   = "categories"
	catImages   = "images"
	catGeneral  = "general"

	hymnCSP    = "default-src 'none'; style-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
	archiveCSP = "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

	formatHTML = "html"
	formatJSON = "json"
)

//go:embed templates/*.html static/style.css
var files embed.FS

var (
	pages    = template.Must(template.ParseFS(files, "templates/*.html"))
	style, _ = files.ReadFile("static/style.css") // The embed directive requires this file.
)

type searchFunc func(context.Context, search.Query) (search.Page, error)

type handler struct {
	find    searchFunc
	meta    snapshot.Metadata
	slots   chan struct{}
	archive *archiveHandler // nil when the archive is disabled
}

// New serves one already-open immutable index, or reports unavailability if
// index is nil. A nil logger disables request logging. The caller owns the index and closes it after the server stops.
func New(index *search.Index, logger *slog.Logger) http.Handler {
	return NewWithArchive(index, Archive{}, logger)
}

// NewWithArchive is New plus the /archive/ routes; see Archive for the disabled and unavailable cases.
func NewWithArchive(index *search.Index, arc Archive, logger *slog.Logger) http.Handler {
	h := newHandler(nil, snapshot.Metadata{})
	if index != nil {
		h = newHandler(index.Search, index.Metadata())
	}
	if arc.Dir != "" {
		h.archive = newArchiveHandler(arc)
	}
	if logger == nil {
		return h
	}
	return logRequests(logger, h)
}

func newHandler(find searchFunc, meta snapshot.Metadata) *handler {
	return &handler{find: find, meta: meta, slots: make(chan struct{}, maxSearches)}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	onArchive := h.archive != nil && isArchivePath(r.URL.Path)
	if onArchive {
		w.Header().Set("Content-Security-Policy", archiveCSP)
	} else {
		w.Header().Set("Content-Security-Policy", hymnCSP)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == searchPath {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "Chỉ hỗ trợ GET và POST.", http.StatusMethodNotAllowed)
			return
		}
	} else if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "Chỉ hỗ trợ GET.", http.StatusMethodNotAllowed)
		return
	}
	if len(r.URL.RawQuery) > maxRawQuery {
		http.Error(w, "Tham số tìm kiếm quá dài.", http.StatusBadRequest)
		return
	}
	if onArchive {
		h.archive.serve(w, r)
		return
	}
	switch r.URL.Path {
	case "/":
		h.serveSearch(w, r)
	case searchPath:
		h.serveSearxng(w, r)
	case "/healthz":
		text(w, "ok\n")
	case "/readyz":
		if h.find == nil {
			http.Error(w, "search index unavailable", http.StatusServiceUnavailable)
			return
		}
		text(w, "ready\n")
	case "/about":
		h.serveAbout(w, r)
	case "/static/style.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(style)
	default:
		http.NotFound(w, r)
	}
}

func (h *handler) serveAbout(w http.ResponseWriter, r *http.Request) {
	format := formatHTML
	if f := r.URL.Query()[paramFormat]; len(f) > 1 {
		http.Error(w, "unsupported format", http.StatusBadRequest)
		return
	} else if len(f) == 1 {
		switch f[0] {
		case "", formatHTML:
		case formatJSON:
			format = formatJSON
		default:
			http.Error(w, "unsupported format", http.StatusBadRequest)
			return
		}
	}
	if format == formatJSON {
		h.serveAboutJSON(w)
		return
	}
	data := aboutView{Ready: h.find != nil, Meta: h.meta}
	if data.Ready {
		for id, origin := range h.meta.SourceOrigins {
			data.Sources = append(data.Sources, aboutSource{ID: id, Origin: origin, Count: h.meta.SourceCounts[id]})
		}
		sort.Slice(data.Sources, func(i, j int) bool { return data.Sources[i].ID < data.Sources[j].ID })
		data.BuiltAt = h.meta.BuiltAt.UTC().Format(time.RFC3339)
	}
	render(w, http.StatusOK, "about", data)
}

// aboutJSON is the /about?format=json body; its field names are a stable contract for sheet-agent.
type aboutJSON struct {
	SchemaVersion        int                 `json:"schema_version"`
	BuilderVersion       string              `json:"builder_version"`
	NormalizationVersion string              `json:"normalization_version"`
	BuiltAt              string              `json:"built_at"`
	ContentID            string              `json:"content_id"`
	DocumentCount        int                 `json:"document_count"`
	SourceCounts         map[string]int      `json:"source_counts"`
	SourceOrigins        map[string]string   `json:"source_origins"`
	SourceAssetHosts     map[string][]string `json:"source_asset_hosts"`
}

func (h *handler) serveAboutJSON(w http.ResponseWriter) {
	if h.find == nil {
		jsonError(w, http.StatusServiceUnavailable, errUnavailable)
		return
	}
	m := h.meta
	body := aboutJSON{
		SchemaVersion:        m.SchemaVersion,
		BuilderVersion:       m.BuilderVersion,
		NormalizationVersion: m.NormalizationVersion,
		BuiltAt:              m.BuiltAt.UTC().Format(time.RFC3339),
		ContentID:            m.ContentID,
		DocumentCount:        m.DocumentCount,
		SourceCounts:         make(map[string]int, len(m.SourceCounts)),
		SourceOrigins:        make(map[string]string, len(m.SourceOrigins)),
		SourceAssetHosts:     make(map[string][]string, len(m.SourceAssetHosts)),
	}
	for k, v := range m.SourceCounts {
		body.SourceCounts[k] = v
	}
	for k, v := range m.SourceOrigins {
		body.SourceOrigins[k] = v
	}
	for k, v := range m.SourceAssetHosts {
		body.SourceAssetHosts[k] = append([]string{}, v...)
	}
	out, err := json.Marshal(body)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, out)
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

type outcome int

const (
	outcomeOK outcome = iota
	outcomeBusy
	outcomeInvalid
	outcomeTimeout
	outcomeFailed
	outcomeCanceled
)

func (h *handler) serveSearch(w http.ResponseWriter, r *http.Request) {
	q, ok := parseQuery(r.URL.RawQuery)
	if !ok {
		render(w, http.StatusBadRequest, "search", searchView{Notice: "Tham số tìm kiếm không hợp lệ. Số trang phải từ 1 đến 50."})
		return
	}
	h.serveHTML(w, r, q)
}

func (h *handler) serveHTML(w http.ResponseWriter, r *http.Request, q search.Query) {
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

	page, out := h.execute(r.Context(), q)
	status := http.StatusOK
	switch out {
	case outcomeCanceled:
		return
	case outcomeBusy:
		view.Notice = "Đang có quá nhiều lượt tìm kiếm. Vui lòng thử lại sau."
		w.Header().Set("Retry-After", "1")
		status = http.StatusServiceUnavailable
	case outcomeInvalid:
		status = http.StatusBadRequest
		view.Notice = "Hãy nhập từ khóa có nghĩa, tối đa 200 ký tự và 12 từ, và chọn trang từ 1 đến 50."
	case outcomeTimeout:
		status = http.StatusGatewayTimeout
		view.Notice = "Tìm kiếm đã hết thời gian chờ. Vui lòng thử lại."
	case outcomeFailed:
		status = http.StatusServiceUnavailable
		view.Notice = "Hiện không thể tìm kiếm. Vui lòng thử lại sau."
	default:
		requestLogFrom(r.Context()).setResults(len(page.Results))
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

// execute takes a search slot without queueing and classifies the result for both HTML and JSON.
func (h *handler) execute(ctx context.Context, q search.Query) (search.Page, outcome) {
	select {
	case h.slots <- struct{}{}:
	default:
		return search.Page{}, outcomeBusy
	}
	page, err := h.runSearch(ctx, q)
	switch {
	case ctx.Err() != nil:
		return search.Page{}, outcomeCanceled
	case errors.Is(err, search.ErrInvalidQuery), errors.Is(err, search.ErrInvalidPage):
		return search.Page{}, outcomeInvalid
	case errors.Is(err, context.DeadlineExceeded):
		return search.Page{}, outcomeTimeout
	case err != nil:
		return search.Page{}, outcomeFailed
	}
	return page, outcomeOK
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
		if len(values) != 1 || !validParam(values[0]) {
			return search.Query{}, false
		}
		s := values[0]
		switch key {
		case "q":
			q.Text = s
		case "source":
			q.Source = s
		case "category":
			q.Category = s
		case "page":
			page, ok := parsePageNumber(s)
			if !ok {
				return search.Query{}, false
			}
			q.Page = page
		}
	}
	return q, true
}

func validParam(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= search.MaxQueryRunes && strings.IndexFunc(s, unicode.IsControl) < 0
}

func parsePageNumber(s string) (int, bool) {
	if strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return 0, false
	}
	page, err := strconv.Atoi(s)
	if err != nil || page < 1 || page > search.MaxPage {
		return 0, false
	}
	return page, true
}

const (
	errBadParams   = "invalid parameters"
	errEmptyQuery  = "missing query"
	errUnavailable = "search index unavailable"
	errBusy        = "too many concurrent searches"
	errTimeout     = "search timed out"
	errFailed      = "search failed"
)

type searxResult struct {
	URL           string    `json:"url"`
	Title         string    `json:"title"`
	Content       string    `json:"content"`
	Engine        string    `json:"engine"`
	Engines       []string  `json:"engines"`
	Score         float64   `json:"score"`
	Category      string    `json:"category"`
	ParsedURL     [6]string `json:"parsed_url"`
	Positions     []int     `json:"positions"`
	PublishedDate *string   `json:"publishedDate"`
	ImgSrc        string    `json:"img_src,omitempty"`
}

type searxResponse struct {
	Query               string        `json:"query"`
	NumberOfResults     int           `json:"number_of_results"`
	Results             []searxResult `json:"results"`
	Answers             []string      `json:"answers"`
	Corrections         []string      `json:"corrections"`
	Infoboxes           []string      `json:"infoboxes"`
	Suggestions         []string      `json:"suggestions"`
	UnresponsiveEngines []string      `json:"unresponsive_engines"`
}

// serveSearxng handles /search for GET and POST, as HTML or SearXNG-style JSON.
func (h *handler) serveSearxng(w http.ResponseWriter, r *http.Request) {
	params, status, msg := searchParams(r)
	if status != 0 {
		http.Error(w, msg, status)
		return
	}
	rl := requestLogFrom(r.Context())
	rl.setParams(first(params[paramQuery]), first(params[paramFormat]), optFirst(params[paramCats]))
	rl.setPageno(loggedPageno(params[paramPageno]))
	format := formatHTML
	if f := params[paramFormat]; len(f) > 1 {
		http.Error(w, "unsupported format", http.StatusBadRequest)
		return
	} else if len(f) == 1 {
		switch f[0] {
		case "", formatHTML:
		case formatJSON:
			format = formatJSON
		default:
			http.Error(w, "unsupported format", http.StatusBadRequest)
			return
		}
	}
	asJSON := format == formatJSON

	q, ok := searxQuery(params)
	if !ok {
		if asJSON {
			jsonError(w, http.StatusBadRequest, errBadParams)
		} else {
			render(w, http.StatusBadRequest, "search", searchView{Notice: "Tham số tìm kiếm không hợp lệ. Số trang phải từ 1 đến 50."})
		}
		return
	}
	if !asJSON {
		h.serveHTML(w, r, q)
		return
	}
	if v := params[paramCats]; len(v) > 1 {
		jsonError(w, http.StatusBadRequest, errBadParams)
		return
	} else if len(v) == 1 {
		q.Assets = parseCategories(v[0])
	}
	if h.find == nil {
		jsonError(w, http.StatusServiceUnavailable, errUnavailable)
		return
	}
	if strings.TrimSpace(q.Text) == "" {
		jsonError(w, http.StatusBadRequest, errEmptyQuery)
		return
	}
	if v := params[paramCats]; len(v) == 1 && strings.TrimSpace(v[0]) != "" && q.Assets == 0 {
		body, err := marshalSearx(q, search.Page{})
		if err != nil {
			jsonError(w, http.StatusServiceUnavailable, errFailed)
			return
		}
		rl.setResults(0)
		writeJSON(w, http.StatusOK, body)
		return
	}
	page, out := h.execute(r.Context(), q)
	switch out {
	case outcomeCanceled:
	case outcomeBusy:
		w.Header().Set("Retry-After", "1")
		jsonError(w, http.StatusServiceUnavailable, errBusy)
	case outcomeInvalid:
		jsonError(w, http.StatusBadRequest, errBadParams)
	case outcomeTimeout:
		jsonError(w, http.StatusGatewayTimeout, errTimeout)
	case outcomeFailed:
		jsonError(w, http.StatusServiceUnavailable, errFailed)
	default:
		body, err := marshalSearx(q, page)
		if err != nil {
			jsonError(w, http.StatusServiceUnavailable, errFailed)
			return
		}
		rl.setResults(len(page.Results))
		writeJSON(w, http.StatusOK, body)
	}
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

func optFirst(v []string) *string {
	if len(v) == 0 {
		return nil
	}
	return &v[0]
}

// loggedPageno returns the effective page for the log, or 0 when absent-but-invalid.
func loggedPageno(v []string) int {
	switch len(v) {
	case 0:
		return 1
	case 1:
		if page, ok := parsePageNumber(v[0]); ok {
			return page
		}
	}
	return 0
}

// searchParams merges body and URL parameters; body values win per key, as in SearXNG.
func searchParams(r *http.Request) (url.Values, int, string) {
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, http.StatusBadRequest, "invalid query string"
	}
	if r.Method != http.MethodPost {
		return params, 0, ""
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRawQuery+1))
	if err != nil {
		return nil, http.StatusBadRequest, "cannot read request body"
	}
	if len(body) > maxRawQuery {
		return nil, http.StatusRequestEntityTooLarge, "request body too large"
	}
	if len(body) == 0 {
		return params, 0, ""
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
		return nil, http.StatusUnsupportedMediaType, "unsupported content type"
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, http.StatusBadRequest, "invalid form body"
	}
	for k, v := range params {
		if _, ok := form[k]; !ok {
			form[k] = v
		}
	}
	return form, 0, ""
}

func searxQuery(params url.Values) (search.Query, bool) {
	q := search.Query{Page: 1}
	if v := params[paramQuery]; len(v) > 1 || (len(v) == 1 && !validParam(v[0])) {
		return search.Query{}, false
	} else if len(v) == 1 {
		q.Text = v[0]
	}
	if v := params[paramPageno]; len(v) > 1 {
		return search.Query{}, false
	} else if len(v) == 1 {
		page, ok := parsePageNumber(v[0])
		if !ok {
			return search.Query{}, false
		}
		q.Page = page
	}
	return q, true
}

// parseCategories maps a comma list of SearXNG categories to asset kinds; unknown names are ignored.
func parseCategories(list string) search.AssetKinds {
	var kinds search.AssetKinds
	for _, name := range strings.Split(list, ",") {
		switch strings.TrimSpace(name) {
		case catImages:
			kinds |= search.AssetImage
		case catGeneral:
			kinds |= search.AssetPDF
		}
	}
	return kinds
}

// assetRow fills the url, content, category and img_src fields of an asset-mode row.
func assetRow(res search.Result) (link, content, category, imgSrc string) {
	snippet := res.SnippetText()
	if res.Asset.Type == config.AssetTypeImage {
		return res.URL, snippet, catImages, res.Asset.URL
	}
	parts := []string{"PDF"}
	label := strings.TrimSpace(res.Asset.Label)
	if strings.EqualFold(label, "PDF") || strings.EqualFold(label, "[PDF]") {
		label = ""
	}
	for _, p := range []string{label, snippet} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	return res.Asset.URL, strings.Join(parts, " · "), catGeneral, ""
}

func marshalSearx(q search.Query, page search.Page) ([]byte, error) {
	resp := searxResponse{
		Query:               q.Text,
		NumberOfResults:     len(page.Results),
		Results:             make([]searxResult, 0, len(page.Results)),
		Answers:             []string{},
		Corrections:         []string{},
		Infoboxes:           []string{},
		Suggestions:         []string{},
		UnresponsiveEngines: []string{},
	}
	for i, res := range page.Results {
		link, content, category, imgSrc := res.URL, res.SnippetText(), catGeneral, ""
		if res.Asset != nil {
			link, content, category, imgSrc = assetRow(res)
		}
		u, err := url.Parse(link)
		if err != nil {
			return nil, err
		}
		pos := (q.Page-1)*search.PageSize + i + 1
		resp.Results = append(resp.Results, searxResult{
			URL:           link,
			Title:         res.Title,
			Content:       content,
			Engine:        res.SourceID,
			Engines:       []string{res.SourceID},
			Score:         1 / float64(pos),
			Category:      category,
			ParsedURL:     [6]string{u.Scheme, u.Host, u.EscapedPath(), "", u.RawQuery, ""},
			Positions:     []int{pos},
			PublishedDate: nil,
			ImgSrc:        imgSrc,
		})
	}
	return json.Marshal(resp)
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	body, _ := json.Marshal(map[string]string{"error": msg})
	writeJSON(w, status, body)
}

func writeJSON(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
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
