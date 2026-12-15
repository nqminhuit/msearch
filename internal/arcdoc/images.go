package arcdoc

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// ImageFunc maps an image source found in a document to the URL stored in the archive.
// An empty url with a nil error drops the image and records warning. An error aborts the conversion.
type ImageFunc func(src string) (url, warning string, err error)

// pendingImg is a kept img element waiting for its source to be resolved.
type pendingImg struct {
	node *html.Node
	src  string
}

// srcCandidate is one parsed srcset entry; w and x are zero when absent.
type srcCandidate struct {
	url  string
	w, x float64
}

// cleanImg reports whether the img stays. Without a resolver only src decides and images that
// are not relative to the file are dropped; with one, lazy-loading attributes are also considered.
func (c *cleaner) cleanImg(n *html.Node) bool {
	src, hasSrc := attr(n, attrSrc)
	dataSrc, _ := attr(n, attrDataSrc)
	srcset, _ := attr(n, attrSrcset)
	dataSrcset, _ := attr(n, attrDataSrcset)
	kept := n.Attr[:0]
	for _, a := range n.Attr {
		if !lazyImgAttrs[a.Key] {
			kept = append(kept, a)
		}
	}
	n.Attr = kept
	if c.resolve {
		return c.keepResolvable(n, src, dataSrc, srcset, dataSrcset)
	}
	if !hasSrc {
		return false
	}
	switch scheme, remote := urlKind(src); {
	case scheme == schemeData:
		c.warn(warnDataImg)
		return false
	case remote:
		c.warn(warnRemoteImg)
		return false
	case strings.TrimSpace(src) == "":
		return false
	}
	return true
}

// keepResolvable picks the image source for the resolver: a local data-src, src or srcset
// candidate first, then a data: URI. Images with an unarchived remote source warn; images with no source vanish silently.
func (c *cleaner) keepResolvable(n *html.Node, src, dataSrc, srcset, dataSrcset string) bool {
	var remote bool
	var dataURI string
	for _, s := range []string{dataSrc, src} {
		scheme, isRemote := urlKind(s)
		switch {
		case strings.TrimSpace(s) == "":
		case scheme == schemeData:
			if dataURI == "" {
				dataURI = s
			}
		case isRemote:
			remote = true
		default:
			return c.queueImg(n, s)
		}
	}
	for _, set := range []string{srcset, dataSrcset} {
		cands, sawRemote := localCandidates(set)
		remote = remote || sawRemote
		if best, ok := bestCandidate(cands); ok {
			return c.queueImg(n, best)
		}
	}
	// A remote source was seen but not archived: the document is partial even if a data: placeholder stays.
	if remote {
		c.warn(warnRemoteImg)
	}
	if dataURI != "" {
		return c.queueImg(n, dataURI)
	}
	return false
}

func (c *cleaner) queueImg(n *html.Node, src string) bool {
	setAttr(n, attrSrc, src)
	c.imgs = append(c.imgs, pendingImg{node: n, src: src})
	return true
}

func setAttr(n *html.Node, key, val string) {
	for i, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: val})
}

// resolveImages sets each queued img's src from fn or removes the img, recording the warning.
func (c *cleaner) resolveImages(fn ImageFunc) error {
	for _, img := range c.imgs {
		url, warning, err := fn(img.src)
		if err != nil {
			return fmt.Errorf("arcdoc: resolve image: %w", err)
		}
		if warning != "" {
			c.warn(warning)
		}
		if url == "" {
			img.node.Parent.RemoveChild(img.node)
			continue
		}
		setAttr(img.node, attrSrc, url)
	}
	return nil
}

// localCandidates parses a srcset and returns its local candidates, skipping malformed
// entries, plus whether any remote one was seen. data: candidates are ignored.
func localCandidates(set string) (local []srcCandidate, sawRemote bool) {
	for _, cand := range parseSrcset(set) {
		scheme, remote := urlKind(cand.url)
		switch {
		case scheme == schemeData:
		case remote:
			sawRemote = true
		default:
			local = append(local, cand)
		}
	}
	return local, sawRemote
}

// parseSrcset splits a srcset per the HTML candidate-list rules: a URL is a run of
// non-space characters, and a candidate has at most one valid w or x descriptor.
func parseSrcset(set string) []srcCandidate {
	var out []srcCandidate
	i := 0
	for i < len(set) {
		for i < len(set) && (set[i] == ',' || isSrcsetSpace(set[i])) {
			i++
		}
		start := i
		for i < len(set) && !isSrcsetSpace(set[i]) {
			i++
		}
		u := set[start:i]
		if u == "" {
			break
		}
		var descriptors string
		if strings.HasSuffix(u, ",") {
			u = strings.TrimRight(u, ",")
		} else {
			dstart, depth := i, 0
			for ; i < len(set); i++ {
				if set[i] == '(' {
					depth++
				} else if set[i] == ')' && depth > 0 {
					depth--
				} else if set[i] == ',' && depth == 0 {
					break
				}
			}
			descriptors = set[dstart:i]
		}
		if cand, ok := newCandidate(u, descriptors); ok && u != "" {
			out = append(out, cand)
		}
	}
	return out
}

func isSrcsetSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r'
}

var (
	widthDescriptor   = regexp.MustCompile(`^([0-9]+)w$`)
	densityDescriptor = regexp.MustCompile(`^([0-9]*\.?[0-9]+)x$`)
)

func newCandidate(u, descriptors string) (srcCandidate, bool) {
	fields := strings.Fields(descriptors)
	cand := srcCandidate{url: u}
	switch len(fields) {
	case 0:
		return cand, true
	case 1:
		if m := widthDescriptor.FindStringSubmatch(fields[0]); m != nil {
			cand.w, _ = strconv.ParseFloat(m[1], 64)
			return cand, cand.w > 0
		}
		if m := densityDescriptor.FindStringSubmatch(fields[0]); m != nil {
			cand.x, _ = strconv.ParseFloat(m[1], 64)
			return cand, cand.x > 0
		}
	}
	return cand, false
}

// bestCandidate prefers the largest w descriptor, then the largest x (no descriptor counts as 1x); ties keep the first.
func bestCandidate(cands []srcCandidate) (string, bool) {
	if len(cands) == 0 {
		return "", false
	}
	best, bestW := 0, false
	for i, c := range cands {
		w := c.w > 0
		switch {
		case i == 0:
			bestW = w
		case w && !bestW:
			best, bestW = i, true
		case w == bestW && density(c, w) > density(cands[best], bestW):
			best = i
		}
	}
	return cands[best].url, true
}

func density(c srcCandidate, byWidth bool) float64 {
	switch {
	case byWidth:
		return c.w
	case c.x > 0:
		return c.x
	}
	return 1
}
