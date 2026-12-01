package robots

import (
	"slices"
	"sort"
	"strings"
)

// A wildcard pattern is split into fixed octet sequences. Anchored comparisons
// cost at most the size of the rules; unanchored searches share this budget per
// evaluation to bound work even for a file packed with wildcards.
const maxMatchScan = 2 << 20

type rule struct {
	prefix, suffix  []uint16
	search          []segment
	specificity     int
	allow, anchored bool
	wildcard        bool
}

type segment struct {
	octets  []uint16
	failure []int // Knuth–Morris–Pratt failure table
}

func sortRules(rules []rule) {
	sort.Slice(rules, func(i, j int) bool {
		a, b := rules[i], rules[j]
		if a.specificity != b.specificity {
			return a.specificity > b.specificity
		}
		return a.allow && !b.allow
	})
}

func compileRule(value string, allow bool) (rule, bool) {
	octets, specificity, ok := normalize(value)
	if !ok || len(octets) == 0 || octets[0] != '/' {
		return rule{}, false
	}
	r := rule{allow: allow, specificity: specificity, anchored: octets[len(octets)-1] == '$'}
	if r.anchored {
		octets = octets[:len(octets)-1]
	}
	first := slices.Index(octets, '*')
	if first == -1 {
		r.prefix = octets
		return r, true
	}
	r.prefix, r.wildcard = octets[:first], true
	for rest := octets[first+1:]; len(rest) != 0; {
		next := slices.Index(rest, '*')
		if next != -1 {
			if next != 0 {
				r.search = append(r.search, newSegment(rest[:next]))
			}
			rest = rest[next+1:]
			continue
		}
		if r.anchored {
			r.suffix = rest
		} else {
			r.search = append(r.search, newSegment(rest))
		}
		break
	}
	return r, true
}

func newSegment(octets []uint16) segment {
	if len(octets) == 1 {
		return segment{octets: octets}
	}
	failure := make([]int, len(octets))
	for i, k := 1, 0; i < len(octets); i++ {
		for k > 0 && octets[i] != octets[k] {
			k = failure[k-1]
		}
		if octets[i] == octets[k] {
			k++
		}
		failure[i] = k
	}
	return segment{octets, failure}
}

func (r rule) matches(target []uint16, budget *int) (matched, complete bool) {
	if len(target) < len(r.prefix)+len(r.suffix) || !slices.Equal(r.prefix, target[:len(r.prefix)]) {
		return false, true
	}
	if !r.wildcard {
		return !r.anchored || len(r.prefix) == len(target), true
	}
	suffixStart := len(target) - len(r.suffix)
	if !slices.Equal(r.suffix, target[suffixStart:]) {
		return false, true
	}
	// Reserve any anchored suffix, then match the leftmost occurrence of
	// each interior segment. Later matches cannot give later segments more
	// room. Each text octet is visited at most once across these searches.
	rest := target[len(r.prefix):suffixStart]
	for _, s := range r.search {
		end, complete := s.find(rest, budget)
		if !complete || end == 0 {
			return false, complete
		}
		rest = rest[end:]
	}
	return true, true
}

// find returns the position after the first match, or zero if absent. KMP
// amortizes the fallback loop to linear time in the number of octets visited.
func (s segment) find(text []uint16, budget *int) (end int, complete bool) {
	if len(text) < len(s.octets) {
		return 0, true
	}
	k := 0
	for i, b := range text {
		if *budget == 0 {
			return 0, false
		}
		*budget -= 1
		for k > 0 && b != s.octets[k] {
			k = s.failure[k-1]
		}
		if b == s.octets[k] {
			k++
			if k == len(s.octets) {
				return i + 1, true
			}
		}
	}
	return 0, true
}

// ASCII unreserved octets are decoded; encoded reserved octets stay distinct
// from their literal forms (e.g. '/' != '%2F'). Non-ASCII is compared in its
// percent-encoded UTF-8 form. A percent triplet is indivisible, so wildcards
// cannot slip into the middle of an escape. Specificity counts octets of the
// normalized spelling, including wildcard and end-marker bytes in a rule.
func normalize(s string) (octets []uint16, size int, ok bool) {
	octets = make([]uint16, 0, len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == '%' {
			if len(s)-i < 3 {
				return nil, 0, false
			}
			a, hi := unhex(s[i+1])
			z, lo := unhex(s[i+2])
			if !hi || !lo {
				return nil, 0, false
			}
			b = a<<4 | z
			i += 2
			if !unreserved(b) {
				octets = append(octets, 0x100+uint16(b))
				size += 3
				continue
			}
		} else if b <= ' ' || b == 0x7f || b == '#' {
			return nil, 0, false
		}
		if unreserved(b) || strings.IndexByte(":/?[]@!$&'()*+,;=", b) != -1 {
			octets = append(octets, uint16(b))
			size++
		} else {
			octets = append(octets, 0x100+uint16(b))
			size += 3
		}
	}
	return octets, size, true
}

func unreserved(b byte) bool {
	return letter(b) || digit(b) || b == '-' || b == '.' || b == '_' || b == '~'
}

func unhex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	}
	return 0, false
}
