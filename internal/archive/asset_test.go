package archive

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	assetsRoot    = "assets"
	jpegName      = "jpg"
	testAssetSize = 1024
)

var (
	pngMagic  = []byte("\x89PNG\r\n\x1a\n")
	jpegMagic = []byte{0xFF, 0xD8, 0xFF, 0xE0}
	gifMagic  = []byte("GIF89a")
	webpMagic = []byte("RIFF\x00\x00\x00\x00WEBPVP8 ")
)

// pngImage encodes a tiny solid PNG whose bytes depend on shade.
func pngImage(t *testing.T, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for i := range img.Pix {
		img.Pix[i] = shade
	}
	img.Set(0, 0, color.RGBA{R: shade, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// paddedAsset returns size bytes starting with magic, so only the sniffed type and the size matter.
func paddedAsset(magic []byte, size int) []byte {
	data := make([]byte, size)
	copy(data, magic)
	return data
}

func rawSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// assetFileAt is the layout the store promises: assets/<sha[:2]>/<sha>.<ext>.
func assetFileAt(dir, sha, ext string) string {
	return filepath.Join(dir, assetsRoot, sha[:2], sha+"."+ext)
}

// assetFiles lists the regular files under assets/, staged ones included.
func assetFiles(t *testing.T, dir string) []string {
	t.Helper()
	root := filepath.Join(dir, assetsRoot)
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	var files []string
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestPutAssetStoresPNGUnderItsContentHash(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	data := pngImage(t, 10)
	before := s.Usage()

	res, err := s.PutAsset(t.Context(), data)
	if err != nil {
		t.Fatalf("PutAsset: %v", err)
	}
	sha := rawSHA(data)
	if res.SHA256 != sha || res.ContentType != "image/png" || res.Size != int64(len(data)) || res.Existing {
		t.Fatalf("PutAsset = %+v, want a new png asset %s of %d bytes", res, sha, len(data))
	}
	got, err := os.ReadFile(assetFileAt(dir, sha, "png"))
	if err != nil {
		t.Fatalf("asset file: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("stored asset bytes differ from the input")
	}
	if grew := s.Usage() - before; grew != int64(len(data)) {
		t.Fatalf("Usage grew by %d, want %d", grew, len(data))
	}
}

func TestPutAssetSameBytesIsNotRewritten(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	data := pngImage(t, 11)
	first, err := s.PutAsset(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	path := assetFileAt(dir, first.SHA256, "png")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	usage := s.Usage()

	again, err := s.PutAsset(t.Context(), data)
	if err != nil {
		t.Fatalf("second PutAsset: %v", err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Existing || again.SHA256 != first.SHA256 {
		t.Fatalf("second PutAsset = %+v, want existing %s", again, first.SHA256)
	}
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("existing asset was rewritten")
	}
	if s.Usage() != usage {
		t.Fatalf("Usage = %d after a reused asset, want %d", s.Usage(), usage)
	}
}

func TestPutAssetUsesSniffedTypeForExtension(t *testing.T) {
	cases := []struct {
		name, ext, contentType string
		data                   []byte
	}{
		{"jpeg", jpegName, "image/jpeg", paddedAsset(jpegMagic, 64)},
		{"gif", "gif", "image/gif", paddedAsset(gifMagic, 64)},
		{"webp", "webp", "image/webp", paddedAsset(webpMagic, 64)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openTestStore(t, dir, testLimits())
			res, err := s.PutAsset(t.Context(), c.data)
			if err != nil {
				t.Fatalf("PutAsset: %v", err)
			}
			if res.ContentType != c.contentType {
				t.Fatalf("ContentType = %q, want %q", res.ContentType, c.contentType)
			}
			if _, err := os.Stat(assetFileAt(dir, res.SHA256, c.ext)); err != nil {
				t.Fatalf("asset not at the %s path: %v", c.ext, err)
			}
			path, ct, err := AssetFile(dir, res.SHA256)
			if err != nil || path != assetFileAt(dir, res.SHA256, c.ext) || ct != c.contentType {
				t.Fatalf("AssetFile = %q, %q, %v; want the %s path and %s", path, ct, err, c.ext, c.contentType)
			}
		})
	}
}

func TestPutAssetRejectsUnsupportedContent(t *testing.T) {
	cases := map[string][]byte{
		"svg":        []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"></svg>`),
		"plain text": []byte("just some words\n"),
		"binary":     {0x00, 0x01, 0x02, 0x03, 0x04, 0x05},
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := openTestStore(t, dir, testLimits())
			if _, err := s.PutAsset(t.Context(), data); !errors.Is(err, ErrUnsupportedAsset) {
				t.Fatalf("PutAsset error = %v, want ErrUnsupportedAsset", err)
			}
			if files := assetFiles(t, dir); len(files) != 0 {
				t.Fatalf("asset files after refusal = %v, want none", files)
			}
			if s.Usage() != 0 {
				t.Fatalf("Usage = %d after refusal, want 0", s.Usage())
			}
		})
	}
}

func TestPutAssetSizeLimitIsInclusive(t *testing.T) {
	dir := t.TempDir()
	limits := testLimits()
	limits.MaxAssetBytes = testAssetSize
	s := openTestStore(t, dir, limits)

	if _, err := s.PutAsset(t.Context(), paddedAsset(jpegMagic, testAssetSize+1)); !errors.Is(err, ErrAssetTooLarge) {
		t.Fatalf("oversized PutAsset error = %v, want ErrAssetTooLarge", err)
	}
	if files := assetFiles(t, dir); len(files) != 0 {
		t.Fatalf("asset files after oversized refusal = %v, want none", files)
	}

	res, err := s.PutAsset(t.Context(), paddedAsset(jpegMagic, testAssetSize))
	if err != nil {
		t.Fatalf("PutAsset at the limit: %v", err)
	}
	if res.Size != testAssetSize {
		t.Fatalf("Size = %d, want %d", res.Size, testAssetSize)
	}
}

func TestPutAssetRefusedByQuotaWritesNothing(t *testing.T) {
	dir := t.TempDir()
	const size = 2048
	limits := testLimits()
	limits.MaxTotalBytes = size - 1
	s := openTestStore(t, dir, limits)

	if _, err := s.PutAsset(t.Context(), paddedAsset(pngMagic, size)); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("PutAsset error = %v, want ErrQuotaExceeded", err)
	}
	if files := assetFiles(t, dir); len(files) != 0 {
		t.Fatalf("files after quota refusal = %v, want none, not even a staged file", files)
	}
	if s.Usage() != 0 {
		t.Fatalf("Usage = %d after refusal, want 0", s.Usage())
	}
}

func TestPutAssetRefusedOnLowDiskWritesNothing(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	s.freeSpace = func(string) (uint64, error) { return 0, nil }

	if _, err := s.PutAsset(t.Context(), pngImage(t, 12)); !errors.Is(err, ErrLowDiskSpace) {
		t.Fatalf("PutAsset error = %v, want ErrLowDiskSpace", err)
	}
	if files := assetFiles(t, dir); len(files) != 0 {
		t.Fatalf("files after low disk refusal = %v, want none", files)
	}
}

func TestPutAssetRewritesTruncatedFileAndCorrectsUsage(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	data := pngImage(t, 13)
	first, err := s.PutAsset(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path := assetFileAt(dir, first.SHA256, "png")
	if err := os.Truncate(path, 5); err != nil {
		t.Fatal(err)
	}

	s = openTestStore(t, dir, testLimits())
	res, err := s.PutAsset(t.Context(), data)
	if err != nil {
		t.Fatalf("PutAsset over a truncated file: %v", err)
	}
	if res.Existing {
		t.Fatal("truncated asset reported as existing")
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("asset after rewrite: %d bytes, %v; want the original %d bytes", len(got), err, len(data))
	}
	if s.Usage() != int64(len(data)) {
		t.Fatalf("Usage = %d, want %d", s.Usage(), len(data))
	}
}

func TestAssetFileLookup(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	data := pngImage(t, 14)
	res, err := s.PutAsset(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}

	path, ct, err := AssetFile(dir, res.SHA256)
	if err != nil || path != assetFileAt(dir, res.SHA256, "png") || ct != "image/png" {
		t.Fatalf("AssetFile = %q, %q, %v; want the png path and image/png", path, ct, err)
	}
	if _, _, err := AssetFile(dir, strings.Repeat("0", 64)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown sha error = %v, want ErrNotFound", err)
	}
	for name, sha := range map[string]string{
		"traversal": "../x",
		"uppercase": strings.ToUpper(res.SHA256),
		"short":     res.SHA256[:63],
	} {
		if _, _, err := AssetFile(dir, sha); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s sha error = %v, want ErrNotFound", name, err)
		}
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, data, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AssetFile(dir, res.SHA256); !errors.Is(err, ErrNotFound) {
		t.Fatalf("symlinked asset error = %v, want ErrNotFound", err)
	}
}

func TestReconcileRemovesStagedAsset(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir, testLimits())
	res, err := s.PutAsset(t.Context(), pngImage(t, 15))
	if err != nil {
		t.Fatal(err)
	}
	usage := s.Usage()
	staged := filepath.Join(dir, assetsRoot, res.SHA256[:2], "."+res.SHA256+".png.new")
	if err := os.WriteFile(staged, paddedAsset(pngMagic, 300), 0o640); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if _, err := os.Stat(staged); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staged asset left behind: %v", err)
	}
	if _, err := os.Stat(assetFileAt(dir, res.SHA256, "png")); err != nil {
		t.Fatalf("stored asset removed: %v", err)
	}
	if s.Usage() != usage {
		t.Fatalf("Usage after reconcile = %d, want %d without the staged file", s.Usage(), usage)
	}
}
