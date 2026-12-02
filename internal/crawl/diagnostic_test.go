package crawl

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"msearch/internal/robots"
)

const (
	fakeDiagnosticContact = "monitor+trial@example.invalid"
	fakeDiagnosticUA      = "MSearchDiagnostic (contact: mailto:monitor+trial@example.invalid)"
	fakeDiagnosticPolicy  = "User-agent: *\nDisallow: /download/\n"
	fakeDiagnosticHTML    = "<!doctype html><html><head><title>Invented</title></head><body><p>Local fixture</p></body></html>"
)

func wantDiagnosticURLs() []string {
	return []string{
		"https://truongca.com/robots.txt",
		"https://truongca.com/nhac/19542-tu-chon-luyen-hinh",
		"https://truongca.com/nhac/37639-kia-ai",
		"https://truongca.com/nhac/10194-dep-thay",
		"https://truongca.com/nhac/38977-tam-tinh-dang-tien",
	}
}

type diagnosticRoundTripFunc func(*http.Request) (*http.Response, error)

func (f diagnosticRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type diagnosticTestClock struct {
	now   time.Time
	waits []time.Duration
}

func newDiagnosticClock() *diagnosticTestClock {
	return &diagnosticTestClock{now: time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC)}
}

func (c *diagnosticTestClock) controls() diagnosticControls {
	return diagnosticControls{
		now: func() time.Time { return c.now },
		wait: func(_ context.Context, d time.Duration) error {
			c.waits = append(c.waits, d)
			c.now = c.now.Add(d)
			return nil
		},
		jitter: func() time.Duration { return 0 },
		review: func(context.Context, diagnosticReview) bool { return true },
	}
}

type diagnosticTestBody struct {
	io.Reader
	closed  bool
	onClose func()
	err     error
}

func (b *diagnosticTestBody) Close() error {
	if b.closed {
		panic("diagnostic closed the same test body twice")
	}
	b.closed = true
	if b.onClose != nil {
		b.onClose()
	}
	return b.err
}

func fakeDiagnosticResponse(date time.Time, media, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Date":         {date.Format(http.TimeFormat)},
			"Content-Type": {media},
		},
		Body: &diagnosticTestBody{Reader: strings.NewReader(body)}, ContentLength: int64(len(body)),
	}
}

func checkDiagnosticIdentity(t *testing.T, r *http.Request, index int) {
	t.Helper()
	media := "text/html"
	if index == 0 {
		media = "text/plain"
	}
	want := http.Header{"User-Agent": {fakeDiagnosticUA}, "Accept": {media}, "Accept-Encoding": {"identity"}}
	if index == 0 {
		want.Set("Cache-Control", "no-cache")
	}
	if r.Method != http.MethodGet || r.URL.String() != wantDiagnosticURLs()[index] || r.Host != "truongca.com" ||
		!r.Close || r.Body != nil || r.URL.ForceQuery || !reflect.DeepEqual(r.Header, want) {
		t.Fatal("request did not have the exact diagnostic scope, identity, and headers")
	}
	d, ok := r.Context().Deadline()
	if !ok || time.Until(d) > 15*time.Second || time.Until(d) <= 0 {
		t.Fatal("request did not have a bounded deadline")
	}
}

func TestDiagnosticOrderReviewAndCompletionPacing(t *testing.T) {
	clock := newDiagnosticClock()
	started := clock.now
	controls := clock.controls()
	controls.jitter = func() time.Duration { return 2 * time.Second }
	var reviewed bool
	var bodies []*diagnosticTestBody
	var began []time.Time
	controls.review = func(ctx context.Context, p diagnosticReview) bool {
		reviewed = true
		if len(bodies) != 1 || !bodies[0].closed || p.eligible != 4 || p.product != "MSearchDiagnostic" ||
			p.delay != 12*time.Second || p.expires != started.Add(180*time.Second) || p.decision != "eligible-awaiting-operator" {
			t.Fatalf("invalid or premature policy review: %+v", p)
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 177*time.Second {
			t.Fatal("review did not have a policy deadline")
		}
		clock.now = clock.now.Add(5 * time.Second)
		return true
	}
	result := runDiagnostic(t.Context(), fakeDiagnosticContact, diagnosticRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		i := len(bodies)
		if i > 0 && (!reviewed || !bodies[i-1].closed) {
			t.Fatal("dispatched before review or prior body close")
		}
		checkDiagnosticIdentity(t, req, i)
		began = append(began, clock.now)
		resp := fakeDiagnosticResponse(clock.now, "text/html; charset=utf-8", fakeDiagnosticHTML)
		if i == 0 {
			// Named bot delay cannot affect this exact group; the more
			// specific exact paths must override an applicable denial.
			text := "User-agent: OtherBot\nCrawl-delay: 250\nDisallow: /\nUser-agent: *\nDisallow: /\n" +
				"User-agent: MSearchDiagnostic\nCrawl-delay: 12\nDisallow: /nhac/\n"
			paths := diagnosticPaths()
			for _, p := range paths[1:] {
				text += "Allow: " + p + "$\n"
			}
			resp = fakeDiagnosticResponse(clock.now, "text/plain", text)
			resp.Header.Set("Cache-Control", "public, max-age=180")
			resp.Header.Set("Set-Cookie", "session=ignore-this")
		}
		body := resp.Body.(*diagnosticTestBody)
		body.onClose = func() { clock.now = clock.now.Add(3 * time.Second) }
		bodies = append(bodies, body)
		return resp, nil
	}), controls)
	if result.reason != diagnosticOK || result.freshness != "" || result.attempts != 5 || result.statuses != [5]int{200, 200, 200, 200, 200} || !bodies[4].closed {
		t.Fatalf("result=%+v", result)
	}
	if result.summary() != "decision=complete attempts=5 statuses=[200 200 200 200 200] elapsed=1m11s" {
		t.Fatal("successful summary changed")
	}
	for i := 1; i < len(began); i++ {
		if gap := began[i].Sub(began[i-1]); gap != 17*time.Second {
			t.Fatalf("start gap %d=%s; want 3s to close plus 12s plus 2s jitter", i, gap)
		}
	}
	if want := []time.Duration{9 * time.Second, 14 * time.Second, 14 * time.Second, 14 * time.Second}; !slices.Equal(clock.waits, want) {
		t.Fatalf("waits=%v; want %v", clock.waits, want)
	}
}

func TestDiagnosticPolicyStops(t *testing.T) {
	for _, tc := range []struct {
		name, policy string
		headers      http.Header
		want         diagnosticReason
	}{
		{name: "fourth denied", policy: "User-agent: *\nDisallow: /nhac/38977-tam-tinh-dang-tien$\n", want: diagnosticDenied},
		{name: "exact group wins", policy: "User-agent: *\nAllow: /\nUser-agent: MSearchDiagnostic\nDisallow: /nhac/\n", want: diagnosticDenied},
		{name: "malformed", policy: "User-agent: *\nAllow: /\nnot a directive\n", want: diagnosticPolicy},
		{name: "no applicable group", policy: "User-agent: OtherBot\nAllow: /\n", want: diagnosticPolicy},
		{name: "inapplicable text", policy: "Message: OK\n", want: diagnosticPolicy},
		{name: "unterminated", policy: "User-agent: *\nAllow: /", want: diagnosticPolicy},
		{name: "uncertain delay", policy: "User-agent: *\nCrawl-delay: never\nAllow: /\n", want: diagnosticPolicy},
		{name: "max duration without overflow", policy: "User-agent: *\nAllow: /\nCrawl-delay: 9223372036.854775807\n", want: diagnosticExpired},
		{name: "200 challenge", policy: "User-agent: *\nAllow: /\n# Access denied\n", want: diagnosticPolicy},
		{name: "too short for four gaps", headers: http.Header{"Cache-Control": {"max-age=39"}}, want: diagnosticExpired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newDiagnosticClock()
			controls := clock.controls()
			controls.review = func(context.Context, diagnosticReview) bool {
				t.Fatal("uncertain or denied policy reached operator review")
				return false
			}
			policy := tc.policy
			if policy == "" {
				policy = fakeDiagnosticPolicy
			}
			resp := fakeDiagnosticResponse(clock.now, "text/plain", policy)
			body := resp.Body.(*diagnosticTestBody)
			for key, v := range tc.headers {
				resp.Header[key] = v
			}
			calls := 0
			result := runDiagnostic(t.Context(), fakeDiagnosticContact, diagnosticRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if calls > 0 || req.URL.Path != "/robots.txt" {
					t.Fatal("policy failure admitted another attempt")
				}
				calls++
				return resp, nil
			}), controls)
			if result.reason != tc.want || result.freshness != "" || result.attempts != 1 || result.statuses[0] != 200 || !body.closed || len(clock.waits) != 0 {
				t.Fatalf("result=%+v body closed=%t waits=%v", result, body.closed, clock.waits)
			}
			if want := fmt.Sprintf("decision=%s attempts=1 statuses=[200] elapsed=0s", tc.want); result.summary() != want {
				t.Fatal("non-freshness policy stop summary changed")
			}
		})
	}
}

func TestDiagnosticFreshnessGuardStops(t *testing.T) {
	for _, tc := range diagnosticFreshnessRejections() {
		t.Run(tc.name, func(t *testing.T) {
			clock := &diagnosticTestClock{now: tc.began}
			controls := clock.controls()
			controls.review = func(context.Context, diagnosticReview) bool {
				t.Fatal("freshness rejection reached operator review")
				return false
			}
			const rawBody = "private-body-sentinel"
			resp := fakeDiagnosticResponse(clock.now, "text/plain", fakeDiagnosticPolicy+"# "+rawBody+"\n")
			for key, values := range tc.headers {
				resp.Header[key] = values
			}
			resp.Header.Set("X-Synthetic", diagnosticRawHeaderSentinel)
			body := resp.Body.(*diagnosticTestBody)
			body.onClose = func() { clock.now = tc.received }
			calls := 0
			result := runDiagnostic(t.Context(), fakeDiagnosticContact, diagnosticRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls != 1 || req.URL.String() != wantDiagnosticURLs()[0] {
					t.Fatal("freshness rejection admitted a retry or hymn request")
				}
				return resp, nil
			}), controls)
			if result.reason != diagnosticFresh || string(result.freshness) != tc.want || calls != 1 || result.attempts != 1 ||
				result.statuses != [5]int{200} || !body.closed || len(clock.waits) != 0 {
				t.Fatalf("result=%+v calls=%d body closed=%t waits=%v", result, calls, body.closed, clock.waits)
			}
			// Exact comparison excludes the raw header/body sentinels, the
			// contact, and any parse error or other unapproved detail.
			want := fmt.Sprintf("decision=policy-freshness attempts=1 statuses=[200] elapsed=%s freshness=%s",
				tc.received.Sub(tc.began).Round(time.Millisecond), tc.want)
			if result.summary() != want {
				t.Fatal("freshness summary was not limited to the fixed summary and code")
			}
		})
	}
}

func TestDiagnosticExactScope(t *testing.T) {
	for _, target := range wantDiagnosticURLs() {
		if !diagnosticScopeAllows(target) {
			t.Fatal("approved URL missing from scope")
		}
	}
	for _, target := range []string{
		"http://truongca.com/robots.txt", "https://www.truongca.com/robots.txt", "https://truongca.com:443/robots.txt",
		"https://truongca.com.evil.invalid/robots.txt", "https://127.0.0.1/robots.txt", "https://[::1]/robots.txt",
		"https://truongca.com/nhac/", "https://truongca.com/nhac/other", "https://truongca.com/nhac/37639-kia-ai/extra",
		"https://truongca.com/nhac/37639-kia-ai?", "https://truongca.com/nhac/37639-kia-ai?query=1",
		"https://truongca.com/nhac/37639-kia-ai#fragment", "https://truongca.com/nhac/%337639-kia-ai",
	} {
		if diagnosticScopeAllows(target) {
			t.Fatalf("non-exact URL passed scope: %s", target)
		}
	}
	copy := diagnosticPaths()
	copy[0] = "/different"
	if diagnosticPaths()[0] == copy[0] {
		t.Fatal("scope was mutable")
	}
}

func TestDiagnosticContact(t *testing.T) {
	if !diagnosticContact(fakeDiagnosticContact) || !diagnosticContact("A_b.c-D@example.invalid") {
		t.Fatal("safe mailbox rejected")
	}
	for _, contact := range []string{
		"", "monitor", "mailto:monitor@example.invalid", "Name <monitor@example.invalid>", "a@example.invalid\r\nX-Hdr: x",
		"a)b@example.invalid", "a/b@example.invalid", " a@example.invalid", "a@example.invalid ", "é@example.invalid",
		"a@localhost", "a@127.0.0.1", "a@b.example.invalid?x", "a@b.example.invalid.", "a@b..invalid", "a@@example.invalid",
		"a..b@example.invalid", strings.Repeat("x", 65) + "@example.invalid",
	} {
		clock := newDiagnosticClock()
		result := runDiagnostic(t.Context(), contact, diagnosticRoundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("invalid contact reached transport")
			return nil, nil
		}), clock.controls())
		if result.reason != diagnosticInput || result.attempts != 0 || result.statuses != [5]int{} {
			t.Fatalf("result=%+v", result)
		}
	}
}

func TestDiagnosticReviewPacingAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*diagnosticTestClock, *diagnosticControls, context.CancelFunc)
		want  diagnosticReason
	}{
		{"missing gate", func(_ *diagnosticTestClock, c *diagnosticControls, _ context.CancelFunc) { c.review = nil }, diagnosticInput},
		{"decline", func(_ *diagnosticTestClock, c *diagnosticControls, _ context.CancelFunc) {
			c.review = func(context.Context, diagnosticReview) bool { return false }
		}, diagnosticReviewStop},
		{"expired during review", func(clock *diagnosticTestClock, c *diagnosticControls, _ context.CancelFunc) {
			c.review = func(context.Context, diagnosticReview) bool { clock.now = clock.now.Add(5 * time.Minute); return true }
		}, diagnosticExpired},
		{"cancel at review", func(_ *diagnosticTestClock, c *diagnosticControls, cancel context.CancelFunc) {
			c.review = func(context.Context, diagnosticReview) bool { cancel(); return true }
		}, diagnosticCanceled},
		{"expired after wait", func(clock *diagnosticTestClock, c *diagnosticControls, _ context.CancelFunc) {
			c.wait = func(context.Context, time.Duration) error { clock.now = clock.now.Add(5 * time.Minute); return nil }
		}, diagnosticExpired},
		{"cancel during wait", func(_ *diagnosticTestClock, c *diagnosticControls, cancel context.CancelFunc) {
			c.wait = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
		}, diagnosticCanceled},
		{"wait undershoots", func(_ *diagnosticTestClock, c *diagnosticControls, _ context.CancelFunc) {
			c.wait = func(context.Context, time.Duration) error { return nil }
		}, diagnosticPacingStop},
		{"bad jitter", func(_ *diagnosticTestClock, c *diagnosticControls, _ context.CancelFunc) {
			c.jitter = func() time.Duration { return 2*time.Second + 1 }
		}, diagnosticPacingStop},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			clock := newDiagnosticClock()
			controls := clock.controls()
			tc.setup(clock, &controls, cancel)
			calls := 0
			result := runDiagnostic(ctx, fakeDiagnosticContact, diagnosticRoundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				if calls > 1 || tc.want == diagnosticInput {
					t.Fatal("review or pacing failure reached transport")
				}
				return fakeDiagnosticResponse(clock.now, "text/plain", fakeDiagnosticPolicy), nil
			}), controls)
			if result.reason != tc.want || result.freshness != "" || result.attempts != calls {
				t.Fatalf("result=%+v calls=%d", result, calls)
			}
		})
	}
}

func TestDiagnosticSanitizedFailureAccounting(t *testing.T) {
	for _, stopAt := range []int{0, 1, 4} {
		clock := newDiagnosticClock()
		calls := 0
		var failedBody *diagnosticTestBody
		result := runDiagnostic(t.Context(), fakeDiagnosticContact, diagnosticRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			i := calls
			calls++
			checkDiagnosticIdentity(t, req, i)
			if i == stopAt {
				// Even a malformed transport returning an error and a body
				// must be counted, closed, and never print/surface its error.
				failed := fakeDiagnosticResponse(clock.now, "text/html", "private body")
				failed.StatusCode = 0
				failedBody = failed.Body.(*diagnosticTestBody)
				return failed, errors.New("private failure with " + req.UserAgent())
			}
			if i == 0 {
				return fakeDiagnosticResponse(clock.now, "text/plain", fakeDiagnosticPolicy), nil
			}
			return fakeDiagnosticResponse(clock.now, "text/html", fakeDiagnosticHTML), nil
		}), clock.controls())
		state, summary := fmt.Sprintf("%+v", result), result.summary()
		if result.attempts != stopAt+1 || result.attempts != calls || result.reason != diagnosticTransport || result.freshness != "" ||
			result.statuses[stopAt] != 0 || !failedBody.closed || strings.Contains(state, "private") || strings.Contains(state, fakeDiagnosticContact) ||
			strings.Contains(summary, "private") || strings.Contains(summary, fakeDiagnosticContact) || strings.Contains(summary, "freshness=") {
			t.Fatalf("unsafe failure summary or counting (attempts=%d, calls=%d)", result.attempts, calls)
		}
	}
}

func TestDiagnosticCancelledDuringBody(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	clock := newDiagnosticClock()
	resp := fakeDiagnosticResponse(clock.now, "text/plain", fakeDiagnosticPolicy)
	body := resp.Body.(*diagnosticTestBody)
	body.Reader = diagnosticReadFunc(func([]byte) (int, error) { cancel(); return 0, ctx.Err() })
	result := runDiagnostic(ctx, fakeDiagnosticContact, diagnosticRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return resp, nil
	}), clock.controls())
	if result.reason != diagnosticCanceled || result.attempts != 1 || !body.closed {
		t.Fatalf("result=%+v", result)
	}
}

type diagnosticReadFunc func([]byte) (int, error)

func (f diagnosticReadFunc) Read(p []byte) (int, error) { return f(p) }

func TestDiagnosticResponseStops(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		mutate     func(*http.Response)
		want       diagnosticReason
	}{
		{name: "429", mutate: func(r *http.Response) { r.StatusCode = 429; r.Header.Set("Retry-After", "86400") }, want: diagnosticBlock},
		{name: "503", mutate: func(r *http.Response) { r.StatusCode = 503 }, want: diagnosticBlock},
		{name: "401", mutate: func(r *http.Response) { r.StatusCode = 401 }, want: diagnosticBlock},
		{name: "304", mutate: func(r *http.Response) { r.StatusCode = 304 }, want: diagnosticStatus},
		{name: "200 retry-after", mutate: func(r *http.Response) { r.Header.Set("Retry-After", "86400") }, want: diagnosticBlock},
		{name: "200 challenge header", mutate: func(r *http.Response) { r.Header.Set("CF-Mitigated", "challenge") }, want: diagnosticBlock},
		{name: "200 challenge HTML", text: strings.Replace(fakeDiagnosticHTML, "Invented", "Just a moment...", 1), want: diagnosticResponse},
		{name: "200 escaped challenge", text: strings.Replace(fakeDiagnosticHTML, "Invented", "Verify &#121;ou are human", 1), want: diagnosticResponse},
		{name: "script-only", text: "<html><head></head><body><script>check()</script></body></html>", want: diagnosticResponse},
		{name: "incomplete document", text: "<html><head></head><body>ok</body>", want: diagnosticResponse},
		{name: "meta refresh", text: `<html><head><meta http-equiv="&#114;efresh" content="0"></head><body>ok</body></html>`, want: diagnosticResponse},
		{name: "type", mutate: func(r *http.Response) { r.Header.Set("Content-Type", "application/octet-stream") }, want: diagnosticResponse},
		{name: "charset", mutate: func(r *http.Response) { r.Header.Set("Content-Type", "text/html; charset=utf-16") }, want: diagnosticResponse},
		{name: "encoding", mutate: func(r *http.Response) { r.Header.Set("Content-Encoding", "gzip") }, want: diagnosticResponse},
		{name: "partial", mutate: func(r *http.Response) { r.Header.Set("Content-Range", "bytes 0-5/8") }, want: diagnosticResponse},
		{name: "short", mutate: func(r *http.Response) { r.ContentLength++ }, want: diagnosticResponse},
		{name: "unframed", mutate: func(r *http.Response) { r.ContentLength = -1 }, want: diagnosticResponse},
		{name: "too large declared", mutate: func(r *http.Response) { r.ContentLength = maxHTML + 1 }, want: diagnosticResponse},
		{name: "too large streamed", text: strings.Repeat("x", maxHTML+1), mutate: func(r *http.Response) {
			r.ContentLength, r.TransferEncoding = -1, []string{"chunked"}
		}, want: diagnosticResponse},
		{name: "bad close", mutate: func(r *http.Response) { r.Body.(*diagnosticTestBody).err = errors.New("private close error") }, want: diagnosticResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newDiagnosticClock()
			text := tc.text
			if text == "" {
				text = fakeDiagnosticHTML
			}
			resp := fakeDiagnosticResponse(clock.now, "text/html", text)
			body := resp.Body.(*diagnosticTestBody)
			if tc.mutate != nil {
				tc.mutate(resp)
			}
			calls := 0
			result := runDiagnostic(t.Context(), fakeDiagnosticContact, diagnosticRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				switch calls {
				case 1:
					return fakeDiagnosticResponse(clock.now, "text/plain", fakeDiagnosticPolicy), nil
				case 2:
					return resp, nil
				default:
					t.Fatal("unexpected request after abort")
					return nil, nil
				}
			}), clock.controls())
			if result.reason != tc.want || result.freshness != "" || result.attempts != 2 || result.statuses[1] != resp.StatusCode || !body.closed ||
				!slices.Equal(clock.waits, []time.Duration{10 * time.Second}) {
				t.Fatalf("result=%+v waits=%v", result, clock.waits)
			}
		})
	}
}

func TestDiagnosticRobotsCap(t *testing.T) {
	clock := newDiagnosticClock()
	for _, n := range []int{robots.MaxBodyBytes, robots.MaxBodyBytes + 1} {
		text := fakeDiagnosticPolicy + "#" + strings.Repeat(" ", n-len(fakeDiagnosticPolicy)-2) + "\n"
		resp := fakeDiagnosticResponse(clock.now, "text/plain", text)
		resp.ContentLength, resp.TransferEncoding = -1, []string{"chunked"}
		_, _, reason, freshness := diagnosticAttempt(t.Context(), diagnosticRoundTripFunc(func(*http.Request) (*http.Response, error) {
			return resp, nil
		}), clock.controls().now, fakeDiagnosticUA, destination{url: &url.URL{Scheme: "https", Host: "truongca.com", Path: "/robots.txt"}}, nil)
		if n == robots.MaxBodyBytes && reason != diagnosticOK || n > robots.MaxBodyBytes && reason != diagnosticResponse || freshness != "" {
			t.Fatalf("bytes=%d reason=%s freshness=%q", n, reason, freshness)
		}
	}
}

func TestDiagnosticPinnedLoopback(t *testing.T) {
	for _, tc := range []struct {
		name     string
		first    func(http.ResponseWriter)
		attempts int
		status   int
		want     diagnosticReason
	}{
		{"all five", nil, 5, 200, diagnosticOK},
		{"same-origin redirect to approved URL", func(w http.ResponseWriter) {
			w.Header().Set("Location", "/nhac/37639-kia-ai")
			w.WriteHeader(302)
		}, 2, 302, diagnosticStatus},
		{"truncated body", func(w http.ResponseWriter) {
			w.Header().Set("Content-Length", "6000")
			_, _ = io.WriteString(w, fakeDiagnosticHTML)
		}, 2, 200, diagnosticResponse},
		{"interim response", func(w http.ResponseWriter) {
			w.WriteHeader(103)
			_, _ = io.WriteString(w, fakeDiagnosticHTML)
		}, 2, 0, diagnosticTransport},
		{"oversized headers", func(w http.ResponseWriter) {
			w.Header().Set("X-Large", strings.Repeat("x", 65<<10))
			_, _ = io.WriteString(w, fakeDiagnosticHTML)
		}, 2, 0, diagnosticTransport},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newDiagnosticClock()
			type observed struct{ target, remote string }
			wire := make(chan observed, 10)
			s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				wire <- observed{r.URL.RequestURI(), r.RemoteAddr}
				if r.Host != "truongca.com" || r.Proto != "HTTP/1.1" || r.TLS == nil || r.UserAgent() != fakeDiagnosticUA ||
					r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" ||
					r.Header.Get("If-Modified-Since") != "" || r.Header.Get("If-None-Match") != "" || r.Method != "GET" || !r.Close {
					t.Error("wrong loopback wire identity, protocol, or credentials")
				}
				w.Header().Set("Date", "Wed, 02 Dec 2026 01:00:00 GMT")
				if r.URL.Path == "/robots.txt" {
					w.Header().Set("Content-Type", "text/plain")
					w.Header().Set("Set-Cookie", "trial=do-not-replay")
					_, _ = io.WriteString(w, fakeDiagnosticPolicy)
					return
				}
				w.Header().Set("Content-Type", "text/html")
				if tc.first != nil {
					tc.first(w)
					return
				}
				w.(http.Flusher).Flush() // valid, complete chunked HTML
				_, _ = io.WriteString(w, fakeDiagnosticHTML)
			}))
			s.Config.ErrorLog = log.New(io.Discard, "", 0)
			s.StartTLS()
			defer s.Close()
			pin := netip.MustParseAddrPort(s.Listener.Addr().String())
			u, err := url.Parse(s.URL)
			if err != nil || u.Scheme != "https" || u.Host != pin.String() || !pin.Addr().IsLoopback() {
				t.Fatal("untrusted test listener")
			}
			dial := &net.Dialer{FallbackDelay: -1}
			rt := transport(safeDial{dial: dial.DialContext, loopback: pin, hosts: map[string]bool{pin.String(): true}})
			defer rt.CloseIdleConnections()
			roots := x509.NewCertPool()
			roots.AddCert(s.Certificate())
			rt.TLSClientConfig.RootCAs = roots
			i := 0
			result := runDiagnostic(t.Context(), fakeDiagnosticContact, diagnosticRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				checkDiagnosticIdentity(t, req, i)
				i++
				// Redirect only the test socket, not guard/request scope. The
				// literal pin and trusted cert exist only in this offline test.
				copy := req.Clone(req.Context())
				copy.URL.Host = u.Host
				return rt.RoundTrip(copy)
			}), clock.controls())
			if result.attempts != tc.attempts || result.reason != tc.want || result.statuses[result.attempts-1] != tc.status || len(wire) != tc.attempts {
				t.Fatalf("result=%+v wire attempts=%d", result, len(wire))
			}
			seen := make(map[string]bool)
			for i := range tc.attempts {
				x := <-wire
				if x.target != diagnosticPaths()[i] || seen[x.remote] {
					t.Fatalf("bad scope order or reused connection: %+v", x)
				}
				seen[x.remote] = true
			}
		})
	}
}
