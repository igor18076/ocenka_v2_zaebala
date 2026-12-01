// Package valuation — корневой пакет сервиса: встроенные миграции.
//
// Миграции лежат в services/valuation/migrations и встраиваются в бинарник,
// чтобы образ сервиса не зависел от файловой системы репозитория
// (SERVICE_CONVENTIONS §3: forward-only, применяются pgdb.Migrate).
package valuation

import "embed"

// Migrations — встроенные SQL-миграции схемы ocenka_valuation.
//
//go:embed migrations/*.sql
var Migrations embed.FS
