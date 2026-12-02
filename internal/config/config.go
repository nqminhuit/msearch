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
	Follow  *regexp.Regexp `json:"follow,omitempty"`
	Pages   *regexp.Regexp `json:"pages,omitempty"`
	Content []Selector     `json:"content,omitempty"`
	Exclude []Selector     `json:"exclude,omitempty"`
	// Title rules are tried in order before the default h1/<title>.
	Title []SelectorPath `json:"title,omitempty"`
}

// SitemapMode says where a web source finds sitemaps.
type SitemapMode string

const SitemapsRobots SitemapMode = "robots"

const (
	maxSeeds        = 64
	maxSelectors    = 32
	maxPatternBytes = 512
	maxUserAgent    = 512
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
		src.Pages != nil || len(src.Content) > 0 || len(src.Exclude) > 0 || len(src.Title) > 0 {
		return errors.New("synthetic source must not set user_agent, seeds, sitemaps, sitemap_urls, follow, pages, content, exclude or title")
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
	if err := validUserAgent(src.UserAgent); err != nil {
		return err
	}
	if err := validURLs("seeds", src.Seeds, host); err != nil {
		return err
	}
	if err := validURLs("sitemap_urls", src.SitemapURLs, host); err != nil {
		return err
	}
	seeds := map[string]bool{}
	for _, seed := range src.Seeds {
		seeds[seed] = true
	}
	for _, u := range src.SitemapURLs {
		if seeds[u] {
			return fmt.Errorf("%q is in both seeds and sitemap_urls", u)
		}
	}
	if src.Sitemaps != "" && src.Sitemaps != SitemapsRobots {
		return errors.New(`sitemaps must be "" or "robots"`)
	}
	if len(src.Seeds) == 0 && src.Sitemaps == "" && len(src.SitemapURLs) == 0 {
		return errors.New("seeds, sitemaps or sitemap_urls is required")
	}
	if src.Pages == nil {
		return errors.New("pages is required")
	}
	for name, re := range map[string]*regexp.Regexp{"pages": src.Pages, "follow": src.Follow} {
		if re != nil && (re.String() == "" || len(re.String()) > maxPatternBytes) {
			return fmt.Errorf("%s must be 1 to %d bytes", name, maxPatternBytes)
		}
	}
	for name, list := range map[string][]Selector{"content": src.Content, "exclude": src.Exclude} {
		if err := validSelectors(name, list); err != nil {
			return err
		}
	}
	return validTitle(src.Title)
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
	var userAgent, sitemaps, follow, pages *string
	var seeds, sitemapURLs, content, exclude, title *[]string
	err := decodeObject(json.NewDecoder(bytes.NewReader(raw)), map[string]any{
		"id":           &src.ID,
		"origin":       &src.Origin,
		"lyric_mode":   &src.LyricMode,
		"user_agent":   &userAgent,
		"seeds":        &seeds,
		"sitemaps":     &sitemaps,
		"sitemap_urls": &sitemapURLs,
		"follow":       &follow,
		"pages":        &pages,
		"content":      &content,
		"exclude":      &exclude,
		"title":        &title,
	})
	if err != nil {
		return Source{}, err
	}
	// A pointer stays nil for both an absent field and JSON null; re-scan the
	// raw object so an explicit null is rejected.
	var present map[string]json.RawMessage
	if err := json.Unmarshal(raw, &present); err != nil {
		return Source{}, err
	}
	for _, name := range []string{"user_agent", "seeds", "sitemaps", "sitemap_urls", "follow", "pages", "content", "exclude", "title"} {
		if v, ok := present[name]; ok && bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return Source{}, fmt.Errorf("field %q must not be null", name)
		}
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
	}{{"follow", follow, &src.Follow}, {"pages", pages, &src.Pages}} {
		if p.in == nil {
			continue
		}
		re, err := regexp.Compile(*p.in)
		if err != nil {
			return Source{}, fmt.Errorf("field %q: %w", p.name, err)
		}
		*p.out = re
	}
	for _, p := range []struct {
		name string
		in   *[]string
		out  *[]Selector
	}{{"content", content, &src.Content}, {"exclude", exclude, &src.Exclude}} {
		if p.in == nil {
			continue
		}
		for _, s := range *p.in {
			sel, err := ParseSelector(s)
			if err != nil {
				return Source{}, fmt.Errorf("field %q: %w", p.name, err)
			}
			*p.out = append(*p.out, sel)
		}
	}
	if title != nil {
		for _, t := range *title {
			path, err := ParseSelectorPath(t)
			if err != nil {
				return Source{}, fmt.Errorf("field %q: %w", "title", err)
			}
			src.Title = append(src.Title, path)
		}
	}
	return src, nil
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
