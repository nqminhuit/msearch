package state

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"msearch/internal/config"
	"msearch/internal/index/snapshot"
)

// Source is the configuration persisted for a source. ID is a stable
// caller-assigned key; ConfigHash is a nonblank, caller-computed fingerprint.
// Origin must be an HTTP(S) scheme and authority without a path or credentials.
// LyricMode is immutable for a source ID. For legacy Go callers only, an empty
// mode selects synthetic; any other source must pass its mode on every upsert.
// Synthetic and text sources keep lyrics; metadata-only sources drop them.
type Source struct {
	ID         string
	Origin     string
	Enabled    bool
	ConfigHash string
	LyricMode  config.LyricMode
	// AssetHosts are extra HTTPS origins the source's asset links may use.
	AssetHosts []string
}

// UpsertSource inserts or updates source configuration without changing its
// scheduling fields or stored hymns. Disabling a source hides it from reads.
// Mode changes require a new state database and snapshot.
func (s *Store) UpsertSource(ctx context.Context, src Source) error {
	if src.LyricMode == "" {
		src.LyricMode = config.LyricModeSynthetic
	}
	if !src.LyricMode.Valid() {
		return errors.New("state: invalid source lyric mode")
	}
	if !nonblankText(src.ID) || !nonblankText(src.ConfigHash) {
		return errors.New("state: source ID and config hash must be nonblank text")
	}
	u, err := webURL(src.Origin)
	if err != nil || u.Path != "" || strings.ContainsAny(src.Origin, "?#") {
		return errors.New("state: source origin must be an HTTP(S) origin with no path, credentials, query or fragment")
	}
	if len(src.AssetHosts) > config.MaxAssetHosts {
		return errors.New("state: too many asset hosts")
	}
	for _, h := range src.AssetHosts {
		if !config.ValidAssetHost(h) {
			return fmt.Errorf("state: invalid asset host %q: want an https://host[:port] origin", h)
		}
	}
	hosts, err := json.Marshal(append([]string{}, src.AssetHosts...))
	if err != nil {
		return fmt.Errorf("state: encode asset hosts: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO sources (id, origin, enabled, config_hash, lyric_mode, asset_hosts_json) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET origin = excluded.origin, enabled = excluded.enabled,
			config_hash = excluded.config_hash, lyric_mode = excluded.lyric_mode,
			asset_hosts_json = excluded.asset_hosts_json`,
		src.ID, src.Origin, src.Enabled, src.ConfigHash, src.LyricMode, string(hosts))
	if err != nil {
		return fmt.Errorf("state: upsert source: %w", err)
	}
	return nil
}

// Asset is a display link, not a fetch instruction. URL is an absolute HTTP(S)
// URL without credentials, Type is nonblank, and Label may be empty.
type Asset struct {
	URL   string `json:"url"`
	Label string `json:"label"`
	Type  string `json:"type"`
}

// Hymn is a successful extraction. The caller must canonicalize the page URL
// (without a fragment), validate its provenance, and include lyrics only when
// permitted. Failed or partial extractions must not be submitted. ParserVersion
// identifies the caller's extraction rules and must be nonblank.
type Hymn struct {
	SourceID        string
	URL             string
	Title           string
	AlternateTitles string
	Composer        string
	Lyricist        string
	OpeningLine     string
	Lyrics          string
	Categories      []string
	Assets          []Asset
	Language        string // Empty defaults to "vi".
	ParserVersion   string
}

// ActiveHymn is a persisted hymn with its source provenance. IDs are assigned
// by SQLite and remain stable across upserts of the same page. ContentHash is
// the hex SHA-256 of a versioned JSON encoding of the display data (including
// category and asset order), not the HTML, parser version, or search-normalized
// text. ExtractedAt is when this content/parser combination was stored;
// UpdatedAt advances only for display changes. Both are UTC Unix seconds.
type ActiveHymn struct {
	Hymn
	ID          int64
	URLID       int64
	Origin      string
	AssetHosts  []string // the source's asset host allowlist; empty for legacy state
	LyricMode   config.LyricMode
	ContentHash string
	ExtractedAt int64
	UpdatedAt   int64
}

// UpsertHymn atomically stores a hymn and its URL. Exact URL text is the unique
// page key; this operation cannot transfer it to another source or convert a
// non-hymn URL. A successful import makes the page active unless it was already
// explicitly blocked or disabled. Metadata-only sources drop opening lines,
// lyrics and assets before validation, hashing or writing. No HTTP metadata is
// changed.
func (s *Store) UpsertHymn(ctx context.Context, h Hymn) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: begin hymn transaction: %w", err)
	}
	defer tx.Rollback()
	if _, err := upsertHymn(ctx, tx, h, time.Now().Unix()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: commit hymn: %w", err)
	}
	return nil
}

func upsertHymn(ctx context.Context, tx *sql.Tx, h Hymn, now int64) (int64, error) {
	var mode config.LyricMode
	var origin, hostsJSON string
	err := tx.QueryRowContext(ctx, `SELECT lyric_mode, origin, asset_hosts_json FROM sources WHERE id = ?`, h.SourceID).
		Scan(&mode, &origin, &hostsJSON)
	if err != nil {
		return 0, fmt.Errorf("state: read hymn source policy: %w", err)
	}
	var hosts []string
	if err := json.Unmarshal([]byte(hostsJSON), &hosts); err != nil {
		return 0, fmt.Errorf("state: decode source asset hosts: %w", err)
	}
	switch mode {
	case config.LyricModeMetadataOnly:
		h.OpeningLine, h.Lyrics, h.Assets = "", "", nil
	case config.LyricModeSynthetic, config.LyricModeText:
	default:
		return 0, errors.New("state: invalid stored source lyric mode")
	}
	if h.Language == "" {
		h.Language = "vi"
	}
	if err := h.validate(); err != nil {
		return 0, err
	}
	for i, asset := range h.Assets {
		if !snapshot.AllowedAssetLink(asset.URL, origin, hosts) {
			return 0, fmt.Errorf("state: hymn asset %d is not on the source origin or its asset hosts", i)
		}
	}
	categories, assets, hash, err := encodeContent(h)
	if err != nil {
		return 0, fmt.Errorf("state: encode hymn content: %w", err)
	}
	var urlID int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO urls (source_id, url, kind, discovered_at, next_fetch_at, content_hash, status)
		VALUES (?, ?, 'hymn', ?, 0, ?, 'active')
		ON CONFLICT(url) DO UPDATE SET
			content_hash = excluded.content_hash,
			status = CASE WHEN urls.status IN ('blocked', 'disabled') THEN urls.status ELSE 'active' END
		WHERE urls.source_id = excluded.source_id AND urls.kind = excluded.kind
		RETURNING id`, h.SourceID, h.URL, now, hash).Scan(&urlID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errors.New("state: hymn URL already belongs to another source or kind")
	}
	if err != nil {
		return 0, fmt.Errorf("state: upsert hymn URL: %w", err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO hymns (url_id, title, alternate_titles, composer, lyricist, opening_line, lyrics,
			categories_json, assets_json, language, content_hash, parser_version, extracted_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(url_id) DO UPDATE SET
			title = excluded.title, alternate_titles = excluded.alternate_titles, composer = excluded.composer,
			lyricist = excluded.lyricist, opening_line = excluded.opening_line, lyrics = excluded.lyrics,
			categories_json = excluded.categories_json, assets_json = excluded.assets_json,
			language = excluded.language, content_hash = excluded.content_hash,
			parser_version = excluded.parser_version, extracted_at = excluded.extracted_at,
			updated_at = CASE WHEN hymns.content_hash <> excluded.content_hash
				THEN excluded.updated_at ELSE hymns.updated_at END
		WHERE hymns.content_hash <> excluded.content_hash OR hymns.parser_version <> excluded.parser_version`,
		urlID, h.Title, h.AlternateTitles, h.Composer, h.Lyricist, h.OpeningLine, h.Lyrics,
		categories, assets, h.Language, hash, h.ParserVersion, now, now)
	if err != nil {
		return 0, fmt.Errorf("state: upsert hymn content: %w", err)
	}
	return urlID, nil
}

// ReadActiveHymns returns a consistent committed snapshot of active hymn URLs
// from enabled sources, ordered by hymn ID. It materializes the small corpus
// as one result so the caller need not hold a database connection open.
func (s *Store) ReadActiveHymns(ctx context.Context) ([]ActiveHymn, error) {
	if !s.readOnly {
		return readActiveHymns(ctx, s.db, false, true)
	}
	// A writer can migrate legacy state after OpenReadOnly. Inspect the
	// version and read the rows in the same committed SQLite snapshot.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("state: begin read transaction: %w", err)
	}
	defer tx.Rollback()
	version, err := readOnlyVersion(ctx, tx)
	if err != nil {
		return nil, fmt.Errorf("state: read schema version: %w", err)
	}
	legacy := version == legacySyntheticVersion
	if legacy {
		var hasModeColumn bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM pragma_table_info('sources') WHERE name = 'lyric_mode')`).Scan(&hasModeColumn)
		if err != nil {
			return nil, fmt.Errorf("state: inspect legacy schema: %w", err)
		}
		if hasModeColumn {
			return nil, errors.New("state: legacy schema version unexpectedly has explicit source lyric modes")
		}
	}
	return readActiveHymns(ctx, tx, legacy, version >= assetHostsVersion)
}

func readActiveHymns(ctx context.Context, reader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, legacy, hasAssetHosts bool) ([]ActiveHymn, error) {
	// Do not return excluded fields even if a metadata-only row was populated
	// outside the Store API. Only the v1 schema has an implicit mode.
	fields := `s.lyric_mode,
		CASE WHEN s.lyric_mode IN ('synthetic', 'text') THEN h.opening_line ELSE '' END,
		CASE WHEN s.lyric_mode IN ('synthetic', 'text') THEN h.lyrics ELSE '' END,
		CASE WHEN s.lyric_mode IN ('synthetic', 'text') THEN h.assets_json ELSE '[]' END`
	if legacy {
		fields = `'synthetic', h.opening_line, h.lyrics, h.assets_json`
	}
	hostsField := `'[]'`
	if hasAssetHosts {
		hostsField = `s.asset_hosts_json`
	}
	rows, err := reader.QueryContext(ctx, `
		SELECT h.id, u.id, s.id, s.origin, `+hostsField+`, u.url, h.title, h.alternate_titles, h.composer, h.lyricist,
			`+fields+`, h.categories_json, h.language, h.content_hash, h.parser_version, h.extracted_at, h.updated_at
		FROM hymns AS h JOIN urls AS u ON h.url_id = u.id JOIN sources AS s ON u.source_id = s.id
		WHERE s.enabled = 1 AND u.kind = 'hymn' AND u.status = 'active'
		ORDER BY h.id`)
	if err != nil {
		return nil, fmt.Errorf("state: query active hymns: %w", err)
	}
	defer rows.Close()

	var hymns []ActiveHymn
	for rows.Next() {
		var h ActiveHymn
		var categories, assets, hosts string
		if err := rows.Scan(&h.ID, &h.URLID, &h.SourceID, &h.Origin, &hosts, &h.URL, &h.Title, &h.AlternateTitles,
			&h.Composer, &h.Lyricist, &h.LyricMode, &h.OpeningLine, &h.Lyrics, &assets, &categories, &h.Language,
			&h.ContentHash, &h.ParserVersion, &h.ExtractedAt, &h.UpdatedAt); err != nil {
			return nil, fmt.Errorf("state: scan active hymn: %w", err)
		}
		if !h.LyricMode.Valid() {
			return nil, fmt.Errorf("state: invalid stored source lyric mode for hymn %d", h.ID)
		}
		if err := json.Unmarshal([]byte(hosts), &h.AssetHosts); err != nil {
			return nil, fmt.Errorf("state: decode hymn %d asset hosts: %w", h.ID, err)
		}
		if err := json.Unmarshal([]byte(categories), &h.Categories); err != nil {
			return nil, fmt.Errorf("state: decode hymn %d categories: %w", h.ID, err)
		}
		if err := json.Unmarshal([]byte(assets), &h.Assets); err != nil {
			return nil, fmt.Errorf("state: decode hymn %d assets: %w", h.ID, err)
		}
		if err := h.validate(); err != nil {
			return nil, fmt.Errorf("state: invalid stored hymn %d: %w", h.ID, err)
		}
		hymns = append(hymns, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("state: read active hymns: %w", err)
	}
	return hymns, nil
}

func (h Hymn) validate() error {
	if !nonblankText(h.SourceID) || !nonblankText(h.Title) || !nonblankText(h.Language) || !nonblankText(h.ParserVersion) {
		return errors.New("state: hymn source ID, title, language and parser version must be nonblank text")
	}
	if _, err := webURL(h.URL); err != nil || strings.ContainsRune(h.URL, '#') {
		return errors.New("state: hymn URL must be an absolute HTTP(S) URL without credentials or a fragment")
	}
	for _, display := range []string{h.AlternateTitles, h.Composer, h.Lyricist, h.OpeningLine, h.Lyrics} {
		if !validText(display) {
			return errors.New("state: invalid hymn display text")
		}
	}
	for i, category := range h.Categories {
		if !nonblankText(category) {
			return fmt.Errorf("state: hymn category %d must be nonblank text", i)
		}
	}
	for i, asset := range h.Assets {
		if _, err := webURL(asset.URL); err != nil || !nonblankText(asset.Type) || !validText(asset.Label) {
			return fmt.Errorf("state: invalid hymn asset %d: require an HTTP(S) URL without credentials, nonblank type and valid label text", i)
		}
	}
	return nil
}

func webURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || !validText(raw) || strings.ContainsRune(raw, '\\') || strings.IndexFunc(raw, unicode.IsSpace) >= 0 ||
		(u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("invalid HTTP(S) URL")
	}
	return u, nil
}

func validText(s string) bool    { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }
func nonblankText(s string) bool { return validText(s) && strings.TrimSpace(s) != "" }

func encodeContent(h Hymn) (categories, assets, hash string, err error) {
	// Normalize only absent list representation; preserve display strings and
	// the order of lists. Bump the first element if the encoding changes.
	if h.Categories == nil {
		h.Categories = []string{}
	}
	if h.Assets == nil {
		h.Assets = []Asset{}
	}
	c, err := json.Marshal(h.Categories)
	if err != nil {
		return "", "", "", err
	}
	a, err := json.Marshal(h.Assets)
	if err != nil {
		return "", "", "", err
	}
	payload, err := json.Marshal([]any{
		"hymn-content-v1", h.Title, h.AlternateTitles, h.Composer, h.Lyricist, h.OpeningLine, h.Lyrics,
		json.RawMessage(c), json.RawMessage(a), h.Language,
	})
	if err != nil {
		return "", "", "", err
	}
	return string(c), string(a), fmt.Sprintf("%x", sha256.Sum256(payload)), nil
}
