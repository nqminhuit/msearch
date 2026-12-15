package archive

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"msearch/internal/config"
)

const timeLayout = time.RFC3339Nano

var (
	ErrLocked        = errors.New("archive: directory is in use by another writer")
	ErrQuotaExceeded = errors.New("archive: archive budget exceeded")
	ErrLowDiskSpace  = errors.New("archive: free disk space below minimum")
	ErrTooLarge      = errors.New("archive: document larger than max_response_bytes")
	ErrInconsistent  = errors.New("archive: document files are inconsistent")
	ErrNotFound      = errors.New("archive: document not found")
)

// Store writes documents into one archive directory. It holds the directory's
// writer lock until Close and is safe for concurrent use.
type Store struct {
	dir    string
	limits config.ArchiveLimits
	db     *sql.DB
	lock   *Lock

	mu    sync.Mutex
	usage int64

	freeSpace func(string) (uint64, error)
	// Test seams, nil in production: a non-nil error aborts the write as a crash would.
	afterContentRename func() error
	beforeState        func() error
}

// WriteResult reports a WriteDocument outcome. Unchanged means nothing was
// written; Metadata is then the stored copy, with its original fetched_at.
type WriteResult struct {
	Unchanged bool
	Metadata  Metadata
}

// Open locks dir (which must exist), prepares its layout and state database,
// and measures current usage. Writers should call Reconcile next. Call Close when finished.
func Open(ctx context.Context, dir string, limits config.ArchiveLimits) (*Store, error) {
	if st, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("archive: %w", err)
	} else if !st.IsDir() {
		return nil, fmt.Errorf("archive: %s is not a directory", dir)
	}
	lock, err := AcquireLock(dir)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, limits: limits, lock: lock, freeSpace: statfsFree}
	if err := s.init(ctx); err != nil {
		if s.db != nil {
			_ = s.db.Close()
		}
		_ = lock.Release()
		return nil, err
	}
	return s, nil
}

func (s *Store) init(ctx context.Context) error {
	for _, d := range []string{archivesDir, assetsDir} {
		if err := os.MkdirAll(filepath.Join(s.dir, d), dirMode); err != nil {
			return fmt.Errorf("archive: create %s: %w", d, err)
		}
	}
	db, err := openAndMigrate(ctx, filepath.Join(s.dir, StateDBName))
	if err != nil {
		return err
	}
	s.db = db
	return s.recomputeUsage()
}

// Close closes the state database and releases the directory lock.
func (s *Store) Close() error {
	err := s.db.Close()
	if lerr := s.lock.Release(); err == nil {
		err = lerr
	}
	return err
}

// Usage returns the bytes currently used by archive and asset files.
func (s *Store) Usage() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usage
}

func (s *Store) recomputeUsage() error {
	var total int64
	for _, d := range []string{archivesDir, assetsDir} {
		err := filepath.WalkDir(filepath.Join(s.dir, d), func(_ string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.Type().IsRegular() {
				info, err := e.Info()
				if err != nil {
					return err
				}
				total += info.Size()
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("archive: measure usage: %w", err)
		}
	}
	s.usage = total
	return nil
}

func statfsFree(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

func fileSize(path string) int64 {
	if st, err := os.Stat(path); err == nil {
		return st.Size()
	}
	return 0
}

// WriteDocument stores content and metadata atomically per file and records
// the document in the state database. The store sets format_version,
// content_hash and archive_path. A document whose content and metadata (apart
// from fetched_at) match the stored copy is left untouched and reported Unchanged.
func (s *Store) WriteDocument(ctx context.Context, meta Metadata, content []byte) (WriteResult, error) {
	if err := ctx.Err(); err != nil {
		return WriteResult{}, err
	}
	meta = meta.normalized()
	if err := meta.Validate(); err != nil {
		return WriteResult{}, err
	}
	meta.FormatVersion = formatVersion
	meta.ContentHash = hashContent(content)
	meta.ArchivePath = relPath(meta.Collection, meta.SourceID, meta.ID)

	s.mu.Lock()
	defer s.mu.Unlock()

	dir := docDir(s.dir, meta.Collection, meta.SourceID, meta.ID)
	contentPath, metaPath := filepath.Join(dir, ContentName), filepath.Join(dir, MetadataName)
	if stored, ok := s.unchanged(meta, content, contentPath, metaPath); ok {
		if _, err := syncRow(ctx, s.db, rowFor(stored, int64(len(content))), time.Now().UTC().Format(timeLayout)); err != nil {
			return WriteResult{}, err
		}
		return WriteResult{Unchanged: true, Metadata: stored}, nil
	}

	metaBytes, err := meta.encode()
	if err != nil {
		return WriteResult{}, err
	}
	newBytes := int64(len(content)) + int64(len(metaBytes))
	oldBytes := fileSize(contentPath) + fileSize(metaPath)
	if err := s.checkLimits(int64(len(content)), s.limits.MaxResponseBytes, ErrTooLarge, newBytes, oldBytes); err != nil {
		return WriteResult{}, err
	}

	if err := s.writeFiles(dir, contentPath, metaPath, content, metaBytes); err != nil {
		// Files may be partly replaced, so the tracked usage is stale.
		if rerr := s.recomputeUsage(); rerr != nil {
			return WriteResult{}, errors.Join(err, rerr)
		}
		return WriteResult{}, err
	}
	s.usage += newBytes - oldBytes
	if s.beforeState != nil {
		if err := s.beforeState(); err != nil {
			return WriteResult{}, err
		}
	}
	if _, err := syncRow(ctx, s.db, rowFor(meta, int64(len(content))), time.Now().UTC().Format(timeLayout)); err != nil {
		return WriteResult{}, err
	}
	return WriteResult{Metadata: meta}, nil
}

// unchanged returns the stored metadata when the files already hold this document.
func (s *Store) unchanged(meta Metadata, content []byte, contentPath, metaPath string) (Metadata, bool) {
	storedBytes, err := os.ReadFile(metaPath)
	if err != nil {
		return Metadata{}, false
	}
	storedContent, err := os.ReadFile(contentPath)
	if err != nil || !bytes.Equal(storedContent, content) {
		return Metadata{}, false
	}
	stored, err := decodeMetadata(storedBytes)
	if err != nil {
		return Metadata{}, false
	}
	meta.FetchedAt = stored.FetchedAt
	want, err := meta.encode()
	if err != nil || !bytes.Equal(want, storedBytes) {
		return Metadata{}, false
	}
	return stored, true
}

// checkLimits refuses a payload above max (with errTooLarge), a write that would exceed the total quota, or low free disk.
func (s *Store) checkLimits(payloadLen, max int64, errTooLarge error, newBytes, oldBytes int64) error {
	if payloadLen > max {
		return fmt.Errorf("%w: %d > %d bytes", errTooLarge, payloadLen, max)
	}
	if after := s.usage - oldBytes + newBytes; after > s.limits.MaxTotalBytes {
		return fmt.Errorf("%w: would use %d of %d bytes", ErrQuotaExceeded, after, s.limits.MaxTotalBytes)
	}
	free, err := s.freeSpace(s.dir)
	if err != nil {
		return fmt.Errorf("archive: read free disk space: %w", err)
	}
	// free is unsigned, so compare by addition and never subtract.
	if free < uint64(s.limits.MinFreeDiskBytes)+uint64(newBytes) {
		return fmt.Errorf("%w: %d bytes free, need %d plus %d", ErrLowDiskSpace, free, s.limits.MinFreeDiskBytes, newBytes)
	}
	return nil
}

// writeFiles stages both files, then renames content before metadata; Reconcile
// finishes or undoes an interruption. Fixed staging names are safe under the run lock.
func (s *Store) writeFiles(dir, contentPath, metaPath string, content, metaBytes []byte) error {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("archive: create document directory: %w", err)
	}
	stagedC, stagedM := filepath.Join(dir, stagedContent), filepath.Join(dir, stagedMetadata)
	for _, f := range []struct {
		path string
		data []byte
	}{{stagedC, content}, {stagedM, metaBytes}} {
		if err := writeSynced(f.path, f.data); err != nil {
			_ = os.Remove(stagedC)
			_ = os.Remove(stagedM)
			return err
		}
	}
	if err := os.Rename(stagedC, contentPath); err != nil {
		_ = os.Remove(stagedC)
		_ = os.Remove(stagedM)
		return fmt.Errorf("archive: install content: %w", err)
	}
	if s.afterContentRename != nil {
		if err := s.afterContentRename(); err != nil {
			return err
		}
	}
	if err := os.Rename(stagedM, metaPath); err != nil {
		return fmt.Errorf("archive: install metadata: %w", err)
	}
	return syncDirs(dir, filepath.Dir(dir))
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fileMode)
	if err != nil {
		return fmt.Errorf("archive: create %s: %w", filepath.Base(path), err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("archive: write %s: %w", filepath.Base(path), err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("archive: sync %s: %w", filepath.Base(path), err)
	}
	return f.Close()
}

func syncDirs(dirs ...string) error {
	for _, d := range dirs {
		f, err := os.Open(d)
		if err != nil {
			return fmt.Errorf("archive: sync directory: %w", err)
		}
		err = f.Sync()
		_ = f.Close()
		if err != nil {
			return fmt.Errorf("archive: sync directory: %w", err)
		}
	}
	return nil
}
