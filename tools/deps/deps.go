//go:build tools

// Package deps фиксирует набор внешних зависимостей платформы.
// Файл не компилируется в сборку (build tag tools) и нужен только для
// `go mod tidy`: он гарантирует, что зависимости всех шести сервисов
// разрешаются один раз и попадают в go.sum, а сборка остаётся воспроизводимой.
package deps

import (
	_ "github.com/ClickHouse/clickhouse-go/v2"
	_ "github.com/coreos/go-oidc/v3/oidc"
	_ "github.com/google/uuid"
	_ "github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/minio/minio-go/v7"
	_ "github.com/parquet-go/parquet-go"
	_ "github.com/prometheus/client_golang/prometheus"
	_ "github.com/prometheus/client_golang/prometheus/promauto"
	_ "github.com/prometheus/client_golang/prometheus/promhttp"
	_ "github.com/rabbitmq/amqp091-go"
	_ "github.com/shopspring/decimal"
	_ "github.com/stretchr/testify/require"
	_ "github.com/uber/h3-go/v4"
	_ "golang.org/x/crypto/bcrypt"
	_ "golang.org/x/oauth2"
	_ "golang.org/x/sync/errgroup"
	_ "golang.org/x/text/encoding/charmap"
	_ "golang.org/x/text/transform"
)
