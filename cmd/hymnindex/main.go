// hymnindex builds an immutable local search snapshot from synthetic state.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"msearch/internal/index"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "hymnindex:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("hymnindex", flag.ContinueOnError)
	flags.SetOutput(stderr)
	statePath := flags.String("state", "", "existing local SQLite state filename (required)")
	outPath := flags.String("out", "", "new local search SQLite filename (required)")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: hymnindex -state PATH -out PATH")
		fmt.Fprintln(stderr, "Builds a synthetic search snapshot without replacing an existing file.")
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
	for _, path := range []string{*statePath, *outPath} {
		if path == "" || strings.Contains(path, "://") {
			return errors.New("-state and -out must name local files")
		}
	}
	artifact, err := index.Build(ctx, *statePath, *outPath)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "documents=%d content_id=%s sha256=%s bytes=%d\n",
		artifact.DocumentCount, artifact.ContentID, artifact.SHA256, artifact.Size)
	return err
}
