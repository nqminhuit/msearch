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

// maxPathSteps bounds the length of a SelectorPath.
const maxPathSteps = 4

// SelectorPath is a descendant chain of selectors such as "h1 strong".
type SelectorPath []Selector

// ParseSelectorPath parses 1 to maxPathSteps selectors separated by single spaces.
func ParseSelectorPath(s string) (SelectorPath, error) {
	bad := fmt.Errorf("invalid title selector %q: want 1 to %d #id, .class or tag selectors separated by single spaces", s, maxPathSteps)
	parts := strings.Split(s, " ")
	if len(parts) > maxPathSteps {
		return nil, bad
	}
	path := make(SelectorPath, 0, len(parts))
	for _, part := range parts {
		sel, err := ParseSelector(part)
		if err != nil {
			return nil, bad
		}
		path = append(path, sel)
	}
	return path, nil
}

// Valid reports whether the path has 1 to maxPathSteps valid steps.
func (p SelectorPath) Valid() bool {
	if len(p) == 0 || len(p) > maxPathSteps {
		return false
	}
	for _, s := range p {
		if !s.Valid() {
			return false
		}
	}
	return true
}

// String returns the source form of the path.
func (p SelectorPath) String() string {
	parts := make([]string, len(p))
	for i, s := range p {
		parts[i] = s.String()
	}
	return strings.Join(parts, " ")
}

func (p SelectorPath) MarshalText() ([]byte, error) {
	if !p.Valid() {
		return nil, fmt.Errorf("invalid title selector %q", p.String())
	}
	return []byte(p.String()), nil
}

func (p *SelectorPath) UnmarshalText(text []byte) error {
	parsed, err := ParseSelectorPath(string(text))
	if err != nil {
		return err
	}
	*p = parsed
	return nil
}

// Matches reports whether n matches the last step and its ancestors match the
// earlier steps in order (descendant combinator).
func (p SelectorPath) Matches(n *html.Node) bool {
	if n == nil || !p.Valid() || !p[len(p)-1].Matches(n) {
		return false
	}
	step := len(p) - 2
	for a := n.Parent; step >= 0 && a != nil; a = a.Parent {
		if p[step].Matches(a) {
			step--
		}
	}
	return step < 0
}
