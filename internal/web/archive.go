package web

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"msearch/internal/archive"
	"msearch/internal/arcread"
	"msearch/internal/arcsearch"
)

const (
	archiveRoot    = "/archive/"
	archiveDocRoot = "/archive/doc/"
	archiveAsset   = "/archive/asset/"
	maxArchive     = 2
	archiveTimeout = 2 * time.Second

	paramCollection = "collection"
	paramSource     = "source"
	paramVersion    = "version"
	paramPage       = "page"

	msgArchiveUnavailable = "Chưa có chỉ mục kho tài liệu hợp lệ. Hãy chạy arcindex và khởi động lại máy chủ."
	msgArchiveBusy        = "Đang có quá nhiều yêu cầu. Vui lòng thử lại sau."
	msgArchiveTimeout     = "Yêu cầu đã hết thời gian chờ. Vui lòng thử lại."
	msgArchiveFailed      = "Hiện không thể đọc kho tài liệu. Vui lòng thử lại sau."
	msgBadParams          = "Tham số tìm kiếm không hợp lệ. Số trang phải từ 1 đến 50."
	msgDocNotFound        = "Không tìm thấy tài liệu."
	msgDocMissingFile     = "Tài liệu có trong chỉ mục nhưng không còn trong kho. Hãy chạy lại arcindex."
	msgDocUpdating        = "Tài liệu đang được cập nhật. Vui lòng thử lại sau."
	msgAssetNotFound      = "Không tìm thấy tệp."
)

// Archive is the optional offline archive. A zero Dir disables it; a Dir
// with a nil Index serves 503 on every archive route.
type Archive struct {
	Dir   string
	Index *arcsearch.Index
}

// archiveHandler holds function fields so tests can fake the index. A nil
// search means the index is unavailable.
type archiveHandler struct {
	search   func(context.Context, arcsearch.Query) (arcsearch.Page, error)
	document func(context.Context, string) (arcsearch.DocRef, error)
	existing func(context.Context, []string) (map[string]bool, error)
	facets   []arcsearch.Facet
	meta     arcsearch.Metadata
	dir      string
	slots    chan struct{}
}

func newArchiveHandler(a Archive) *archiveHandler {
	h := &archiveHandler{dir: a.Dir, slots: make(chan struct{}, maxArchive)}
	if a.Index != nil {
		h.search, h.document, h.existing = a.Index.Search, a.Index.Document, a.Index.Existing
		h.facets, h.meta = a.Index.Facets(), a.Index.Metadata()
	}
	return h
}

func isArchivePath(p string) bool { return p == "/archive" || strings.HasPrefix(p, archiveRoot) }

func (a *archiveHandler) serve(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/archive" {
		target := archiveRoot
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}
	if a.search == nil {
		if strings.HasPrefix(p, archiveAsset) {
			http.Error(w, msgArchiveUnavailable, http.StatusServiceUnavailable)
			return
		}
		renderArchiveMessage(w, http.StatusServiceUnavailable, msgArchiveUnavailable)
		return
	}
	switch {
	case p == archiveRoot:
		a.serveSearch(w, r)
	case strings.HasPrefix(p, archiveDocRoot):
		a.serveDoc(w, r, strings.TrimPrefix(p, archiveDocRoot))
	case strings.HasPrefix(p, archiveAsset):
		a.serveAsset(w, r, strings.TrimPrefix(p, archiveAsset))
	default:
		http.NotFound(w, r)
	}
}

func (a *archiveHandler) acquire() bool {
	select {
	case a.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (a *archiveHandler) release() { <-a.slots }

// classifyArchive maps an error from a deadline-bound call to an outcome.
func classifyArchive(parent context.Context, err error) outcome {
	switch {
	case parent.Err() != nil:
		return outcomeCanceled
	case errors.Is(err, arcsearch.ErrInvalidQuery), errors.Is(err, arcsearch.ErrInvalidPage), errors.Is(err, arcsearch.ErrInvalidFilter):
		return outcomeInvalid
	case errors.Is(err, context.DeadlineExceeded):
		return outcomeTimeout
	default:
		return outcomeFailed
	}
}

type archiveSearchView struct {
	Query         arcsearch.Query
	Page          arcsearch.Page
	Searched      bool
	Notice        string
	Prev, Next    string
	Selects       []archiveSelect
	DocumentCount int
	BuiltAt       string
}

type archiveSelect struct {
	Name, Label string
	Options     []archiveOption
}

type archiveOption struct {
	Value    string
	Selected bool
}

func (a *archiveHandler) serveSearch(w http.ResponseWriter, r *http.Request) {
	q, ok := parseArchiveQuery(r.URL.RawQuery)
	view := a.searchView(q)
	if !ok {
		view.Notice = msgBadParams
		render(w, http.StatusBadRequest, "archive-search", view)
		return
	}
	if strings.TrimSpace(q.Text) == "" {
		render(w, http.StatusOK, "archive-search", view)
		return
	}
	if !a.acquire() {
		w.Header().Set("Retry-After", "1")
		view.Notice = msgArchiveBusy
		render(w, http.StatusServiceUnavailable, "archive-search", view)
		return
	}
	defer a.release()
	ctx, cancel := context.WithTimeout(r.Context(), archiveTimeout)
	defer cancel()
	page, err := a.search(ctx, q)
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	status := http.StatusOK
	if err != nil {
		switch classifyArchive(r.Context(), err) {
		case outcomeCanceled:
			return
		case outcomeInvalid:
			status = http.StatusBadRequest
			view.Notice = "Hãy nhập từ khóa, tối đa 500 ký tự và 32 từ, và chọn trang từ 1 đến 50."
			if errors.Is(err, arcsearch.ErrInvalidFilter) {
				view.Notice = "Bộ lọc không hợp lệ."
			}
		case outcomeTimeout:
			status = http.StatusGatewayTimeout
			view.Notice = "Tìm kiếm đã hết thời gian chờ. Vui lòng thử lại."
		default:
			status = http.StatusServiceUnavailable
			view.Notice = "Hiện không thể tìm kiếm. Vui lòng thử lại sau."
		}
		render(w, status, "archive-search", view)
		return
	}
	view.Page, view.Searched = page, true
	if page.Page > 1 {
		view.Prev = archivePageURL(q, page.Page-1)
	}
	if page.HasNext {
		view.Next = archivePageURL(q, page.Page+1)
	}
	render(w, status, "archive-search", view)
}

func (a *archiveHandler) searchView(q arcsearch.Query) archiveSearchView {
	v := archiveSearchView{Query: q, DocumentCount: a.meta.DocumentCount}
	if !a.meta.BuiltAt.IsZero() {
		v.BuiltAt = a.meta.BuiltAt.UTC().Format("2006-01-02 15:04")
	}
	var cols, srcs, vers []string
	for _, f := range a.facets {
		cols, srcs, vers = append(cols, f.Collection), append(srcs, f.SourceID), append(vers, f.Version)
	}
	v.Selects = []archiveSelect{
		{paramCollection, "Bộ sưu tập", options(cols, q.Collection)},
		{paramSource, "Nguồn", options(srcs, q.Source)},
		{paramVersion, "Phiên bản", options(vers, q.Version)},
	}
	return v
}

// options returns the sorted distinct non-empty values, keeping a selected value that is not in the list.
func options(values []string, selected string) []archiveOption {
	set := map[string]bool{}
	for _, s := range values {
		if s != "" {
			set[s] = true
		}
	}
	if selected != "" {
		set[selected] = true
	}
	out := make([]archiveOption, 0, len(set))
	for s := range set {
		out = append(out, archiveOption{Value: s, Selected: s == selected})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	return out
}

// parseArchiveQuery reads q, collection, source, version and page; each may appear at most once.
func parseArchiveQuery(raw string) (arcsearch.Query, bool) {
	v, err := url.ParseQuery(raw)
	q := arcsearch.Query{Page: 1}
	if err != nil {
		return q, false
	}
	ok := true
	get := func(key string, maxRunes int) string {
		values := v[key]
		if len(values) == 0 {
			return ""
		}
		if len(values) != 1 || !validParamMax(values[0], maxRunes) {
			ok = false
			return ""
		}
		return values[0]
	}
	q.Text = get(paramQuery, arcsearch.MaxQueryRunes)
	q.Collection = get(paramCollection, arcsearch.MaxFilterRunes)
	q.Source = get(paramSource, arcsearch.MaxFilterRunes)
	q.Version = get(paramVersion, arcsearch.MaxFilterRunes)
	if p := get(paramPage, arcsearch.MaxQueryRunes); p != "" {
		page, valid := parsePageNumber(p)
		ok = ok && valid
		if valid {
			q.Page = page
		}
	}
	return q, ok
}

func archivePageURL(q arcsearch.Query, page int) string {
	v := url.Values{paramQuery: {q.Text}, paramPage: {strconv.Itoa(page)}}
	for k, s := range map[string]string{paramCollection: q.Collection, paramSource: q.Source, paramVersion: q.Version} {
		if s != "" {
			v.Set(k, s)
		}
	}
	return archiveRoot + "?" + v.Encode()
}

type archiveDocView struct {
	Meta       archive.Metadata
	Body       template.HTML
	Partial    bool
	Archived   string
	ArchivedAt string
	Updated    string
	UpdatedAt  string
	Original   string // external link, only http or https
	SourceFile string // local source document, shown as text
}

func (a *archiveHandler) serveDoc(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" || strings.Contains(id, "/") {
		renderArchiveMessage(w, http.StatusNotFound, msgDocNotFound)
		return
	}
	if !a.acquire() {
		w.Header().Set("Retry-After", "1")
		renderArchiveMessage(w, http.StatusServiceUnavailable, msgArchiveBusy)
		return
	}
	defer a.release()
	ctx, cancel := context.WithTimeout(r.Context(), archiveTimeout)
	defer cancel()

	ref, err := a.document(ctx, id)
	if errors.Is(err, arcsearch.ErrNotFound) {
		renderArchiveMessage(w, http.StatusNotFound, msgDocNotFound)
		return
	}
	if a.docFailed(ctx, w, r, err) {
		return
	}
	meta, content, err := archive.ReadDocument(a.dir, ref.Collection, ref.SourceID, ref.ID)
	switch {
	case errors.Is(err, archive.ErrNotFound):
		renderArchiveMessage(w, http.StatusNotFound, msgDocMissingFile)
		return
	case errors.Is(err, archive.ErrInconsistent):
		// A writer may be replacing the document; the client can retry.
		w.Header().Set("Retry-After", "1")
		renderArchiveMessage(w, http.StatusServiceUnavailable, msgDocUpdating)
		return
	}
	if a.docFailed(ctx, w, r, err) {
		return
	}
	body, err := arcread.Rewrite(ctx, content, arcread.Doc{
		Collection: meta.Collection, SourceID: meta.SourceID, Version: meta.Version,
		SourceDocumentID: meta.SourceDocumentID, CanonicalURL: meta.CanonicalURL,
	}, a.existing)
	if a.docFailed(ctx, w, r, err) {
		return
	}
	view := archiveDocView{
		Meta: meta, Partial: meta.Status == archive.StatusPartial,
		// Safe as raw HTML: sanitized at import, hash-checked by ReadDocument,
		// link/image-rewritten by arcread, and the CSP has no script-src.
		Body:       template.HTML(body),
		Archived:   meta.FetchedAt.UTC().Format(time.DateOnly),
		ArchivedAt: meta.FetchedAt.UTC().Format(time.RFC3339),
		SourceFile: meta.SourceDocumentID,
	}
	if meta.UpdatedAt != nil {
		view.Updated, view.UpdatedAt = meta.UpdatedAt.UTC().Format(time.DateOnly), meta.UpdatedAt.UTC().Format(time.RFC3339)
	}
	if u, err := url.Parse(meta.CanonicalURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		view.Original = u.String()
	}
	render(w, http.StatusOK, "archive-doc", view)
}

// docFailed writes the response for a non-nil err (or an expired deadline) and reports whether it did.
func (a *archiveHandler) docFailed(ctx context.Context, w http.ResponseWriter, r *http.Request, err error) bool {
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil {
		return false
	}
	switch classifyArchive(r.Context(), err) {
	case outcomeCanceled:
	case outcomeTimeout:
		renderArchiveMessage(w, http.StatusGatewayTimeout, msgArchiveTimeout)
	default:
		renderArchiveMessage(w, http.StatusServiceUnavailable, msgArchiveFailed)
	}
	return true
}

func (a *archiveHandler) serveAsset(w http.ResponseWriter, r *http.Request, sha string) {
	p, contentType, err := archive.AssetFile(a.dir, sha)
	if errors.Is(err, archive.ErrNotFound) {
		http.Error(w, msgAssetNotFound, http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, msgArchiveFailed, http.StatusServiceUnavailable)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.Error(w, msgAssetNotFound, http.StatusNotFound)
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		http.Error(w, msgAssetNotFound, http.StatusNotFound)
		return
	}
	// The type is set here so ServeContent never sniffs; assets are content-addressed.
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", time.Time{}, f)
}

func renderArchiveMessage(w http.ResponseWriter, status int, msg string) {
	render(w, status, "archive-message", msg)
}

func validParamMax(s string, maxRunes int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= maxRunes && strings.IndexFunc(s, unicode.IsControl) < 0
}
