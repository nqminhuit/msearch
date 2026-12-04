// Package search reads immutable hymn index snapshots. It does not fetch source
// pages or open the crawler database.
package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-sqlite3"

	"msearch/internal/index/snapshot"
	"msearch/internal/normalize"
)

const (
	MaxQueryRunes  = 200
	MaxQueryTokens = 12
	PageSize       = 20
	MaxPage        = 50
)

var (
	ErrInvalidQuery = errors.New("search: enter a query of at most 200 characters and 12 words")
	ErrInvalidPage  = errors.New("search: page must be between 1 and 50")
)

// Query uses whitespace-separated normalized tokens that all must match.
// Source and Category are optional, exact filters. Page zero means page one.
type Query struct {
	Text     string
	Source   string
	Category string
	Page     int
}

type Asset struct {
	URL   string `json:"url"`
	Label string `json:"label"`
	Type  string `json:"type"`
}

// SnippetTokens bounds the lyric excerpt shown per result.
const SnippetTokens = 24

// SnippetPart is a run of snippet text; Match marks query-term highlights.
type SnippetPart struct {
	Text  string `json:"text"`
	Match bool   `json:"match"`
}

// Result holds display strings, a bounded lyric snippet and validated source
// links, but not full lyrics.
type Result struct {
	ID              int64         `json:"id"`
	URLID           int64         `json:"url_id"`
	SourceID        string        `json:"source_id"`
	URL             string        `json:"url"`
	Domain          string        `json:"domain"`
	Title           string        `json:"title"`
	AlternateTitles string        `json:"alternate_titles"`
	Composer        string        `json:"composer"`
	Lyricist        string        `json:"lyricist"`
	OpeningLine     string        `json:"opening_line"`
	Language        string        `json:"language"`
	Categories      []string      `json:"categories"`
	Assets          []Asset       `json:"assets"`
	Snippet         []SnippetPart `json:"snippet"`
}

// SnippetText returns the snippet as plain text without highlight markers.
func (r Result) SnippetText() string {
	var b strings.Builder
	for _, p := range r.Snippet {
		b.WriteString(p.Text)
	}
	return b.String()
}

type Page struct {
	Results []Result `json:"results"`
	Page    int      `json:"page"`
	HasNext bool     `json:"has_next"`
}

// Index is safe for concurrent reads. Close it after all users are done.
type Index struct {
	db   *sql.DB
	meta snapshot.Metadata
}

const readerDriver = "msearch-snapshot"

func init() {
	sql.Register(readerDriver, &sqlite3.SQLiteDriver{
		ConnectHook: func(conn *sqlite3.SQLiteConn) error {
			_, err := conn.Exec("PRAGMA mmap_size=0; PRAGMA trusted_schema=OFF", nil)
			return err
		},
	})
}

// Open validates snapshot compatibility and performs a single search smoke
// check. The file must remain unchanged for the lifetime of the returned Index.
func Open(ctx context.Context, path string) (*Index, error) {
	if path == "" || strings.ContainsRune(path, 0) {
		return nil, errors.New("search: invalid index filename")
	}
	// Resolve links once so different pooled connections cannot follow different
	// targets. The resolved file itself must be an immutable versioned snapshot.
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
	db, err := openDatabase(path)
	if err != nil {
		return nil, fmt.Errorf("search: open index: %w", err)
	}
	i := &Index{db: db}
	if err := i.checkReady(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("search: index not ready: %w", err)
	}
	return i, nil
}

func openDatabase(path string) (*sql.DB, error) {
	dsn, err := snapshot.FileURI(path, "mode=ro&immutable=1&_query_only=on&_cache_size=-4096")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open(readerDriver, dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(2)
	return db, nil
}

func (i *Index) checkReady(ctx context.Context) error {
	meta, err := snapshot.ReadMetadata(ctx, i.db)
	if err != nil {
		return err
	}
	i.meta = meta
	var title string
	if err := i.db.QueryRowContext(ctx, `SELECT title_search FROM documents ORDER BY id LIMIT 1`).Scan(&title); err != nil {
		return fmt.Errorf("read sample title: %w", err)
	}
	// Sample from content rather than hardcoding a fixture-specific title.
	token, _, _ := strings.Cut(title, " ")
	if token == "" || normalize.Text(token) != token {
		return errors.New("invalid indexed title")
	}
	results, err := i.find(ctx, matchExpression([]string{token}), "", "", 1, 0)
	if err != nil {
		return err
	}
	if len(results) == 0 {
		return errors.New("sample index query returned no documents")
	}
	return nil
}

func (i *Index) Close() error { return i.db.Close() }

// Metadata returns a copy of the metadata validated at open time.
func (i *Index) Metadata() snapshot.Metadata {
	m := i.meta
	m.SourceCounts = maps.Clone(m.SourceCounts)
	m.SourceOrigins = maps.Clone(m.SourceOrigins)
	return m
}

// Search finds ranked results using the caller's context, including while
// waiting for a pooled connection. It never passes user FTS syntax to SQLite.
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
	if !boundedText(q.Text) || !boundedText(q.Source) || !boundedText(q.Category) {
		return Page{}, ErrInvalidQuery
	}
	normalized := normalize.Text(q.Text)
	if normalized == "" {
		return Page{}, ErrInvalidQuery
	}
	tokens := strings.Split(normalized, " ")
	if len(tokens) > MaxQueryTokens {
		return Page{}, ErrInvalidQuery
	}
	results, err := i.find(ctx, matchExpression(tokens), q.Source, q.Category, PageSize+1, (page-1)*PageSize)
	if err != nil {
		return Page{}, err
	}
	hasNext := len(results) > PageSize && page < MaxPage
	if len(results) > PageSize {
		results = results[:PageSize]
	}
	return Page{Results: results, Page: page, HasNext: hasNext}, nil
}

func boundedText(text string) bool {
	return len(text) <= MaxQueryRunes*utf8.UTFMax && utf8.ValidString(text) &&
		utf8.RuneCountInString(text) <= MaxQueryRunes && !strings.ContainsRune(text, 0)
}

func matchExpression(tokens []string) string {
	var expr strings.Builder
	for n, token := range tokens {
		if n > 0 {
			expr.WriteString(" AND ")
		}
		expr.WriteByte('"')
		expr.WriteString(strings.ReplaceAll(token, `"`, `""`))
		expr.WriteByte('"')
	}
	return expr.String()
}

const (
	snippetStart = '\x01'
	snippetEnd   = '\x02'
)

var searchSQL = `
	SELECT d.id, d.url_id, d.source_id, d.url, d.title, d.alternate_titles,
		d.composer, d.lyricist, d.opening_line, d.language, d.categories_json, d.assets_json,
		snippet(hymn_fts, 4, char(1), char(2), '…', ` + fmt.Sprint(SnippetTokens) + `)
	FROM hymn_fts JOIN documents AS d ON d.id = hymn_fts.rowid
	WHERE hymn_fts MATCH ?
		AND (? = '' OR d.source_id = ?)
		AND (? = '' OR EXISTS (SELECT 1 FROM json_each(d.categories_json) WHERE value = ?))
	ORDER BY bm25(hymn_fts, 10.0, 8.0, 5.0, 4.0, 1.0) ASC, d.id ASC
	LIMIT ? OFFSET ?`

func (i *Index) find(ctx context.Context, match, source, category string, limit, offset int) ([]Result, error) {
	rows, err := i.db.QueryContext(ctx, searchSQL, match, source, source, category, category, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("search: query index: %w", err)
	}
	defer rows.Close()
	results := make([]Result, 0, limit)
	for rows.Next() {
		var r Result
		var categories, assets, snippet string
		if err := rows.Scan(&r.ID, &r.URLID, &r.SourceID, &r.URL, &r.Title, &r.AlternateTitles,
			&r.Composer, &r.Lyricist, &r.OpeningLine, &r.Language, &categories, &assets, &snippet); err != nil {
			return nil, fmt.Errorf("search: read result: %w", err)
		}
		if err := json.Unmarshal([]byte(categories), &r.Categories); err != nil {
			return nil, fmt.Errorf("search: decode categories: %w", err)
		}
		if err := json.Unmarshal([]byte(assets), &r.Assets); err != nil {
			return nil, fmt.Errorf("search: decode assets: %w", err)
		}
		origin, ok := i.meta.SourceOrigins[r.SourceID]
		if !ok || strings.ContainsRune(r.URL, '#') || !snapshot.SameOriginLink(r.URL, origin) {
			return nil, errors.New("search: invalid result source")
		}
		for _, asset := range r.Assets {
			if !snapshot.AllowedAssetLink(asset.URL, origin, i.meta.SourceAssetHosts[r.SourceID]) {
				return nil, errors.New("search: invalid result asset URL")
			}
		}
		u, err := url.Parse(r.URL)
		if err != nil {
			return nil, errors.New("search: invalid result source")
		}
		r.Domain = u.Hostname()
		r.Snippet = parseSnippet(snippet)
		results = append(results, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search: read results: %w", err)
	}
	return results, nil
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
			// lastSpace starts true, which also drops leading space.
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
