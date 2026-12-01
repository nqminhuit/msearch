// Package config loads the source configuration for the offline prototype.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const SyntheticSourceID = "synthetic"

type LyricMode string

const LyricModeSynthetic LyricMode = "synthetic"

type Config struct {
	Sources []Source `json:"sources"`
}

type Source struct {
	ID        string    `json:"id"`
	Origin    string    `json:"origin"`
	LyricMode LyricMode `json:"lyric_mode"`
}

// Load reads a single JSON configuration. Milestone A permits only one
// synthetic source; its reserved origin is an identifier, not a fetch target.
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
	if len(rawSources) != 1 {
		return Config{}, errors.New("config: sources must contain exactly one synthetic source")
	}

	var src Source
	if err := decodeObject(json.NewDecoder(bytes.NewReader(rawSources[0])), map[string]any{
		"id":         &src.ID,
		"origin":     &src.Origin,
		"lyric_mode": &src.LyricMode,
	}); err != nil {
		return Config{}, fmt.Errorf("config: sources[0]: %w", err)
	}
	if src.ID != SyntheticSourceID {
		return Config{}, errors.New(`config: sources[0].id must be "synthetic"`)
	}
	if !isSyntheticOrigin(src.Origin) {
		return Config{}, errors.New("config: sources[0].origin must be https:// followed by a lowercase DNS name under .invalid, with no port or other URL parts")
	}
	if src.LyricMode != LyricModeSynthetic {
		return Config{}, errors.New(`config: sources[0].lyric_mode must be "synthetic"`)
	}
	return Config{Sources: []Source{src}}, nil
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
