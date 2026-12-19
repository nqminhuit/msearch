// hymncrawl either imports local, invented HTML fixtures (a single synthetic
// source; no requests) or crawls the configured web sources politely and
// resumably into the -state database.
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
	"time"

	"msearch/internal/config"
	"msearch/internal/crawl"
	"msearch/internal/sources"
	"msearch/internal/state"
)

const (
	defaultMaxRequests = 60
	defaultMaxDuration = 15 * time.Minute
)

// runLive is a seam so tests never touch the network.
var runLive = crawl.RunLive

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stderr, slog.Default())
	stop()
	if err != nil {
		slog.Error("hymncrawl failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, flagOutput io.Writer, logger *slog.Logger) error {
	flags := flag.NewFlagSet("hymncrawl", flag.ContinueOnError)
	flags.SetOutput(flagOutput)
	configPath := flags.String("config", "config/sources.example.json", "local JSON source config (one synthetic source for fixtures, or web sources)")
	fixtureDir := flags.String("fixtures", "testdata/sources/synthetic", "local directory of invented HTML fixtures")
	statePath := flags.String("state", "", "local SQLite state filename (required)")
	maxRequests := flags.Int64("max-requests", defaultMaxRequests, "live mode: maximum requests in this run, including robots.txt")
	maxDuration := flags.Duration("max-duration", defaultMaxDuration, "live mode: maximum run duration")
	minSpacing := flags.Duration("min-spacing", crawl.DefaultMinSpacing, "live mode: minimum gap between requests to one host (at least 1s); jitter adds up to 60%")
	flags.Usage = func() {
		fmt.Fprintln(flagOutput, "Usage: hymncrawl -state PATH [-config PATH] [-fixtures DIR] [-max-requests N] [-max-duration D] [-min-spacing D]")
		fmt.Fprintln(flagOutput, "A config with one synthetic source imports fixtures (-fixtures; no requests are made).")
		fmt.Fprintln(flagOutput, "A config of web sources crawls them live; rerun with the same -state to resume.")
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
	explicit := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	for _, path := range []string{*configPath, *fixtureDir, *statePath} {
		if path == "" || strings.Contains(path, "://") {
			return errors.New("-config, -fixtures and -state must name local paths; -state is required")
		}
	}

	if *maxRequests <= 0 || *maxDuration <= 0 {
		return errors.New("-max-requests and -max-duration must be positive")
	}

	if *minSpacing < crawl.MinSpacingFloor {
		return errors.New("-min-spacing must be at least 1s")
	}

	cfg, err := sources.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	if len(cfg.Sources) == 1 && cfg.Sources[0].ID == config.SyntheticSourceID {
		if explicit["max-requests"] || explicit["max-duration"] || explicit["min-spacing"] {
			return errors.New("fixture mode makes no requests; -max-requests, -max-duration and -min-spacing do not apply")
		}
		return runFixtures(ctx, cfg.Sources[0], *fixtureDir, *statePath, logger)
	}
	if explicit["fixtures"] {
		return errors.New("-fixtures given but fixture mode needs exactly one synthetic source")
	}
	return runWeb(ctx, cfg, *statePath, *maxRequests, *maxDuration, *minSpacing, logger)
}

func runWeb(ctx context.Context, cfg config.Config, statePath string, maxRequests int64, maxDuration, minSpacing time.Duration, logger *slog.Logger) error {
	live := crawl.LiveConfig{MaxRequests: maxRequests, MaxDuration: maxDuration, MinSpacing: minSpacing}
	var agentIDs []string
	for _, src := range cfg.Sources {
		if src.ID == config.SyntheticSourceID {
			return errors.New("the synthetic source cannot be combined with web sources")
		}
		if live.UserAgent == "" {
			live.UserAgent = src.UserAgent
		}
		if src.UserAgent != live.UserAgent {
			agentIDs = append(agentIDs, src.ID)
		}
		hash, err := fingerprint(src)
		if err != nil {
			return err
		}
		live.Sources = append(live.Sources, crawl.LiveSource{
			ID: src.ID, Origin: src.Origin, LyricMode: src.LyricMode, ConfigHash: hash,
			Seeds: src.Seeds, SitemapURLs: src.SitemapURLs, RobotsSitemaps: src.Sitemaps == config.SitemapsRobots,
			Rules:   sources.LinkRules{Follow: src.Follow, Pages: src.Pages, Skip: src.Skip},
			Content: src.Content, Exclude: src.Exclude, Title: src.Title,
			Assets: src.Assets, AssetHosts: src.AssetHosts, MaxPages: src.MaxPages, JSONLD: src.JSONLD,
			StreamedSegments: src.StreamedSegments,
		})
	}
	if len(agentIDs) > 0 {
		return fmt.Errorf("all web sources must share one user_agent; differing sources: %s", strings.Join(agentIDs, ", "))
	}
	var err error
	if live.ConfigHash, err = fingerprint(cfg); err != nil {
		return err
	}
	store, err := state.Open(ctx, statePath)
	if err != nil {
		return err
	}
	defer store.Close()
	_, err = runLive(ctx, store, live, logger)
	return err
}

func fingerprint(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("fingerprint config: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func runFixtures(ctx context.Context, src config.Source, fixtureDir, statePath string, logger *slog.Logger) error {
	hymns, err := sources.LoadFixtures(ctx, src, fixtureDir)
	if err != nil {
		return fmt.Errorf("preflight: %w", err)
	}
	logger.Info("synthetic fixtures validated", "source", src.ID, "fixtures", len(hymns), "parser", sources.ParserVersion)

	configJSON, err := json.Marshal(src)
	if err != nil {
		return fmt.Errorf("fingerprint config: %w", err)
	}
	store, err := state.Open(ctx, statePath)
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
