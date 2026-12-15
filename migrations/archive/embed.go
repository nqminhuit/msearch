// Package archivemigrations embeds the archive-state schema migrations.
package archivemigrations

import _ "embed"

//go:embed 0001_initial.sql
var initial string

// Scripts returns the migrations in user_version order, starting at version 1.
// Add new versions at the end; never edit a migration that has shipped.
func Scripts() []string {
	return []string{initial}
}
