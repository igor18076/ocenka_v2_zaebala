# Runbook: DLQ, повторные попытки и зависшие задания

## Топология

- `ocenka.events` (topic) — доменные события; `ocenka.commands` (direct) — команды;
  `ocenka.dlx` — мёртвые письма.
- Очереди: `<service>.commands`, `<service>.commands.retry` (TTL 30 s),
  `<service>.commands.dlq`.
- Параметры повторов: `x-retry-count`, максимум 5 попыток
  (`libs/go/evt`, `defaultMaxTry`). После исчерпания — DLQ.

## Переподключение к брокеру

Go-сервисы (`core`, `control`, `market`, `valuation`) переподключаются к
RabbitMQ автоматически: экспоненциальный backoff (1 s → 30 s, до 30 попыток),
после соединения топология переобъявляется, потребители перезапускаются.
Событие фиксируется в логах (`rabbitmq reconnected`). Python-сервисы
(`intelligence`, `report`) используют `aio_pika` robust-connection с тем же
поведением.

Проверка: `docker compose restart rabbitmq`, затем `make test-e2e` — сценарий
должен пройти без перезапуска прикладных сервисов. Если сервис не
переподключился, `GET /readyz` вернёт 503, а в outbox будут копиться
неопубликованные события.

## Диагностика

```bash
# состояние очередей
docker compose exec rabbitmq rabbitmqctl list_queues name messages_ready messages_unacknowledged

# содержимое DLQ (без ack, только чтение)
docker compose exec rabbitmq rabbitmqadmin --username "$RABBITMQ_USER" --password "$RABBITMQ_PASSWORD" \
  get queue=core.commands.dlq count=10 ackmode=ack_requeue_false

# задания в состоянии failed
docker compose exec postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_core -c \
  "SELECT id, type, status, attempts, error_code, updated_at FROM jobs WHERE status IN ('failed','cancel_requested') ORDER BY updated_at DESC LIMIT 20;"
```

## Повтор

1. Устранить причину (см. `error_code` в `jobs`/DLQ payload).
2. Явный повтор задания через API:
   `POST /api/v1/jobs/{id}/retry` (право `project.write`).
   Повтор идемпотентен: `inbox`-дедупликация по `message_id` не даст применить
   результат дважды.
3. Повтор сообщения из DLQ (управляемый):
   ```bash
   docker compose exec rabbitmq rabbitmqadmin --username "$RABBITMQ_USER" --password "$RABBITMQ_PASSWORD" \
     publish exchange=ocenka.dlx routing_key=<service>.commands.dlq \
     payload="$(cat message.json)" properties='{"delivery_mode":2}'
   ```
   Перепубликовать в основную очередь: `publish exchange="" routing_key=<service>.commands`.

## Зависшие задания

- Heartbeat/lease: задание без обновления `jobs.updated_at` дольше
  `JOB_LEASE_TIMEOUT` (по умолчанию 15 мин) переводится в `failed` с кодом
  `lease_expired`; повтор — вручную.
- После рестарта worker: незавершённые задачи переопубликовываются из
  `jobs` (status `running` и истёкший lease) — см. реализацию сервиса.

## Отмена

`POST /api/v1/jobs/{id}/cancel` → `cancel_requested`; обработчик проверяет флаг
и завершает работу в безопасной точке, статус `cancelled`. История не удаляется;
частичный результат помечается как неполный.

## Что запрещено

- Бесконечно retry'ить постоянные ошибки (валидация, 4xx).
- Удалять сообщения из DLQ без разбора.
- Сбрасывать очередь `*.commands` при живых заданиях.
