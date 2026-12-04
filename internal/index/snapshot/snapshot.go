// Package snapshot defines the on-disk format shared by the index builder and
// reader. It has no dependency on crawler state.
package snapshot

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"msearch/internal/config"
	"msearch/internal/normalize"
)

// SchemaVersion identifies the tables, fields, and FTS settings of a snapshot.
const SchemaVersion = 4

// MaxAssets caps the asset links stored for one hymn.
const MaxAssets = 8

// Metadata describes a validated snapshot. ContentID identifies the searchable
// data and format, not the bytes of the SQLite file or when it was built.
type Metadata struct {
	SchemaVersion        int
	NormalizationVersion string
	BuilderVersion       string
	BuiltAt              time.Time
	ContentID            string
	DocumentCount        int
	SourceCounts         map[string]int
	SourceOrigins        map[string]string // source ID to origin, for every source with a document
	// SourceAssetHosts maps every source ID to the extra HTTPS origins its asset links may use.
	SourceAssetHosts map[string][]string
}

// Fields encodes the metadata values for storage.
func (m Metadata) Fields() (map[string]string, error) {
	counts, err := json.Marshal(m.SourceCounts)
	if err != nil {
		return nil, err
	}
	origins, err := json.Marshal(m.SourceOrigins)
	if err != nil {
		return nil, err
	}
	assetHosts, err := json.Marshal(m.SourceAssetHosts)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"schema_version":        strconv.Itoa(m.SchemaVersion),
		"normalization_version": m.NormalizationVersion,
		"builder_version":       m.BuilderVersion,
		"built_at":              m.BuiltAt.Format(time.RFC3339Nano),
		"content_id":            m.ContentID,
		"document_count":        strconv.Itoa(m.DocumentCount),
		"source_counts":         string(counts),
		"source_origins":        string(origins),
		"source_asset_hosts":    string(assetHosts),
	}, nil
}

// ReadMetadata checks required metadata and compatibility with this reader.
// It does not scan document or FTS contents.
func ReadMetadata(ctx context.Context, db *sql.DB) (Metadata, error) {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return Metadata{}, fmt.Errorf("read schema version: %w", err)
	}
	if version != SchemaVersion {
		return Metadata{}, fmt.Errorf("unsupported schema version %d (requires %d)", version, SchemaVersion)
	}
	rows, err := db.QueryContext(ctx, `SELECT key, value FROM metadata WHERE key IN (
		'schema_version', 'normalization_version', 'builder_version', 'built_at', 'content_id',
		'document_count', 'source_counts', 'source_origins', 'source_asset_hosts')`)
	if err != nil {
		return Metadata{}, fmt.Errorf("read metadata: %w", err)
	}
	defer rows.Close()
	fields := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return Metadata{}, fmt.Errorf("read metadata: %w", err)
		}
		if _, dup := fields[k]; dup || strings.TrimSpace(v) == "" {
			return Metadata{}, errors.New("repeated or empty metadata value")
		}
		fields[k] = v
	}
	if err := rows.Err(); err != nil {
		return Metadata{}, fmt.Errorf("read metadata: %w", err)
	}
	if len(fields) != 9 {
		return Metadata{}, errors.New("missing required metadata")
	}
	if fields["schema_version"] != strconv.Itoa(version) || fields["normalization_version"] != normalize.Version {
		return Metadata{}, errors.New("incompatible schema or normalization metadata")
	}
	builtAt, err := time.Parse(time.RFC3339Nano, fields["built_at"])
	if err != nil || builtAt.IsZero() {
		return Metadata{}, errors.New("invalid build time metadata")
	}
	contentID := fields["content_id"]
	if _, err := hex.DecodeString(contentID); err != nil || len(contentID) != 64 || strings.ToLower(contentID) != contentID {
		return Metadata{}, errors.New("invalid content ID metadata")
	}
	count, err := strconv.Atoi(fields["document_count"])
	if err != nil || count <= 0 {
		return Metadata{}, errors.New("invalid document count metadata")
	}
	var counts map[string]int
	var origins map[string]string
	var assetHosts map[string][]string
	if json.Unmarshal([]byte(fields["source_counts"]), &counts) != nil ||
		json.Unmarshal([]byte(fields["source_origins"]), &origins) != nil || !validSources(counts, origins, count) ||
		json.Unmarshal([]byte(fields["source_asset_hosts"]), &assetHosts) != nil || !validAssetHosts(assetHosts, origins) {
		return Metadata{}, errors.New("invalid source metadata")
	}
	return Metadata{
		SchemaVersion: version, NormalizationVersion: normalize.Version, BuilderVersion: fields["builder_version"],
		BuiltAt: builtAt.UTC(), ContentID: contentID, DocumentCount: count, SourceCounts: counts,
		SourceOrigins: origins, SourceAssetHosts: assetHosts,
	}, nil
}

// validSources checks that counts and origins describe the same non-empty set of
// sources, with positive counts summing to total and distinct, legal origins.
func validSources(counts map[string]int, origins map[string]string, total int) bool {
	if len(counts) == 0 || len(counts) != len(origins) {
		return false
	}
	sum := 0
	seen := map[string]bool{}
	for id, n := range counts {
		origin, ok := origins[id]
		if !ok || n <= 0 || !config.ValidSourceOrigin(id, origin) || seen[origin] {
			return false
		}
		seen[origin] = true
		sum += n
	}
	return sum == total
}

// validAssetHosts requires one entry per source, each a valid HTTPS origin other than the source's own.
func validAssetHosts(hosts map[string][]string, origins map[string]string) bool {
	if len(hosts) != len(origins) {
		return false
	}
	for id, list := range hosts {
		origin, ok := origins[id]
		if !ok || len(list) > config.MaxAssetHosts {
			return false
		}
		seen := map[string]bool{}
		for _, h := range list {
			if !config.ValidAssetHost(h) || h == origin || seen[h] {
				return false
			}
			seen[h] = true
		}
	}
	return true
}

// FileURI treats path as a local filename, never as a SQLite URI or DSN.
// options must be an internally constructed query string.
func FileURI(path, options string) (string, error) {
	if path == "" || strings.ContainsRune(path, 0) {
		return "", errors.New("invalid database filename")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // Local Windows drive path.
	}
	return (&url.URL{Scheme: "file", Path: p, RawQuery: options}).String(), nil
}

// SameOriginLink requires an absolute display link on an already validated
// origin. Check both raw and decoded components; never rewrite display URLs.
func SameOriginLink(raw, origin string) bool {
	if !strings.HasPrefix(raw, origin+"/") || !utf8.ValidString(raw) || badURLChars(raw) ||
		strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.Scheme+"://"+u.Host != origin ||
		badURLChars(u.Path) || badURLChars(u.Fragment) {
		return false
	}
	query, err := url.QueryUnescape(u.RawQuery)
	return err == nil && !badURLChars(query)
}

func badURLChars(s string) bool {
	return strings.ContainsRune(s, '\\') || strings.IndexFunc(s, unicode.IsControl) >= 0
}

// AllowedAssetLink accepts a display link on the source origin or on one of its allowlisted asset hosts.
func AllowedAssetLink(raw, origin string, hosts []string) bool {
	if SameOriginLink(raw, origin) {
		return true
	}
	for _, h := range hosts {
		if SameOriginLink(raw, h) {
			return true
		}
	}
	return false
}
