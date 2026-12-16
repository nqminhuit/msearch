// Package arcread rewrites archived document HTML at read time: links to
// archived documents become local, other links are marked, and only archived
// images remain. It never fetches anything.
package arcread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"

	"golang.org/x/net/html"

	"msearch/internal/archive"
)

const (
	// MaxCandidates caps the document IDs looked up for one document.
	MaxCandidates = 2000

	readerPrefix    = "/archive/doc/"
	classExternal   = "arc-external"
	classUnarchived = "arc-unarchived"
	titleExternal   = "Liên kết ngoài"
	titleUnarchived = "Chưa có trong kho"
	relExternal     = "noopener noreferrer"

	attrHref = "href"
	attrSrc  = "src"
	attrRel  = "rel"
)

var (
	assetSrcPattern = regexp.MustCompile(`^` + regexp.QuoteMeta(archive.AssetURLPrefix) + `[0-9a-f]{64}$`)
	indexNames      = []string{"index.html", "index.htm", "index.md", "README.md"}
	imgKept         = map[string]bool{"alt": true, "width": true, "height": true, "title": true}
	errTokenize     = errors.New("arcread: cannot parse document")
)

// Doc identifies the document being rewritten; links stay within its collection, source and version.
type Doc struct {
	Collection, SourceID, Version, SourceDocumentID, CanonicalURL string
}

// Lookup reports which of the given document IDs are archived.
type Lookup func(ctx context.Context, ids []string) (map[string]bool, error)

type linkKind int

const (
	linkKeep       linkKind = iota // no change
	linkExternal                   // keep href, mark as external
	linkLocal                      // resolve against the archive
	linkUnarchived                 // drop href
)

type link struct {
	kind       linkKind
	href       string   // external target
	candidates []string // document IDs, in preference order
	fragment   string   // unescaped fragment for local links
}

// Rewrite returns content with links and images rewritten; see the package comment.
// Comments and the doctype are dropped. A tokenizer or lookup error is returned.
func Rewrite(ctx context.Context, content []byte, doc Doc, exists Lookup) ([]byte, error) {
	found, err := lookupLinks(ctx, content, doc, exists)
	if err != nil {
		return nil, err
	}
	z := html.NewTokenizer(bytes.NewReader(content))
	var out bytes.Buffer
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if err := z.Err(); err != io.EOF {
				return nil, fmt.Errorf("%w: %w", errTokenize, err)
			}
			return out.Bytes(), nil
		}
		if tt == html.CommentToken || tt == html.DoctypeToken {
			continue
		}
		t := z.Token()
		if tt == html.StartTagToken || tt == html.SelfClosingTagToken {
			switch t.Data {
			case "a":
				t = rewriteAnchor(t, doc, found)
			case "img":
				var keep bool
				if t, keep = rewriteImage(t); !keep {
					continue
				}
			}
		}
		out.WriteString(t.String())
	}
}

// lookupLinks collects candidate IDs from every anchor and resolves them with one lookup.
func lookupLinks(ctx context.Context, content []byte, doc Doc, exists Lookup) (map[string]bool, error) {
	var ids []string
	seen := map[string]bool{}
	z := html.NewTokenizer(bytes.NewReader(content))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if err := z.Err(); err != io.EOF {
				return nil, fmt.Errorf("%w: %w", errTokenize, err)
			}
			break
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		t := z.Token()
		if t.Data != "a" {
			continue
		}
		href, ok := attr(t, attrHref)
		if !ok {
			continue
		}
		for _, id := range classify(href, doc).candidates {
			if !seen[id] && len(ids) < MaxCandidates {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return map[string]bool{}, nil
	}
	found, err := exists(ctx, ids)
	if err != nil {
		return nil, err
	}
	return found, nil
}

// classify decides what an href becomes. It is pure so both passes agree.
func classify(raw string, doc Doc) link {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "#") {
		return link{kind: linkKeep}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return link{kind: linkUnarchived}
	}
	switch strings.ToLower(u.Scheme) {
	case "":
	case "http", "https", "mailto":
		return link{kind: linkExternal, href: raw}
	default:
		return link{kind: linkUnarchived}
	}
	if u.Host != "" {
		return link{kind: linkUnarchived}
	}
	if doc.SourceDocumentID == "" {
		return classifyRemote(u, doc.CanonicalURL)
	}
	return classifyLocal(u, doc)
}

// classifyRemote resolves a relative link against the canonical URL of a fetched document.
func classifyRemote(u *url.URL, canonical string) link {
	base, err := url.Parse(canonical)
	if canonical == "" || err != nil || (base.Scheme != "http" && base.Scheme != "https") {
		return link{kind: linkUnarchived}
	}
	return link{kind: linkExternal, href: base.ResolveReference(u).String()}
}

func classifyLocal(u *url.URL, doc Doc) link {
	p := u.Path
	dirLike := strings.HasSuffix(p, "/")
	var key string
	if p == "" {
		// A query-only link refers to the current document.
		key = path.Clean(doc.SourceDocumentID)
	} else if strings.HasPrefix(p, "/") {
		key = path.Clean(strings.TrimPrefix(p, "/"))
	} else {
		key = path.Clean(path.Join(path.Dir(doc.SourceDocumentID), p))
	}
	if key == ".." || strings.HasPrefix(key, "../") {
		return link{kind: linkUnarchived}
	}
	keys := []string{key}
	if dirLike || key == "." {
		keys = keys[:0]
		for _, name := range indexNames {
			if key == "." {
				keys = append(keys, name)
			} else {
				keys = append(keys, key+"/"+name)
			}
		}
	}
	l := link{kind: linkLocal}
	for _, k := range keys {
		l.candidates = append(l.candidates, archive.DocumentID(doc.Collection, doc.SourceID, doc.Version, k))
	}
	if f, err := url.PathUnescape(u.EscapedFragment()); err == nil {
		l.fragment = f
	}
	return l
}

func rewriteAnchor(t html.Token, doc Doc, found map[string]bool) html.Token {
	href, ok := attr(t, attrHref)
	if !ok {
		return t
	}
	l := classify(href, doc)
	switch l.kind {
	case linkKeep:
		return t
	case linkExternal:
		return markAnchor(t, classExternal, titleExternal, l.href, false)
	case linkLocal:
		for _, id := range l.candidates {
			if found[id] {
				target := readerPrefix + id
				if l.fragment != "" {
					target += "#" + (&url.URL{Fragment: l.fragment}).EscapedFragment()
				}
				return markAnchor(t, "", "", target, true)
			}
		}
	}
	return markAnchor(t, classUnarchived, titleUnarchived, "", false)
}

// markAnchor drops source target/rel, then applies the class, title and href; an empty href removes it.
func markAnchor(t html.Token, class, title, href string, local bool) html.Token {
	var attrs []html.Attribute
	var oldClass string
	hasTitle := false
	for _, a := range t.Attr {
		switch a.Key {
		case attrHref, "target", attrRel:
		case "class":
			oldClass = a.Val
		default:
			hasTitle = hasTitle || a.Key == "title"
			attrs = append(attrs, a)
		}
	}
	if class != "" {
		oldClass = strings.TrimSpace(oldClass + " " + class)
	}
	if oldClass != "" {
		attrs = append(attrs, html.Attribute{Key: "class", Val: oldClass})
	}
	if title != "" {
		if class == classUnarchived || !hasTitle {
			attrs = setAttr(attrs, "title", title)
		}
	}
	if href != "" {
		attrs = append(attrs, html.Attribute{Key: attrHref, Val: href})
		if !local {
			attrs = append(attrs, html.Attribute{Key: attrRel, Val: relExternal})
		}
	}
	t.Attr = attrs
	return t
}

func setAttr(attrs []html.Attribute, key, val string) []html.Attribute {
	for i := range attrs {
		if attrs[i].Key == key {
			attrs[i].Val = val
			return attrs
		}
	}
	return append(attrs, html.Attribute{Key: key, Val: val})
}

// rewriteImage keeps only images served from the archive's asset route.
func rewriteImage(t html.Token) (html.Token, bool) {
	src, _ := attr(t, attrSrc)
	if !assetSrcPattern.MatchString(strings.TrimSpace(src)) {
		return t, false
	}
	attrs := []html.Attribute{{Key: attrSrc, Val: strings.TrimSpace(src)}}
	for _, a := range t.Attr {
		if imgKept[a.Key] {
			attrs = append(attrs, a)
		}
	}
	t.Attr = append(attrs, html.Attribute{Key: "loading", Val: "lazy"})
	return t, true
}

func attr(t html.Token, key string) (string, bool) {
	for _, a := range t.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}
