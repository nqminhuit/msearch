package sources

import (
	"errors"
	"net/url"
	"strings"
	"unicode"
)

// resolveLink treats href as display data. Never honor a document's <base>,
// network-path reference, scheme change, userinfo or alternate authority.
func resolveLink(page *url.URL, href string) (string, error) {
	unsafe := errors.New("unsafe asset URL")
	if href == "" || strings.HasPrefix(href, "//") || hasURLControl(href) || strings.IndexFunc(href, unicode.IsSpace) >= 0 {
		return "", unsafe
	}
	ref, err := url.Parse(href)
	if err != nil || ref.Opaque != "" || ref.User != nil || ref.Path == "" || hasURLControl(ref.Path) || hasURLControl(ref.Fragment) {
		return "", unsafe
	}
	u := page.ResolveReference(ref)
	if u.Scheme != page.Scheme || !strings.EqualFold(u.Host, page.Host) {
		return "", errors.New("asset URL must use the configured .invalid origin")
	}
	u.Host = page.Host
	u.Fragment, u.RawFragment = "", ""
	if u.RawQuery != "" {
		// Drop only the allowlisted tracking keys. Preserve all other pairs as
		// authored, including their escaping, duplicates, and order.
		var keep []string
		for pair := range strings.SplitSeq(u.RawQuery, "&") {
			key, val, _ := strings.Cut(pair, "=")
			key, keyErr := url.QueryUnescape(key)
			val, valErr := url.QueryUnescape(val)
			if keyErr != nil || valErr != nil || hasURLControl(key) || hasURLControl(val) {
				return "", unsafe
			}
			switch strings.ToLower(key) {
			case "utm_source", "utm_medium", "utm_campaign", "utm_id", "utm_term", "utm_content", "gclid", "fbclid":
			default:
				keep = append(keep, pair)
			}
		}
		u.RawQuery = strings.Join(keep, "&")
	}
	return u.String(), nil
}

func hasURLControl(s string) bool {
	return strings.ContainsRune(s, '\\') || strings.IndexFunc(s, unicode.IsControl) >= 0
}
