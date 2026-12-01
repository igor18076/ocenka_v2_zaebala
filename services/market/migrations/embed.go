// Package migrations содержит SQL-миграции Market Service: PostgreSQL
// (метаданные) и ClickHouse (наблюдения). Оба набора встроены в бинарник,
// применяются подкомандой `migrate`.
package migrations

import "embed"

// Postgres — forward-only миграции схемы PostgreSQL (owner-роль).
//
// Файлы лежат в подкаталоге postgres: pgdb.Migrate читает каталог и склеивает
// путь как dir + "/" + name, поэтому плоский корень embed.FS ("."/
// "./file.sql") не подходит — fs.ValidPath требует путь без "./".
//
//go:embed postgres/*.sql
var Postgres embed.FS

// PostgresDir — каталог PostgreSQL-миграций внутри Postgres FS.
const PostgresDir = "postgres"

// ClickHouse — DDL ClickHouse; применяется пользователем-мигратором
// CLICKHOUSE_MIGRATOR_USER.
//
//go:embed clickhouse/*.sql
var ClickHouse embed.FS

// ClickHouseDir — каталог ClickHouse-миграций внутри ClickHouse FS.
const ClickHouseDir = "clickhouse"
