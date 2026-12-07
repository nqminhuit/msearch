package crawl

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"msearch/internal/robots"
	"msearch/internal/state"
)

const (
	// DefaultMinSpacing is the gap between requests to one host unless configured.
	DefaultMinSpacing = 5 * time.Second
	// MinSpacingFloor is the lowest accepted MinSpacing.
	MinSpacingFloor = 1 * time.Second
	runTimeout      = 15 * time.Minute
	requestTimeout  = 20 * time.Second
	pauseFallback   = 24 * time.Hour
	writeTimeout    = 2 * time.Second
	maxRedirects    = 3
)

// Config is a caller-supplied, reviewed scope; it is not live CLI configuration.
// UserAgent must begin with a robots product token, optionally followed by a
// version and contact information, e.g. OfflineCrawler/0.1 (+contact).
type Config struct {
	UserAgent string
	Origins   []Origin
	// Zero keeps the defaults (60 requests, 15 minutes). MaxRequests sets the
	// run and per-host caps; MaxDuration replaces the run timeout. Negative is invalid.
	MaxRequests int64
	MaxDuration time.Duration
	// Zero means DefaultMinSpacing; nonzero values below MinSpacingFloor are invalid.
	// Jitter adds up to 60% of it per request.
	MinSpacing time.Duration
}

type Kind uint8

const (
	HTML Kind = iota + 1
	XML
)

// Validators are tied to the exact canonical URL returned by a prior fetch.
// An empty URL disables conditional GET, as does omitting both validators.
type Validators struct {
	URL          string
	ETag         string
	LastModified string
}

type Request struct {
	URL        string
	Kind       Kind
	Validators Validators
}

// Result describes the last content response observed (not the robots check).
// Body is present only on a successful 200; discard it if Fetch returns an
// error. PauseUntil is nonzero on a successfully persisted host pause.
type Result struct {
	URL         string
	Status      int
	ContentType string // the single Content-Type header of a 200 response
	Validators  Validators
	Body        []byte
	PauseUntil  time.Time
}

var (
	ErrRobotsDisallowed  = errors.New("crawl: robots policy disallows URL")
	ErrRobotsUnavailable = errors.New("crawl: no usable robots policy")
	ErrAlreadyAttempted  = errors.New("crawl: URL already attempted in this run")
	ErrHostStopped       = errors.New("crawl: host stopped for this run")
	ErrRunStopped        = errors.New("crawl: run stopped")
	ErrRedirect          = errors.New("crawl: redirect rejected")
	ErrBotChallenge      = errors.New("crawl: redirected to a bot challenge")
	errPolicyExpired     = errors.New("crawl: robots policy expired during pacing")
)

// AdmissionError is a durable gate denial. RetryAt, if set, is a lower bound;
// a run cap can only be reset by starting a new run.
type AdmissionError struct{ state.Admission }

func (e *AdmissionError) Error() string { return "crawl: request not admitted: " + string(e.Reason) }

// RobotsError signals that a policy check could not authorize content. Status
// refers to robots, not content. Review identifies a 401/403 robots response.
type RobotsError struct {
	Status  int
	RetryAt time.Time
	Review  bool
	Cause   error
}

func (e *RobotsError) Error() string {
	s := ErrRobotsUnavailable.Error()
	if e.Status != 0 {
		s += " (HTTP " + strconv.Itoa(e.Status) + ")"
	}
	if e.Cause != nil {
		s += ": " + e.Cause.Error()
	}
	return s
}

func (e *RobotsError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrRobotsUnavailable}
	}
	return []error{ErrRobotsUnavailable, e.Cause}
}

// Fetcher is shared by all adapters in one registered run. Fetch calls are
// safe for concurrent use: at most one is in flight per hostname, while different hosts proceed in
// parallel. Use a single Fetcher for that run; Close cancels pending work.
type Fetcher struct {
	store     *state.Store
	runID     string
	ua        string
	product   string
	origins   map[string][]string
	dial      safeDial
	transport *http.Transport
	runCtx    context.Context
	cancel    context.CancelFunc
	// mu guards the maps and fatal below, and gates; never hold it across I/O or waits.
	mu                    sync.Mutex
	gates                 map[string]chan struct{}
	opt                   fetchOptions
	minSpacing, maxJitter time.Duration
	attempted             map[string]bool
	// Short-lived robots policies kept for this run only; never persisted.
	runPolicies map[string]runPolicy
	stopped     map[string]bool
	delays      map[string]time.Duration
	fatal       error
}

type fetchOptions struct {
	loopback netip.AddrPort
	// Private test seam for multi-host tests; production leaves it empty.
	extraLoopbacks []netip.AddrPort
	now            func() time.Time
	wait           func(context.Context, time.Duration) error
	jitter         func() time.Duration
	limits         *state.RequestLimits // caps only; production always uses the defaults
	request        time.Duration
	run            time.Duration
}

// NewFetcher starts the work deadline. Call immediately after StartRun, with
// the run's context. Does not resolve names, dial, or perform database I/O.
func NewFetcher(ctx context.Context, store *state.Store, runID string, cfg Config) (*Fetcher, error) {
	return newFetcherWithOptions(ctx, store, runID, cfg, fetchOptions{})
}

func newFetcherWithOptions(ctx context.Context, store *state.Store, runID string, cfg Config, opt fetchOptions) (*Fetcher, error) {
	product := strings.SplitN(cfg.UserAgent, " ", 2)[0]
	product, _, _ = strings.Cut(product, "/")
	if cfg.MaxRequests < 0 || cfg.MaxDuration < 0 {
		return nil, errors.New("crawl: negative request or duration cap")
	}
	minSpacing := cfg.MinSpacing
	if minSpacing == 0 {
		minSpacing = DefaultMinSpacing
	}
	if minSpacing < MinSpacingFloor {
		return nil, errors.New("crawl: min spacing below 1s")
	}
	maxJitter := minSpacing / 5 * 3
	if _, err := robots.Parse(nil, product); err != nil || store == nil || strings.TrimSpace(runID) == "" ||
		len(cfg.UserAgent) > 512 || len(cfg.Origins) == 0 || strings.TrimSpace(cfg.UserAgent) != cfg.UserAgent {
		return nil, errors.New("crawl: invalid run, user agent, or empty scope")
	}
	for i := range len(cfg.UserAgent) {
		if b := cfg.UserAgent[i]; b < ' ' || b >= 0x7f {
			return nil, errors.New("crawl: invalid user agent")
		}
	}
	if opt.loopback.IsValid() && (!opt.loopback.Addr().IsLoopback() || opt.loopback.Port() == 0) {
		return nil, errors.New("crawl: invalid test listener pin")
	}
	seenPins := map[netip.AddrPort]bool{}
	if opt.loopback.IsValid() {
		seenPins[opt.loopback] = true
	}
	for _, pin := range opt.extraLoopbacks {
		if !pin.IsValid() || !pin.Addr().IsLoopback() || pin.Port() == 0 || seenPins[pin] {
			return nil, errors.New("crawl: invalid test listener pin")
		}
		seenPins[pin] = true
	}
	if opt.now == nil {
		opt.now = time.Now
	}
	if opt.wait == nil {
		opt.wait = waitContext
	}
	if opt.jitter == nil {
		opt.jitter = func() time.Duration { return time.Duration(rand.Int64N(int64(maxJitter) + 1)) }
	}
	limits := state.RequestLimits{PerRun: 60, PerHostPerRun: 20, PerHostPerDay: 100}
	if n := cfg.MaxRequests; n > 0 {
		limits = state.RequestLimits{PerRun: n, PerHostPerRun: n, PerHostPerDay: max(100, n)}
	}
	runLimit := runTimeout
	if cfg.MaxDuration > 0 {
		runLimit = cfg.MaxDuration
	}
	if v := opt.limits; v != nil {
		limits.PerRun = min(limits.PerRun, v.PerRun)
		limits.PerHostPerRun = min(limits.PerHostPerRun, v.PerHostPerRun)
		limits.PerHostPerDay = min(limits.PerHostPerDay, v.PerHostPerDay)
		if limits.PerRun < 0 || limits.PerHostPerRun < 0 || limits.PerHostPerDay < 0 {
			return nil, errors.New("crawl: invalid request limits")
		}
	}
	opt.limits = &limits
	if opt.request <= 0 || opt.request > requestTimeout {
		opt.request = requestTimeout
	}
	if opt.run <= 0 || opt.run > runLimit {
		opt.run = runLimit
	}
	resolver := &net.Resolver{PreferGo: true, StrictErrors: true}
	dial := &net.Dialer{FallbackDelay: -1}
	f := &Fetcher{
		store: store, runID: runID, opt: opt, minSpacing: minSpacing, maxJitter: maxJitter, ua: cfg.UserAgent, product: product,
		origins: make(map[string][]string), gates: make(map[string]chan struct{}),
		dial:      safeDial{lookup: resolver.LookupNetIP, dial: dial.DialContext, loopback: opt.loopback, extraLoopbacks: slices.Clone(opt.extraLoopbacks), hosts: make(map[string]bool)},
		attempted: make(map[string]bool), runPolicies: make(map[string]runPolicy), stopped: make(map[string]bool), delays: make(map[string]time.Duration),
	}
	for _, origin := range cfg.Origins {
		dst, err := parseTarget(origin.URL, nil)
		if err != nil || dst.url.EscapedPath() != "/" || dst.url.ForceQuery || dst.url.RawQuery != "" ||
			!f.dial.hostPermitted(dst) || len(origin.Paths) == 0 {
			return nil, fmt.Errorf("%w: invalid origin or empty path scope", ErrDestination)
		}
		if _, exists := f.origins[dst.origin]; exists {
			return nil, fmt.Errorf("%w: duplicate canonical origin", ErrDestination)
		}
		for _, p := range origin.Paths {
			u, err := url.Parse(p)
			if err != nil || !visibleASCII(p) || strings.ContainsAny(p, "?#\\") || !strings.HasPrefix(p, "/") ||
				p == "/robots.txt" || u.Host != "" || u.EscapedPath() != p || !validPath(u, false) {
				return nil, fmt.Errorf("%w: invalid path scope", ErrDestination)
			}
		}
		f.origins[dst.origin] = append([]string(nil), origin.Paths...)
		host, port, _ := canonicalAuthority(dst.url)
		f.dial.hosts[net.JoinHostPort(host, port)] = true
	}
	f.transport = transport(f.dial)
	f.runCtx, f.cancel = context.WithTimeout(ctx, opt.run)
	return f, nil
}

func (f *Fetcher) Close() {
	f.cancel()
	f.transport.CloseIdleConnections()
}

// Fetch checks robots and admission for the original URL and every followed
// redirect. Valid final statuses such as 404/429 are returned in Result; the
// caller owns queue outcomes. Robots redirects are never followed.
func (f *Fetcher) Fetch(ctx context.Context, req Request) (Result, error) {
	var media []string
	var limit int64
	switch req.Kind {
	case HTML:
		media, limit = []string{"text/html", "application/xhtml+xml"}, maxHTML
	case XML:
		media, limit = []string{"application/xml", "text/xml", "application/rss+xml", "application/atom+xml"}, maxXML
	default:
		return Result{}, errors.New("crawl: unknown content kind")
	}
	ctx, release, err := f.acquire(ctx, requestHost(req.URL))
	if err != nil {
		return Result{}, err
	}
	defer release()
	dst, err := f.contentTarget(req.URL, nil)
	if err != nil {
		return Result{}, err
	}
	var result Result
	for redirects := 0; ; redirects++ {
		if err := f.before(ctx, dst); err != nil {
			return result, err
		}
		v := Validators{}
		if req.Validators.URL == dst.url.String() {
			v = req.Validators
			if !validETag(v.ETag) || !validLastModified(v.LastModified) {
				return result, errors.New("crawl: invalid conditional validator")
			}
		}
		p, err := f.policy(ctx, dst)
		if err != nil {
			return result, err
		}
		if !p.allowed(dst.url) {
			return result, ErrRobotsDisallowed
		}
		r, err := f.attempt(ctx, dst, v, limit, media, p.expires)
		if errors.Is(err, errPolicyExpired) {
			// Pacing consumed a cached policy's remaining lifetime. Wait it
			// out so policy() refetches, then check again; no content was debited.
			if d := p.expires.Sub(f.opt.now()); d > 0 {
				if err := f.opt.wait(ctx, d); err != nil {
					return result, err
				}
			}
			p, err = f.policy(ctx, dst)
			if err != nil {
				return result, err
			}
			if !p.allowed(dst.url) {
				return result, ErrRobotsDisallowed
			}
			r, err = f.attempt(ctx, dst, v, limit, media, p.expires)
		}
		if r.Status != 0 {
			result = r.Result
		}
		if err != nil || !redirectStatus(r.Status) {
			return result, err
		}
		if redirects >= maxRedirects || r.location == "" {
			return result, ErrRedirect
		}
		next, err := f.contentTarget(r.location, dst.url)
		if err != nil {
			if botChallenge(r.location) {
				return result, fmt.Errorf("%w: %w: %w (location %s)", ErrRedirect, ErrBotChallenge, err, redactLocation(r.location))
			}
			return result, fmt.Errorf("%w: %w (location %s)", ErrRedirect, err, redactLocation(r.location))
		}
		if dst.url.Scheme == "https" && next.url.Scheme != "https" {
			return result, fmt.Errorf("%w: HTTPS downgrade", ErrRedirect)
		}
		dst = next
	}
}

// botChallenge reports whether a redirect location is Google's bot-challenge page.
func botChallenge(location string) bool {
	u, err := url.Parse(location)
	return err == nil && strings.EqualFold(u.Hostname(), "www.google.com") && strings.HasPrefix(u.Path, "/sorry/")
}

// redactLocation drops the query and fragment so opaque tokens stay out of errors and logs.
func redactLocation(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "unparsable"
	}
	return u.Scheme + "://" + u.Host + u.Path
}

// requestHost is the gate key; an unparsable URL maps to "" and fails later in contentTarget.
func requestHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func (f *Fetcher) gate(host string) chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.gates[host]
	if !ok {
		g = make(chan struct{}, 1)
		f.gates[host] = g
	}
	return g
}

func (f *Fetcher) fatalErr() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fatal
}

// setFatal keeps the first fatal error and returns it.
func (f *Fetcher) setFatal(err error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fatal == nil {
		f.fatal = err
	}
	return f.fatal
}

func (f *Fetcher) delay(host string) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.delays[host]
}

func (f *Fetcher) raiseDelay(host string, d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delays[host] = max(f.delays[host], d)
}

func (f *Fetcher) markStopped(host string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped[host] = true
}

func (f *Fetcher) markAttempted(raw string, v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v {
		f.attempted[raw] = true
	} else {
		delete(f.attempted, raw)
	}
}

// acquire applies the run deadline and takes host's gate. Call the returned
// func to release both.
func (f *Fetcher) acquire(ctx context.Context, host string) (context.Context, func(), error) {
	gate := f.gate(host)
	deadline, _ := f.runCtx.Deadline()
	ctx, cancel := context.WithDeadline(ctx, deadline)
	stop := context.AfterFunc(f.runCtx, func() {
		// The shared deadline was already applied above. Only propagate
		// explicit cancellation here so a race cannot change its error.
		if f.runCtx.Err() != context.DeadlineExceeded {
			cancel()
		}
	})
	select {
	case <-ctx.Done():
		stop()
		cancel()
		return nil, nil, ctx.Err()
	case <-f.runCtx.Done():
		stop()
		cancel()
		return nil, nil, f.runCtx.Err()
	case gate <- struct{}{}:
	}
	return ctx, func() { <-gate; stop(); cancel() }, nil
}

// Deadline is when the run's work deadline expires.
func (f *Fetcher) Deadline() time.Time {
	deadline, _ := f.runCtx.Deadline()
	return deadline
}

// InScope reports whether raw is already a canonical, fetchable content URL.
func (f *Fetcher) InScope(raw string) bool {
	dst, err := f.contentTarget(raw, nil)
	return err == nil && dst.url.String() == raw
}

// Sitemaps returns the Sitemap hints of origin's robots policy (nil when robots
// is missing). The hints are unvalidated; check each with InScope.
func (f *Fetcher) Sitemaps(ctx context.Context, origin string) ([]string, error) {
	ctx, release, err := f.acquire(ctx, requestHost(origin))
	if err != nil {
		return nil, err
	}
	defer release()
	dst, err := f.contentTarget(origin+"/", nil)
	if err != nil {
		return nil, err
	}
	p, err := f.policy(ctx, dst)
	if err != nil {
		return nil, err
	}
	return p.rules.Sitemaps(), nil
}

func redirectStatus(n int) bool {
	return n == 301 || n == 302 || n == 303 || n == 307 || n == 308
}

func (f *Fetcher) before(ctx context.Context, dst destination) error {
	if err := f.runCtx.Err(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fatal != nil {
		return f.fatal
	}
	if f.stopped[dst.url.Hostname()] {
		return ErrHostStopped
	}
	if f.attempted[dst.url.String()] {
		return ErrAlreadyAttempted
	}
	return nil
}

func spacing(delay, floor, jitter time.Duration) time.Duration {
	delay = max(delay, floor)
	if delay > math.MaxInt64-jitter {
		return math.MaxInt64
	}
	return delay + jitter
}

func (f *Fetcher) admit(ctx context.Context, dst destination, expires time.Time, jitter time.Duration) error {
	limits := *f.opt.limits
	limits.Spacing = spacing(f.delay(dst.url.Hostname()), f.minSpacing, jitter)
	for {
		if err := f.before(ctx, dst); err != nil {
			return err
		}
		now := f.opt.now()
		if !expires.IsZero() && !now.Before(expires) {
			return errPolicyExpired
		}
		a, err := f.store.AdmitRequest(ctx, f.runID, dst.url.String(), now, limits)
		if err != nil {
			return err
		}
		if a.Allowed {
			return nil
		}
		if a.Reason != state.DenialHostSpacing {
			return &AdmissionError{a}
		}
		next := a.RetryAt
		delta := next.Sub(now)
		// The run-deadline denial comes first: a refetch could not fit either.
		if deadline, ok := ctx.Deadline(); ok && delta > 0 && delta >= time.Until(deadline) {
			return &AdmissionError{state.Admission{Reason: state.DenialHostSpacing, RetryAt: next}}
		}
		if !expires.IsZero() && !next.Before(expires) {
			// Don't use stale policy after waiting, and don't debit content
			// to see whether a policy revalidation fits in the budget.
			return errPolicyExpired
		}
		if delta > 0 {
			if err := f.opt.wait(ctx, delta); err != nil {
				return err
			}
		}
	}
}

func waitContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
