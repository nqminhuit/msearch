package archive

import (
	"path"
	"path/filepath"
	"regexp"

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

	dirMode  = 0o750
	fileMode = 0o640
)

var (
	// sourceIDPattern mirrors the archive source ID rule in internal/config.
	sourceIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	docIDPattern    = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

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
