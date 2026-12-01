package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// RobotsCache is a cache entry keyed by the caller-canonicalized HTTP origin
// and user-agent policy identity. Unlike request budgets, these entries do
// distinguish scheme and port. Optional times are zero if unset. The caller
// interprets cache freshness, retry state and permission to fetch.
type RobotsCache struct {
	Origin       string
	UserAgent    string
	FetchedAt    time.Time
	ExpiresAt    time.Time
	NextRetryAt  time.Time
	HTTPStatus   int
	ETag         string
	LastModified string
	Body         []byte
	FailureCount int64
}

// ReadRobots returns the entry for the exact key, or sql.ErrNoRows.
func (s *Store) ReadRobots(ctx context.Context, origin, userAgent string) (RobotsCache, error) {
	entry := RobotsCache{Origin: origin, UserAgent: userAgent}
	var fetched, expires sql.NullInt64
	var retry int64
	err := s.db.QueryRowContext(ctx, `SELECT fetched_at, expires_at, next_retry_at, COALESCE(http_status, 0),
		COALESCE(etag, ''), COALESCE(last_modified, ''), body, failure_count
		FROM robots_cache WHERE origin = ? AND user_agent = ?`, origin, userAgent).
		Scan(&fetched, &expires, &retry, &entry.HTTPStatus, &entry.ETag, &entry.LastModified, &entry.Body, &entry.FailureCount)
	if err != nil {
		return RobotsCache{}, err
	}
	entry.FetchedAt, entry.ExpiresAt = optionalTime(fetched), optionalTime(expires)
	if retry != 0 {
		entry.NextRetryAt = unixTime(retry)
	}
	return entry, nil
}

// SaveRobots replaces an entry; the caller must carry forward any usable body
// or validators it wants to retain after a conditional response or a failure.
// The body is bounded to 512 KiB. This method does not apply policy or debit a
// request, and it never changes a host-wide pause.
func (s *Store) SaveRobots(ctx context.Context, entry RobotsCache) error {
	origin, err := webURL(entry.Origin)
	if err != nil || origin.Path != "" || strings.ContainsAny(entry.Origin, "?#") || !nonblankText(entry.UserAgent) ||
		len(entry.Body) > 512*1024 || entry.FailureCount < 0 || !validValidators(entry.ETag, entry.LastModified) ||
		(entry.HTTPStatus != 0 && (entry.HTTPStatus < 100 || entry.HTTPStatus > 599)) {
		return errors.New("state: invalid robots cache entry")
	}
	for _, t := range []time.Time{entry.FetchedAt, entry.ExpiresAt, entry.NextRetryAt} {
		if !t.IsZero() && !validTime(t) {
			return errors.New("state: invalid robots cache timestamp")
		}
	}
	var retry int64
	if !entry.NextRetryAt.IsZero() {
		retry = entry.NextRetryAt.Unix()
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO robots_cache (origin, user_agent, fetched_at, expires_at, next_retry_at,
		http_status, etag, last_modified, body, failure_count)
		VALUES (?, ?, ?, ?, ?, NULLIF(?, 0), NULLIF(?, ''), NULLIF(?, ''), ?, ?)
		ON CONFLICT(origin, user_agent) DO UPDATE SET fetched_at = excluded.fetched_at, expires_at = excluded.expires_at,
			next_retry_at = excluded.next_retry_at, http_status = excluded.http_status, etag = excluded.etag,
			last_modified = excluded.last_modified, body = excluded.body, failure_count = excluded.failure_count`,
		entry.Origin, entry.UserAgent, nullableUnix(entry.FetchedAt), nullableUnix(entry.ExpiresAt), retry,
		entry.HTTPStatus, entry.ETag, entry.LastModified, entry.Body, entry.FailureCount)
	if err != nil {
		return fmt.Errorf("state: save robots cache: %w", err)
	}
	return nil
}

func nullableUnix(t time.Time) sql.NullInt64 {
	if t.IsZero() {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.Unix(), Valid: true}
}
