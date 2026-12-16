package arcsearch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-sqlite3"

	"msearch/internal/config"
	"msearch/internal/index/snapshot"
)

var (
	ErrInvalidQuery  = errors.New("search: enter a query of at most 500 characters and 32 words")
	ErrInvalidFilter = errors.New("search: invalid collection, source or version filter")
	ErrInvalidPage   = errors.New("search: page must be between 1 and 50")
	ErrSearchFailed  = errors.New("search: the search failed")
	ErrNotFound      = errors.New("search: document not found")
)

var (
	// sourceIDPattern mirrors the archive source ID rule in internal/archive.
	sourceIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	docIDPattern    = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

const (
	readerDriver  = "msearch-archive-snapshot"
	readerRoot    = "/archive/doc/"
	existingChunk = 500

	snippetStart = '\x01'
	snippetEnd   = '\x02'
)

func init() {
	sql.Register(readerDriver, &sqlite3.SQLiteDriver{
		ConnectHook: func(conn *sqlite3.SQLiteConn) error {
			_, err := conn.Exec("PRAGMA mmap_size=0; PRAGMA trusted_schema=OFF", nil)
			return err
		},
	})
}

// Query uses whitespace-separated words that all must match. Collection,
// Source and Version are optional exact filters. Page zero means page one.
type Query struct {
	Text, Collection, Source, Version string
	Page                              int
}

// SnippetPart is a run of snippet text; Match marks query-term highlights.
type SnippetPart struct {
	Text  string `json:"text"`
	Match bool   `json:"match"`
}

// Result holds display fields and a bounded body snippet, never the full text.
type Result struct {
	ID               string        `json:"id"`
	Collection       string        `json:"collection"`
	SourceID         string        `json:"source_id"`
	Version          string        `json:"version"`
	SourceDocumentID string        `json:"source_document_id"`
	CanonicalURL     string        `json:"canonical_url"`
	Title            string        `json:"title"`
	Status           string        `json:"status"`
	License          string        `json:"license"`
	Attribution      string        `json:"attribution"`
	FetchedAt        time.Time     `json:"fetched_at"`
	Snippet          []SnippetPart `json:"snippet"`
	ReaderPath       string        `json:"reader_path"`
}

type Page struct {
	Results []Result `json:"results"`
	Page    int      `json:"page"`
	HasNext bool     `json:"has_next"`
}

// DocRef locates and describes one indexed document for the reader.
type DocRef struct {
	ID, Collection, SourceID, Version, SourceDocumentID, CanonicalURL string
	Title, Language, License, Attribution, Status, ContentHash        string
	FetchedAt                                                         time.Time
}

// Facet counts the documents of one collection, source and version.
type Facet struct {
	Collection, SourceID, Version string
	Count                         int
}

// Index is safe for concurrent reads. Close it after all users are done.
type Index struct {
	db     *sql.DB
	meta   Metadata
	facets []Facet
}

// Open validates snapshot compatibility and runs one search smoke check. The
// file must stay unchanged for the lifetime of the returned Index.
func Open(ctx context.Context, path string) (*Index, error) {
	if path == "" || strings.ContainsRune(path, 0) {
		return nil, errors.New("search: invalid index filename")
	}
	// Resolve links once so pooled connections cannot follow different targets.
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, fmt.Errorf("search: resolve index filename: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("search: inspect index: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("search: index must be a regular file")
	}
	dsn, err := snapshot.FileURI(path, "mode=ro&immutable=1&_query_only=on&_cache_size=-4096")
	if err != nil {
		return nil, fmt.Errorf("search: open index: %w", err)
	}
	db, err := sql.Open(readerDriver, dsn)
	if err != nil {
		return nil, fmt.Errorf("search: open index: %w", err)
	}
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(2)
	i := &Index{db: db}
	if err := i.checkReady(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("search: index not ready: %w", err)
	}
	return i, nil
}

func (i *Index) checkReady(ctx context.Context) error {
	meta, err := readMetadata(ctx, i.db)
	if err != nil {
		return err
	}
	i.meta = meta
	if err := i.loadFacets(ctx); err != nil {
		return err
	}
	total := 0
	for _, f := range i.facets {
		total += f.Count
	}
	if total != meta.DocumentCount {
		return fmt.Errorf("document count %d does not match metadata %d", total, meta.DocumentCount)
	}
	return i.smoke(ctx)
}

// smoke requires the first indexable title word of the first document to find it.
func (i *Index) smoke(ctx context.Context) error {
	rows, err := i.db.QueryContext(ctx, `SELECT seq, title FROM documents ORDER BY seq`)
	if err != nil {
		return fmt.Errorf("read sample title: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var seq int64
		var title string
		if err := rows.Scan(&seq, &title); err != nil {
			return fmt.Errorf("read sample title: %w", err)
		}
		word := firstWord(title)
		if word == "" {
			continue
		}
		var n int
		err := i.db.QueryRowContext(ctx, `SELECT count(*) FROM archive_fts WHERE archive_fts MATCH ? AND rowid = ?`,
			quote(word), seq).Scan(&n)
		if err != nil {
			return fmt.Errorf("sample index query: %w", err)
		}
		if n != 1 {
			return errors.New("sample index query did not find its document")
		}
		return nil
	}
	return rows.Err()
}

// firstWord returns the first run of tokenizer word characters in s.
func firstWord(s string) string {
	start := -1
	for pos, r := range s {
		if isWordRune(r) {
			if start < 0 {
				start = pos
			}
		} else if start >= 0 {
			return s[start:pos]
		}
	}
	if start < 0 {
		return ""
	}
	return s[start:]
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || unicode.Is(unicode.Co, r)
}

func (i *Index) loadFacets(ctx context.Context) error {
	rows, err := i.db.QueryContext(ctx, `SELECT collection, source_id, version, count(*) FROM documents
		GROUP BY collection, source_id, version ORDER BY collection, source_id, version`)
	if err != nil {
		return fmt.Errorf("read facets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var f Facet
		if err := rows.Scan(&f.Collection, &f.SourceID, &f.Version, &f.Count); err != nil {
			return fmt.Errorf("read facets: %w", err)
		}
		i.facets = append(i.facets, f)
	}
	return rows.Err()
}

func (i *Index) Close() error { return i.db.Close() }

// Metadata returns a copy of the metadata validated at open time.
func (i *Index) Metadata() Metadata {
	m := i.meta
	m.SourceCounts = maps.Clone(m.SourceCounts)
	return m
}

// Facets returns the sorted document counts computed at open time.
func (i *Index) Facets() []Facet { return append([]Facet(nil), i.facets...) }

// Document looks up an indexed document by ID; unknown or malformed IDs give ErrNotFound.
func (i *Index) Document(ctx context.Context, id string) (DocRef, error) {
	if !docIDPattern.MatchString(id) {
		return DocRef{}, ErrNotFound
	}
	var d DocRef
	var fetched string
	err := i.db.QueryRowContext(ctx, `SELECT id, collection, source_id, version, source_document_id, canonical_url,
		title, language, license, attribution, status, content_hash, fetched_at FROM documents WHERE id = ?`, id).Scan(
		&d.ID, &d.Collection, &d.SourceID, &d.Version, &d.SourceDocumentID, &d.CanonicalURL,
		&d.Title, &d.Language, &d.License, &d.Attribution, &d.Status, &d.ContentHash, &fetched)
	if errors.Is(err, sql.ErrNoRows) {
		return DocRef{}, ErrNotFound
	}
	if err != nil {
		return DocRef{}, searchFailed(ctx, err)
	}
	if d.FetchedAt, err = time.Parse(time.RFC3339Nano, fetched); err != nil {
		return DocRef{}, searchFailed(ctx, err)
	}
	return d, nil
}

// Existing reports which of ids are indexed documents; malformed ids are absent. It
// is one bounded lookup per chunk, so the reader can resolve links without a query per link.
func (i *Index) Existing(ctx context.Context, ids []string) (map[string]bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	found := make(map[string]bool)
	var valid []string
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if docIDPattern.MatchString(id) && !seen[id] {
			seen[id] = true
			valid = append(valid, id)
		}
	}
	for len(valid) > 0 {
		n := min(len(valid), existingChunk)
		chunk := valid[:n]
		valid = valid[n:]
		rows, err := i.db.QueryContext(ctx, `SELECT id FROM documents WHERE id IN (`+
			strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)`, stringsToAny(chunk)...)
		if err != nil {
			return nil, searchFailed(ctx, err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, searchFailed(ctx, err)
			}
			found[id] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, searchFailed(ctx, err)
		}
	}
	return found, nil
}

// Search finds ranked results using the caller's context. It never passes user
// text to SQLite as FTS syntax.
func (i *Index) Search(ctx context.Context, q Query) (Page, error) {
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	page := q.Page
	if page == 0 {
		page = 1
	}
	if page < 1 || page > MaxPage {
		return Page{}, ErrInvalidPage
	}
	if err := validateFilters(q); err != nil {
		return Page{}, err
	}
	match, err := matchExpression(q.Text)
	if err != nil {
		return Page{}, err
	}
	results, err := i.find(ctx, q, match, PageSize+1, (page-1)*PageSize)
	if err != nil {
		return Page{}, err
	}
	hasNext := len(results) > PageSize && page < MaxPage
	if len(results) > PageSize {
		results = results[:PageSize]
	}
	return Page{Results: results, Page: page, HasNext: hasNext}, nil
}

func validText(s string, maxRunes int) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= maxRunes
}

func validateFilters(q Query) error {
	if (q.Collection != "" && !config.ValidArchiveCollection(q.Collection)) ||
		(q.Source != "" && !sourceIDPattern.MatchString(q.Source)) || !validText(q.Version, MaxFilterRunes) {
		return ErrInvalidFilter
	}
	return nil
}

// matchExpression quotes each word that has a letter or digit as an FTS5
// phrase and ANDs them. Words with none would tokenize to nothing.
func matchExpression(text string) (string, error) {
	if !validText(text, MaxQueryRunes) {
		return "", ErrInvalidQuery
	}
	words := strings.Fields(text)
	if len(words) > MaxQueryWords {
		return "", ErrInvalidQuery
	}
	var phrases []string
	for _, w := range words {
		if strings.IndexFunc(w, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) >= 0 {
			phrases = append(phrases, quote(w))
		}
	}
	if len(phrases) == 0 {
		return "", ErrInvalidQuery
	}
	return strings.Join(phrases, " AND "), nil
}

func quote(word string) string { return `"` + strings.ReplaceAll(word, `"`, `""`) + `"` }

var searchColumns = `d.id, d.collection, d.source_id, d.version, d.source_document_id, d.canonical_url, d.title,
	d.status, d.fetched_at, d.license, d.attribution, snippet(archive_fts, 3, char(1), char(2), '…', ` + fmt.Sprint(SnippetTokens) + `)`

const searchTail = `
	FROM archive_fts JOIN documents AS d ON d.seq = archive_fts.rowid
	WHERE archive_fts MATCH ? AND (? = '' OR d.collection = ?) AND (? = '' OR d.source_id = ?) AND (? = '' OR d.version = ?)
	ORDER BY hits DESC, bm25(archive_fts, 10.0, 5.0, 2.0, 1.0) ASC, d.id ASC
	LIMIT ? OFFSET ?`

func (i *Index) find(ctx context.Context, q Query, match string, limit, offset int) ([]Result, error) {
	hits := "0"
	var args []any
	if syms := symbols(q.Text, MaxQueryWords); len(syms) > 0 {
		hits = `(SELECT count(*) FROM symbols s WHERE s.doc = d.seq AND s.symbol IN (` +
			strings.TrimSuffix(strings.Repeat("?,", len(syms)), ",") + `))`
		args = stringsToAny(syms)
	}
	args = append(args, match, q.Collection, q.Collection, q.Source, q.Source, q.Version, q.Version, limit, offset)
	rows, err := i.db.QueryContext(ctx, `SELECT `+searchColumns+`, `+hits+` AS hits`+searchTail, args...)
	if err != nil {
		return nil, searchFailed(ctx, err)
	}
	defer rows.Close()
	results := make([]Result, 0, limit)
	for rows.Next() {
		var r Result
		var fetched, snippet string
		var hitCount int
		if err := rows.Scan(&r.ID, &r.Collection, &r.SourceID, &r.Version, &r.SourceDocumentID, &r.CanonicalURL,
			&r.Title, &r.Status, &fetched, &r.License, &r.Attribution, &snippet, &hitCount); err != nil {
			return nil, searchFailed(ctx, err)
		}
		if r.FetchedAt, err = time.Parse(time.RFC3339Nano, fetched); err != nil {
			return nil, searchFailed(ctx, err)
		}
		r.Snippet = parseSnippet(snippet)
		r.ReaderPath = readerRoot + r.ID
		results = append(results, r)
	}
	if err := rows.Err(); err != nil {
		return nil, searchFailed(ctx, err)
	}
	return results, nil
}

// searchFailed wraps a database error for callers to log; context errors pass through.
func searchFailed(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrSearchFailed, err)
}

// parseSnippet splits FTS5 snippet output on its match markers, collapses
// whitespace and merges runs. Stray markers only toggle the match state.
func parseSnippet(raw string) []SnippetPart {
	var parts []SnippetPart
	var cur strings.Builder
	match, lastSpace := false, true
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		if n := len(parts); n > 0 && parts[n-1].Match == match {
			parts[n-1].Text += cur.String()
		} else {
			parts = append(parts, SnippetPart{Text: cur.String(), Match: match})
		}
		cur.Reset()
	}
	for _, r := range raw {
		switch {
		case r == snippetStart || r == snippetEnd:
			flush()
			match = r == snippetStart
		case unicode.IsSpace(r):
			if !lastSpace {
				cur.WriteByte(' ')
			}
			lastSpace = true
		default:
			cur.WriteRune(r)
			lastSpace = false
		}
	}
	flush()
	if n := len(parts); n > 0 {
		parts[n-1].Text = strings.TrimSuffix(parts[n-1].Text, " ")
		if parts[n-1].Text == "" {
			parts = parts[:n-1]
		}
	}
	return parts
}
