// Package migrations содержит embed-набор SQL-миграций ocenka_core.
package migrations

import "embed"

// FS — встроенные миграции (применяются pgdb.Migrate, forward-only).
//
//go:embed *.sql
var FS embed.FS
