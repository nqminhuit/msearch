package archive

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"msearch/internal/config"
)

// File and directory names inside an archive directory.
const (
	StateDBName  = "archive-state.sqlite"
	SnapshotName = "archive.sqlite"
	LockName     = "archive.lock"
	ContentName  = "content.html"
	MetadataName = "metadata.json"

	archivesDir = "archives"
	assetsDir   = "assets"

	stagedContent  = ".content.html.new"
	stagedMetadata = ".metadata.json.new"

	stagedAssetSuffix = ".new"

	// AssetURLPrefix starts the URL an archived document uses for a stored asset.
	AssetURLPrefix = "/archive/asset/"

	dirMode  = 0o750
	fileMode = 0o640
)

var (
	// sourceIDPattern mirrors the archive source ID rule in internal/config.
	sourceIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	docIDPattern    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	assetSHAPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// assetTypes maps each allowed sniffed content type to its file extension.
var assetTypes = []struct{ contentType, ext string }{
	{"image/png", "png"},
	{"image/jpeg", "jpg"},
	{"image/gif", "gif"},
	{"image/webp", "webp"},
}

func assetExt(contentType string) (string, bool) {
	for _, t := range assetTypes {
		if t.contentType == contentType {
			return t.ext, true
		}
	}
	return "", false
}

func assetPrefixDir(dir, sha string) string {
	return filepath.Join(dir, assetsDir, sha[:2])
}

func assetPath(dir, sha, ext string) string {
	return filepath.Join(assetPrefixDir(dir, sha), sha+"."+ext)
}

func stagedAsset(sha, ext string) string {
	return "." + sha + "." + ext + stagedAssetSuffix
}

func isStagedAsset(name string) bool {
	return strings.HasPrefix(name, ".") && strings.HasSuffix(name, stagedAssetSuffix)
}

// validLocation reports whether the three components may name a document directory.
func validLocation(collection, sourceID, id string) bool {
	return config.ValidArchiveCollection(collection) && sourceIDPattern.MatchString(sourceID) && docIDPattern.MatchString(id)
}

// relPath is the slash-separated archive_path of a document.
func relPath(collection, sourceID, id string) string {
	return path.Join(archivesDir, collection, sourceID, id)
}

func docDir(dir, collection, sourceID, id string) string {
	return filepath.Join(dir, archivesDir, collection, sourceID, id)
}
