# Мониторинг (Prometheus + Grafana)

Профиль мониторинга отдельный: при обычной разработке он не запускается и не
тратит RAM. Порты публикуются только на loopback.

## Запуск

```bash
docker compose -f compose.yaml -f compose.monitoring.yaml up -d prometheus grafana
# Prometheus  http://127.0.0.1:9090
# Grafana     http://127.0.0.1:3000  (admin / GRAFANA_ADMIN_PASSWORD из .env)
```

Остановка:

```bash
docker compose -f compose.yaml -f compose.monitoring.yaml stop prometheus grafana
```

> Оба файла compose обязательны: профиль мониторинга подключается к сетям
> `app`/`data`, иначе Prometheus не резолвит имена сервисов.

## Что собирается

| Job | Источник | Метрики |
|---|---|---|
| `ocenka-core/control/market/valuation` | Go-сервисы `/metrics` | `http_requests_total`, `http_request_duration_seconds` (histogram), `http_request_errors_total`, runtime-метрики Go |
| `ocenka-intelligence/report` | Python `/metrics` | `*_http_requests_total`, `*_http_request_duration_seconds`, предметные счётчики (извлечения, отчёты) |
| `clickhouse` | `clickhouse:9363/metrics` | `ClickHouseMetrics_*`, `ClickHouseAsyncMetrics_*` (parts, merges, диск, память) |
| `rabbitmq` | `rabbitmq:15692/metrics` | очереди, сообщения, потребители, повторные доставки |
| `market` (доменные) | `/metrics` | `market_import_queue_depth`, `market_import_rows_per_second`, `market_publish_total`, `market_active_parts`, `market_query_duration_seconds`, `market_duplicates_total`, `market_rejects_total`, `market_bytes_total`, `market_checkpoint_lag_seconds` |

Prometheus-плагин RabbitMQ включается один раз и сохраняется в томе:

```bash
docker compose exec -T rabbitmq rabbitmq-plugins enable rabbitmq_prometheus
```

## Дашборд

`infrastructure/monitoring/grafana/dashboards/ocenka-overview.json` (provisioning,
папка «Ocenka») — панели по ТЗ §13:

- доступность сервисов, RPS, доля 5xx, очередь импорта;
- p50/p95/p99 HTTP по сервисам;
- p95 поиска и аналитики рынка с ориентирами SLO 2 с / 5 с;
- скорость импорта и глубина очереди;
- активные парты ClickHouse и максимум партов в партиции;
- RSS процессов, сообщения и потребители RabbitMQ;
- таблица активных алертов.

## Алерты

`infrastructure/monitoring/prometheus/alerts.yml`:

- `ServiceDown`, `HighHttpErrorRate` (>5% 5xx), `HighHttpLatencyP95` (>2 с);
- `MarketSearchLatencyP95` (>2 с, critical), `MarketAnalyticsLatencyP95` (>5 с);
- `MarketImportQueueGrowing` (>50, 15 мин), `MarketImportFailures`,
  `MarketActivePartsHigh` (>8000);
- `ClickHouseMergeBacklog` (>300 партов в партиции), `ClickHouseDiskLow` (<15%);
- `RabbitMQQueueBacklog` (>100 сообщений), `RabbitMQNoConsumers` (критично —
  именно этот случай ломал E2E после пересоздания брокера).

Метки намеренно низкокардинальные: `service`, `job`, `route`, `status`. ID
проектов и пользователей в метрики не попадают.

## Логи

Структурированные JSON-логи, поля `service`, `request_id`, `correlation_id`,
`job_id`, `batch_id` (см. `docker compose logs -f <service>`). Секреты и
содержимое документов в логи не пишутся: токены маскируются, тела запросов не
логируются.

## Ограничения

- Host-метрики (CPU/RAM/IO хоста) не собираются node-exporter'ом — на Windows
  он не даёт сопоставимых данных. Для локальных испытаний ресурсы снимаются
  через `docker stats` и фиксируются в отчётах (`docs/performance/`).
- Метрики MinIO не скрейпятся: требует токена и не входит в обязательный
  минимум §13; состояние S3 проверяется healthcheck'ом и backup-тестами.
- Retention Prometheus — 15 дней, данные хранятся в томе `prometheus-data`.
