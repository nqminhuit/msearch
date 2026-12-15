package archive

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// DocumentID returns a stable 32-hex ID. key is the source-native document ID
// if known, else the canonical URL. Fields are length-prefixed so they cannot collide.
func DocumentID(collection, sourceID, version, key string) string {
	h := sha256.New()
	for _, f := range []string{collection, sourceID, version, key} {
		h.Write([]byte(strconv.Itoa(len(f)) + ":" + f))
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}
