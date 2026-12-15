package archive

import (
	"errors"
	"os"
	"path/filepath"
	"sort"

	"msearch/internal/config"
)

// Location names one document directory in an archive.
type Location struct{ Collection, SourceID, ID string }

// ListDocuments lists document directories sorted by collection, source and ID,
// and counts the entries it skipped. It reads only directory names: it takes
// no lock, opens no database and reads no document file.
func ListDocuments(dir string) ([]Location, int, error) {
	root := filepath.Join(dir, archivesDir)
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	var locs []Location
	var rep ReconcileReport
	err := eachDir(root, config.ValidArchiveCollection, &rep, func(collection, collPath string) error {
		return eachDir(collPath, sourceIDPattern.MatchString, &rep, func(sourceID, srcPath string) error {
			return eachDir(srcPath, docIDPattern.MatchString, &rep, func(id, _ string) error {
				locs = append(locs, Location{Collection: collection, SourceID: sourceID, ID: id})
				return nil
			})
		})
	})
	if err != nil {
		return nil, 0, err
	}
	sort.Slice(locs, func(i, j int) bool {
		a, b := locs[i], locs[j]
		if a.Collection != b.Collection {
			return a.Collection < b.Collection
		}
		if a.SourceID != b.SourceID {
			return a.SourceID < b.SourceID
		}
		return a.ID < b.ID
	})
	return locs, rep.Skipped, nil
}
