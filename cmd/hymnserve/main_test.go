package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"msearch/internal/web"
)

func TestListenAddressAcceptsLiteralIPs(t *testing.T) {
	for _, raw := range []string{"127.0.0.1:8080", "127.23.45.67:1", "127.0.0.1:0", "[::1]:8080", "[0:0:0:0:0:0:0:1]:65535",
		"0.0.0.0:8080", "[::]:8080", "192.168.0.1:8080", "[2001:db8::1]:8080"} {
		got, err := listenAddress(raw)
		if err != nil {
			t.Errorf("literal address rejected: %q: %v", raw, err)
			continue
		}
		if want := netip.MustParseAddrPort(raw); got != want {
			t.Errorf("listenAddress(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestListenRejectsNonLiteral(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, addr := range []string{"", ":8080", "localhost:8080", "[::ffff:127.0.0.1]:8080", "[::1%lo]:8080",
		"::1:8080", "127.1:80", "127.0.0.01:80", "http://127.0.0.1:80", "127.0.0.1", "127.0.0.1:http",
		"127.0.0.1:", "127.0.0.1:65536", "127.0.0.1:-1", " 127.0.0.1:8080", "0.0.0.0", "224.0.0.1:8080",
		"[ff02::1]:8080", "example.com:8080"} {
		// Reject the flag before opening an index or creating a listener.
		if err := run(t.Context(), []string{"-listen", addr}, io.Discard, logger); err == nil || !strings.Contains(err.Error(), "literal IP address") {
			t.Errorf("invalid listen address %q not rejected: %v", addr, err)
		}
	}
}

func TestRunListenWiring(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// A cancelled context makes run return after the address check and warning, before the index or a listener.
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	if err := run(ctx, nil, io.Discard, logger); err != nil {
		t.Fatalf("default listen: %v", err)
	}
	if strings.Contains(buf.String(), "non-loopback") {
		t.Errorf("default listen warned: %q", buf.String())
	}
	buf.Reset()
	if err := run(ctx, []string{"-listen", "0.0.0.0:8080"}, io.Discard, logger); err != nil {
		t.Fatalf("explicit non-loopback listen: %v", err)
	}
	if !strings.Contains(buf.String(), "non-loopback") {
		t.Errorf("explicit non-loopback listen did not warn: %q", buf.String())
	}
}

func TestDefaultListenIsLoopback(t *testing.T) {
	addr, err := listenAddress(defaultListen)
	if err != nil {
		t.Fatal(err)
	}
	if !addr.Addr().IsLoopback() {
		t.Errorf("default listen address %v is not loopback", addr)
	}
}

func TestNonLoopbackListenWarns(t *testing.T) {
	for _, raw := range []string{"0.0.0.0:8080", "[::]:8080", "192.168.0.1:8080"} {
		var buf bytes.Buffer
		warnIfExposed(slog.New(slog.NewTextHandler(&buf, nil)), netip.MustParseAddrPort(raw))
		if !strings.Contains(buf.String(), "non-loopback") {
			t.Errorf("no non-loopback warning for %q: %q", raw, buf.String())
		}
	}
	for _, raw := range []string{"127.0.0.1:8080", "[::1]:8080"} {
		var buf bytes.Buffer
		warnIfExposed(slog.New(slog.NewTextHandler(&buf, nil)), netip.MustParseAddrPort(raw))
		if buf.Len() != 0 {
			t.Errorf("unexpected warning for loopback %q: %q", raw, buf.String())
		}
	}
}

func TestMissingAndInvalidSnapshot(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.sqlite")
	if err := os.WriteFile(bad, []byte("not a SQLite snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, path := range []string{"", filepath.Join(dir, "missing.sqlite"), bad, dir} {
		idx := openIndex(t.Context(), path, logger)
		if idx != nil {
			idx.Close()
			t.Fatalf("startup accepted invalid path %q", path)
		}
		h := web.New(idx, nil)
		for target, want := range map[string]int{"/healthz": 200, "/readyz": 503, "/?q=duc+me": 503} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
			if w.Code != want || strings.Contains(w.Body.String(), dir) || strings.Contains(w.Body.String(), "SQLite") {
				t.Errorf("invalid snapshot: %s = %d %s, want %d without diagnostics", target, w.Code, w.Body, want)
			}
		}
	}
}

func TestServerBudgets(t *testing.T) {
	s := newServer(web.New(nil, nil))
	if s.ReadHeaderTimeout != 3*time.Second || s.ReadTimeout != 5*time.Second ||
		s.WriteTimeout != 5*time.Second || s.IdleTimeout != 30*time.Second || s.MaxHeaderBytes != 8<<10 {
		t.Fatal("missing expected HTTP server budgets")
	}
}

func TestGracefulShutdownDrainsActiveRequest(t *testing.T) {
	addr, err := listenAddress("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(addr))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	entered := make(chan struct{})
	draining := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	server := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-release:
			fmt.Fprintln(w, "finished")
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	server.RegisterOnShutdown(func() { close(draining) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- serve(ctx, server, listener) }()
	transport := &http.Transport{} // No environment proxy or other remote dependencies.
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 4 * time.Second}
	response := make(chan error, 1)
	go func() {
		resp, err := client.Get("http://" + listener.Addr().String() + "/healthz")
		if err == nil {
			defer resp.Body.Close()
			var b []byte
			b, err = io.ReadAll(resp.Body)
			if err == nil && (resp.StatusCode != http.StatusOK || string(b) != "finished\n") {
				err = fmt.Errorf("active request not completed: %s %q", resp.Status, b)
			}
		}
		response <- err
	}()
	select {
	case <-entered:
	case err := <-response:
		t.Fatalf("did not reach server: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("did not enter request")
	}
	cancel()
	select {
	case <-draining:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not begin")
	}
	select {
	case err := <-stopped:
		t.Fatalf("server did not wait for active request: %v", err)
	default:
	}
	unblock()
	select {
	case err := <-response:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("active request did not finish")
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not stop")
	}
}
