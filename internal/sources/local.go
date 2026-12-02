package sources

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"msearch/internal/config"
	"msearch/internal/state"
)

const (
	maxConfigBytes = 16 << 10
	maxDirEntries  = 128
)

// LoadConfig loads a bounded local configuration file using config.Load.
func LoadConfig(path string) (config.Config, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return config.Config{}, fmt.Errorf("open config directory: %w", err)
	}
	defer root.Close()
	data, err := readRegular(root, filepath.Base(path), maxConfigBytes)
	if err != nil {
		return config.Config{}, fmt.Errorf("read config: %w", err)
	}
	return config.Load(bytes.NewReader(data))
}

// LoadFixtures parses top-level <slug>.html files in lexical order. Other
// names are ignored. It returns no batch on any error, so the caller can
// preflight all fixtures before touching state. No links are followed.
func LoadFixtures(ctx context.Context, src config.Source, dir string) ([]state.Hymn, error) {
	if err := src.Validate(); err != nil {
		return nil, err
	}
	if src.ID != config.SyntheticSourceID {
		return nil, errors.New("fixture import needs the synthetic source")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open fixture directory: %w", err)
	}
	defer root.Close()
	d, err := root.Open(".")
	if err != nil {
		return nil, fmt.Errorf("open fixture directory for listing: %w", err)
	}
	entries, err := d.ReadDir(maxDirEntries + 1)
	d.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("list fixture directory: %w", err)
	}
	if len(entries) > maxDirEntries {
		return nil, fmt.Errorf("fixture directory exceeds %d entries", maxDirEntries)
	}
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".html") {
			names = append(names, entry.Name())
		}
	}
	if len(names) == 0 {
		return nil, errors.New("fixture directory contains no .html files")
	}
	slices.Sort(names)
	hymns := make([]state.Hymn, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := readRegular(root, name, maxPageBytes)
		if err != nil {
			return nil, fmt.Errorf("fixture %q: %w", name, err)
		}
		h, err := ParseHymn(src, strings.TrimSuffix(name, ".html"), bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("fixture %q: %w", name, err)
		}
		hymns = append(hymns, h)
	}
	return hymns, nil
}

func readRegular(root *os.Root, name string, maxBytes int64) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file (symlinks are not accepted)")
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("input exceeds %d bytes", maxBytes)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, errors.New("input file changed during open")
	}
	return readBounded(f, maxBytes)
}

func readBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("input exceeds %d bytes", maxBytes)
	}
	return data, nil
}
