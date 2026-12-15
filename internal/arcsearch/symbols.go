package arcsearch

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const symbolSeparators = "()[]{}<>\"'`,;=|"

func isSymbolSeparator(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(symbolSeparators, r)
}

// Symbols extracts punctuated technical tokens such as "c++", "go.mod" or
// "--hard", lowercased and deduplicated in first-seen order. Documents and
// queries use the same function so exact matches line up.
func Symbols(text string) []string {
	return symbols(text, 0)
}

// symbols returns at most limit symbols; zero means no limit.
func symbols(text string, limit int) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, piece := range strings.FieldsFunc(text, isSymbolSeparator) {
		piece = strings.TrimLeft(strings.TrimRight(piece, ".:!?"), ".")
		if !isSymbol(piece) {
			continue
		}
		piece = strings.ToLower(piece)
		if _, dup := seen[piece]; dup {
			continue
		}
		seen[piece] = struct{}{}
		out = append(out, piece)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// isSymbol requires a letter or digit plus at least one other character.
func isSymbol(s string) bool {
	if utf8.RuneCountInString(s) > MaxSymbolRunes {
		return false
	}
	alnum, other := false, false
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			alnum = true
		case !unicode.IsMark(r):
			other = true
		}
	}
	return alnum && other
}
