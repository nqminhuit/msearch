package crawl

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"

	"msearch/internal/config"
	"msearch/internal/extract"
	"msearch/internal/sources"
	"msearch/internal/state"
)

// Run outcomes recorded in crawl_runs.
const (
	OutcomeDone           = "done"
	OutcomeInterrupted    = "interrupted"
	OutcomeMaxDuration    = "max-duration"
	OutcomeMaxRequests    = "max-requests"
	OutcomeSourcesStopped = "sources-stopped"
	OutcomeError          = "error"
)

const (
	reasonUnreachable  = "unreachable"
	reasonBotChallenge = "bot-challenge"
	botChallengeMin    = 20  // challenges in a run before a source can stop
	botChallengeShare  = 0.5 // min share of responses; a share, not a streak, so a minority of challenges keeps crawling
	maxNoResponse      = 3   // consecutive no-response failures that stop a source
	finishTimeout      = 2 * time.Second

	hymnRevisit      = 30 * 24 * time.Hour
	discoveryRevisit = 24 * time.Hour
	missingRevisit   = 7 * 24 * time.Hour
	deniedRevisit    = 30 * 24 * time.Hour
	maxBackoff       = 7 * 24 * time.Hour

	// maxSkipAge bounds trust in a feed hint that never moves (Atom `published`
	// fallback, RSS pubDate, date-only lastmod), so such pages are still revalidated.
	maxSkipAge    = 180 * 24 * time.Hour
	hintFreshness = 2 * discoveryRevisit
)

// LiveSource is one configured web source, already mapped from config.
type LiveSource struct {
	ID, Origin       string
	LyricMode        config.LyricMode
	ConfigHash       string
	Seeds            []string
	SitemapURLs      []string
	RobotsSitemaps   bool
	Rules            sources.LinkRules
	Content, Exclude []config.Selector
	Title            []config.SelectorPath
	Assets           []config.AssetRule
	AssetHosts       []string
	MaxPages         int // most hymn URLs kept in state; 0 means no cap
	JSONLD           bool
	StreamedSegments bool
}

type LiveConfig struct {
	UserAgent   string
	MaxRequests int64
	MaxDuration time.Duration
	MinSpacing  time.Duration // zero means DefaultMinSpacing
	ConfigHash  string        // whole-config fingerprint for crawl_runs
	Sources     []LiveSource
}

type LiveSummary struct {
	RunID, Outcome string
	Fetched        int64 // content responses received
	Saved          int64 // hymns stored
	ParserFailures int64
	Fallbacks      int64 // hymns extracted with the body fallback
	Queued         int64 // newly queued URLs
	Skipped        int64 // discovered links not queued
	Capped         int64 // new hymn links not queued because max_pages was reached
	NotModified    int64 // 304 responses for hymns
	Unchanged      int64 // hymns not fetched: feed/sitemap time not newer than the last fetch
	Advanced       int64 // hymns made due early by a newer feed/sitemap hint
	Outdated       int64 // stored hymns made due at run start because their source's selectors changed
}

// RunLive crawls the configured sources until nothing is due or a cap or
// signal ends the run. The queue lives in store, so a rerun resumes the work.
func RunLive(ctx context.Context, store *state.Store, cfg LiveConfig, logger *slog.Logger) (LiveSummary, error) {
	return runLive(ctx, store, cfg, logger, fetchOptions{})
}

type liveSource struct {
	LiveSource
	parserVersion string
	stopped       bool
	stopReason    string
	noResponse    int
	responses     int   // requests that got an HTTP response this run
	challenges    int   // responses redirected to a bot challenge this run
	hymnURLs      int64 // hymn URLs in state, counted once per run when MaxPages > 0
	hymnsCounted  bool
	capLogged     bool
}

type liveRun struct {
	store   *state.Store
	f       *Fetcher
	logger  *slog.Logger
	now     func() time.Time
	sources []*liveSource
	mu      sync.Mutex // guards sum and classes while source workers run
	sum     LiveSummary
	classes [5]int64
	started time.Time
	runEnd  time.Time // nothing is rescheduled before this: a URL is attempted once per run
}

func runLive(ctx context.Context, store *state.Store, cfg LiveConfig, logger *slog.Logger, opt fetchOptions) (LiveSummary, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if err := validateLive(cfg); err != nil {
		return LiveSummary{}, err
	}
	if err := checkLiveProvenance(ctx, store, cfg.Sources); err != nil {
		return LiveSummary{}, err
	}
	for _, src := range cfg.Sources {
		err := store.UpsertSource(ctx, state.Source{
			ID: src.ID, Origin: src.Origin, LyricMode: src.LyricMode, Enabled: true, ConfigHash: src.ConfigHash,
			AssetHosts: src.AssetHosts,
		})
		if err != nil {
			return LiveSummary{}, err
		}
	}
	if opt.now == nil {
		opt.now = time.Now
	}
	started := opt.now().UTC()
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return LiveSummary{}, err
	}
	runID := started.Format("20060102T150405Z") + "-" + hex.EncodeToString(suffix[:])
	err := store.StartRun(ctx, state.Run{
		ID: runID, StartedAt: started, CodeVersion: "hymncrawl/" + extract.Version, ConfigHash: cfg.ConfigHash,
	})
	if err != nil {
		return LiveSummary{}, err
	}
	r := &liveRun{store: store, logger: logger, now: opt.now, started: started, sum: LiveSummary{RunID: runID}}
	outcome, runErr := r.run(ctx, runID, cfg, opt)
	r.sum.Outcome = outcome

	finishCtx, cancel := context.WithTimeout(context.Background(), finishTimeout)
	defer cancel()
	finishErr := store.FinishRun(finishCtx, runID, state.RunFinish{
		FinishedAt: r.now().UTC(), Outcome: outcome, ResponseCounts: r.classes,
		ChangedPages: r.sum.Saved, ExtractionFailures: r.sum.ParserFailures,
	})
	if finishErr != nil {
		finishErr = fmt.Errorf("finish run %s: %w", runID, finishErr)
	}
	msg := "crawl finished"
	if outcome != OutcomeDone {
		msg += "; rerun with the same -state to resume"
	}
	logger.Info(msg, "run", runID, "outcome", outcome, "fetched", r.sum.Fetched, "saved", r.sum.Saved,
		"parser_failures", r.sum.ParserFailures, "fallbacks", r.sum.Fallbacks, "queued", r.sum.Queued, "skipped", r.sum.Skipped, "capped", r.sum.Capped,
		"not_modified", r.sum.NotModified, "unchanged", r.sum.Unchanged, "advanced", r.sum.Advanced, "outdated", r.sum.Outdated)
	return r.sum, errors.Join(runErr, finishErr)
}

// extractionVersion identifies the extractor and the selectors that shape its
// output, so a selector change forces re-extraction instead of a 304.
func extractionVersion(content, exclude []config.Selector, title []config.SelectorPath) string {
	return versionHash(textVersionInput(content, exclude, title))
}

// sourceVersion extends extractionVersion with the asset rules and hosts, only when rules exist.
func sourceVersion(src LiveSource) string {
	in := textVersionInput(src.Content, src.Exclude, src.Title)
	// Appended only when set so existing sources keep their stored versions.
	suffix := ""
	if src.JSONLD {
		suffix = "|jsonld"
	}
	if len(src.Assets) == 0 {
		if src.JSONLD {
			return versionHash(in + suffix)
		}
		return extractionVersion(src.Content, src.Exclude, src.Title)
	}
	for _, a := range src.Assets {
		within := make([]string, len(a.Within))
		for i, w := range a.Within {
			within[i] = w.String()
		}
		in += fmt.Sprint("|asset|", a.Type, "|", a.Tag, "|", strings.Join(within, ","), "|", a.URL.String(), "|", a.Drive)
	}
	return versionHash(in + "|hosts|" + strings.Join(src.AssetHosts, ",") + suffix)
}

func textVersionInput(content, exclude []config.Selector, title []config.SelectorPath) string {
	in := fmt.Sprint(content, "|", exclude)
	if len(title) > 0 {
		rules := make([]string, len(title))
		for i, t := range title {
			rules[i] = t.String()
		}
		in += "|" + strings.Join(rules, ",")
	}
	return in
}

func versionHash(in string) string {
	sum := sha256.Sum256([]byte(in))
	return extract.Version + "+" + hex.EncodeToString(sum[:])[:12]
}

func validateLive(cfg LiveConfig) error {
	if len(cfg.Sources) == 0 {
		return errors.New("crawl: no sources to crawl")
	}
	if strings.TrimSpace(cfg.UserAgent) == "" || strings.TrimSpace(cfg.ConfigHash) == "" {
		return errors.New("crawl: user agent and config hash are required")
	}
	seen := make(map[string]bool)
	for _, src := range cfg.Sources {
		if strings.TrimSpace(src.ID) == "" || seen[src.ID] {
			return fmt.Errorf("crawl: blank or duplicate source ID %q", src.ID)
		}
		seen[src.ID] = true
	}
	return nil
}

// checkLiveProvenance refuses to relabel an existing corpus under a changed origin.
func checkLiveProvenance(ctx context.Context, store *state.Store, srcs []LiveSource) error {
	hymns, err := store.ReadActiveHymns(ctx)
	if err != nil {
		return err
	}
	for _, src := range srcs {
		for _, h := range hymns {
			if h.SourceID == src.ID && (h.Origin != src.Origin || !strings.HasPrefix(h.URL, src.Origin+"/")) {
				return fmt.Errorf("active hymn provenance differs from configured source %q; use a new -state database", src.ID)
			}
		}
	}
	return nil
}

func (r *liveRun) run(ctx context.Context, runID string, cfg LiveConfig, opt fetchOptions) (string, error) {
	fcfg := Config{UserAgent: cfg.UserAgent, MaxRequests: cfg.MaxRequests, MaxDuration: cfg.MaxDuration, MinSpacing: cfg.MinSpacing}
	for _, src := range cfg.Sources {
		fcfg.Origins = append(fcfg.Origins, Origin{URL: src.Origin, Paths: []string{"/"}})
		r.sources = append(r.sources, &liveSource{LiveSource: src, parserVersion: sourceVersion(src)})
	}
	for _, s := range r.sources {
		n, err := r.store.AdvanceOutdatedHymns(ctx, s.ID, s.parserVersion, r.now())
		if err != nil {
			return r.endOf(ctx, "", err)
		}
		r.sum.Outdated += n
		if n > 0 {
			r.logger.Info("selectors changed; stored hymns due now", "source", s.ID, "hymns", n)
		}
	}
	f, err := newFetcherWithOptions(ctx, r.store, runID, fcfg, opt)
	if err != nil {
		return OutcomeError, err
	}
	defer f.Close()
	r.f = f
	r.runEnd = roundUpSecond(r.now().Add(f.opt.run))
	if end, err := r.seed(ctx); end != "" || err != nil {
		return r.endOf(ctx, end, err)
	}
	if end, err := r.crawl(ctx); end != "" || err != nil {
		return end, err
	}
	return r.finalOutcome(ctx)
}

// crawl runs one worker per source; requests to one host stay serialized by the
// fetcher. The first worker to end the run wins and cancels the others. It
// returns "" and nil when every worker ran out of due work.
func (r *liveRun) crawl(parent context.Context) (string, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var wg sync.WaitGroup
	var once sync.Once
	var runEnd string
	var runErr error
	for _, s := range r.sources {
		if s.stopped {
			continue
		}
		wg.Go(func() {
			end, err := r.work(ctx, s)
			if end == "" && err == nil {
				return
			}
			once.Do(func() {
				runEnd, runErr = r.endOf(parent, end, err)
				cancel()
			})
		})
	}
	wg.Wait()
	return runEnd, runErr
}

// work processes s's due URLs until it has none, stops, or the run ends.
func (r *liveRun) work(ctx context.Context, s *liveSource) (string, error) {
	for !s.stopped {
		if ctx.Err() != nil {
			return OutcomeInterrupted, nil
		}
		u, err := r.nextDueFor(ctx, s)
		if err != nil || u == nil {
			return "", err
		}
		if end, err := r.process(ctx, s, *u); end != "" || err != nil {
			return end, err
		}
	}
	return "", nil
}

func (r *liveRun) add(p *int64, n int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	*p += n
}

// endOf maps a step's result to the run outcome and error; a failure caused by
// cancellation is an interruption, not an error.
func (r *liveRun) endOf(ctx context.Context, end string, err error) (string, error) {
	switch {
	case err == nil:
		return end, nil
	case ctx.Err() != nil:
		return OutcomeInterrupted, nil
	}
	return OutcomeError, err
}

// seed queues each source's seeds and robots sitemap hints; queuing is idempotent.
func (r *liveRun) seed(ctx context.Context) (string, error) {
	for _, s := range r.sources {
		now := r.now()
		for _, seed := range s.Seeds {
			if !r.f.InScope(seed) {
				r.logger.Warn("seed is outside the source scope; skipped", "source", s.ID, "url", seed)
				continue
			}
			kind := state.URLKindListing
			if s.Rules.Classify(seed) == sources.LinkPage {
				kind = state.URLKindHymn
			}
			if _, err := r.queue(ctx, s, seed, kind, now, time.Time{}); err != nil {
				return "", err
			}
		}
		for _, sm := range s.SitemapURLs {
			if !r.f.InScope(sm) {
				r.logger.Warn("sitemap URL is outside the source scope; skipped", "source", s.ID, "url", sm)
				continue
			}
			if _, err := r.queue(ctx, s, sm, state.URLKindSitemap, now, time.Time{}); err != nil {
				return "", err
			}
		}
		if !s.RobotsSitemaps {
			continue
		}
		hints, err := r.f.Sitemaps(ctx, s.Origin)
		if err != nil {
			handled, end, abort := r.handleStop(ctx, s, err)
			if !handled {
				return "", err
			}
			if end != "" || abort != nil {
				return end, abort
			}
			continue
		}
		inScope := 0
		for _, hint := range hints {
			if !r.f.InScope(hint) {
				continue
			}
			inScope++
			if _, err := r.queue(ctx, s, hint, state.URLKindSitemap, now, time.Time{}); err != nil {
				return "", err
			}
		}
		if len(hints) > 0 && inScope == 0 {
			r.logger.Warn("robots sitemap hints are all off-origin (http/www variant?)", "source", s.ID, "hints", len(hints))
		}
	}
	return "", nil
}

// queue adds a discovered URL; a URL that is out of scope or owned by another
// source or kind is counted as skipped. A hymn's feed/sitemap updated time is
// kept as a skip hint unless it lies implausibly in the future. A hint newer than
// the hymn's last success also makes it due now (see hintNewer).
func (r *liveRun) queue(ctx context.Context, s *liveSource, link, kind string, now, updated time.Time) (int64, error) {
	if !r.f.InScope(link) {
		r.add(&r.sum.Skipped, 1)
		return 0, nil
	}
	prev, readErr := r.store.ReadURL(ctx, link)
	if readErr != nil && !errors.Is(readErr, sql.ErrNoRows) {
		return 0, readErr
	}
	isNew := errors.Is(readErr, sql.ErrNoRows)
	if isNew && kind == state.URLKindHymn && s.MaxPages > 0 {
		if !s.hymnsCounted {
			n, err := r.store.CountURLs(ctx, s.ID, state.URLKindHymn)
			if err != nil {
				return 0, err
			}
			s.hymnURLs, s.hymnsCounted = n, true
		}
		if s.hymnURLs >= int64(s.MaxPages) {
			r.add(&r.sum.Capped, 1)
			if !s.capLogged {
				s.capLogged = true
				r.logger.Info("max_pages reached; new hymn links skipped", "source", s.ID, "max_pages", s.MaxPages)
			}
			return 0, nil
		}
	}
	seed := state.URLSeed{SourceID: s.ID, URL: link, Kind: kind, DiscoveredAt: now, NextFetchAt: now}
	if kind == state.URLKindHymn && !updated.IsZero() && !updated.After(now.Add(time.Hour)) {
		// Rounding up keeps a sub-second edit newer than a fetch in the same second.
		seed.ListedUpdatedAt, seed.ListedSeenAt = roundUpSecond(updated), now
	}
	id, err := r.store.QueueURL(ctx, seed)
	if errors.Is(err, state.ErrURLConflict) {
		r.add(&r.sum.Skipped, 1)
		r.logger.Info("URL already queued for another source or kind; skipped", "source", s.ID, "url", link, "kind", kind)
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if isNew {
		r.add(&r.sum.Queued, 1)
		if kind == state.URLKindHymn && s.hymnsCounted {
			s.hymnURLs++
		}
	}
	if kind == state.URLKindHymn && readErr == nil && r.hintNewer(prev, seed.ListedUpdatedAt, now) {
		if err := r.store.DeferURL(ctx, id, now); err != nil {
			return 0, err
		}
		r.add(&r.sum.Advanced, 1)
		r.logger.Debug("newer feed hint; hymn revisit pulled forward", "source", s.ID, "url", link)
	}
	return id, nil
}

// hintNewer reports whether a hint postdates a successfully fetched hymn that is
// not yet due. Failure schedules and URLs already attempted this run are left alone.
func (r *liveRun) hintNewer(prev state.URLState, hint, now time.Time) bool {
	lastOK := prev.LastFetchKind == state.FetchSuccess || prev.LastFetchKind == state.FetchNotModified
	return !hint.IsZero() && lastOK && !prev.LastSuccessAt.IsZero() && hint.After(prev.LastSuccessAt) &&
		prev.LastFetchAt.Before(r.started) && prev.NextFetchAt.After(now)
}

// duePass is one tier of nextDue: URL kinds ("" = any) and whether to take only
// never-fetched URLs.
type duePass struct {
	kinds        []string
	neverFetched bool
}

// dueTiers orders nextDue: sitemaps and feeds first so hymn hints are fresh,
// then never-fetched pages so new URLs are not starved by a revisit backlog,
// then everything else due (revisits, retries, missing rechecks).
var dueTiers = []duePass{
	{kinds: []string{state.URLKindSitemap, state.URLKindFeed}},
	{kinds: []string{""}, neverFetched: true},
	{kinds: []string{""}},
}

// dueFor returns s's earliest due URL of one tier, or nil.
func (r *liveRun) dueFor(ctx context.Context, s *liveSource, pass duePass, now time.Time) (*state.URLState, error) {
	var best *state.URLState
	for _, k := range pass.kinds {
		due, err := r.store.DueURLs(ctx, state.DueQuery{Now: now, SourceID: s.ID, Kind: k, NeverFetched: pass.neverFetched, Limit: 1})
		if err != nil {
			return nil, err
		}
		if len(due) == 0 {
			continue
		}
		u := due[0]
		if best == nil || earlierDue(u, *best) {
			best = &u
		}
	}
	return best, nil
}

func earlierDue(a, b state.URLState) bool {
	return a.NextFetchAt.Before(b.NextFetchAt) || a.NextFetchAt.Equal(b.NextFetchAt) && a.ID < b.ID
}

// nextDueFor returns s's earliest due URL from the first tier in dueTiers that has any.
func (r *liveRun) nextDueFor(ctx context.Context, s *liveSource) (*state.URLState, error) {
	now := r.now()
	for _, pass := range dueTiers {
		u, err := r.dueFor(ctx, s, pass, now)
		if err != nil || u != nil {
			return u, err
		}
	}
	return nil, nil
}

// finalOutcome is called when no running source has due URLs.
func (r *liveRun) finalOutcome(ctx context.Context) (string, error) {
	now := r.now()
	pending, spacingOnly := false, true
	for _, s := range r.sources {
		if !s.stopped {
			continue
		}
		due, err := r.store.DueURLs(ctx, state.DueQuery{Now: now, SourceID: s.ID, Limit: 1})
		if err != nil {
			return OutcomeError, err
		}
		if len(due) > 0 {
			pending = true
			spacingOnly = spacingOnly && s.stopReason == OutcomeMaxDuration
		}
	}
	switch {
	case !pending:
		return OutcomeDone, nil
	case spacingOnly:
		return OutcomeMaxDuration, nil
	default:
		return OutcomeSourcesStopped, nil
	}
}

func (r *liveRun) stop(s *liveSource, reason string, retryAt time.Time, err error) {
	s.stopped, s.stopReason = true, reason
	r.logger.Warn("source stopped for this run", "source", s.ID, "reason", reason, "retry_at", retryAt, "error", err)
}

// handleStop applies run-level and source-level handling of a Fetch or Sitemaps
// error. handled is false for errors that describe a single URL.
func (r *liveRun) handleStop(ctx context.Context, s *liveSource, err error) (handled bool, end string, abort error) {
	var admission *AdmissionError
	var robotsErr *RobotsError
	switch {
	case ctx.Err() != nil:
		return true, OutcomeInterrupted, nil
	case r.f.runCtx.Err() == context.DeadlineExceeded:
		return true, OutcomeMaxDuration, nil
	case errors.Is(err, ErrRunStopped), errors.Is(err, state.ErrRunNotActive):
		return true, "", err
	case errors.As(err, &admission):
		if admission.Reason == state.DenialRunLimit {
			return true, OutcomeMaxRequests, nil
		}
		reason := string(admission.Reason)
		if admission.Reason == state.DenialHostSpacing {
			reason = OutcomeMaxDuration // the wait would pass the run deadline
		}
		r.stop(s, reason, admission.RetryAt, err)
		return true, "", nil
	case errors.Is(err, errPolicyExpired):
		// Fallback only: crawl-delay is at least the policy lifetime, so a refetch cannot help.
		// The robots policy lapses before the host's pacing allows the next request.
		r.stop(s, "robots-expired", time.Time{}, err)
		return true, "", nil
	case errors.Is(err, ErrHostStopped):
		r.stop(s, "host-stopped", time.Time{}, err)
		return true, "", nil
	case errors.As(err, &robotsErr):
		r.stop(s, "robots-unavailable", robotsErr.RetryAt, err)
		return true, "", nil
	}
	return false, "", nil
}

// notBefore keeps a URL's next fetch outside the current run.
func (r *liveRun) notBefore(t time.Time) time.Time { return maxTime(t, r.runEnd) }

func backoff(now time.Time, failures int64) time.Time {
	return roundUpSecond(now.Add(min(time.Hour<<min(failures, 8), maxBackoff)))
}

// responseStatus maps a status outside the recordable range to 0 (no response).
func responseStatus(n int) int {
	if n < 100 || n > 599 {
		return 0
	}
	return n
}

// process fetches one due URL and records its outcome. A non-empty end ends
// the run; an error aborts it.
func (r *liveRun) process(ctx context.Context, s *liveSource, u state.URLState) (string, error) {
	kind := HTML
	if u.Kind == state.URLKindSitemap || u.Kind == state.URLKindFeed {
		kind = XML
	}
	req := Request{URL: u.URL, Kind: kind}
	if u.Kind == state.URLKindHymn {
		current := u.ParserVersion == s.parserVersion && u.ContentHash != "" && !u.LastSuccessAt.IsZero()
		if current && r.hintUnchanged(u) {
			// Nothing was fetched, so only the schedule moves; history stays as the last real fetch.
			r.add(&r.sum.Unchanged, 1)
			return "", r.store.DeferURL(ctx, u.ID, r.notBefore(roundUpSecond(r.now().Add(hymnRevisit))))
		}
		if current {
			// Without current extraction a 304 could not re-extract, so validators are sent only then.
			v := Validators{URL: u.URL}
			if u.ETag != "" && validETag(u.ETag) {
				v.ETag = u.ETag
			}
			if u.LastModified != "" && validLastModified(u.LastModified) {
				v.LastModified = u.LastModified
			}
			if v.ETag != "" || v.LastModified != "" {
				req.Validators = v
			}
		}
	}
	res, err := r.f.Fetch(ctx, req)
	now := r.now()
	if err != nil {
		if handled, end, abort := r.handleStop(ctx, s, err); handled {
			return end, abort
		}
	}
	// A fetched page is stored even if the run was just interrupted.
	ctx = context.WithoutCancel(ctx)
	record := func(out state.FetchOutcome) error {
		out.FetchedAt = now
		return r.store.RecordFetch(ctx, u.ID, out)
	}
	failure := func(status int, next time.Time) (string, error) {
		return "", record(state.FetchOutcome{Kind: state.FetchFailure, HTTPStatus: status, NextFetchAt: r.notBefore(next)})
	}
	switch {
	// A rejected redirect (e.g. a bot-protection interstitial) is transient, so it takes normal backoff below.
	case !errors.Is(err, ErrRedirect) && (errors.Is(err, ErrRobotsDisallowed) || errors.Is(err, ErrDestination)):
		return failure(0, roundUpSecond(now.Add(deniedRevisit)))
	case errors.Is(err, ErrAlreadyAttempted):
		return failure(0, backoff(now, u.FailureCount))
	case res.Status == 0, err != nil && !errors.Is(err, ErrResponse) && !errors.Is(err, ErrRedirect):
		// No usable response (network, TLS, timeout, or a failure on a later hop).
		r.logger.Warn("request failed without a response", "source", s.ID, "url", u.URL, "error", err)
		s.noResponse++
		if s.noResponse >= maxNoResponse {
			r.stop(s, reasonUnreachable, time.Time{}, err)
		}
		return failure(0, backoff(now, u.FailureCount))
	}
	s.noResponse = 0
	r.add(&r.sum.Fetched, 1)
	s.responses++
	if n := responseStatus(res.Status); n != 0 {
		r.add(&r.classes[n/100-1], 1)
	}
	switch {
	case !res.PauseUntil.IsZero():
		r.stop(s, "host-paused", res.PauseUntil, nil)
		return failure(responseStatus(res.Status), roundUpSecond(maxTime(backoff(now, u.FailureCount), res.PauseUntil)))
	case res.Status == http.StatusNotFound || res.Status == http.StatusGone:
		return "", record(state.FetchOutcome{Kind: state.FetchMissing, HTTPStatus: res.Status,
			NextFetchAt: r.notBefore(roundUpSecond(now.Add(missingRevisit)))})
	case res.Status == http.StatusNotModified && err == nil && res.URL == u.URL && u.Kind == state.URLKindHymn:
		out := state.FetchOutcome{Kind: state.FetchNotModified, HTTPStatus: http.StatusNotModified,
			NextFetchAt: r.notBefore(roundUpSecond(now.Add(hymnRevisit)))}
		if res.Validators.URL == u.URL {
			out.ETag, out.LastModified = res.Validators.ETag, res.Validators.LastModified
		}
		r.add(&r.sum.NotModified, 1)
		return "", record(out)
	case res.Status != http.StatusOK || err != nil:
		if errors.Is(err, ErrRedirect) {
			r.logger.Warn("redirect rejected; retrying with backoff", "source", s.ID, "url", u.URL, "status", res.Status, "error", err)
		}
		out, recErr := failure(responseStatus(res.Status), backoff(now, u.FailureCount))
		if errors.Is(err, ErrBotChallenge) {
			s.challenges++
			if s.challenges >= botChallengeMin && float64(s.challenges) >= botChallengeShare*float64(s.responses) {
				r.stop(s, reasonBotChallenge, time.Time{}, err)
			}
		}
		return out, recErr
	}
	return "", r.handleOK(ctx, s, u, res, now)
}

// hintUnchanged reports whether a fresh feed/sitemap hint says the hymn has not
// changed since its last successful fetch.
func (r *liveRun) hintUnchanged(u state.URLState) bool {
	now := r.now()
	lastOK := u.LastFetchKind == state.FetchSuccess || u.LastFetchKind == state.FetchNotModified
	return lastOK && !u.ListedUpdatedAt.IsZero() && !u.ListedUpdatedAt.After(u.LastSuccessAt) &&
		now.Sub(u.ListedSeenAt) <= hintFreshness && now.Sub(u.LastSuccessAt) < maxSkipAge
}

// handleOK stores a 200 response according to the queued URL's kind.
func (r *liveRun) handleOK(ctx context.Context, s *liveSource, u state.URLState, res Result, now time.Time) error {
	parserFailure := func(id int64, cause error) error {
		r.add(&r.sum.ParserFailures, 1)
		r.logger.Warn("response could not be parsed", "source", s.ID, "url", res.URL, "error", cause)
		return r.store.RecordFetch(ctx, id, state.FetchOutcome{Kind: state.FetchParserFailure, HTTPStatus: http.StatusOK,
			FetchedAt: now, NextFetchAt: r.notBefore(backoff(now, u.FailureCount))})
	}
	final := res.URL
	if u.Kind != state.URLKindHymn {
		return r.handleDiscovery(ctx, s, u, res, now, parserFailure)
	}
	if final == u.URL {
		return r.saveHymn(ctx, s, u.ID, u.FailureCount, res, now, parserFailure)
	}
	// Redirect: index the final page under its own URL, and retire the original.
	r.logger.Info("hymn URL redirected", "source", s.ID, "from", u.URL, "to", final)
	if r.f.InScope(final) && s.Rules.Classify(final) == sources.LinkPage {
		id, err := r.queue(ctx, s, final, state.URLKindHymn, now, time.Time{})
		if err != nil {
			return err
		}
		if id != 0 {
			if err := r.saveHymn(ctx, s, id, 0, res, now, parserFailure); err != nil {
				return err
			}
		}
	} else {
		r.add(&r.sum.Skipped, 1)
	}
	return r.store.RecordFetch(ctx, u.ID, state.FetchOutcome{Kind: state.FetchFailure, FetchedAt: now,
		NextFetchAt: roundUpSecond(now.Add(deniedRevisit))})
}

func (r *liveRun) saveHymn(ctx context.Context, s *liveSource, id, failures int64, res Result, now time.Time,
	parserFailure func(int64, error) error) error {
	rd, err := decodeHTML(res.Body, res.ContentType)
	if err != nil {
		return parserFailure(id, err)
	}
	base, err := url.Parse(res.URL)
	if err != nil {
		return parserFailure(id, err)
	}
	page, err := extract.ExtractAll(rd, extract.Rules{Content: s.Content, Exclude: s.Exclude, Title: s.Title,
		Assets: s.Assets, AssetHosts: s.AssetHosts, Base: base, JSONLD: s.JSONLD,
		StreamedSegments: s.StreamedSegments})
	if err != nil {
		return parserFailure(id, err)
	}
	if page.Fallback {
		r.add(&r.sum.Fallbacks, 1)
		r.logger.Warn("content selectors matched nothing (template drift?)", "source", s.ID, "url", res.URL)
	}
	if page.TitleFallback {
		r.logger.Warn("title selectors matched nothing (template drift?)", "source", s.ID, "url", res.URL)
	}
	out := state.FetchOutcome{Kind: state.FetchSuccess, HTTPStatus: http.StatusOK, FetchedAt: now,
		NextFetchAt: r.notBefore(roundUpSecond(now.Add(hymnRevisit)))}
	if res.Validators.URL == res.URL {
		out.ETag, out.LastModified = res.Validators.ETag, res.Validators.LastModified
	}
	err = r.store.SaveHymnFetch(ctx, state.Hymn{SourceID: s.ID, URL: res.URL, Title: page.Title, Lyrics: page.Text,
		Assets: page.Assets, ParserVersion: s.parserVersion}, out)
	if err != nil {
		return err
	}
	r.add(&r.sum.Saved, 1)
	return nil
}

func (r *liveRun) handleDiscovery(ctx context.Context, s *liveSource, u state.URLState, res Result, now time.Time,
	parserFailure func(int64, error) error) error {
	base, err := url.Parse(res.URL)
	if err != nil {
		return parserFailure(u.ID, err)
	}
	var links []discovered
	switch u.Kind {
	case state.URLKindListing:
		rd, err := decodeHTML(res.Body, res.ContentType)
		if err != nil {
			return parserFailure(u.ID, err)
		}
		found, err := sources.ParseHTMLLinks(base, rd, s.Rules)
		if err != nil {
			return parserFailure(u.ID, err)
		}
		r.add(&r.sum.Skipped, int64(found.Skipped))
		for _, l := range found.Follow {
			links = append(links, discovered{url: l, kind: state.URLKindListing})
		}
		for _, l := range found.Pages {
			links = append(links, discovered{url: l, kind: state.URLKindHymn})
		}
	default:
		found, err := sources.ParseDiscoveryXML(base, bytes.NewReader(res.Body))
		if err != nil {
			return parserFailure(u.ID, err)
		}
		r.add(&r.sum.Skipped, int64(found.Skipped))
		for _, l := range found.Sitemaps {
			links = append(links, discovered{url: l.URL, kind: state.URLKindSitemap})
		}
		for _, l := range found.Pages {
			// XML entries are not filtered by LinkRules, so classify them here.
			switch s.Rules.Classify(l.URL) {
			case sources.LinkPage:
				links = append(links, discovered{url: l.URL, kind: state.URLKindHymn, updated: l.Updated})
			case sources.LinkFollow:
				links = append(links, discovered{url: l.URL, kind: state.URLKindListing})
			default:
				r.add(&r.sum.Skipped, 1)
			}
		}
		if len(links) == 0 && found.Skipped > 0 {
			r.logger.Warn("all entries were off-origin or unsafe (http/www variant?)", "source", s.ID, "url", res.URL,
				"skipped", found.Skipped)
		}
	}
	for _, l := range links {
		if _, err := r.queue(ctx, s, l.url, l.kind, now, l.updated); err != nil {
			return err
		}
	}
	return r.store.RecordFetch(ctx, u.ID, state.FetchOutcome{Kind: state.FetchSuccess, HTTPStatus: http.StatusOK,
		FetchedAt: now, NextFetchAt: r.notBefore(roundUpSecond(now.Add(discoveryRevisit)))})
}

type discovered struct {
	url, kind string
	updated   time.Time
}

// decodeHTML returns a UTF-8 reader; valid UTF-8 is trusted over the declared charset.
func decodeHTML(body []byte, contentType string) (io.Reader, error) {
	if utf8.Valid(body) {
		return bytes.NewReader(body), nil
	}
	return charset.NewReader(bytes.NewReader(body), contentType)
}
