// hymnserve serves an immutable hymn index. It listens on loopback by default and
// on a non-loopback address only when -listen says so.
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
	"path/filepath"
	"syscall"
	"time"

	"msearch/internal/archive"
	"msearch/internal/arcsearch"
	"msearch/internal/search"
	"msearch/internal/web"
)

const (
	defaultListen   = "127.0.0.1:8080"
	startupTimeout  = 5 * time.Second
	shutdownTimeout = 5 * time.Second
	archiveWarning  = "no valid archive index loaded; build one with arcindex and restart"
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
	listen := flags.String("listen", defaultListen, "literal IP and numeric port; default loopback, pass e.g. 0.0.0.0:8080 explicitly to listen on all interfaces")
	archiveDir := flags.String("archive-dir", "", "offline archive directory; enables /archive/ routes")
	archiveIndex := flags.String("archive-index", "", "archive search SQLite filename; default is archive.sqlite inside -archive-dir")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: hymnserve -index PATH [-listen ADDRESS:PORT] [-archive-dir DIR [-archive-index PATH]]")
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
	if *archiveIndex != "" && *archiveDir == "" {
		return errors.New("-archive-index requires -archive-dir")
	}
	addr, err := listenAddress(*listen)
	if err != nil {
		return err
	}
	warnIfExposed(logger, addr)
	if ctx.Err() != nil {
		return nil
	}
	idx := openIndex(ctx, *indexPath, logger)
	if idx != nil {
		defer idx.Close()
	}
	var arc *arcsearch.Index
	if *archiveDir != "" {
		arc = openArchive(ctx, *archiveDir, *archiveIndex, logger)
		if arc != nil {
			defer arc.Close()
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	listener, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(addr))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer listener.Close()
	fields := []any{"address", listener.Addr().String(), "ready", idx != nil}
	var handler http.Handler
	if *archiveDir != "" {
		fields = append(fields, "archive_ready", arc != nil)
		handler = web.NewWithArchive(idx, web.Archive{Dir: *archiveDir, Index: arc}, logger)
	} else {
		handler = web.New(idx, logger)
	}
	logger.Info("serving hymn search", fields...)
	return serve(ctx, newServer(handler), listener)
}

func listenAddress(raw string) (netip.AddrPort, error) {
	addr, err := netip.ParseAddrPort(raw)
	if err != nil || addr.Addr().Zone() != "" || addr.Addr().Is4In6() || addr.Addr().IsMulticast() {
		return netip.AddrPort{}, errors.New("-listen requires a literal IP address with a numeric port, e.g. 127.0.0.1:8080, [::1]:8080 or 0.0.0.0:8080")
	}
	return addr, nil
}

func warnIfExposed(logger *slog.Logger, addr netip.AddrPort) {
	if !addr.Addr().IsLoopback() {
		logger.Warn("listening on a non-loopback address; anyone who can reach it can search the index", "address", addr.String())
	}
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

// openArchive returns nil, after one warning, when the directory or index is unusable; the archive then serves 503.
func openArchive(ctx context.Context, dir, indexPath string, logger *slog.Logger) *arcsearch.Index {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		logger.Warn(archiveWarning)
		return nil
	}
	if indexPath == "" {
		indexPath = filepath.Join(dir, archive.SnapshotName)
	}
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	idx, err := arcsearch.Open(ctx, indexPath)
	if err != nil {
		logger.Warn(archiveWarning)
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
