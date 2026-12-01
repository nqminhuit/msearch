package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

// Run registers a caller-assigned ID and the versions used for a local crawl.
type Run struct {
	ID          string
	StartedAt   time.Time
	CodeVersion string
	ConfigHash  string
}

// StartRun creates a run with no admissions. A duplicate ID is an error:
// reopening a Store never resets the counters of an existing run.
func (s *Store) StartRun(ctx context.Context, run Run) error {
	if !nonblankText(run.ID) || !nonblankText(run.CodeVersion) || !nonblankText(run.ConfigHash) || !validTime(run.StartedAt) {
		return errors.New("state: invalid crawl run")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO crawl_runs (id, started_at, code_version, config_hash) VALUES (?, ?, ?, ?)`,
		run.ID, run.StartedAt.Unix(), run.CodeVersion, run.ConfigHash)
	if err != nil {
		return fmt.Errorf("state: start run: %w", err)
	}
	return nil
}

// RunFinish records a terminal outcome and optional summary counts.
// ResponseCounts is ordered 1xx through 5xx. Request counts are maintained
// separately by admission and are not overwritten at finish.
type RunFinish struct {
	FinishedAt         time.Time
	Outcome            string
	ResponseCounts     [5]int64
	ChangedPages       int64
	ExtractionFailures int64
}

// ErrRunNotActive means the run is either unknown or already finished.
var ErrRunNotActive = errors.New("state: crawl run is not active")

// FinishRun seals a run against further admissions.
func (s *Store) FinishRun(ctx context.Context, id string, finish RunFinish) error {
	if !nonblankText(id) || !validTime(finish.FinishedAt) || !nonblankText(finish.Outcome) ||
		finish.Outcome == "running" || finish.ChangedPages < 0 || finish.ExtractionFailures < 0 {
		return errors.New("state: invalid crawl run finish")
	}
	c := finish.ResponseCounts
	for _, count := range c {
		if count < 0 {
			return errors.New("state: negative run response count")
		}
	}
	var startedAt int64
	err := s.db.QueryRowContext(ctx, `UPDATE crawl_runs
		SET finished_at = ?, outcome = ?, response_1xx = ?, response_2xx = ?, response_3xx = ?,
			response_4xx = ?, response_5xx = ?, changed_pages = ?, extraction_failures = ?
		WHERE id = ? AND finished_at IS NULL AND started_at <= ? RETURNING started_at`,
		finish.FinishedAt.Unix(), finish.Outcome, c[0], c[1], c[2], c[3], c[4],
		finish.ChangedPages, finish.ExtractionFailures, id, finish.FinishedAt.Unix()).Scan(&startedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w at finish time", ErrRunNotActive)
	}
	if err != nil {
		return fmt.Errorf("state: finish run: %w", err)
	}
	return nil
}

// RequestLimits are the caller's effective ceilings for this attempt, shared
// across source adapters. Zero counts mean no allowance; negative values are
// invalid. Spacing is a nonnegative gap between admissions for a hostname.
type RequestLimits struct {
	PerRun        int64
	PerHostPerRun int64
	PerHostPerDay int64
	Spacing       time.Duration
}

// DenialReason distinguishes caps from time gates without a database error.
type DenialReason string

const (
	DenialRunLimit     DenialReason = "run-limit"
	DenialHostRunLimit DenialReason = "host-run-limit"
	DenialHostDayLimit DenialReason = "host-day-limit"
	DenialHostPaused   DenialReason = "host-paused"
	DenialHostSpacing  DenialReason = "host-spacing"
)

// Admission permits I/O only when Allowed is true and the error is nil.
// RetryAt is a lower bound for time-gated denials (or the next UTC midnight for
// day caps); it is zero for run-cap denials and successful admissions.
type Admission struct {
	Allowed bool
	Reason  DenialReason
	RetryAt time.Time
}

// AdmitRequest checks and, on success, durably debits one attempt before I/O.
// Call it for every request, including each redirect hop, robots and failures.
// The debit is never refunded. The request URL must already have passed the
// caller's destination and policy checks; admission is not an allowlist or an
// in-flight lock. Source ID, scheme and port do not partition host counters.
func (s *Store) AdmitRequest(ctx context.Context, runID, requestURL string, now time.Time, limits RequestLimits) (Admission, error) {
	host, err := requestHostname(requestURL)
	if err != nil {
		return Admission{}, err
	}
	if !nonblankText(runID) || !validTime(now) || limits.PerRun < 0 || limits.PerHostPerRun < 0 ||
		limits.PerHostPerDay < 0 || limits.Spacing < 0 {
		return Admission{}, errors.New("state: invalid request admission parameters")
	}
	now = now.UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	// Writable Store connections begin IMMEDIATE transactions, serializing
	// this read/check/write across independent handles as well as goroutines.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Admission{}, fmt.Errorf("state: begin request admission: %w", err)
	}
	defer tx.Rollback()
	var runCount, runHostCount, dayHostCount int64
	var nextAllowed, pausedUntil sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT r.request_count,
		COALESCE((SELECT request_count FROM run_host_requests WHERE run_id = r.id AND hostname = :host), 0),
		COALESCE((SELECT request_count FROM day_host_requests WHERE utc_day = :day AND hostname = :host), 0),
		h.next_allowed_ms, h.paused_until_ms
		FROM crawl_runs AS r LEFT JOIN request_hosts AS h ON h.hostname = :host
		WHERE r.id = :run AND r.finished_at IS NULL AND r.started_at <= :now`,
		sql.Named("host", host), sql.Named("day", day.Unix()), sql.Named("run", runID), sql.Named("now", now.Unix())).
		Scan(&runCount, &runHostCount, &dayHostCount, &nextAllowed, &pausedUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return Admission{}, ErrRunNotActive
	}
	if err != nil {
		return Admission{}, fmt.Errorf("state: read request gates: %w", err)
	}
	nowMS := now.UnixMilli()
	switch {
	case runCount >= limits.PerRun:
		return Admission{Reason: DenialRunLimit}, nil
	case runHostCount >= limits.PerHostPerRun:
		return Admission{Reason: DenialHostRunLimit}, nil
	case dayHostCount >= limits.PerHostPerDay:
		return Admission{Reason: DenialHostDayLimit, RetryAt: day.AddDate(0, 0, 1)}, nil
	case pausedUntil.Valid && pausedUntil.Int64 > nowMS:
		retry := pausedUntil.Int64
		if nextAllowed.Valid {
			retry = max(retry, nextAllowed.Int64)
		}
		return Admission{Reason: DenialHostPaused, RetryAt: time.UnixMilli(retry).UTC()}, nil
	case nextAllowed.Valid && nextAllowed.Int64 > nowMS:
		return Admission{Reason: DenialHostSpacing, RetryAt: time.UnixMilli(nextAllowed.Int64).UTC()}, nil
	}

	if _, err := tx.ExecContext(ctx, `UPDATE crawl_runs SET request_count = request_count + 1 WHERE id = ?`, runID); err != nil {
		return Admission{}, fmt.Errorf("state: debit run request: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO run_host_requests (run_id, hostname, request_count) VALUES (?, ?, 1)
		ON CONFLICT(run_id, hostname) DO UPDATE SET request_count = request_count + 1`, runID, host); err != nil {
		return Admission{}, fmt.Errorf("state: debit host run request: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO day_host_requests (utc_day, hostname, request_count) VALUES (?, ?, 1)
		ON CONFLICT(utc_day, hostname) DO UPDATE SET request_count = request_count + 1`, day.Unix(), host); err != nil {
		return Admission{}, fmt.Errorf("state: debit host daily request: %w", err)
	}
	next := nowMS
	if limits.Spacing > 0 {
		next = ceilMillis(now.Add(limits.Spacing))
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO request_hosts (hostname, next_allowed_ms) VALUES (?, ?)
		ON CONFLICT(hostname) DO UPDATE SET next_allowed_ms = excluded.next_allowed_ms`, host, next); err != nil {
		return Admission{}, fmt.Errorf("state: advance host spacing: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Admission{}, fmt.Errorf("state: commit request admission: %w", err)
	}
	return Admission{Allowed: true}, nil
}

// ExtendHostSpacing monotonically extends the host-wide spacing gate without
// debiting a request or changing a pause. This lets the fetcher persist a
// longer delay learned from a just-completed robots request.
func (s *Store) ExtendHostSpacing(ctx context.Context, requestURL string, next time.Time) error {
	host, err := requestHostname(requestURL)
	if err != nil {
		return err
	}
	if !validTime(next) {
		return errors.New("state: invalid host spacing time")
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO request_hosts (hostname, next_allowed_ms) VALUES (?, ?)
		ON CONFLICT(hostname) DO UPDATE SET next_allowed_ms = excluded.next_allowed_ms
		WHERE request_hosts.next_allowed_ms IS NULL OR request_hosts.next_allowed_ms < excluded.next_allowed_ms`,
		host, ceilMillis(next))
	if err != nil {
		return fmt.Errorf("state: extend host spacing: %w", err)
	}
	return nil
}

// PauseHost extends the host-wide pause to at least until, without shortening
// an existing pause or touching request counts. It persists across runs.
func (s *Store) PauseHost(ctx context.Context, requestURL string, until time.Time) error {
	host, err := requestHostname(requestURL)
	if err != nil {
		return err
	}
	if !validTime(until) {
		return errors.New("state: invalid host pause time")
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO request_hosts (hostname, paused_until_ms) VALUES (?, ?)
		ON CONFLICT(hostname) DO UPDATE SET paused_until_ms = excluded.paused_until_ms
		WHERE request_hosts.paused_until_ms IS NULL OR request_hosts.paused_until_ms < excluded.paused_until_ms`,
		host, ceilMillis(until))
	if err != nil {
		return fmt.Errorf("state: pause host: %w", err)
	}
	return nil
}

var canonicalDNS = idna.New(idna.MapForLookup(), idna.VerifyDNSLength(true))

func requestHostname(raw string) (string, error) {
	u, err := webURL(raw)
	if err != nil {
		return "", fmt.Errorf("state: invalid request URL: %w", err)
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		return ip.Unmap().String(), nil
	}
	ascii, err := canonicalDNS.ToASCII(host)
	ascii = strings.ToLower(strings.TrimSuffix(ascii, "."))
	if err != nil || ascii == "" {
		return "", errors.New("state: invalid request hostname")
	}
	return ascii, nil
}

func validTime(t time.Time) bool {
	// Bound inputs to a range that fits every supported SQL representation.
	year := t.UTC().Year()
	return !t.IsZero() && year >= 1 && year <= 9999
}

func ceilMillis(t time.Time) int64 {
	ms := t.UnixMilli()
	if t.Nanosecond()%int(time.Millisecond) != 0 {
		ms++
	}
	return ms
}
