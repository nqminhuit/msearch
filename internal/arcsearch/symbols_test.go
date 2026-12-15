package arcsearch

import (
	"slices"
	"strings"
	"testing"
)

func TestSymbols(t *testing.T) {
	// Lengths are in runes: "c." plus 62 or 63 more runes gives 64 or 65.
	atLimit := "c." + strings.Repeat("x", 62)
	overLimit := "c." + strings.Repeat("x", 63)
	cases := []struct {
		name, text string
		want       []string
	}{
		{"dotted call", "context.WithCancel(parent)", []string{"context.withcancel"}},
		{"trailing plus", "C++.", []string{"c++"}},
		{"flags and tilde", "git reset --hard HEAD~1", []string{"--hard", "head~1"}},
		{"sentence punctuation", "Note: see go.mod, then.", []string{"go.mod"}},
		{"operators only", "++ -- &&", nil},
		{"plain identifier", "ConcurrentModificationException", nil},
		{"over 64 runes", overLimit, nil},
		{"64 runes", atLimit, []string{atLimit}},
		{"duplicates ignore case", "go.mod go.mod GO.MOD", []string{"go.mod"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Symbols(c.text); !slices.Equal(got, c.want) {
				t.Fatalf("Symbols(%q) = %q, want %q", c.text, got, c.want)
			}
		})
	}
}
