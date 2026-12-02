//go:build msearch_diagnostic_manual && linux

package crawl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// A separately compiled test binary must be launched directly with this
// sole argument. go test (including tagged test runs) cannot enter this path
// through -run, environment variables, or an opt-in test flag.
func TestMain(m *testing.M) {
	if len(os.Args) != 2 || os.Args[1] != "--msearch-diagnostic-live" {
		os.Exit(m.Run())
	}
	os.Exit(diagnosticManual())
}

func diagnosticManual() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE, syscall.SIGTSTP)
	defer stop()
	var result diagnosticResult
	result.reason = diagnosticInput
	restore, ok := diagnosticSilentTTY(os.Stdin)
	if ok {
		result = diagnosticInteractive(ctx, bufio.NewReaderSize(os.Stdin, 256))
		if !restore() && result.reason == diagnosticOK {
			result.reason = diagnosticInput
		}
	}
	_, err := fmt.Fprintf(os.Stdout, "decision=%s attempts=%d statuses=%v elapsed=%s\n",
		result.reason, result.attempts, result.statuses[:result.attempts], result.elapsed.Round(time.Millisecond))
	if err != nil || result.reason != diagnosticOK {
		return 1
	}
	return 0
}

func diagnosticInteractive(ctx context.Context, r *bufio.Reader) diagnosticResult {
	if _, err := fmt.Fprintf(os.Stdout, "product=%s targets=%d decision=enter-approved-runtime-contact (hidden)\n", diagnosticProduct, diagnosticPages); err != nil {
		return diagnosticResult{reason: diagnosticInput}
	}
	inputCtx, cancel := context.WithTimeout(ctx, time.Minute)
	contact, ok := diagnosticReadTerminal(inputCtx, r)
	cancel()
	if ctx.Err() != nil {
		return diagnosticResult{reason: diagnosticCanceled}
	}
	if !ok || !diagnosticContact(contact) {
		return diagnosticResult{reason: diagnosticInput}
	}
	// Ignore opt-in Go debug diagnostics and net/http's standard logger (e.g.
	// unsolicited bytes from a server). Only fixed summaries are emitted.
	if err := os.Unsetenv("GODEBUG"); err != nil {
		return diagnosticResult{reason: diagnosticInput}
	}
	log.SetOutput(io.Discard)
	return runDiagnostic(ctx, contact, diagnosticPublicTransport{}, diagnosticControls{
		now: time.Now, wait: waitContext,
		jitter: func() time.Duration { return time.Duration(rand.Int64N(int64(diagnosticJitter) + 1)) },
		review: func(ctx context.Context, p diagnosticReview) bool {
			expires := p.expires.UTC().Format(time.RFC3339Nano)
			approve := "APPROVE " + expires
			if _, err := fmt.Fprintf(os.Stdout,
				"product=%s eligible=%d delay=%s usable_expiry=%s decision=%s\nType %s to approve this policy and scope (hidden); any other line aborts.\n",
				p.product, p.eligible, p.delay, expires, p.decision, approve); err != nil {
				return false
			}
			line, ok := diagnosticReadTerminal(ctx, r)
			return ok && line == approve
		},
	})
}

// No production hook accepts an override address, resolver, TLS root pool,
// or alternate origin. One fresh transport owns each attempt's connection.
type diagnosticPublicTransport struct{}

func (diagnosticPublicTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	deadline, bounded := ctx.Deadline()
	if !diagnosticScopeAllows(req.URL.String()) || !bounded || ctx.Err() != nil {
		return nil, errors.New("invalid diagnostic dispatch")
	}
	resolver := &net.Resolver{PreferGo: true, StrictErrors: true}
	dialer := &net.Dialer{FallbackDelay: -1}
	d := safeDial{
		lookup: resolver.LookupNetIP, dial: dialer.DialContext,
		hosts: map[string]bool{diagnosticHost + ":443": true},
	}
	rt := transport(d)
	rt.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
		// Transport can detach its dial context for later reuse. Honor the
		// original deadline in DNS/TCP and on the socket through TLS/body.
		conn, err := d.connect(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		if err := conn.SetDeadline(deadline); err != nil {
			_ = conn.Close()
			return nil, err
		}
		return conn, nil
	}
	defer rt.CloseIdleConnections()
	return rt.RoundTrip(req)
}

// Only interactive stdin is accepted. Not using argv, env, terminal echo or
// a temporary file for contact keeps it out of shell history and run output.
func diagnosticSilentTTY(file *os.File) (restore func() bool, ok bool) {
	fd := file.Fd()
	ioctl := func(cmd uintptr, state *syscall.Termios) bool {
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, cmd, uintptr(unsafe.Pointer(state)))
		runtime.KeepAlive(file)
		return errno == 0
	}
	var original syscall.Termios
	if !ioctl(syscall.TCGETS, &original) || original.Lflag&syscall.ICANON == 0 {
		return nil, false
	}
	hidden := original
	hidden.Lflag &^= syscall.ECHO | syscall.ECHONL
	if !ioctl(syscall.TCSETS, &hidden) {
		return nil, false
	}
	return func() bool { return ioctl(syscall.TCSETS, &original) }, true
}

// There is only one outstanding, length-bounded stdin reader. On deadline or
// cancellation this standalone process restores termios and exits; it never
// issues another read while the outstanding read is blocked.
func diagnosticReadTerminal(ctx context.Context, r *bufio.Reader) (string, bool) {
	line := make(chan string, 1)
	go func() {
		b, err := r.ReadSlice('\n')
		if err != nil {
			close(line)
			return
		}
		s := string(b[:len(b)-1])
		clear(b)
		line <- s
	}()
	select {
	case s, ok := <-line:
		return s, ok && ctx.Err() == nil
	case <-ctx.Done():
		return "", false
	}
}
