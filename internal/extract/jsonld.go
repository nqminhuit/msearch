package extract

import (
	"encoding/json"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

const (
	jsonLDType        = "application/ld+json"
	musicComposition  = "MusicComposition"
	lyricVerseDivider = "---"
)

type assetCandidate struct{ url, label string }

// findMusicComposition returns the first MusicComposition node of any ld+json script, or nil.
func findMusicComposition(doc *html.Node) map[string]any {
	var found map[string]any
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil {
			return
		}
		if n.Type == html.ElementNode && n.Namespace == "" && n.Data == "script" {
			if t, _ := attr(n, "type"); strings.EqualFold(strings.TrimSpace(t), jsonLDType) {
				found = compositionIn(scriptText(n))
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return found
}

func scriptText(n *html.Node) string {
	var sb strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			sb.WriteString(c.Data)
		}
	}
	return sb.String()
}

// compositionIn decodes one JSON-LD block; an invalid block yields nil.
func compositionIn(src string) map[string]any {
	var v any
	if err := json.Unmarshal([]byte(src), &v); err != nil {
		return nil
	}
	var nodes []any
	switch t := v.(type) {
	case map[string]any:
		nodes = append(nodes, t)
		if g, ok := t["@graph"].([]any); ok {
			nodes = append(nodes, g...)
		}
	case []any:
		nodes = t
	}
	for _, n := range nodes {
		if m, ok := n.(map[string]any); ok && hasType(m["@type"], musicComposition) {
			return m
		}
	}
	return nil
}

func hasType(v any, want string) bool {
	switch t := v.(type) {
	case string:
		return t == want
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

// compositionText returns "composers\n\nlyrics", or "" when the lyrics are missing or blank.
func compositionText(comp map[string]any) string {
	if comp == nil {
		return ""
	}
	lyrics := normalizeLyrics(nestedString(comp["lyrics"], "text"))
	if lyrics == "" {
		return ""
	}
	var names []string
	for _, c := range asList(comp["composer"]) {
		if n := strings.TrimSpace(nestedString(c, "name")); n != "" {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return lyrics
	}
	return strings.Join(names, ", ") + "\n\n" + lyrics
}

// normalizeLyrics trims lines, turns "---" lines into paragraph breaks and collapses blank runs.
func normalizeLyrics(raw string) string {
	var paras []string
	var cur []string
	flush := func() {
		if len(cur) > 0 {
			paras = append(paras, strings.Join(cur, "\n"))
			cur = nil
		}
	}
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n") {
		line = strings.TrimFunc(line, unicode.IsSpace)
		if line == "" || line == lyricVerseDivider {
			flush()
			continue
		}
		cur = append(cur, line)
	}
	flush()
	return strings.Join(paras, "\n\n")
}

// jsonLDAssetCandidates lists hasPart entries, then the image, as URL and label pairs.
func jsonLDAssetCandidates(comp map[string]any) []assetCandidate {
	if comp == nil {
		return nil
	}
	var out []assetCandidate
	for _, p := range asList(comp["hasPart"]) {
		if u := nestedString(p, "url"); u != "" {
			out = append(out, assetCandidate{u, nestedString(p, "name")})
		}
	}
	img := comp["image"]
	u, _ := img.(string)
	if u == "" {
		if u = nestedString(img, "url"); u == "" {
			u = nestedString(img, "contentUrl")
		}
	}
	if u != "" {
		out = append(out, assetCandidate{u, nestedString(img, "name")})
	}
	return out
}

// asList wraps a single JSON value as a one-element list.
func asList(v any) []any {
	switch t := v.(type) {
	case nil:
		return nil
	case []any:
		return t
	}
	return []any{v}
}

// nestedString reads obj[key] when v is an object, else "" ; non-strings give "".
func nestedString(v any, key string) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	s, _ := m[key].(string)
	return s
}
