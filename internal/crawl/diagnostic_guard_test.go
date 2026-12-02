package crawl

// The entire diagnostic is test-binary-only. Only the separately tagged
// manual entry constructs a real public transport; ordinary tests use fakes
// or a literal loopback pin. Nothing is linked into a project CLI.
import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"strings"
	"time"

	"msearch/internal/robots"
)

const (
	diagnosticHost    = "truongca.com"
	diagnosticOrigin  = "https://" + diagnosticHost
	diagnosticProduct = "MSearchDiagnostic"
	diagnosticPages   = 4
	diagnosticCap     = 1 + diagnosticPages
	diagnosticTimeout = 15 * time.Second
	diagnosticMaxAge  = 5 * time.Minute
	diagnosticJitter  = 2 * time.Second
)

func diagnosticPaths() [diagnosticCap]string {
	return [diagnosticCap]string{
		"/robots.txt",
		"/nhac/19542-tu-chon-luyen-hinh",
		"/nhac/37639-kia-ai",
		"/nhac/10194-dep-thay",
		"/nhac/38977-tam-tinh-dang-tien",
	}
}

func diagnosticScopeAllows(rawURL string) bool {
	for _, path := range diagnosticPaths() {
		if rawURL == diagnosticOrigin+path {
			return true
		}
	}
	return false
}

// Permit only a narrow bare ASCII mailbox, not a display name, quoted local
// part, mailto parameter, or any characters that can modify the UA comment.
func diagnosticContact(s string) bool {
	local, domain, ok := strings.Cut(s, "@")
	if !ok || len(s) > 254 || len(local) == 0 || len(local) > 64 ||
		local[0] == '.' || local[len(local)-1] == '.' || strings.Contains(local, "..") ||
		!validDNSName(strings.ToLower(domain)) {
		return false
	}
	for i := range len(s) {
		if s[i] >= 0x7f {
			return false
		}
	}
	for i := range len(local) {
		c := local[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._+-", rune(c))) {
			return false
		}
	}
	return true
}

type diagnosticReason string

const (
	diagnosticOK         diagnosticReason = "complete"
	diagnosticInput      diagnosticReason = "invalid-input"
	diagnosticCanceled   diagnosticReason = "canceled"
	diagnosticTransport  diagnosticReason = "transport"
	diagnosticDeadline   diagnosticReason = "request-timeout"
	diagnosticStatus     diagnosticReason = "http-status"
	diagnosticBlock      diagnosticReason = "access-block"
	diagnosticResponse   diagnosticReason = "invalid-response"
	diagnosticPolicy     diagnosticReason = "invalid-policy"
	diagnosticDenied     diagnosticReason = "robots-denied"
	diagnosticFresh      diagnosticReason = "policy-freshness"
	diagnosticExpired    diagnosticReason = "policy-expiry"
	diagnosticReviewStop diagnosticReason = "review-not-approved"
	diagnosticPacingStop diagnosticReason = "pacing"
)

type diagnosticResult struct {
	reason    diagnosticReason
	attempts  int
	statuses  [diagnosticCap]int // zero means no final HTTP status received
	elapsed   time.Duration
	freshness diagnosticFreshnessCode // set only for policy-freshness
}

func (r diagnosticResult) summary() string {
	summary := fmt.Sprintf("decision=%s attempts=%d statuses=%v elapsed=%s",
		r.reason, r.attempts, r.statuses[:r.attempts], r.elapsed.Round(time.Millisecond))
	if r.reason == diagnosticFresh && r.freshness != "" {
		summary += " freshness=" + string(r.freshness)
	}
	return summary
}

// This is the only data that crosses the policy review gate. In particular,
// the callback cannot see a request, headers, policy text, or the contact.
type diagnosticReview struct {
	product  string
	eligible int
	delay    time.Duration // effective minimum gap, before jitter
	expires  time.Time
	decision string
}

type diagnosticControls struct {
	now    func() time.Time
	wait   func(context.Context, time.Duration) error
	jitter func() time.Duration
	review func(context.Context, diagnosticReview) bool
}

// runDiagnostic has no URL or host inputs. Its single forward-only pass owns
// all debits, and returns only sanitized scalars, including on failure.
func runDiagnostic(ctx context.Context, contact string, rt http.RoundTripper, c diagnosticControls) (result diagnosticResult) {
	started := c.now()
	defer func() { result.elapsed = c.now().Sub(started) }()
	if !diagnosticContact(contact) || c.review == nil {
		result.reason = diagnosticInput
		return
	}
	var scope [diagnosticCap]destination
	for i, path := range diagnosticPaths() {
		d, err := parseTarget(diagnosticOrigin+path, nil)
		if err != nil || d.origin != diagnosticOrigin || d.url.RequestURI() != path {
			result.reason = diagnosticInput
			return
		}
		scope[i] = d
	}
	ua := diagnosticProduct + " (contact: mailto:" + contact + ")"
	var expires, finished time.Time
	var delay time.Duration
	for i, dst := range scope {
		if i > 0 {
			jitter := c.jitter()
			if jitter < 0 || jitter > diagnosticJitter {
				result.reason = diagnosticPacingStop
				return
			}
			// Separate adds cannot overflow even for the largest parsed delay.
			earliest := finished.Add(delay).Add(jitter)
			// Stop before any request if even the subsequent minimum gaps
			// could no longer fit in the usable policy lifetime.
			latest := expires
			for range diagnosticCap - i - 1 {
				latest = latest.Add(-delay)
			}
			result.reason = diagnosticPace(ctx, c, earliest, latest)
			if result.reason != diagnosticOK {
				return
			}
		}
		if ctx.Err() != nil {
			result.reason = diagnosticCanceled
			return
		}
		if i > 0 && !c.now().Before(expires) {
			result.reason = diagnosticExpired
			return
		}
		// Forever debit this position before invoking any transport (even DNS
		// and TLS failures). There is no other dispatch point or repeat path.
		result.attempts++
		var policy diagnosticReview
		result.statuses[i], policy, result.reason, result.freshness = diagnosticAttempt(ctx, rt, c.now, ua, dst, scope[1:])
		finished = c.now() // after the entire body was closed
		if result.reason != diagnosticOK {
			return
		}
		if i == 0 {
			expires, delay = policy.expires, policy.delay
			// Don't offer to begin a run whose four gaps alone cannot fit.
			if !finished.Before(expires) || delay >= expires.Sub(finished)/diagnosticPages {
				result.reason = diagnosticExpired
				return
			}
			reviewCtx, cancel := context.WithTimeout(ctx, expires.Sub(c.now()))
			approved := c.review(reviewCtx, policy)
			reviewErr := reviewCtx.Err()
			cancel()
			switch {
			case ctx.Err() != nil:
				result.reason = diagnosticCanceled
			case reviewErr != nil || !c.now().Before(expires):
				result.reason = diagnosticExpired
			case !approved:
				result.reason = diagnosticReviewStop
			}
			if result.reason != diagnosticOK {
				return
			}
		}
	}
	return
}

func diagnosticPace(ctx context.Context, c diagnosticControls, earliest, expires time.Time) diagnosticReason {
	if ctx.Err() != nil {
		return diagnosticCanceled
	}
	if !earliest.Before(expires) || !c.now().Before(expires) {
		return diagnosticExpired
	}
	if wait := earliest.Sub(c.now()); wait > 0 {
		if err := c.wait(ctx, wait); ctx.Err() != nil {
			return diagnosticCanceled
		} else if err != nil || c.now().Before(earliest) {
			return diagnosticPacingStop
		}
	}
	if !c.now().Before(expires) {
		return diagnosticExpired
	}
	return diagnosticOK
}

func diagnosticAttempt(parent context.Context, rt http.RoundTripper, now func() time.Time, ua string, dst destination, pages []destination) (int, diagnosticReview, diagnosticReason, diagnosticFreshnessCode) {
	var review diagnosticReview
	began := now()
	ctx, cancel := context.WithTimeout(parent, diagnosticTimeout)
	defer cancel()
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		Got1xxResponse: func(int, textproto.MIMEHeader) error { return errors.New("unexpected informational response") },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dst.url.String(), nil)
	if err != nil {
		return 0, review, diagnosticInput, ""
	}
	isPolicy := dst.url.Path == "/robots.txt"
	limit, media := int64(maxHTML), "text/html"
	if isPolicy {
		limit, media = robots.MaxBodyBytes, "text/plain"
		req.Header.Set("Cache-Control", "no-cache")
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", media)
	req.Header.Set("Accept-Encoding", "identity")
	req.Close = true
	resp, err := rt.RoundTrip(req) // no redirect, auth, cookie jar, or retry layer
	status := 0
	closed := false
	if resp != nil {
		if resp.StatusCode >= 100 && resp.StatusCode <= 599 {
			status = resp.StatusCode
		}
		if resp.Body != nil {
			defer func() {
				if !closed {
					_ = resp.Body.Close()
				}
			}()
		}
	}
	if err != nil || resp == nil || resp.Body == nil {
		return status, review, diagnosticFailure(parent, ctx, diagnosticTransport), ""
	}
	if diagnosticBlocked(resp.Header) || status == 401 || status == 403 || status == 429 || status == 503 {
		return status, review, diagnosticBlock, ""
	}
	if status != http.StatusOK {
		return status, review, diagnosticStatus, ""
	}
	body, err := diagnosticBody(resp, limit, media)
	closeErr := resp.Body.Close()
	closed = true
	if err != nil || closeErr != nil {
		return status, review, diagnosticFailure(parent, ctx, diagnosticResponse), ""
	}
	received := now()
	if reason := diagnosticFailure(parent, ctx, diagnosticOK); reason != diagnosticOK {
		return status, review, reason, ""
	}
	if !isPolicy {
		if !diagnosticHTML(body) {
			return status, review, diagnosticResponse, ""
		}
		return status, review, diagnosticFailure(parent, ctx, diagnosticOK), ""
	}
	expires, freshness := diagnosticFreshness(resp.Header, began, received)
	if expires.IsZero() {
		return status, review, diagnosticFresh, freshness
	}
	p, err := robots.Parse(body, diagnosticProduct)
	if err != nil || !diagnosticRobotsText(body) {
		return status, review, diagnosticPolicy, ""
	}
	for _, page := range pages {
		if !p.Allowed(page.url) {
			return status, review, diagnosticDenied, ""
		}
	}
	review = diagnosticReview{
		product: diagnosticProduct, eligible: len(pages), delay: max(minSpacing, p.CrawlDelay()),
		expires: expires, decision: "eligible-awaiting-operator",
	}
	return status, review, diagnosticFailure(parent, ctx, diagnosticOK), ""
}

func diagnosticFailure(parent, attempt context.Context, fallback diagnosticReason) diagnosticReason {
	switch {
	case parent.Err() != nil:
		return diagnosticCanceled
	case attempt.Err() != nil:
		return diagnosticDeadline
	default:
		return fallback
	}
}
