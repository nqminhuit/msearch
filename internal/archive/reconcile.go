package archive

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"msearch/internal/config"
)

// ReconcileReport counts what Reconcile changed or found.
type ReconcileReport struct {
	Added, Updated, Removed, RolledForward, RolledBack, Inconsistent, Skipped int
}

// Reconcile repairs interrupted writes and makes the state database match the
// files. It deletes only staging files and empty document directories, never
// archive files. Writers call it after Open.
func (s *Store) Reconcile(ctx context.Context) (ReconcileReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rep ReconcileReport

	root := filepath.Join(s.dir, archivesDir)
	err := eachDir(root, config.ValidArchiveCollection, &rep, func(collection, collPath string) error {
		return eachDir(collPath, sourceIDPattern.MatchString, &rep, func(sourceID, srcPath string) error {
			return eachDir(srcPath, docIDPattern.MatchString, &rep, func(id, path string) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				return s.reconcileDoc(ctx, path, collection, sourceID, id, &rep)
			})
		})
	})
	if err != nil {
		return rep, err
	}
	if err := s.removeOrphanRows(ctx, &rep); err != nil {
		return rep, err
	}
	if err := s.removeStagedAssets(); err != nil {
		return rep, err
	}
	return rep, s.recomputeUsage()
}

// eachDir calls fn for each subdirectory of path whose name is valid and counts the rest as skipped.
func eachDir(path string, valid func(string) bool, rep *ReconcileReport, fn func(name, path string) error) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return fmt.Errorf("archive: list %s: %w", path, err)
	}
	for _, e := range entries {
		if !e.IsDir() || !valid(e.Name()) {
			rep.Skipped++
			continue
		}
		if err := fn(e.Name(), filepath.Join(path, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) reconcileDoc(ctx context.Context, path, collection, sourceID, id string, rep *ReconcileReport) error {
	if err := finishStaged(path, collection, sourceID, id, rep); err != nil {
		return err
	}
	if entries, err := os.ReadDir(path); err == nil && len(entries) == 0 {
		return os.Remove(path) // An interrupted first write left nothing behind.
	}
	meta, content, err := loadDoc(path, collection, sourceID, id)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInconsistent) {
		rep.Inconsistent++
		return nil
	}
	if err != nil {
		return err
	}
	outcome, err := syncRow(ctx, s.db, rowFor(meta, int64(len(content))), time.Now().UTC().Format(timeLayout))
	if err != nil {
		return err
	}
	switch outcome {
	case rowAdded:
		rep.Added++
	case rowUpdated:
		rep.Updated++
	}
	return nil
}

// finishStaged rolls a staged metadata file forward when it matches the
// installed content, and deletes every other staged file.
func finishStaged(path, collection, sourceID, id string, rep *ReconcileReport) error {
	stagedM := filepath.Join(path, stagedMetadata)
	if staged, err := os.ReadFile(stagedM); err == nil {
		forward := false
		content, cerr := os.ReadFile(filepath.Join(path, ContentName))
		if m, derr := decodeMetadata(staged); cerr == nil && derr == nil && m.Validate() == nil &&
			m.ID == id && m.Collection == collection && m.SourceID == sourceID && m.ContentHash == hashContent(content) {
			if err := os.Rename(stagedM, filepath.Join(path, MetadataName)); err != nil {
				return fmt.Errorf("archive: roll forward: %w", err)
			}
			if err := syncDirs(path); err != nil {
				return err
			}
			forward = true
			rep.RolledForward++
		}
		if !forward {
			if err := os.Remove(stagedM); err != nil {
				return fmt.Errorf("archive: roll back: %w", err)
			}
			rep.RolledBack++
		}
	}
	err := os.Remove(filepath.Join(path, stagedContent))
	if err == nil {
		rep.RolledBack++
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("archive: roll back: %w", err)
	}
	return nil
}

// removeOrphanRows deletes state rows whose metadata.json is gone.
func (s *Store) removeOrphanRows(ctx context.Context, rep *ReconcileReport) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, archive_path FROM documents`)
	if err != nil {
		return fmt.Errorf("archive: list state rows: %w", err)
	}
	var gone []string
	for rows.Next() {
		var id, p string
		if err := rows.Scan(&id, &p); err != nil {
			_ = rows.Close()
			return fmt.Errorf("archive: list state rows: %w", err)
		}
		if _, err := os.Stat(filepath.Join(s.dir, filepath.FromSlash(p), MetadataName)); errors.Is(err, os.ErrNotExist) {
			gone = append(gone, id)
		}
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("archive: list state rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("archive: list state rows: %w", err)
	}
	for _, id := range gone {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, id); err != nil {
			return fmt.Errorf("archive: delete state row: %w", err)
		}
		rep.Removed++
	}
	return nil
}

// removeStagedAssets deletes staging files left by an interrupted asset write.
func (s *Store) removeStagedAssets() error {
	root := filepath.Join(s.dir, assetsDir)
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type().IsRegular() && isStagedAsset(e.Name()) {
			return os.Remove(p)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("archive: remove staged assets: %w", err)
	}
	return nil
}
