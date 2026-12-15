package archive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

var (
	ErrAssetTooLarge    = errors.New("archive: asset larger than max_asset_bytes")
	ErrUnsupportedAsset = errors.New("archive: unsupported asset type")
)

// AssetResult reports a PutAsset outcome. Existing means the asset was already stored and nothing was written.
type AssetResult struct {
	SHA256, ContentType string
	Size                int64
	Existing            bool
}

// PutAsset stores an image under assets/<sha[:2]>/<sha>.<ext>, named by the
// SHA-256 of its bytes. The type is sniffed from the bytes, never taken from a
// name, and only PNG, JPEG, GIF and WebP are accepted.
func (s *Store) PutAsset(ctx context.Context, data []byte) (AssetResult, error) {
	if err := ctx.Err(); err != nil {
		return AssetResult{}, err
	}
	size := int64(len(data))
	if size > s.limits.MaxAssetBytes {
		return AssetResult{}, fmt.Errorf("%w: %d > %d bytes", ErrAssetTooLarge, size, s.limits.MaxAssetBytes)
	}
	contentType := http.DetectContentType(data)
	ext, ok := assetExt(contentType)
	if !ok {
		return AssetResult{}, fmt.Errorf("%w: %s", ErrUnsupportedAsset, contentType)
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	res := AssetResult{SHA256: sha, ContentType: contentType, Size: size}

	s.mu.Lock()
	defer s.mu.Unlock()

	final := assetPath(s.dir, sha, ext)
	var oldBytes int64
	if st, err := os.Lstat(final); err == nil && st.Mode().IsRegular() {
		if st.Size() == size {
			res.Existing = true
			return res, nil
		}
		oldBytes = st.Size()
	}
	if err := s.checkLimits(size, s.limits.MaxAssetBytes, ErrAssetTooLarge, size, oldBytes); err != nil {
		return AssetResult{}, err
	}
	if err := s.writeAsset(sha, ext, final, data); err != nil {
		if rerr := s.recomputeUsage(); rerr != nil {
			return AssetResult{}, errors.Join(err, rerr)
		}
		return AssetResult{}, err
	}
	s.usage += size - oldBytes
	return res, nil
}

func (s *Store) writeAsset(sha, ext, final string, data []byte) error {
	prefix := assetPrefixDir(s.dir, sha)
	if err := os.MkdirAll(prefix, dirMode); err != nil {
		return fmt.Errorf("archive: create asset directory: %w", err)
	}
	staged := filepath.Join(prefix, stagedAsset(sha, ext))
	if err := writeSynced(staged, data); err != nil {
		_ = os.Remove(staged)
		return err
	}
	if err := os.Rename(staged, final); err != nil {
		_ = os.Remove(staged)
		return fmt.Errorf("archive: install asset: %w", err)
	}
	return syncDirs(prefix, filepath.Join(s.dir, assetsDir))
}

// AssetFile returns the path and content type of a stored asset, without the
// state database or the writer lock. sha must be lowercase hex SHA-256.
func AssetFile(dir, sha string) (path, contentType string, err error) {
	if !assetSHAPattern.MatchString(sha) {
		return "", "", fmt.Errorf("%w: invalid asset sha", ErrNotFound)
	}
	for _, t := range assetTypes {
		p := assetPath(dir, sha, t.ext)
		if st, lerr := os.Lstat(p); lerr == nil && st.Mode().IsRegular() {
			return p, t.contentType, nil
		}
	}
	return "", "", ErrNotFound
}
