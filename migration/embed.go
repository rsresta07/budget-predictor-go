// Package migration embeds the goose files so a deployed binary can bring its own database up to date.
package migration

import "embed"

//go:embed *.sql
var FS embed.FS
