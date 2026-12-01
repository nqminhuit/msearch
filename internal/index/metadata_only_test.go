package index

import (
	"reflect"
	"testing"

	"msearch/internal/config"
	"msearch/internal/state"
)

func TestPrepareDocumentIndependentlyEnforcesLyricMode(t *testing.T) {
	const origin = "https://paper.invalid"
	h := state.ActiveHymn{
		ID: 1, URLID: 1, Origin: origin, LyricMode: config.LyricModeMetadataOnly,
		Hymn: state.Hymn{SourceID: config.SyntheticSourceID, URL: origin + "/hymns/star", Title: "Đèn Sao"},
	}
	clean, err := prepareDocument(h, origin)
	if err != nil {
		t.Fatal(err)
	}
	h.OpeningLine, h.Lyrics = "Excluded opening", "Excluded lyrics"
	h.Assets = []state.Asset{{URL: origin + "/excluded-score.pdf", Type: "score"}}
	doc, err := prepareDocument(h, origin)
	if err != nil || !reflect.DeepEqual(doc, clean) || doc.Opening != "" || doc.Search[3] != "" || doc.Search[4] != "" || string(doc.Assets) != "[]" {
		t.Fatalf("builder trusted contaminated metadata-only fields: %+v, %v", doc, err)
	}
	for _, unknownMode := range []config.LyricMode{"", "unsupported"} {
		h.LyricMode = unknownMode
		if _, err := prepareDocument(h, origin); err == nil {
			t.Errorf("builder accepted unknown source policy %q", unknownMode)
		}
	}
}
