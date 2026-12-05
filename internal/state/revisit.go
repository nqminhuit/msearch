package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"
)

// URL kinds mirror the state schema.
const (
	URLKindSitemap = "sitemap"
	URLKindFeed    = "feed"
	URLKindListing = "listing"
	URLKindHymn    = "hymn"
)

// ErrURLConflict means a URL is already queued under another source or kind.
var ErrURLConflict = errors.New("state: URL already belongs to another source or kind")

type URLSeed struct {
	SourceID     string
	URL          string
	Kind         string
	DiscoveredAt time.Time
	NextFetchAt  time.Time
	// ListedUpdatedAt and ListedSeenAt are an optional feed/sitemap hint (zero =
	// none); both must be set together.
	ListedUpdatedAt, ListedSeenAt time.Time
}

// QueueURL inserts a pending URL. Rediscovery returns the existing ID without
// changing its schedule or history, but keeps the newest listed hint times.
// A URL cannot change its source or kind.
func (s *Store) QueueURL(ctx context.Context, seed URLSeed) (int64, error) {
	if _, err := webURL(seed.URL); err != nil || strings.ContainsRune(seed.URL, '#') ||
		!nonblankText(seed.SourceID) || !validURLKind(seed.Kind) || !validTime(seed.DiscoveredAt) || !validTime(seed.NextFetchAt) {
		return 0, errors.New("state: invalid URL seed")
	}
	var listedUpdated, listedSeen sql.NullInt64
	if hinted := !seed.ListedUpdatedAt.IsZero(); hinted != !seed.ListedSeenAt.IsZero() ||
		hinted && (!validTime(seed.ListedUpdatedAt) || !validTime(seed.ListedSeenAt)) {
		return 0, errors.New("state: invalid URL seed listed hint")
	} else if hinted {
		listedUpdated = sql.NullInt64{Int64: seed.ListedUpdatedAt.Unix(), Valid: true}
		listedSeen = sql.NullInt64{Int64: seed.ListedSeenAt.Unix(), Valid: true}
	}
	var id int64
	err := s.db.QueryRowContext(ctx, `INSERT INTO urls (source_id, url, kind, discovered_at, next_fetch_at, status,
		listed_updated_at, listed_seen_at)
		VALUES (?, ?, ?, ?, ?, 'pending', ?, ?)
		ON CONFLICT(url) DO UPDATE SET url = excluded.url,
			listed_updated_at = CASE WHEN excluded.listed_updated_at IS NULL THEN urls.listed_updated_at
				ELSE MAX(COALESCE(urls.listed_updated_at, 0), excluded.listed_updated_at) END,
			listed_seen_at = CASE WHEN excluded.listed_seen_at IS NULL THEN urls.listed_seen_at
				ELSE MAX(COALESCE(urls.listed_seen_at, 0), excluded.listed_seen_at) END
		WHERE urls.source_id = excluded.source_id AND urls.kind = excluded.kind
		RETURNING id`, seed.SourceID, seed.URL, seed.Kind, seed.DiscoveredAt.Unix(), seed.NextFetchAt.Unix(),
		listedUpdated, listedSeen).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrURLConflict
	}
	if err != nil {
		return 0, fmt.Errorf("state: queue URL: %w", err)
	}
	return id, nil
}

// AdvanceOutdatedHymns makes due now the successfully fetched hymns of a source
// whose stored extraction used another parser version; it returns how many moved.
func (s *Store) AdvanceOutdatedHymns(ctx context.Context, sourceID, parserVersion string, now time.Time) (int64, error) {
	if !nonblankText(sourceID) || !nonblankText(parserVersion) || !validTime(now) {
		return 0, errors.New("state: invalid outdated hymn query")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE urls SET next_fetch_at = ?
		WHERE source_id = ? AND kind = ? AND status IN ('pending', 'active') AND next_fetch_at > ?
		AND last_fetch_kind IN (?, ?)
		AND EXISTS (SELECT 1 FROM hymns AS h WHERE h.url_id = urls.id AND h.parser_version <> ?)`,
		now.Unix(), sourceID, URLKindHymn, now.Unix(), FetchSuccess, FetchNotModified, parserVersion)
	if err != nil {
		return 0, fmt.Errorf("state: advance outdated hymns: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("state: advance outdated hymns: %w", err)
	}
	return n, nil
}

// URLState holds the latest fetch history, the last usable validators, and any
// extracted content's hash and hymn parser version. Times have second
// precision in UTC; missing fetch timestamps are zero time. A missing HTTP
// response has status code 0.
type URLState struct {
	ID            int64
	SourceID      string
	URL           string
	Kind          string
	Status        string
	DiscoveredAt  time.Time
	LastFetchAt   time.Time
	LastSuccessAt time.Time
	NextFetchAt   time.Time
	LastFetchKind FetchKind
	ETag          string
	LastModified  string
	ContentHash   string
	ParserVersion string
	HTTPStatus    int
	FailureCount  int64
	MissingCount  int64
	// Newest feed/sitemap hint and when it was last reported; zero when none.
	ListedUpdatedAt time.Time
	ListedSeenAt    time.Time
}

const selectURL = `SELECT u.id, u.source_id, u.url, u.kind, u.status, u.discovered_at,
	u.last_fetch_at, u.last_success_at, u.next_fetch_at, COALESCE(u.last_fetch_kind, ''),
	COALESCE(u.etag, ''), COALESCE(u.last_modified, ''), COALESCE(u.content_hash, ''),
	COALESCE(h.parser_version, ''), COALESCE(u.http_status, 0), u.failure_count, u.missing_count,
	u.listed_updated_at, u.listed_seen_at
	FROM urls AS u LEFT JOIN hymns AS h ON h.url_id = u.id`

// ReadURL returns metadata by exact URL, even for disabled sources or blocked
// URLs. An unqueued URL returns sql.ErrNoRows.
func (s *Store) ReadURL(ctx context.Context, url string) (URLState, error) {
	return scanURL(s.db.QueryRowContext(ctx, selectURL+` WHERE u.url = ?`, url))
}

// DeferURL reschedules a URL that was not fetched; it records no fetch.
func (s *Store) DeferURL(ctx context.Context, urlID int64, next time.Time) error {
	if !validTime(next) {
		return errors.New("state: invalid deferred time")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE urls SET next_fetch_at = ? WHERE id = ?`, next.Unix(), urlID)
	if err != nil {
		return fmt.Errorf("state: defer URL: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return fmt.Errorf("state: defer URL %d: no such URL", urlID)
	}
	return nil
}

// DueQuery selects up to Limit URLs. SourceID and Kind are optional filters
// that let the scheduler divide its work; Limit must be positive. NeverFetched
// keeps only URLs with no fetch attempt yet, so failed URLs awaiting a retry
// are excluded.
type DueQuery struct {
	Now          time.Time
	SourceID     string
	Kind         string
	NeverFetched bool
	Limit        int
}

// DueURLs lists URLs from enabled sources in (next_fetch_at, id) order. It
// includes missing URLs for rechecks, but not blocked or disabled URLs. It
// does not claim work or evaluate request admission, origin or robots policy.
func (s *Store) DueURLs(ctx context.Context, q DueQuery) ([]URLState, error) {
	if !validTime(q.Now) || q.Limit <= 0 || (q.Kind != "" && !validURLKind(q.Kind)) {
		return nil, errors.New("state: invalid due URL query")
	}
	query := selectURL + ` JOIN sources AS s ON s.id = u.source_id
		WHERE s.enabled = 1 AND u.status IN ('pending', 'active', 'missing') AND u.next_fetch_at <= ?`
	args := []any{q.Now.Unix()}
	if q.SourceID != "" {
		query += ` AND u.source_id = ?`
		args = append(args, q.SourceID)
	}
	if q.Kind != "" {
		query += ` AND u.kind = ?`
		args = append(args, q.Kind)
	}
	if q.NeverFetched {
		query += ` AND u.last_fetch_at IS NULL`
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY u.next_fetch_at, u.id LIMIT ?`, append(args, q.Limit)...)
	if err != nil {
		return nil, fmt.Errorf("state: query due URLs: %w", err)
	}
	defer rows.Close()
	var due []URLState
	for rows.Next() {
		u, err := scanURL(rows)
		if err != nil {
			return nil, fmt.Errorf("state: scan due URL: %w", err)
		}
		due = append(due, u)
	}
	return due, rows.Err()
}

func scanURL(row interface{ Scan(...any) error }) (URLState, error) {
	var u URLState
	var discovered, next int64
	var fetched, succeeded, listedUpdated, listedSeen sql.NullInt64
	err := row.Scan(&u.ID, &u.SourceID, &u.URL, &u.Kind, &u.Status, &discovered, &fetched, &succeeded, &next,
		&u.LastFetchKind, &u.ETag, &u.LastModified, &u.ContentHash, &u.ParserVersion, &u.HTTPStatus, &u.FailureCount, &u.MissingCount,
		&listedUpdated, &listedSeen)
	if err != nil {
		return URLState{}, err
	}
	u.DiscoveredAt, u.NextFetchAt = unixTime(discovered), unixTime(next)
	u.LastFetchAt, u.LastSuccessAt = optionalTime(fetched), optionalTime(succeeded)
	u.ListedUpdatedAt, u.ListedSeenAt = optionalTime(listedUpdated), optionalTime(listedSeen)
	return u, nil
}

func unixTime(t int64) time.Time { return time.Unix(t, 0).UTC() }

func optionalTime(t sql.NullInt64) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return unixTime(t.Int64)
}

func validURLKind(kind string) bool {
	return kind == URLKindSitemap || kind == URLKindFeed || kind == URLKindListing || kind == URLKindHymn
}

// FetchKind distinguishes a usable 200/304, an unsuccessful attempt (including
// an unreadable response or parser error), and a 404/410 for missing detection.
type FetchKind string

const (
	FetchSuccess       FetchKind = "success"
	FetchNotModified   FetchKind = "not-modified"
	FetchFailure       FetchKind = "failure"
	FetchParserFailure FetchKind = "parser-failure"
	FetchMissing       FetchKind = "missing"
)

// FetchOutcome describes the result of a URL's logical fetch. The caller
// classifies the outcome and chooses the next schedule (including backoff).
// ETag/LastModified are only used on a usable 200/304.
type FetchOutcome struct {
	Kind         FetchKind
	FetchedAt    time.Time
	NextFetchAt  time.Time
	HTTPStatus   int
	ETag         string
	LastModified string
}

// RecordFetch saves revisit metadata without deleting or overwriting extracted
// content. Use SaveHymnFetch for a new successful hymn extraction: separate
// calls to UpsertHymn and RecordFetch can leave new content with old validators
// if interrupted. Do not record success if extraction could not be stored.
// A 304 is only valid after a recorded success; the caller must also verify
// the request was conditional on a usable representation. Failed fetches do
// not replace validators. Two consecutive, separated misses (the second at
// or after the first miss's scheduled revisit) hide a URL from hymn reads but
// preserve the hymn. Disabled and blocked statuses are never overridden.
func (s *Store) RecordFetch(ctx context.Context, urlID int64, out FetchOutcome) error {
	if err := out.validate(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: begin fetch outcome: %w", err)
	}
	defer tx.Rollback()
	if err := recordFetch(ctx, tx, urlID, out); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: commit fetch outcome: %w", err)
	}
	return nil
}

// SaveHymnFetch atomically stores a successful 200 hymn extraction and its
// revisit metadata. It uses FetchedAt for extraction and change timestamps.
// Call RecordFetch for 304, missing or unsuccessful responses instead.
func (s *Store) SaveHymnFetch(ctx context.Context, h Hymn, out FetchOutcome) error {
	if out.Kind != FetchSuccess {
		return errors.New("state: saving a hymn fetch requires a successful 200")
	}
	if err := out.validate(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: begin hymn fetch: %w", err)
	}
	defer tx.Rollback()
	id, err := upsertHymn(ctx, tx, h, out.FetchedAt.Unix())
	if err != nil {
		return err
	}
	if err := recordFetch(ctx, tx, id, out); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: commit hymn fetch: %w", err)
	}
	return nil
}

func recordFetch(ctx context.Context, tx *sql.Tx, urlID int64, out FetchOutcome) error {
	var sourceID, kind, status, etag, modified string
	var failures, missing, next int64
	var lastFetch, lastSuccess sql.NullInt64
	var extracted bool
	err := tx.QueryRowContext(ctx, `SELECT source_id, kind, status, COALESCE(etag, ''), COALESCE(last_modified, ''),
		failure_count, missing_count, next_fetch_at, last_fetch_at, last_success_at,
		EXISTS(SELECT 1 FROM hymns WHERE url_id = urls.id) FROM urls WHERE id = ?`, urlID).
		Scan(&sourceID, &kind, &status, &etag, &modified, &failures, &missing, &next, &lastFetch, &lastSuccess, &extracted)
	if err != nil {
		return fmt.Errorf("state: read fetch history: %w", err)
	}
	fetchedAt := out.FetchedAt.Unix()
	if lastFetch.Valid && fetchedAt < lastFetch.Int64 {
		return errors.New("state: stale fetch outcome")
	}
	changeStatus := status != "blocked" && status != "disabled"
	success := out.Kind == FetchSuccess || out.Kind == FetchNotModified
	switch out.Kind {
	case FetchSuccess, FetchNotModified:
		if kind == URLKindHymn && !extracted {
			return errors.New("state: successful hymn fetch requires a stored extraction")
		}
		if out.Kind == FetchNotModified && !lastSuccess.Valid {
			return errors.New("state: not-modified fetch has no recorded successful representation")
		}
		if out.Kind == FetchSuccess || out.ETag != "" {
			etag = out.ETag
		}
		if out.Kind == FetchSuccess || out.LastModified != "" {
			modified = out.LastModified
		}
		lastSuccess = sql.NullInt64{Int64: fetchedAt, Valid: true}
		failures, missing = 0, 0
		if changeStatus {
			status = "active"
		}
	case FetchFailure, FetchParserFailure:
		failures++
		missing = 0
	case FetchMissing:
		failures = 0
		if missing == 0 {
			missing = 1
		} else if lastFetch.Valid && fetchedAt > lastFetch.Int64 && fetchedAt >= next {
			missing++
		}
		if missing >= 2 && changeStatus {
			status = "missing"
		}
	}

	_, err = tx.ExecContext(ctx, `UPDATE urls SET last_fetch_at = ?, last_success_at = ?, next_fetch_at = ?,
		last_fetch_kind = ?, http_status = NULLIF(?, 0), etag = NULLIF(?, ''), last_modified = NULLIF(?, ''),
		failure_count = ?, missing_count = ?, status = ? WHERE id = ?`, fetchedAt, lastSuccess,
		out.NextFetchAt.Unix(), out.Kind, out.HTTPStatus, etag, modified, failures, missing, status, urlID)
	if err != nil {
		return fmt.Errorf("state: save fetch outcome: %w", err)
	}
	if success {
		_, err := tx.ExecContext(ctx, `UPDATE sources SET last_success_at = ?
			WHERE id = ? AND (last_success_at IS NULL OR last_success_at < ?)`, fetchedAt, sourceID, fetchedAt)
		if err != nil {
			return fmt.Errorf("state: save source success time: %w", err)
		}
	}
	return nil
}

func (out FetchOutcome) validate() error {
	if !validTime(out.FetchedAt) || !validTime(out.NextFetchAt) || out.NextFetchAt.UTC().Before(out.FetchedAt.UTC()) {
		return errors.New("state: invalid fetch schedule")
	}
	status := out.HTTPStatus
	var valid bool
	switch out.Kind {
	case FetchSuccess, FetchParserFailure:
		valid = status == 200
	case FetchNotModified:
		valid = status == 304
	case FetchFailure:
		valid = status == 0 || (status >= 100 && status <= 599)
	case FetchMissing:
		valid = status == 404 || status == 410
	}
	if !valid {
		return errors.New("state: invalid fetch outcome or HTTP status")
	}
	if (out.Kind == FetchSuccess || out.Kind == FetchNotModified) && !validValidators(out.ETag, out.LastModified) {
		return errors.New("state: invalid HTTP validator")
	}
	return nil
}

func validValidators(etag, modified string) bool {
	const max = 8192 // Bound each untrusted header saved for future requests.
	return len(etag) <= max && len(modified) <= max &&
		httpguts.ValidHeaderFieldValue(etag) && httpguts.ValidHeaderFieldValue(modified)
}

// CountURLs returns how many URLs a source holds of one kind.
func (s *Store) CountURLs(ctx context.Context, sourceID, kind string) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM urls WHERE source_id = ? AND kind = ?`, sourceID, kind).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("state: count URLs: %w", err)
	}
	return n, nil
}
