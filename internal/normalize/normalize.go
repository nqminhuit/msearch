// Package normalize produces accent-insensitive search text. Keep original text
// for display and identity; distinct strings may normalize to the same text.
package normalize

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Version identifies the normalization rules shared by the index and queries.
// Bump it when the same input may produce different search text.
const Version = "1"

// Text returns lowercase Unicode letter and number tokens separated by single
// spaces, with combining marks removed and Vietnamese đ mapped to d.
func Text(s string) string {
	var out strings.Builder
	boundary := false
	for _, r := range norm.NFD.String(s) {
		r = unicode.ToLower(r)
		if r == 'đ' {
			r = 'd'
		}
		if unicode.IsMark(r) {
			continue
		}
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
			boundary = out.Len() > 0
			continue
		}
		if boundary {
			out.WriteByte(' ')
			boundary = false
		}
		out.WriteRune(r)
	}
	return out.String()
}
