package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// Archive collections. "hymns" is deliberately absent: it keeps its own pipeline.
const (
	CollectionDocs     = "docs"
	CollectionQA       = "qa"
	CollectionArticles = "articles"
	CollectionNotes    = "notes"
)

// Archive source types.
const (
	ArchiveTypeLocalHTML     = "local_html"
	ArchiveTypeLocalMarkdown = "local_markdown"
	ArchiveTypeHTTP          = "http"
)

const (
	maxArchiveText = 256
	// MaxMaxDepth is the largest allowed max_depth.
	MaxMaxDepth = 32
)

// httpOnlyFields are rejected on local sources.
var httpOnlyFields = []string{"origin", "user_agent", "seeds", "sitemaps", "sitemap_urls", "pages", "follow", "skip", "max_pages", "max_depth", "asset_hosts"}

// ValidArchiveCollection reports whether c is a collection the archive stores.
func ValidArchiveCollection(c string) bool {
	switch c {
	case CollectionDocs, CollectionQA, CollectionArticles, CollectionNotes:
		return true
	}
	return false
}

// ArchiveLimits are the archive-wide byte budgets; every field must be positive.
type ArchiveLimits struct {
	MaxTotalBytes    int64
	MaxResponseBytes int64
	MaxAssetBytes    int64
	MinFreeDiskBytes int64
}

// Validate checks that every limit is positive and one response or asset fits the total.
func (l ArchiveLimits) Validate() error {
	for _, f := range []struct {
		name string
		v    int64
	}{{"max_total_bytes", l.MaxTotalBytes}, {"max_response_bytes", l.MaxResponseBytes}, {"max_asset_bytes", l.MaxAssetBytes}, {"min_free_disk_bytes", l.MinFreeDiskBytes}} {
		if f.v <= 0 {
			return fmt.Errorf("%s must be greater than 0", f.name)
		}
	}
	if l.MaxResponseBytes > l.MaxTotalBytes || l.MaxAssetBytes > l.MaxTotalBytes {
		return errors.New("max_response_bytes and max_asset_bytes must not exceed max_total_bytes")
	}
	return nil
}

// ArchiveConfig is the parsed archive configuration file.
type ArchiveConfig struct {
	Limits  ArchiveLimits
	Sources []ArchiveSource
}

// ArchiveSource is one configured archive source. Root is set for local types;
// the web fields mirror Source and are set for the http type only.
type ArchiveSource struct {
	ID          string
	Collection  string
	Type        string
	Enabled     bool
	Version     string
	License     string
	Attribution string
	Content     []Selector
	Exclude     []Selector
	Title       []SelectorPath

	Root string

	Origin      string
	UserAgent   string
	Seeds       []string
	Sitemaps    SitemapMode
	SitemapURLs []string
	Follow      *regexp.Regexp
	Pages       *regexp.Regexp
	Skip        *regexp.Regexp
	MaxPages    int
	MaxDepth    int
	AssetHosts  []string
}

// Validate enforces the archive source rules for JSON-loaded and programmatic sources.
func (src ArchiveSource) Validate() error {
	if !webIDPattern.MatchString(src.ID) {
		return errors.New("id must match ^[a-z][a-z0-9-]{0,31}$")
	}
	if !ValidArchiveCollection(src.Collection) {
		return errors.New(`collection must be "docs", "qa", "articles" or "notes"`)
	}
	for name, v := range map[string]string{"version": src.Version, "license": src.License, "attribution": src.Attribution} {
		if err := validArchiveText(name, v); err != nil {
			return err
		}
	}
	for name, list := range map[string][]Selector{"content": src.Content, "exclude": src.Exclude} {
		if err := validSelectors(name, list); err != nil {
			return err
		}
	}
	if err := validTitle(src.Title); err != nil {
		return err
	}
	switch src.Type {
	case ArchiveTypeLocalHTML, ArchiveTypeLocalMarkdown:
		return src.validateLocal()
	case ArchiveTypeHTTP:
		return src.validateHTTP()
	}
	return fmt.Errorf("type must be %q, %q or %q", ArchiveTypeLocalHTML, ArchiveTypeLocalMarkdown, ArchiveTypeHTTP)
}

func validArchiveText(name, v string) error {
	if len(v) > maxArchiveText || v != strings.TrimSpace(v) || strings.ContainsFunc(v, unicode.IsControl) {
		return fmt.Errorf("%s must be at most %d bytes with no control characters or leading or trailing space", name, maxArchiveText)
	}
	return nil
}

func (src ArchiveSource) validateLocal() error {
	if src.Origin != "" || src.UserAgent != "" || len(src.Seeds) > 0 || src.Sitemaps != "" || len(src.SitemapURLs) > 0 ||
		src.Follow != nil || src.Pages != nil || src.Skip != nil || src.MaxPages != 0 || src.MaxDepth != 0 || len(src.AssetHosts) > 0 {
		return fmt.Errorf("%s source must not set %s", src.Type, strings.Join(httpOnlyFields, ", "))
	}
	r := src.Root
	if r == "" || !filepath.IsAbs(r) || filepath.Clean(r) != r || r == "/" || strings.ContainsFunc(r, unicode.IsControl) {
		return errors.New("root must be a clean absolute path other than /, with no control characters")
	}
	return nil
}

func (src ArchiveSource) validateHTTP() error {
	if src.Root != "" {
		return errors.New("http source must not set root")
	}
	host, ok := webHost(src.Origin)
	if !ok {
		return errors.New("origin must be https:// followed by a lowercase DNS name with at least two labels, with no port or other URL parts")
	}
	if err := validCrawlScope(host, src.UserAgent, src.Seeds, src.Sitemaps, src.SitemapURLs, src.Pages, src.Follow, src.Skip); err != nil {
		return err
	}
	if src.MaxPages < 0 || src.MaxPages > MaxMaxPages {
		return fmt.Errorf("max_pages must be 1 to %d", MaxMaxPages)
	}
	if src.MaxDepth < 0 || src.MaxDepth > MaxMaxDepth {
		return fmt.Errorf("max_depth must be 1 to %d", MaxMaxDepth)
	}
	_, err := validAssetHosts(src.AssetHosts, src.Origin)
	return err
}

// LoadArchive reads a JSON archive configuration: limits plus one or more sources.
func LoadArchive(r io.Reader) (ArchiveConfig, error) {
	cfg, err := loadArchive(r)
	if err != nil {
		return ArchiveConfig{}, fmt.Errorf("archive config: %w", err)
	}
	return cfg, nil
}

func loadArchive(r io.Reader) (ArchiveConfig, error) {
	dec := json.NewDecoder(r)
	var rawArchive json.RawMessage
	var rawSources []json.RawMessage
	if err := decodeObject(dec, map[string]any{"archive": &rawArchive, "sources": &rawSources}); err != nil {
		return ArchiveConfig{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return ArchiveConfig{}, fmt.Errorf("trailing data: %w", err)
		}
		return ArchiveConfig{}, errors.New("trailing data")
	}
	if len(rawArchive) == 0 || bytes.Equal(bytes.TrimSpace(rawArchive), []byte("null")) {
		return ArchiveConfig{}, errors.New("archive must be an object")
	}
	if len(rawSources) == 0 {
		return ArchiveConfig{}, errors.New("sources must be a non-empty array")
	}
	limits, err := decodeArchiveLimits(rawArchive)
	if err != nil {
		return ArchiveConfig{}, fmt.Errorf("archive: %w", err)
	}
	cfg := ArchiveConfig{Limits: limits, Sources: make([]ArchiveSource, 0, len(rawSources))}
	ids := map[string]bool{}
	for i, raw := range rawSources {
		src, err := decodeArchiveSource(raw)
		if err == nil {
			err = src.Validate()
		}
		if err == nil && ids[src.ID] {
			err = fmt.Errorf("duplicate id %q", src.ID)
		}
		if err != nil {
			return ArchiveConfig{}, fmt.Errorf("sources[%d]: %w", i, err)
		}
		ids[src.ID] = true
		cfg.Sources = append(cfg.Sources, src)
	}
	return cfg, nil
}

func decodeArchiveLimits(raw json.RawMessage) (ArchiveLimits, error) {
	var total, response, asset, free *int64
	err := decodeObject(json.NewDecoder(bytes.NewReader(raw)), map[string]any{
		"max_total_bytes": &total, "max_response_bytes": &response, "max_asset_bytes": &asset, "min_free_disk_bytes": &free,
	})
	if err != nil {
		return ArchiveLimits{}, err
	}
	for name, v := range map[string]*int64{"max_total_bytes": total, "max_response_bytes": response, "max_asset_bytes": asset, "min_free_disk_bytes": free} {
		if v == nil {
			return ArchiveLimits{}, fmt.Errorf("%s is required", name)
		}
	}
	limits := ArchiveLimits{MaxTotalBytes: *total, MaxResponseBytes: *response, MaxAssetBytes: *asset, MinFreeDiskBytes: *free}
	return limits, limits.Validate()
}

func decodeArchiveSource(raw json.RawMessage) (ArchiveSource, error) {
	var src ArchiveSource
	var id, collection, typ, version, license, attribution, root, origin, userAgent, sitemaps, follow, pages, skip *string
	var enabled *bool
	var maxPages, maxDepth *int
	var seeds, sitemapURLs, content, exclude, title, assetHosts *[]string
	err := decodeObject(json.NewDecoder(bytes.NewReader(raw)), map[string]any{
		"id": &id, "collection": &collection, "type": &typ, "enabled": &enabled,
		"version": &version, "license": &license, "attribution": &attribution,
		"content": &content, "exclude": &exclude, "title": &title, "root": &root,
		"origin": &origin, "user_agent": &userAgent, "seeds": &seeds, "sitemaps": &sitemaps, "sitemap_urls": &sitemapURLs,
		"pages": &pages, "follow": &follow, "skip": &skip, "max_pages": &maxPages, "max_depth": &maxDepth, "asset_hosts": &assetHosts,
	})
	if err != nil {
		return ArchiveSource{}, err
	}
	all := []string{"id", "collection", "type", "enabled", "version", "license", "attribution", "content", "exclude", "title", "root"}
	present, err := scanPresent(raw, append(all, httpOnlyFields...)...)
	if err != nil {
		return ArchiveSource{}, err
	}
	for name, v := range map[string]bool{"id": id != nil, "collection": collection != nil, "type": typ != nil, "enabled": enabled != nil} {
		if !v {
			return ArchiveSource{}, fmt.Errorf("%s is required", name)
		}
	}
	src.ID, src.Collection, src.Type, src.Enabled = *id, *collection, *typ, *enabled
	if src.Type != ArchiveTypeHTTP {
		for _, name := range httpOnlyFields {
			if _, ok := present[name]; ok {
				return ArchiveSource{}, fmt.Errorf("%s source must not set %q", src.Type, name)
			}
		}
	}
	if root != nil {
		if src.Root = *root; src.Root == "" {
			return ArchiveSource{}, errors.New("root must not be empty")
		}
	}
	for _, f := range []struct {
		name string
		in   *string
		out  *string
	}{{"version", version, &src.Version}, {"license", license, &src.License}, {"attribution", attribution, &src.Attribution}} {
		if f.in == nil {
			continue
		}
		if *f.in == "" {
			return ArchiveSource{}, fmt.Errorf("%s must not be empty", f.name)
		}
		*f.out = *f.in
	}
	if maxPages != nil && *maxPages == 0 {
		return ArchiveSource{}, fmt.Errorf("max_pages must be 1 to %d", MaxMaxPages)
	}
	if maxDepth != nil && *maxDepth == 0 {
		return ArchiveSource{}, fmt.Errorf("max_depth must be 1 to %d", MaxMaxDepth)
	}
	for _, p := range []struct {
		name string
		in   *string
		out  **regexp.Regexp
	}{{"follow", follow, &src.Follow}, {"pages", pages, &src.Pages}, {"skip", skip, &src.Skip}} {
		if err := compilePattern(p.name, p.in, p.out); err != nil {
			return ArchiveSource{}, err
		}
	}
	if src.Content, err = parseSelectors("content", content); err != nil {
		return ArchiveSource{}, err
	}
	if src.Exclude, err = parseSelectors("exclude", exclude); err != nil {
		return ArchiveSource{}, err
	}
	if src.Title, err = parseTitleSelectors(title); err != nil {
		return ArchiveSource{}, err
	}
	if origin != nil {
		src.Origin = *origin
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
	if assetHosts != nil {
		src.AssetHosts = *assetHosts
	}
	if maxPages != nil {
		src.MaxPages = *maxPages
	}
	if maxDepth != nil {
		src.MaxDepth = *maxDepth
	}
	return src, nil
}
