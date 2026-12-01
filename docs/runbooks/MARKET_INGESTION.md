# Runbook: импорт рынка, восстановление, quarantine и replay

Сервис: `market` (`services/market`, порт 8083). Владелец ClickHouse `market`,
PostgreSQL `ocenka_market`, S3-бакетов рынка. Все команды — из корня репозитория.

> В среде агента инфраструктура была недоступна (порты 5432/8123/9100 не
> открывались из песочницы), поэтому шаги миграции/импорта/бэкапа **не
> выполнялись**. Инструкция составлена по фактическому коду и DDL; статус
> проверки указан у каждого раздела.

## 0. Переменные окружения

Минимум для `serve` (см. `.env.example`):

```
DB_URL, CLICKHOUSE_ADDR, CLICKHOUSE_DB, CLICKHOUSE_USER, CLICKHOUSE_PASSWORD,
CLICKHOUSE_MIGRATOR_USER, CLICKHOUSE_MIGRATOR_PASSWORD,
S3_ENDPOINT, S3_ACCESS_KEY, S3_SECRET_KEY,
S3_BUCKET_RAW, S3_BUCKET_PARQUET, S3_BUCKET_QUARANTINE,
INTERNAL_SERVICE_TOKEN, RABBITMQ_URL
```

Для миграций дополнительно `MIGRATE_DB_URL` (owner-роль PostgreSQL).
Отсутствие обязательной переменной — падение на старте (не «тихий дефолт»).

Полезные настройки: `MARKET_MAX_UPLOAD_BYTES`, `MARKET_MAX_ROW_BYTES`,
`MARKET_MAX_DECOMPRESS_BYTES`, `MARKET_CHUNK_TARGET_BYTES`,
`MARKET_CH_INSERT_BATCH_ROWS`, `MARKET_IMPORT_WORKERS`, `MARKET_QUEUE_DEPTH`,
`MARKET_LEASE_TTL`, `MARKET_SEARCH_CANDIDATES`, `MARKET_TEMP_DIR`,
`MARKET_AGGREGATES_ENABLED`, `MARKET_CONSUMER_ENABLED`, `MARKET_GEO_SEED`.

## 1. Миграции

```powershell
# PostgreSQL (owner) + ClickHouse (мигратор) + синтетический геосправочник
docker compose run --rm -e MIGRATE_DB_URL="postgres://ocenka_market_owner:$env:MARKET_DB_OWNER_PASSWORD@postgres:5432/ocenka_market?sslmode=disable" market migrate
```

```bash
docker compose run --rm \
  -e MIGRATE_DB_URL="postgres://ocenka_market_owner:${MARKET_DB_OWNER_PASSWORD}@postgres:5432/ocenka_market?sslmode=disable" \
  market migrate
```

Что происходит:

1. `pgdb.Migrate` применяет `services/market/migrations/NNNN_*.sql` под
   advisory-lock, forward-only, с checksum.
2. `chstore.Migrate` применяет `services/market/migrations/clickhouse/*.sql`
   под `CLICKHOUSE_MIGRATOR_USER` (нужно право управления доступом — в compose
   `CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1`). Учёт версий — `market.schema_migrations`;
   изменение уже применённой миграции = ошибка (checksum mismatch).
3. `SeedSyntheticGeo` заполняет `geo_reference` (5 регионов/10 городов,
   `is_synthetic=true`), если синтетических записей ещё нет.

Отдельно: `market geo-import` (повторный импорт справочника под runtime-ролью),
`market healthcheck` (docker healthcheck).

Проверка:

```sql
-- PostgreSQL
SELECT version, applied_at FROM schema_migrations ORDER BY version;
SELECT level, count(*) FROM geo_reference GROUP BY level;
-- ClickHouse
SELECT version, applied_at FROM market.schema_migrations ORDER BY version;
SHOW TABLES FROM market;
```

Статус: **не выполнялось** (нет доступа к инфраструктуре).

## 2. Обычный импорт

### 2.1. Через Core (внешний маршрут)

`POST /api/v1/market/imports` (multipart) → Core проксирует в
`POST /internal/v1/imports`. Обязателен `X-Idempotency-Key`.

### 2.2. Напрямую во внутренний API (диагностика)

```bash
curl -sS -X POST http://127.0.0.1:8083/internal/v1/imports \
  -H "Authorization: Bearer $INTERNAL_SERVICE_TOKEN" \
  -H "X-Tenant-Id: $TENANT_ID" \
  -H "X-Actor-Id: $ACTOR_ID" \
  -H "X-Permissions: market.import" \
  -H "X-Caller-Service: core" \
  -H "X-Idempotency-Key: $(uuidgen)" \
  -F "source_code=avito" -F "domain=real_estate" -F "scope=tenant" \
  -F "encoding=windows-1251" -F "delimiter=;" \
  -F "file=@fixture.csv"
```

Ответ `202` — `{id, status:"queued", ...}`. Статус и сверка:

```bash
curl -sS -H "Authorization: Bearer $INTERNAL_SERVICE_TOKEN" \
  -H "X-Tenant-Id: $TENANT_ID" -H "X-Permissions: market.read" \
  http://127.0.0.1:8083/internal/v1/imports/$BATCH_ID
```

Инвариант: `rows_read = rows_accepted + rows_rejected + rows_duplicate`.
`rows_updated` — информационный счётчик (наблюдения для уже известных объявлений).

### 2.3. Статусы партии

```
queued → running → (normalizing → writing) → published
                                        ↘ failed
                                        ↘ cancelled
```

`quarantined` зарезервирован для партии, полностью состоящей из отклонённых
строк; при частичных ошибках партия публикуется, а агрегаты ошибок доступны
через `/imports/{id}/errors`.

### 2.4. Dry-run

`dry_run=true` (form field): партия разбирается, нормализуется и дедуплицируется,
счётчики и ошибки записываются, но Parquet/ClickHouse/watermark не пишутся.
Статус завершения — `published` с `dry_run=true` и `watermark_at=null`. Данные
поиску не видны.

## 3. Ошибки строк, quarantine, error summary

- Причины: `missing_external_id`, `observed_at_invalid`, `observed_at_missing`,
  `price_zero`, `price_negative`, `price_unparsable`, `currency_unknown`,
  `currency_conflict`, `area_not_positive`, `value_negative`, `coordinate_invalid`,
  `coordinate_incomplete`, `observation_identity_conflict`, ...
- Агрегаты: `import_error_summaries` (код, count, sample row/reason, S3-ключ
  quarantine). Выдача: `GET /internal/v1/imports/{id}/errors?limit=100`.
- Полные отклонённые строки: S3 `quarantine/<scope>/<batch_id>/quarantine.jsonl`
  (JSONL: `line`, `code`, `field`, `detail`, `raw`).
- Структурные ошибки файла (битая кавычка CSV, невалидный JSONL, превышение
  `MARKET_MAX_ROW_BYTES`) останавливают партию кодом `parse_error`/`row_too_long`:
  поток после такой ошибки невосстановим, поэтому строка не «угадывается».

Разбор quarantine:

```bash
aws --endpoint-url http://127.0.0.1:9100 s3 cp \
  s3://ocenka-market-quarantine/tenant/$TENANT_ID/$BATCH_ID/quarantine.jsonl - | head
```

Ожидаемо: у синтетической фикстуры часть строк отклоняется (в генераторе
`-error-rate 0.02`), поэтому `rows_rejected > 0`.

## 4. Resume после сбоя и отмена

### 4.1. Resume

```bash
curl -sS -X POST -H "Authorization: Bearer $INTERNAL_SERVICE_TOKEN" \
  -H "X-Tenant-Id: $TENANT_ID" -H "X-Permissions: market.import" \
  http://127.0.0.1:8083/internal/v1/imports/$BATCH_ID/resume
```

Поведение:

- разрешено для `failed`, `cancelled`, `quarantined`;
- worker берёт lease с новым `lease_epoch`; устаревший worker не может писать
  (`ErrLeaseLost`, метрика `market_lease_lost_total`);
- продолжение с последнего checkpoint: byte offset (csv/jsonl),
  row index (parquet), decompressed offset (gzip — gzip распаковывается в
  temp-файл, поэтому поток seekable);
- перед повторной вставкой chunk'а staging-строки этого chunk'а удаляются
  (`ALTER TABLE ingest_staging DELETE ...`, ожидание mutation ≤ 30 s);
- фактическая запись сверяется: `uniqExact(observation_id)` истории по партии
  должно совпасть с принятыми; иначе партия `failed` с `publish_verify_failed`.

### 4.2. Cancel

```bash
curl -sS -X POST -H "Authorization: Bearer $INTERNAL_SERVICE_TOKEN" \
  -H "X-Tenant-Id: $TENANT_ID" -H "X-Permissions: market.import" \
  http://127.0.0.1:8083/internal/v1/imports/$BATCH_ID/cancel
```

Worker останавливается на границе chunk'а, статус `cancelled`. Уже записанные
staging-строки не публикуются и поиску не видны; опубликованная история не
удаляется. Отменённую партию можно `resume`.

## 4.1. Персистентная очередь и восстановление после рестарта

Очередь импорта в памяти ограничена (по умолчанию 64 позиции): при переполнении
API отвечает **503 `queue_full`**, а не копит партии бесконечно. Под этим
backpressure клиент обязан повторять загрузку с задержкой (так делает
`scripts/market-scale-test.sh`).

Каждая принятая партия фиксируется в таблице `import_queue` (только `batch_id`
и `tenant_id`, без содержимого). При старте сервис читает очередь и возвращает
партии в обработку:

```text
{"msg":"pending batches recovered","count":48,"limit":64}
```

После терминального статуса (`published`/`failed`/`cancelled`) запись удаляется.
Поэтому рестарт больше не оставляет задания «висеть» в статусе `queued`.

Проверка:

```sql
-- должно быть 0 после публикации
SELECT count(*) FROM import_queue;
```

Если партия всё же застряла (например, её отменили до старта воркера):

```sql
-- поставить в очередь повторно и перезапустить market
INSERT INTO import_queue (batch_id, tenant_id)
SELECT id, tenant_id FROM import_batches WHERE id = '<batch-id>';
```

## 5. Очередь RabbitMQ, retry, DLQ

- Очередь `market.commands`, привязка к `ocenka.commands` по routing key
  `market.import.requested.v1`; payload — `{batch_id, resume_from_chunk?, dry_run?}`,
  объявления в сообщении не передаются.
- Потребитель: `libs/go/evt` (manual ack, prefetch 4, до 5 попыток, затем
  `.dlq`). Ack ставится после надёжной постановки в очередь воркеров; повторная
  доставка безопасна (lease + статус + inbox по `message_id`).
- Outbox: события `market.imported.v1`, `job.progress.v1`, `job.failed.v1`
  пишутся в PostgreSQL в одной транзакции с фиксацией партии; relay
  (`libs/go/outbox.Relay`) публикует и помечает. Без RabbitMQ сервис работает,
  события копятся в `outbox` (следите за `market`/`outbox` backlog).

Диагностика DLQ:

```bash
docker compose exec rabbitmq rabbitmqctl list_queues name messages consumers
# переотправка: вычитать из market.commands.dlq и опубликовать в ocenka.commands
docker compose exec rabbitmq rabbitmqadmin get queue=market.commands.dlq count=10
```

Переотправка руками (без секретов в логах): скопировать тело в
`ocenka.commands` с routing key `market.import.requested.v1`; сообщение
идемпотентно по `batch_id`/lease.

## 6. Replay из Parquet

Назначение: восстановить ClickHouse после потери/повреждения, не перечитывая
исходные CSV (и не завися от доступности raw).

```powershell
# тенант и партия — из PG: SELECT id, tenant_id, status FROM import_batches;
.\market.exe replay <batch_id> <tenant_id>
# или
docker compose run --rm market replay <batch_id> <tenant_id>
```

Что делает `replay`:

1. Проверяет наличие Parquet-манифестов партии.
2. Читает chunks из S3 (`ScopePath/.../chunk-*.parquet`) и вставляет в staging.
3. `InsertStaging` + checkpoint (status `inserted`).
4. `PublishBatch` + `FinalizePublish` (watermark = max observed_at).
5. Пересобирает витрины затронутых месяцев.

Свойства: `observation_id` не меняется, `insert_deduplication_token` и `FINAL`
не дают удвоить логический счётчик; повторный replay безопасен.

## 7. Backup/restore ClickHouse

> Не проверено в среде агента (нет доступа к ClickHouse). Команды приведены для
> ClickHouse 24.8; бакет backup должен быть отдельным (не публичным).

### 7.1. Backup

```sql
BACKUP DATABASE market TO S3(
  'https://minio:9000/ocenka-ch-backup/market-2026-11-25',
  'ocenka', '<S3_SECRET_KEY>', 'region'
) SETTINGS compression_method = 'zstd';
```

Плюс обязательно: `pg_dump` метаданных (owner), копия S3 raw/parquet и
`market.schema_migrations` (входит в backup БД). Согласованность: watermark —
единственный источник истины о видимости; backup ClickHouse должен
сопровождаться `pg_dump` таблицы `published_watermarks`.

### 7.2. Restore в отдельную среду

```sql
RESTORE DATABASE market AS market_restore FROM S3(...);
```

Затем: сверить `schema_migrations`, количество строк по партиям (`uniqExact`
по `observation_id`), watermark; при расхождении — replay недостающих партий
из Parquet. Приложение переключается на восстановленную БД после проверки
`/readyz` и сверки watermark.

### 7.3. Проверка полноты

```sql
-- для каждой партии: фактически записано vs счётчик PG
SELECT batch_id, uniqExact(observation_id) FROM market.listings_history GROUP BY batch_id;
SELECT id, rows_accepted FROM import_batches WHERE status='published';
```

## 8. Добавление диска/узла

1. **Диск.** Смонтировать новый том в каталог данных ClickHouse
   (`/var/lib/clickhouse`) или добавить путь в `<storage_configuration><disks>`.
   Перенос: `ALTER TABLE market.listings_history MOVE PARTITION '<YYYYMM>' TO DISK '<disk>'`,
   затем `SYSTEM RELOAD CONFIG`. Контроль — `system.parts`, `system.disks`.
2. **Узел (вертикально).** Увеличить CPU/RAM/диск; профиль `market_app`
   (`max_memory_usage`, `max_threads`) пересчитать от RAM.
3. **Репликация.** Single-node достаточен для P0. Переход на
   `ReplicatedMergeTree` требует ZooKeeper/ClickHouse Keeper, пересоздания
   таблиц (или `clone` + `ATTACH`), обновления DDL и проверки
   `insert_deduplication_token`/registry. **Не выполнять в P0 без отдельного
   ADR и стенда.**
4. **Шардирование** — только по измеренному дефициту и с распределённой
   таблицей; поиск/аналитика должны сохранять scope-фильтр на каждом шарде.

## 9. Мониторинг и тревоги

| Метрика | Тревога |
|---|---|
| `market_checkpoint_lag_seconds` | > 15 мин при наличии `running` — застрявшая партия/worker |
| `market_import_queue_depth` ≈ cap | backpressure: 503 на импорт, увеличить workers/уменьшить партии |
| `market_rejects_total{code}` резко растёт | изменился формат источника; смотреть quarantine |
| `market_active_parts` растёт без спада | merge backlog: проверить диск/IO |
| `market_lease_lost_total` > 0 | конкурирующие worker'ы/долгий lease |
| `market_query_duration_seconds{op="search"}` p95 | деградация запросов: EXPLAIN, кандидаты, витрины |
| диск < 20% | импорт приостановить (`cancel`/`resume` после очистки) |

`/readyz` отдаёт 503 при недоступности PostgreSQL/ClickHouse/S3 — это не
«здоровый» сервис, импорт и поиск в этот момент недоступны.

## 10. Типовые инциденты

| Симптом | Причина | Действие |
|---|---|---|
| `parser_init_failed` / `csv header has no external id` | нет колонки id или неверный delimiter/encoding | задать `encoding`, `delimiter`, `columns`; проверить header |
| `row_too_long` | строка > `MARKET_MAX_ROW_BYTES` | увеличить лимит осознанно или исправить источник |
| `decompressed size exceeds MARKET_MAX_DECOMPRESS_BYTES` | zip/gzip bomb или большой файл | увеличить лимит на доверенном источнике |
| `observation_identity_conflict` | один `observed_at`, разные данные (или переиспользован external_id) | исправить источник; при смене семантики — новая `normalization_version` + replay |
| `staging_verify_failed` | строки staging не совпали с принятыми (прерванная запись) | `resume` (chunk перезаписывается) |
| `publish_verify_failed` | история не совпала после publish | проверить `insert_deduplication_token`, registry, повторить `resume`/`replay` |
| `batch_active` при resume | партия уже обрабатывается | дождаться terminal или истечения lease |
| `queue_full` (503) | очередь импорта переполнена | уменьшить конкурентность/увеличить `MARKET_QUEUE_DEPTH` |
| поиск пуст, но импорт «published» | scope/tenant не совпал, `as_of` слишком ранний, фильтры | проверить `scope_key` партии, `as_of`, `watermark_at` |
| аналитика `empty=true` при ожидаемых данных | пустая выборка по фильтрам/валюте | проверить фильтры, `currencies`, даты |

## 11. Чек-лист приёмки импорта (AC07/AC21–AC28)

1. `market migrate` — без ошибок, `schema_migrations` заполнен.
2. Импорт фикстуры (CSV cp1251, `;`) — `published`, сверка счётчиков сходится.
3. Повтор файла — тот же `batch_id`, число строк истории не изменилось.
4. Поиск с geo/датой — непустой, есть `score`/`explanation`/`watermark_at`.
5. Другой tenant — 0 результатов и 404 на чужую партию.
6. `dry_run` — данные не видны.
7. Cancel+resume на большой партии — `published`, `uniq(observation_id) = accepted`.
8. Датасет — `ready`, есть `manifest_key`/`sha256`.
9. PostGIS — `geo/reference` возвращает синтетические регионы.
10. `tenant_id` в теле поиска → 422 `scope_injection_rejected`.
