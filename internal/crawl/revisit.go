package crawl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"msearch/internal/state"
)

const revisitInterval = time.Hour

var errRevisitIdentity = errors.New("crawl: response belongs to a different page; redirect indexing is unsupported")

// revisitOne demonstrates the queue handoff for one due hymn on the pinned
// offline fixture listener. It is not a scheduler or a work claim: callers must
// serialize queue processing and use dedicated state whose extractions come
// from SaveHymnFetch, not an independent import. parse supplies display fields;
// the queued row and this invocation supply the identity and parser version.
// An empty returned kind means no URL outcome was committed.
func (f *Fetcher) revisitOne(ctx context.Context, sourceID, parserVersion string, parse func([]byte) (state.Hymn, error)) (state.FetchKind, error) {
	// A test listener pin alone does not disable separately approved public
	// origins in Fetch. Restrict this workflow (including redirects) to the
	// single HTTP fixture origin.
	fixtureOrigin := "http://" + f.opt.loopback.String()
	if !f.opt.loopback.IsValid() || len(f.origins) != 1 || len(f.origins[fixtureOrigin]) == 0 ||
		strings.TrimSpace(sourceID) == "" || strings.TrimSpace(parserVersion) == "" || parse == nil {
		return "", errors.New("crawl: revisit requires a single pinned fixture origin, a source, and a versioned parser")
	}
	due, err := f.store.DueURLs(ctx, state.DueQuery{Now: f.opt.now(), SourceID: sourceID, Kind: state.URLKindHymn, Limit: 1})
	if err != nil || len(due) == 0 {
		return "", err
	}
	u := due[0]
	dst, err := f.contentTarget(u.URL, nil)
	if err != nil || dst.url.String() != u.URL {
		return "", fmt.Errorf("%w: queued URL must be an exact canonical content URL", ErrDestination)
	}
	req := Request{URL: u.URL, Kind: HTML}
	if u.ParserVersion == parserVersion && u.ContentHash != "" && !u.LastSuccessAt.IsZero() {
		req.Validators = Validators{URL: u.URL, ETag: u.ETag, LastModified: u.LastModified}
	}
	r, err := f.Fetch(ctx, req)
	if r.Status == 0 || errors.Is(err, ErrRobotsUnavailable) ||
		err != nil && !errors.Is(err, ErrResponse) && !errors.Is(err, ErrRedirect) {
		// No usable content outcome (e.g. paused, disallowed, canceled,
		// failed safety write, or no response). In particular r may be a
		// previous redirect hop, not evidence of a completed page fetch.
		return "", err
	}

	now := f.opt.now()
	// Fixture policy: bounded exponential backoff, never waking a page
	// earlier than Retry-After. The durable host gate covers other URLs.
	out := state.FetchOutcome{
		Kind: state.FetchFailure, HTTPStatus: r.Status, FetchedAt: now,
		NextFetchAt: roundUpSecond(maxTime(now.Add(time.Minute<<min(u.FailureCount, 6)), r.PauseUntil)),
	}
	if r.URL != u.URL {
		out.HTTPStatus = 0 // Do not attach a different page's status or validators.
		err = errors.Join(err, errRevisitIdentity)
	} else if out.HTTPStatus < 100 || out.HTTPStatus > 599 {
		out.HTTPStatus = 0
	}
	if err == nil {
		switch r.Status {
		case http.StatusOK, http.StatusNotModified:
			if r.Validators.URL != u.URL {
				err = errRevisitIdentity
				break
			}
			if r.Status == http.StatusOK {
				h, parseErr := parse(r.Body)
				if parseErr != nil {
					out.Kind, err = state.FetchParserFailure, parseErr
					break
				}
				h.SourceID, h.URL, h.ParserVersion = u.SourceID, u.URL, parserVersion
				out.Kind = state.FetchSuccess
				out.NextFetchAt = roundUpSecond(now.Add(revisitInterval))
				out.ETag, out.LastModified = r.Validators.ETag, r.Validators.LastModified
				if err := f.store.SaveHymnFetch(ctx, h, out); err != nil {
					return "", err
				}
				return out.Kind, nil
			}
			// Fetch already checked a conditional header was sent on this
			// hop; we only supply those for a usable extraction.
			out.Kind = state.FetchNotModified
			out.NextFetchAt = roundUpSecond(now.Add(revisitInterval))
			out.ETag, out.LastModified = r.Validators.ETag, r.Validators.LastModified
		case http.StatusNotFound, http.StatusGone:
			out.Kind = state.FetchMissing
			out.NextFetchAt = roundUpSecond(now.Add(revisitInterval))
		}
	}
	if recordErr := f.store.RecordFetch(ctx, u.ID, out); recordErr != nil {
		return "", errors.Join(err, recordErr)
	}
	return out.Kind, err
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
