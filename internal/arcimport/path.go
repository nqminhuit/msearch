package arcimport

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// OpenRoot opens root for confined access; paths opened through it cannot escape it.
func OpenRoot(root string) (*os.Root, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("arcimport: open root: %w", err)
	}
	return r, nil
}

// ResolvePath returns path relative to root as a slash path ("." for root itself).
// Both must be clean absolute paths and path must be root or inside it.
func ResolvePath(root, path string) (string, error) {
	for _, p := range []string{root, path} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return "", fmt.Errorf("arcimport: %q must be a clean absolute path", p)
		}
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", fmt.Errorf("arcimport: %w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("arcimport: path is outside the source root")
	}
	return filepath.ToSlash(rel), nil
}
