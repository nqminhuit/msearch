// hymnserve serves an immutable synthetic hymn index on loopback only.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"msearch/internal/search"
	"msearch/internal/web"
)

const (
	defaultListen   = "127.0.0.1:8080"
	startupTimeout  = 5 * time.Second
	shutdownTimeout = 5 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stderr, slog.Default())
	stop()
	if err != nil {
		slog.Error("hymnserve stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stderr io.Writer, logger *slog.Logger) error {
	flags := flag.NewFlagSet("hymnserve", flag.ContinueOnError)
	flags.SetOutput(stderr)
	indexPath := flags.String("index", "", "local immutable search SQLite filename; absent or invalid means not ready")
	listen := flags.String("listen", defaultListen, "literal IPv4 or bracketed IPv6 loopback with a numeric port")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: hymnserve -index PATH [-listen ADDRESS:PORT]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	addr, err := loopbackAddress(*listen)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	idx := openIndex(ctx, *indexPath, logger)
	if idx != nil {
		defer idx.Close()
	}
	if ctx.Err() != nil {
		return nil
	}
	listener, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(addr))
	if err != nil {
		return fmt.Errorf("listen on loopback: %w", err)
	}
	defer listener.Close()
	logger.Info("serving synthetic hymn search", "address", listener.Addr().String(), "ready", idx != nil)
	return serve(ctx, newServer(web.New(idx)), listener)
}

func loopbackAddress(raw string) (netip.AddrPort, error) {
	addr, err := netip.ParseAddrPort(raw)
	if err != nil || addr.Addr().Zone() != "" || addr.Addr().Is4In6() || !addr.Addr().IsLoopback() {
		return netip.AddrPort{}, errors.New("-listen requires a literal loopback with a numeric port, e.g. " + defaultListen + " or [::1]:8080")
	}
	return addr, nil
}

func openIndex(ctx context.Context, path string, logger *slog.Logger) *search.Index {
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	idx, err := search.Open(ctx, path)
	if err != nil {
		logger.Warn("no valid search index loaded; supply a built local snapshot and restart")
		return nil
	}
	return idx
}

func newServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
}

func serve(ctx context.Context, server *http.Server, listener net.Listener) error {
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()

	var serveErr error
	exited := false
	select {
	case serveErr = <-done:
		exited = true
	case <-ctx.Done():
	}

	// Drain active requests on signal or listener failure. Do not use the
	// signal context for requests or the drain itself.
	drain, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	drainErr := server.Shutdown(drain)
	if drainErr != nil {
		drainErr = errors.Join(drainErr, server.Close())
	}
	if !exited {
		serveErr = <-done
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(serveErr, drainErr)
}
