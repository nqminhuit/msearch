// Package config loads source configuration: synthetic fixture sources for
// offline tests and web sources described by origin, seeds, patterns and selectors.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

const SyntheticSourceID = "synthetic"

// Asset types and the Google Drive origin that drive rules rewrite to.
const (
	AssetTypePDF   = "pdf"
	AssetTypeImage = "image"
	// AssetTagJSONLD takes asset URLs from the page's JSON-LD instead of an HTML tag.
	AssetTagJSONLD = "json-ld"
	DriveOrigin    = "https://drive.google.com"
)

// AssetRule selects PDF or image sheet links from a page.
type AssetRule struct {
	Type   string // AssetTypePDF or AssetTypeImage
	Tag    string // a, img, iframe or json-ld (needs Source.JSONLD)
	Within []SelectorPath
	URL    *regexp.Regexp
	Drive  bool // rewrite a Drive file link to a direct download
}

type LyricMode string

const (
	LyricModeSynthetic    LyricMode = "synthetic"
	LyricModeMetadataOnly LyricMode = "metadata-only"
	LyricModeText         LyricMode = "text"
)

// Valid reports whether m is an explicitly supported source mode.
func (m LyricMode) Valid() bool {
	return m == LyricModeSynthetic || m == LyricModeMetadataOnly || m == LyricModeText
}

// AllowsMode reports whether a source with this ID may use the given lyric mode.
func AllowsMode(id string, mode LyricMode) bool {
	if id == SyntheticSourceID {
		return mode == LyricModeSynthetic || mode == LyricModeMetadataOnly
	}
	return webIDPattern.MatchString(id) && (mode == LyricModeMetadataOnly || mode == LyricModeText)
}

// ValidSourceOrigin reports whether origin is a legal origin for the source ID.
func ValidSourceOrigin(id, origin string) bool {
	if id == SyntheticSourceID {
		return isSyntheticOrigin(origin)
	}
	if !webIDPattern.MatchString(id) {
		return false
	}
	_, ok := webHost(origin)
	return ok
}

type Config struct {
	Sources []Source `json:"sources"`
}

// Source is either the synthetic fixture source or a web source.
type Source struct {
	ID        string    `json:"id"`
	Origin    string    `json:"origin"`
	LyricMode LyricMode `json:"lyric_mode"`

	UserAgent string      `json:"user_agent,omitempty"`
	Seeds     []string    `json:"seeds,omitempty"`
	Sitemaps  SitemapMode `json:"sitemaps,omitempty"`
	// SitemapURLs are sitemap, sitemap-index or feed URLs fetched as XML
	// discovery, in addition to robots hints.
	SitemapURLs []string `json:"sitemap_urls,omitempty"`
	// Pages selects indexable pages; Follow selects listing pages whose links
	// are followed (nil Follow follows none). Config only compiles them; the
	// discovery stage matches each with an unanchored MatchString against a
	// same-origin link's RequestURI (escaped path plus "?query" when present,
	// no scheme or host, fragments and tracking parameters stripped), for
	// example "/theloai/thanh-ca?p=2". Patterns should anchor themselves.
	Follow *regexp.Regexp `json:"follow,omitempty"`
	Pages  *regexp.Regexp `json:"pages,omitempty"`
	// Skip drops matching links: neither a page nor a listing.
	Skip *regexp.Regexp `json:"skip,omitempty"`
	// MaxPages caps the hymn URLs kept in state; 0 means no cap.
	MaxPages int        `json:"max_pages,omitempty"`
	Content  []Selector `json:"content,omitempty"`
	Exclude  []Selector `json:"exclude,omitempty"`
	// Title rules are tried in order before the default h1/<title>.
	Title []SelectorPath `json:"title,omitempty"`
	// Assets select sheet links per hymn page; AssetHosts are the extra HTTPS
	// origins those links may point to.
	Assets     []AssetRule `json:"assets,omitempty"`
	AssetHosts []string    `json:"asset_hosts,omitempty"`
	// JSONLD reads lyrics and asset links from the page's JSON-LD MusicComposition.
	JSONLD bool `json:"json_ld,omitempty"`
	// StreamedSegments reads hidden streaming-SSR segments `<div hidden id="S:n">` as visible.
	StreamedSegments bool `json:"streamed_segments,omitempty"`
}

type assetRuleJSON struct {
	Type   string   `json:"type"`
	Tag    string   `json:"tag"`
	Within []string `json:"within,omitempty"`
	URL    string   `json:"url"`
	Drive  bool     `json:"drive,omitempty"`
}

func (r AssetRule) MarshalJSON() ([]byte, error) {
	out := assetRuleJSON{Type: r.Type, Tag: r.Tag, Drive: r.Drive}
	for _, w := range r.Within {
		out.Within = append(out.Within, w.String())
	}
	if r.URL != nil {
		out.URL = r.URL.String()
	}
	return json.Marshal(out)
}

// SitemapMode says where a web source finds sitemaps.
type SitemapMode string

const SitemapsRobots SitemapMode = "robots"

const (
	maxSeeds        = 64
	maxSelectors    = 32
	maxPatternBytes = 512
	maxUserAgent    = 512
	// MaxAssetRules caps the asset rules of a source; MaxAssetHosts its asset hosts.
	MaxAssetRules = 8
	MaxAssetHosts = 8
	// MaxMaxPages is the largest allowed max_pages.
	MaxMaxPages = 1000000
)

var (
	webIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	digitsOnly   = regexp.MustCompile(`^[0-9]+$`)
)

// Validate enforces the source rules for both JSON-loaded and programmatically
// supplied sources. Synthetic origins are never fetch targets.
func (src Source) Validate() error {
	if src.ID == SyntheticSourceID {
		return src.validateSynthetic()
	}
	return src.validateWeb()
}

func (src Source) validateSynthetic() error {
	if !isSyntheticOrigin(src.Origin) {
		return errors.New("origin must be https:// followed by a lowercase DNS name under .invalid, with no port or other URL parts")
	}
	if !AllowsMode(src.ID, src.LyricMode) {
		return errors.New(`lyric_mode must be "synthetic" or "metadata-only"`)
	}
	if src.UserAgent != "" || len(src.Seeds) > 0 || src.Sitemaps != "" || len(src.SitemapURLs) > 0 || src.Follow != nil ||
		src.Pages != nil || src.Skip != nil || src.MaxPages != 0 || len(src.Content) > 0 || len(src.Exclude) > 0 || len(src.Title) > 0 ||
		len(src.Assets) > 0 || len(src.AssetHosts) > 0 {
		return errors.New("synthetic source must not set user_agent, seeds, sitemaps, sitemap_urls, follow, pages, skip, max_pages, content, exclude, title, assets or asset_hosts")
	}
	return nil
}

func (src Source) validateWeb() error {
	if !webIDPattern.MatchString(src.ID) {
		return errors.New("id must match ^[a-z][a-z0-9-]{0,31}$")
	}
	host, ok := webHost(src.Origin)
	if !ok {
		return errors.New("origin must be https:// followed by a lowercase DNS name with at least two labels, with no port or other URL parts")
	}
	if !AllowsMode(src.ID, src.LyricMode) {
		return errors.New(`lyric_mode must be "metadata-only" or "text"`)
	}
	if err := validCrawlScope(host, src.UserAgent, src.Seeds, src.Sitemaps, src.SitemapURLs, src.Pages, src.Follow, src.Skip); err != nil {
		return err
	}
	if src.MaxPages < 0 || src.MaxPages > MaxMaxPages {
		return fmt.Errorf("max_pages must be 1 to %d", MaxMaxPages)
	}
	for name, list := range map[string][]Selector{"content": src.Content, "exclude": src.Exclude} {
		if err := validSelectors(name, list); err != nil {
			return err
		}
	}
	if err := validTitle(src.Title); err != nil {
		return err
	}
	return src.validateAssets()
}

// validCrawlScope checks the discovery fields shared by hymn and archive web sources.
func validCrawlScope(host, userAgent string, seedURLs []string, sitemapMode SitemapMode, sitemapURLList []string, pagesRE, followRE, skipRE *regexp.Regexp) error {
	if err := validUserAgent(userAgent); err != nil {
		return err
	}
	if err := validURLs("seeds", seedURLs, host); err != nil {
		return err
	}
	if err := validURLs("sitemap_urls", sitemapURLList, host); err != nil {
		return err
	}
	seeds := map[string]bool{}
	for _, seed := range seedURLs {
		seeds[seed] = true
	}
	for _, u := range sitemapURLList {
		if seeds[u] {
			return fmt.Errorf("%q is in both seeds and sitemap_urls", u)
		}
	}
	if sitemapMode != "" && sitemapMode != SitemapsRobots {
		return errors.New(`sitemaps must be "" or "robots"`)
	}
	if len(seedURLs) == 0 && sitemapMode == "" && len(sitemapURLList) == 0 {
		return errors.New("seeds, sitemaps or sitemap_urls is required")
	}
	if pagesRE == nil {
		return errors.New("pages is required")
	}
	for name, re := range map[string]*regexp.Regexp{"pages": pagesRE, "follow": followRE, "skip": skipRE} {
		if re != nil && (re.String() == "" || len(re.String()) > maxPatternBytes) {
			return fmt.Errorf("%s must be 1 to %d bytes", name, maxPatternBytes)
		}
	}
	return nil
}

func (src Source) validateAssets() error {
	if src.JSONLD && src.LyricMode != LyricModeText {
		return errors.New(`json_ld requires lyric_mode "text"`)
	}
	if len(src.Assets) > 0 && src.LyricMode != LyricModeText {
		return errors.New(`assets require lyric_mode "text"`)
	}
	if len(src.Assets) > MaxAssetRules {
		return fmt.Errorf("assets has more than %d rules", MaxAssetRules)
	}
	hosts, err := validAssetHosts(src.AssetHosts, src.Origin)
	if err != nil {
		return err
	}
	for i, r := range src.Assets {
		if err := r.validate(hosts[DriveOrigin], src.JSONLD); err != nil {
			return fmt.Errorf("assets[%d]: %w", i, err)
		}
	}
	return nil
}

func (r AssetRule) validate(driveAllowed, jsonLD bool) error {
	if r.Type != AssetTypePDF && r.Type != AssetTypeImage {
		return fmt.Errorf("type must be %q or %q", AssetTypePDF, AssetTypeImage)
	}
	if r.Tag != "a" && r.Tag != "img" && r.Tag != "iframe" && r.Tag != AssetTagJSONLD {
		return errors.New(`tag must be "a", "img", "iframe" or "json-ld"`)
	}
	if r.Tag == AssetTagJSONLD && (!jsonLD || len(r.Within) > 0) {
		return errors.New(`tag "json-ld" requires json_ld: true and no within`)
	}
	if r.URL == nil || r.URL.String() == "" || len(r.URL.String()) > maxPatternBytes {
		return fmt.Errorf("url must be 1 to %d bytes", maxPatternBytes)
	}
	if len(r.Within) > maxSelectors {
		return fmt.Errorf("within has more than %d selectors", maxSelectors)
	}
	for _, p := range r.Within {
		if !p.Valid() {
			return errors.New("within has an invalid selector")
		}
	}
	if r.Drive && (r.Type != AssetTypePDF || !driveAllowed) {
		return fmt.Errorf("drive requires type %q and %s in asset_hosts", AssetTypePDF, DriveOrigin)
	}
	return nil
}

func validAssetHosts(list []string, origin string) (map[string]bool, error) {
	if len(list) > MaxAssetHosts {
		return nil, fmt.Errorf("asset_hosts has more than %d entries", MaxAssetHosts)
	}
	hosts := map[string]bool{}
	for _, h := range list {
		if !ValidAssetHost(h) || h == origin || hosts[h] {
			return nil, fmt.Errorf("asset_hosts entry %q must be a unique https://host[:port] origin other than the source origin", h)
		}
		hosts[h] = true
	}
	return hosts, nil
}

// ValidAssetHost reports whether h is an https://host[:port] origin with no path, query, fragment or credentials.
func ValidAssetHost(h string) bool {
	u, err := url.Parse(h)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" ||
		u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.ForceQuery {
		return false
	}
	return h == "https://"+u.Host && h == strings.ToLower(h) && !strings.ContainsAny(h, " \\") &&
		!strings.ContainsFunc(h, unicode.IsControl)
}

func validTitle(list []SelectorPath) error {
	if len(list) > maxSelectors {
		return fmt.Errorf("title has more than %d selectors", maxSelectors)
	}
	seen := map[string]bool{}
	for _, p := range list {
		if !p.Valid() {
			return errors.New("title has an invalid selector")
		}
		if seen[p.String()] {
			return fmt.Errorf("title repeats selector %q", p.String())
		}
		seen[p.String()] = true
	}
	return nil
}

func validSelectors(name string, list []Selector) error {
	if len(list) > maxSelectors {
		return fmt.Errorf("%s has more than %d selectors", name, maxSelectors)
	}
	seen := map[Selector]bool{}
	for _, s := range list {
		if !s.Valid() {
			return fmt.Errorf("%s has an invalid selector", name)
		}
		if seen[s] {
			return fmt.Errorf("%s repeats selector %q", name, s.String())
		}
		seen[s] = true
	}
	return nil
}

// webHost returns the host of a canonical https origin naming a public-looking
// lowercase DNS name.
func webHost(origin string) (string, bool) {
	host, ok := strings.CutPrefix(origin, "https://")
	if !ok || len(host) > 253 || strings.HasSuffix(host, ".invalid") {
		return "", false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return "", false
	}
	for _, label := range labels {
		if !dnsLabel.MatchString(label) {
			return "", false
		}
	}
	if digitsOnly.MatchString(labels[len(labels)-1]) {
		return "", false
	}
	return host, true
}

func validUserAgent(ua string) error {
	if ua == "" {
		return errors.New("user_agent is required")
	}
	if len(ua) > maxUserAgent || ua != strings.TrimSpace(ua) {
		return fmt.Errorf("user_agent must be at most %d bytes with no leading or trailing space", maxUserAgent)
	}
	for i := 0; i < len(ua); i++ {
		if ua[i] < 0x20 || ua[i] > 0x7e {
			return errors.New("user_agent must be printable ASCII")
		}
	}
	token, _, _ := strings.Cut(ua, "/")
	token, _, _ = strings.Cut(token, " ")
	if token == "" {
		return errors.New("user_agent product token is empty")
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-' || c == '_') {
			return errors.New("user_agent product token must be ASCII letters, - or _")
		}
	}
	return nil
}

func validURLs(name string, urls []string, host string) error {
	if len(urls) > maxSeeds {
		return fmt.Errorf("%s has more than %d entries", name, maxSeeds)
	}
	seen := map[string]bool{}
	for _, raw := range urls {
		if seen[raw] {
			return fmt.Errorf("%s repeats %q", name, raw)
		}
		seen[raw] = true
		u, err := url.Parse(raw)
		if err != nil || u.String() != raw || u.Scheme != "https" || u.Host != host ||
			u.User != nil || u.Fragment != "" || u.Port() != "" || !strings.HasPrefix(u.Path, "/") ||
			strings.ContainsAny(raw, " \\") || strings.ContainsFunc(raw, unicode.IsControl) {
			return fmt.Errorf("%s %q must be a canonical https URL on the origin host", strings.TrimSuffix(name, "s"), raw)
		}
	}
	return nil
}

// Load reads a JSON configuration with one or more sources.
func Load(r io.Reader) (Config, error) {
	dec := json.NewDecoder(r)
	var rawSources []json.RawMessage
	if err := decodeObject(dec, map[string]any{"sources": &rawSources}); err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return Config{}, fmt.Errorf("config: trailing data: %w", err)
		}
		return Config{}, errors.New("config: trailing data")
	}
	if len(rawSources) == 0 {
		return Config{}, errors.New("config: sources must be a non-empty array")
	}

	cfg := Config{Sources: make([]Source, 0, len(rawSources))}
	ids, origins := map[string]bool{}, map[string]bool{}
	for i, raw := range rawSources {
		src, err := decodeSource(raw)
		if err == nil {
			err = src.Validate()
		}
		if err == nil && ids[src.ID] {
			err = fmt.Errorf("duplicate id %q", src.ID)
		}
		if err == nil && origins[src.Origin] {
			err = fmt.Errorf("duplicate origin %q", src.Origin)
		}
		if err != nil {
			return Config{}, fmt.Errorf("config: sources[%d]: %w", i, err)
		}
		ids[src.ID], origins[src.Origin] = true, true
		cfg.Sources = append(cfg.Sources, src)
	}
	return cfg, nil
}

func decodeSource(raw json.RawMessage) (Source, error) {
	var src Source
	var userAgent, sitemaps, follow, pages, skip *string
	var maxPages *int
	var seeds, sitemapURLs, content, exclude, title, assetHosts *[]string
	var assets *[]json.RawMessage
	err := decodeObject(json.NewDecoder(bytes.NewReader(raw)), map[string]any{
		"id":                &src.ID,
		"origin":            &src.Origin,
		"lyric_mode":        &src.LyricMode,
		"user_agent":        &userAgent,
		"seeds":             &seeds,
		"sitemaps":          &sitemaps,
		"sitemap_urls":      &sitemapURLs,
		"follow":            &follow,
		"pages":             &pages,
		"skip":              &skip,
		"max_pages":         &maxPages,
		"content":           &content,
		"exclude":           &exclude,
		"title":             &title,
		"assets":            &assets,
		"asset_hosts":       &assetHosts,
		"json_ld":           &src.JSONLD,
		"streamed_segments": &src.StreamedSegments,
	})
	if err != nil {
		return Source{}, err
	}
	if _, err := scanPresent(raw, "user_agent", "seeds", "sitemaps", "sitemap_urls", "follow", "pages", "skip", "max_pages", "content", "exclude", "title", "assets", "asset_hosts"); err != nil {
		return Source{}, err
	}
	if maxPages != nil && *maxPages == 0 {
		return Source{}, fmt.Errorf("max_pages must be 1 to %d", MaxMaxPages)
	}
	if userAgent != nil {
		src.UserAgent = *userAgent
	}
	if sitemaps != nil {
		src.Sitemaps = SitemapMode(*sitemaps)
	}
	if seeds != nil {
		src.Seeds = *seeds
	}
	if sitemapURLs != nil {
		src.SitemapURLs = *sitemapURLs
	}
	for _, p := range []struct {
		name string
		in   *string
		out  **regexp.Regexp
	}{{"follow", follow, &src.Follow}, {"pages", pages, &src.Pages}, {"skip", skip, &src.Skip}} {
		if err := compilePattern(p.name, p.in, p.out); err != nil {
			return Source{}, err
		}
	}
	if maxPages != nil {
		src.MaxPages = *maxPages
	}
	if src.Content, err = parseSelectors("content", content); err != nil {
		return Source{}, err
	}
	if src.Exclude, err = parseSelectors("exclude", exclude); err != nil {
		return Source{}, err
	}
	if src.Title, err = parseTitleSelectors(title); err != nil {
		return Source{}, err
	}
	if assetHosts != nil {
		src.AssetHosts = *assetHosts
	}
	if assets != nil {
		for i, raw := range *assets {
			rule, err := decodeAssetRule(raw)
			if err != nil {
				return Source{}, fmt.Errorf("field %q[%d]: %w", "assets", i, err)
			}
			src.Assets = append(src.Assets, rule)
		}
	}
	return src, nil
}

// scanPresent returns the raw object's fields and rejects an explicit null in
// any of nullChecked: a decoded pointer stays nil for both absent and null.
func scanPresent(raw json.RawMessage, nullChecked ...string) (map[string]json.RawMessage, error) {
	var present map[string]json.RawMessage
	if err := json.Unmarshal(raw, &present); err != nil {
		return nil, err
	}
	for _, name := range nullChecked {
		if v, ok := present[name]; ok && bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return nil, fmt.Errorf("field %q must not be null", name)
		}
	}
	return present, nil
}

func compilePattern(name string, in *string, out **regexp.Regexp) error {
	if in == nil {
		return nil
	}
	re, err := regexp.Compile(*in)
	if err != nil {
		return fmt.Errorf("field %q: %w", name, err)
	}
	*out = re
	return nil
}

func parseSelectors(name string, in *[]string) ([]Selector, error) {
	if in == nil {
		return nil, nil
	}
	var out []Selector
	for _, s := range *in {
		sel, err := ParseSelector(s)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", name, err)
		}
		out = append(out, sel)
	}
	return out, nil
}

func parseTitleSelectors(in *[]string) ([]SelectorPath, error) {
	if in == nil {
		return nil, nil
	}
	var out []SelectorPath
	for _, t := range *in {
		path, err := ParseSelectorPath(t)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", "title", err)
		}
		out = append(out, path)
	}
	return out, nil
}

func decodeAssetRule(raw json.RawMessage) (AssetRule, error) {
	var rule AssetRule
	var within *[]string
	var pattern *string
	err := decodeObject(json.NewDecoder(bytes.NewReader(raw)), map[string]any{
		"type": &rule.Type, "tag": &rule.Tag, "within": &within, "url": &pattern, "drive": &rule.Drive,
	})
	if err != nil {
		return AssetRule{}, err
	}
	if pattern != nil {
		if rule.URL, err = regexp.Compile(*pattern); err != nil {
			return AssetRule{}, fmt.Errorf("field %q: %w", "url", err)
		}
	}
	if within != nil {
		for _, w := range *within {
			path, err := ParseSelectorPath(w)
			if err != nil {
				return AssetRule{}, fmt.Errorf("field %q: %w", "within", err)
			}
			rule.Within = append(rule.Within, path)
		}
	}
	return rule, nil
}

// decodeObject requires exact field names and rejects repeats. The decoder's
// default struct mapping would accept both case aliases and duplicate keys.
func decodeObject(dec *json.Decoder, fields map[string]any) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('{') {
		return errors.New("expected a JSON object")
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := tok.(string)
		if !ok {
			return errors.New("expected a JSON field name")
		}
		dst, ok := fields[key]
		if !ok {
			return fmt.Errorf("unknown or duplicate field %q", key)
		}
		if err := dec.Decode(dst); err != nil {
			return fmt.Errorf("field %q: %w", key, err)
		}
		delete(fields, key)
	}
	_, err = dec.Token() // The decoder verifies the closing delimiter.
	return err
}

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func isSyntheticOrigin(origin string) bool {
	host, ok := strings.CutPrefix(origin, "https://")
	if !ok || len(host) > 253 || !strings.HasSuffix(host, ".invalid") {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}
