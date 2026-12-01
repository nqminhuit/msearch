// Package statemigrations embeds the crawler-state schema migrations.
package statemigrations

import _ "embed"

//go:embed 0001_initial.sql
var initial string

//go:embed 0002_lyric_mode.sql
var lyricMode string

// Scripts returns the migrations in user_version order, starting at version 1.
// Add new versions at the end; never edit a migration that has shipped.
func Scripts() []string {
	return []string{initial, lyricMode}
}
