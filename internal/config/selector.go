package config

import (
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// SelectorKind is the kind of a Selector. The zero value is invalid.
type SelectorKind uint8

const (
	SelectID SelectorKind = iota + 1
	SelectClass
	SelectTag
)

var (
	selectorName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	selectorTag  = regexp.MustCompile(`^[a-z][a-z0-9]{0,31}$`)
)

// Selector is a single "#id", ".class" or "tag" selector.
type Selector struct {
	Kind SelectorKind
	Name string
}

// ParseSelector parses exactly one of "#name", ".name" or "tag".
func ParseSelector(s string) (Selector, error) {
	var sel Selector
	switch {
	case strings.HasPrefix(s, "#"):
		sel = Selector{SelectID, s[1:]}
	case strings.HasPrefix(s, "."):
		sel = Selector{SelectClass, s[1:]}
	default:
		sel = Selector{SelectTag, s}
	}
	if !sel.Valid() {
		return Selector{}, fmt.Errorf("invalid selector %q: want #id, .class or a lowercase tag name", s)
	}
	return sel, nil
}

// Valid reports whether the kind is known and the name fits its grammar.
func (s Selector) Valid() bool {
	switch s.Kind {
	case SelectID, SelectClass:
		return selectorName.MatchString(s.Name)
	case SelectTag:
		return selectorTag.MatchString(s.Name)
	}
	return false
}

// String returns the source form of the selector.
func (s Selector) String() string {
	switch s.Kind {
	case SelectID:
		return "#" + s.Name
	case SelectClass:
		return "." + s.Name
	}
	return s.Name
}

func (s Selector) MarshalText() ([]byte, error) {
	if !s.Valid() {
		return nil, fmt.Errorf("invalid selector %q", s.String())
	}
	return []byte(s.String()), nil
}

func (s *Selector) UnmarshalText(text []byte) error {
	parsed, err := ParseSelector(string(text))
	if err != nil {
		return err
	}
	*s = parsed
	return nil
}

// Matches reports whether n is an HTML element selected by s.
func (s Selector) Matches(n *html.Node) bool {
	if n == nil || n.Type != html.ElementNode {
		return false
	}
	switch s.Kind {
	case SelectTag:
		return n.Namespace == "" && n.Data == s.Name
	case SelectID:
		for _, a := range n.Attr {
			if a.Namespace == "" && a.Key == "id" && a.Val == s.Name {
				return true
			}
		}
	case SelectClass:
		for _, a := range n.Attr {
			if a.Namespace == "" && a.Key == "class" {
				for _, tok := range strings.FieldsFunc(a.Val, isHTMLSpace) {
					if tok == s.Name {
						return true
					}
				}
			}
		}
	}
	return false
}

func isHTMLSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\f' || r == '\r'
}
