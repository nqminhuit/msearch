// hymncrawl imports local, invented HTML fixtures for the offline prototype.
// It has no live crawling mode.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"

	"msearch/internal/config"
	"msearch/internal/sources"
	"msearch/internal/state"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stderr, slog.Default())
	stop()
	if err != nil {
		slog.Error("synthetic fixture import failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, flagOutput io.Writer, logger *slog.Logger) error {
	flags := flag.NewFlagSet("hymncrawl", flag.ContinueOnError)
	flags.SetOutput(flagOutput)
	configPath := flags.String("config", "config/sources.example.json", "local synthetic-source JSON config")
	fixtureDir := flags.String("fixtures", "testdata/sources/synthetic", "local directory of invented HTML fixtures")
	statePath := flags.String("state", "", "local SQLite state filename (required)")
	flags.Usage = func() {
		fmt.Fprintln(flagOutput, "Usage: hymncrawl -state PATH [-config PATH] [-fixtures DIR]")
		fmt.Fprintln(flagOutput, "Imports synthetic fixtures only. No requests are made.")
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
	for _, path := range []string{*configPath, *fixtureDir, *statePath} {
		if path == "" || strings.Contains(path, "://") {
			return errors.New("-config, -fixtures and -state must name local paths; -state is required")
		}
	}

	cfg, err := sources.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	if len(cfg.Sources) != 1 || cfg.Sources[0].ID != config.SyntheticSourceID {
		return errors.New("fixture mode needs exactly one synthetic source")
	}
	src := cfg.Sources[0]
	hymns, err := sources.LoadFixtures(ctx, src, *fixtureDir)
	if err != nil {
		return fmt.Errorf("preflight: %w", err)
	}
	logger.Info("synthetic fixtures validated", "source", src.ID, "fixtures", len(hymns), "parser", sources.ParserVersion)

	configJSON, err := json.Marshal(src)
	if err != nil {
		return fmt.Errorf("fingerprint config: %w", err)
	}
	store, err := state.Open(ctx, *statePath)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := checkProvenance(ctx, store, src.ID, src.Origin); err != nil {
		return err
	}
	if err := store.UpsertSource(ctx, state.Source{
		ID: src.ID, Origin: src.Origin, LyricMode: src.LyricMode, Enabled: true,
		ConfigHash: fmt.Sprintf("%x", sha256.Sum256(configJSON)),
	}); err != nil {
		return err
	}
	for i, hymn := range hymns {
		if err := store.UpsertHymn(ctx, hymn); err != nil {
			return fmt.Errorf("store fixture %d of %d (%d previously imported in this run): %w", i+1, len(hymns), i, err)
		}
	}
	logger.Info("synthetic fixture import complete", "source", src.ID, "upserted", len(hymns))
	return nil
}

func checkProvenance(ctx context.Context, store *state.Store, sourceID, origin string) error {
	// Upserting a source does not remove old hymn rows. Don't relabel an
	// existing corpus or mix results across different synthetic origins.
	hymns, err := store.ReadActiveHymns(ctx)
	if err != nil {
		return err
	}
	mismatch := errors.New("active hymn provenance differs from the configured synthetic source; use a new -state database for a changed origin")
	for _, h := range hymns {
		if h.SourceID != sourceID || h.Origin != origin || !strings.HasPrefix(h.URL, origin+"/hymns/") {
			return mismatch
		}
		for _, asset := range h.Assets {
			if !strings.HasPrefix(asset.URL, origin+"/") {
				return mismatch
			}
		}
	}
	return nil
}
