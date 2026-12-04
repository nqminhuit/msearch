package snapshot_test

import (
	"testing"

	"msearch/internal/index/snapshot"
)

func TestAllowedAssetLink(t *testing.T) {
	const origin = "https://text.example"
	hosts := []string{"https://drive.google.com"}
	for _, tc := range []struct {
		name  string
		raw   string
		hosts []string
		want  bool
	}{
		{"same origin", origin + "/images/trang-1.jpg", hosts, true},
		{"allowlisted host", "https://drive.google.com/uc?export=download&id=X", hosts, true},
		{"other host", "https://evil.example/a.pdf", hosts, false},
		{"allowlisted host as prefix of another host", "https://drive.google.com.evil.example/x", hosts, false},
		{"credentials on origin", "https://user:pass@text.example/a.pdf", hosts, false},
		{"credentials on allowlisted host", "https://user@drive.google.com/uc?id=X", hosts, false},
		{"backslash in path", "https://drive.google.com/a\\b", hosts, false},
		{"control character in path", "https://drive.google.com/a\x01b", hosts, false},
		{"empty hosts keep origin", origin + "/a.pdf", nil, true},
		{"empty hosts drop allowlisted host", "https://drive.google.com/uc?id=X", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := snapshot.AllowedAssetLink(tc.raw, origin, tc.hosts); got != tc.want {
				t.Fatalf("AllowedAssetLink(%q) = %t; want %t", tc.raw, got, tc.want)
			}
		})
	}
}
