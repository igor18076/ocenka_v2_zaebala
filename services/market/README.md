# Market Data Service (`market`)

Production-ready Go-сервис рынка недвижимости: потоковый импорт CSV/JSONL/Parquet,
нормализация, дедупликация, геообогащение, хранение наблюдений в ClickHouse,
поиск аналогов с объяснимым ранжированием, аналитика, версионированные
ML-датасеты. Порт — 8083, только внутренняя сеть (`/internal/v1/...`).

## Состав

```
cmd/market        serve | migrate | healthcheck | geo-import | replay
cmd/gen           генератор синтетических данных (SCALE, SEED, CONCURRENCY)
cmd/bench         benchmark профилей запросов (p50/p95/p99, JSON)
internal/api      внутренний HTTP API (strict JSON, anti-scope-injection)
internal/ingest   ETL: spool → parse → normalize → dedupe → parquet → staging → publish
internal/chstore  ClickHouse: миграции, batch insert, publish, search, analytics
internal/pgstore  PostgreSQL: партии, checkpoints, manifests, watermarks, PostGIS
internal/parser   CSV (UTF-8/windows-1251, delimiter), JSONL, Parquet
internal/normalize типы, деньги, площади, координаты, качество, идентичность
internal/search   каскад поиска, score baseline-v1, keyset cursor
internal/identity стабильные observation_id/listing_id (sha256)
internal/blob     S3: raw/parquet/quarantine
internal/dataset  async экспорт Parquet + manifest
internal/queue    потребитель market.commands
internal/metrics  Prometheus-метрики
migrations        PostgreSQL + ClickHouse DDL (embed, применяются `migrate`)
```

## Команды

```powershell
# окружение Go (иначе кеш пишется в системный каталог)
. .\scripts\dev\goenv.ps1    # или переменные GOCACHE/GOMODCACHE/GOPATH/GOTMPDIR в .cache

go build ./services/market/...
go test ./services/market/...
go vet ./services/market/...

# миграции (owner DSN PostgreSQL + CLICKHOUSE_MIGRATOR_*)
docker compose run --rm -e MIGRATE_DB_URL="postgres://ocenka_market_owner:${MARKET_DB_OWNER_PASSWORD}@postgres:5432/ocenka_market?sslmode=disable" market migrate

# сервис (локально)
go run ./services/market/cmd/market serve
go run ./services/market/cmd/market healthcheck

# генерация и benchmark
.\scripts\market\generate.ps1 -Scale 100000 -Seed 42 -Format csv
.\scripts\market\benchmark.ps1 -Tenant <uuid> -ImportDir .cache/market-gen/scale-100000-seed-42 -Scale 100k

# replay партии из Parquet
go run ./services/market/cmd/market replay <batch_id> <tenant_id>
```

## Конфигурация

Обязательные env: `DB_URL`, `CLICKHOUSE_ADDR`, `CLICKHOUSE_USER/PASSWORD`,
`S3_ENDPOINT`, `S3_ACCESS_KEY/SECRET_KEY`, `INTERNAL_SERVICE_TOKEN`;
для `migrate` — `MIGRATE_DB_URL`, `CLICKHOUSE_MIGRATOR_USER/PASSWORD`.
Отсутствие обязательной переменной — падение на старте с перечнем отсутствующих.

Основные настройки: `MARKET_MAX_UPLOAD_BYTES`, `MARKET_MAX_ROW_BYTES`,
`MARKET_MAX_DECOMPRESS_BYTES`, `MARKET_CHUNK_TARGET_BYTES`,
`MARKET_CH_INSERT_BATCH_ROWS`, `MARKET_IMPORT_WORKERS`, `MARKET_QUEUE_DEPTH`,
`MARKET_LEASE_TTL`, `MARKET_SEARCH_CANDIDATES`, `MARKET_AGGREGATES_ENABLED`,
`MARKET_CONSUMER_ENABLED`, `MARKET_GEO_SEED`.

## API

Внутренние маршруты: `contracts/openapi/internal/market.v1.yaml`.
Внешние `/api/v1/market/*` публикует Core. Ключевые:
`POST /internal/v1/imports` (multipart, 202), `GET /imports/{id}`,
`POST /imports/{id}/resume|cancel`, `GET /imports/{id}/errors|manifest`,
`POST /search`, `POST /analytics`, `GET /observations/{id}`,
`GET /listings/{id}/history`, `POST|GET /datasets`, `GET /geo/reference`.

Контекст: `Authorization: Bearer $INTERNAL_SERVICE_TOKEN` + `X-Tenant-Id`,
`X-Actor-Id`, `X-Roles`, `X-Permissions`, `X-Caller-Service`.
Подставленные `tenant_id`/`scope_key` отклоняются (422).

## Документация

- `docs/architecture/MARKET_DATA_PLATFORM.md` — модель, DDL, ключи, публикация,
  scope, sizing 160M/1B.
- `docs/runbooks/MARKET_INGESTION.md` — импорт, resume, DLQ, quarantine, replay,
  backup/restore ClickHouse, добавление диска/узла.
- `docs/performance/MARKET_BENCHMARK.md` — испытания, фактические замеры,
  статус performance acceptance.
- `docs/performance/market-benchmark-results.json` — машиночитаемые результаты.

## Статус проверки

Unit-тесты (`go test ./services/market/...`) проходят. Миграции, импорт и
benchmark на реальном ClickHouse/PostgreSQL/MinIO **не запускались** в среде
агента (инфраструктура недоступна). Интеграционный тест —
`tests/integration/market_test.go` (build tag `integration`), запускается
владельцем стенда.
> **Примечание.** Сгенерированные артефакты тестовых прогонов (JSON-отчёты и образцы отчётов) удалены из репозитория по требованию владельца: данные будут загружаться из реального источника. Числа и методика в этом документе сохранены как исторические результаты тестового стенда.
