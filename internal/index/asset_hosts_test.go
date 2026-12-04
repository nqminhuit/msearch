package index

import (
	"testing"

	"msearch/internal/config"
	"msearch/internal/state"
)

func TestPrepareRejectsSourceWithConflictingAssetHosts(t *testing.T) {
	const origin = "https://text.example"
	hymn := func(url string, hosts ...string) state.ActiveHymn {
		return state.ActiveHymn{
			ID: 1, URLID: 1, Origin: origin, LyricMode: config.LyricModeText, AssetHosts: hosts,
			Hymn: state.Hymn{SourceID: "text-src", URL: origin + url, Title: "Đèn Sao", ParserVersion: "v1"},
		}
	}
	if _, _, err := prepare(t.Context(), []state.ActiveHymn{
		hymn("/a", "https://drive.google.com"), hymn("/b"),
	}); err == nil {
		t.Fatal("prepare accepted hymns of one source with different asset hosts")
	}
	if _, _, err := prepare(t.Context(), []state.ActiveHymn{
		hymn("/a", "https://drive.google.com"), hymn("/b", "https://drive.google.com"),
	}); err != nil {
		t.Fatalf("prepare rejected hymns sharing asset hosts: %v", err)
	}
}
