// Package statemigrations embeds the crawler-state schema migrations.
package statemigrations

import _ "embed"

//go:embed 0001_initial.sql
var initial string

//go:embed 0002_lyric_mode.sql
var lyricMode string

//go:embed 0003_request_budgets.sql
var requestBudgets string

//go:embed 0004_text_lyric_mode.sql
var textLyricMode string

//go:embed 0005_listed_updated.sql
var listedUpdated string

//go:embed 0006_asset_hosts.sql
var assetHosts string

//go:embed 0007_reschedule_redirect_denials.sql
var rescheduleRedirectDenials string

// Scripts returns the migrations in user_version order, starting at version 1.
// Add new versions at the end; never edit a migration that has shipped.
func Scripts() []string {
	return []string{initial, lyricMode, requestBudgets, textLyricMode, listedUpdated, assetHosts, rescheduleRedirectDenials}
}
