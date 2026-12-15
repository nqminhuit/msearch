// arcindex builds an immutable archive search index from archive files.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"msearch/internal/archive"
	"msearch/internal/arcsearch"
)

const maxSkippedLines = 20

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "arcindex:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("arcindex", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("dir", "", "existing local archive directory (required)")
	outPath := flags.String("out", "", "new local index filename (default DIR/"+archive.SnapshotName+")")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: arcindex -dir DIR [-out PATH]")
		fmt.Fprintln(stderr, "Builds an archive search index without replacing an existing file.")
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
	if *dir == "" {
		return errors.New("-dir is required")
	}
	if *outPath == "" {
		*outPath = filepath.Join(*dir, archive.SnapshotName)
	}
	for _, path := range []string{*dir, *outPath} {
		if strings.Contains(path, "://") {
			return errors.New("-dir and -out must be local paths")
		}
	}
	if info, err := os.Stat(*dir); err != nil {
		return fmt.Errorf("inspect -dir: %w", err)
	} else if !info.IsDir() {
		return errors.New("-dir must be an existing directory")
	}
	start := time.Now()
	artifact, err := arcsearch.Build(ctx, *dir, *outPath)
	if err != nil {
		return err
	}
	for n, s := range artifact.Skipped {
		if n == maxSkippedLines {
			fmt.Fprintf(stderr, "… and %d more\n", len(artifact.Skipped)-n)
			break
		}
		fmt.Fprintf(stderr, "skipped %s/%s/%s: %s\n", s.Location.Collection, s.Location.SourceID, s.Location.ID, s.Reason)
	}
	_, err = fmt.Fprintf(stdout, "documents=%d skipped=%d content_id=%s sha256=%s bytes=%d elapsed=%s\n",
		artifact.DocumentCount, len(artifact.Skipped), artifact.ContentID, artifact.SHA256, artifact.Size,
		time.Since(start).Round(time.Millisecond))
	return err
}
