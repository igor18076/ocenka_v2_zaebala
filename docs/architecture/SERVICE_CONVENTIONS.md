# Соглашения реализации (обязательны для всех шести сервисов)

Документ фиксирует технические правила, общие для `core`, `control`, `market`,
`valuation`, `intelligence`, `report`. Он дополняет ТЗ `AGENT_SPEC_v2.md` и
решения в `docs/architecture/` и не заменяет их.

## 1. Состав и порты

| Сервис | Стек | Внутренний порт | Env порта | Каталог |
|---|---|---|---|---|
| core | Go | 8081 | `HTTP_PORT` | `services/core` |
| control | Go | 8082 | `HTTP_PORT` | `services/control` |
| market | Go | 8083 | `HTTP_PORT` | `services/market` |
| valuation | Go | 8084 | `HTTP_PORT` | `services/valuation` |
| intelligence | Python | 8085 | `HTTP_PORT` | `services/intelligence` |
| report | Python | 8086 | `HTTP_PORT` | `services/report` |

Наружу опубликован только Caddy (`:8080`). Внешний API — `/api/v1/...` (только core),
внутренний — `/internal/v1/...` (только внутри docker-сети + служебный токен).

## 2. Общие технические правила

- JSON UTF-8. UUID — строкой. Время — UTC ISO 8601 (`2026-01-01T12:00:00Z`).
  Дата оценки — ISO `YYYY-MM-DD`. Деньги и decimal — **строкой** (`"23200000.00"`).
- Ошибки: RFC 9457 Problem Details, поля `type`, `title`, `status`, `detail`,
  `code`, `trace_id`, `field_errors[{field,code,message}]`. Без stack trace.
  Готовые хелперы: `libs/go/httpx` (Go), `app/problem.py` (Python).
- Каждый сервис обязан отдавать `/healthz` (живость) и `/readyz` (готовность:
  БД/брокер/S3, от которых зависит основная функция) и `/metrics` (Prometheus).
  Метрики не публикуются наружу.
- Каждый Go-бинарник поддерживает подкоманды: `serve` (по умолчанию),
  `migrate`, `healthcheck`. `docker compose` использует `healthcheck`.
- Логи — JSON в stdout, поля `time`, `level`, `msg`, `service`, `request_id`.
  Никаких документов, токенов, ПДн и содержимого файлов в логах.
- Секреты — только из env. Отсутствие обязательного секрета = падение на старте.
- Таймауты на все внешние вызовы (по умолчанию 10 s), лимиты тела запроса,
  bounded retry с backoff, отсутствие бесконечных повторов.
- Никаких `SELECT *` в коде, никакой конкатенации пользовательских значений в SQL.
  Разрешённые фильтры/сортировки — allowlist.

## 3. Базы данных

Один PostgreSQL, шесть логических БД. У каждой БД две роли:

- `ocenka_<svc>_owner` — владелец схемы, используется **только** командой `migrate`;
- `ocenka_<svc>` — runtime-роль: `SELECT/INSERT/UPDATE/DELETE`, без DDL,
  без `BYPASSRLS`.

Env: `DB_URL` (runtime DSN), `MIGRATE_DB_URL` (owner DSN, только для миграций;
в compose-сервисах приложения он не задаётся, а передаётся через
`docker compose run --rm -e MIGRATE_DB_URL=... <svc> migrate`).

Миграции:

- Go: `services/<svc>/migrations/NNNN_name.sql`, встроены через `embed`,
  применяются `pgdb.Migrate` (forward-only, checksum, advisory lock).
- Python: Alembic, `services/<svc>/migrations/versions/*.py`, команда
  `alembic upgrade head`.
- Одна миграция — одно логическое изменение. Откат описывается в runbook
  (forward-only: исправляющая миграция, а не downgrade на проде).

### RLS (обязательно для tenant-owned таблиц)

```sql
ALTER TABLE documents ENABLE ROW LEVEL SECURITY;
ALTER TABLE documents FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON documents
  USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
  WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);
```

Контекст задаётся `set_config('app.tenant_id', $1, true)` внутри транзакции
(`pgdb.Tenant`). Системный (общий) scope — **не NULL**, а фиксированный UUID
`00000000-0000-0000-0000-000000000000` в `tenant_id`, чтобы `NOT NULL` и
уникальные индексы работали одинаково.

## 4. Аутентификация

- Пользователь: OIDC Authorization Code + PKCE (Dex), сессия в cookie
  `ocenka_session` (HttpOnly, SameSite=Lax, Secure по env), серверное хранение
  в `control.sessions`, отзыв — `POST /internal/v1/sessions/{id}/revoke`.
- Core — единственный, кто принимает cookie. Core проверяет сессию в control
  (`POST /internal/v1/sessions/validate`), получает `actor_id`, `tenant_id`,
  `roles`, `permissions` и **сам** передаёт их внутренним сервисам.
- Внутренние вызовы: `Authorization: Bearer $INTERNAL_SERVICE_TOKEN` +
  заголовки `X-Actor-Id`, `X-Tenant-Id`, `X-Roles`, `X-Permissions`,
  `X-Request-Id`, `X-Caller-Service`. `X-Tenant-Id` из интернета не принимается
  ни одним сервисом. Проверка — `authz.InternalAuth`.
- Пользователь в нескольких организациях: активная организация хранится в
  сессии (`control.sessions.tenant_id`) и меняется
  `POST /api/v1/me/active-organization` (проверка членства).

Роли: `platform_admin`, `org_admin`, `appraiser` (роль `reviewer` удалена;
её права утверждения и финализации перешли оценщику, один оценщик проходит
цикл проекта).
Разрешения (deny by default): `project.read`, `project.write`, `document.write`,
`evidence.write`, `evidence.approve`, `comparable.write`, `comparable.approve`,
`calculation.run`, `calculation.approve`, `draft.write`, `validation.run`,
`report.finalize`, `report.read`, `org.manage`, `license.manage`,
`market.import`, `market.read`, `knowledge.manage`, `audit.read`, `platform.admin`.

Правило `project_owner` (authorize): при переданном `project_owner_id`, не
равном `actor_id`, действие над проектом в своей организации разрешено
`org_admin` и `appraiser`. После объединения роли `reviewer` в `appraiser`
оценщик наследует возможность утверждать/финализировать проекты коллег;
изоляция организаций по-прежнему обеспечивается членством и RLS. Core сейчас
передаёт `project_owner_id=nil`, поэтому на уровне API ограничение фактически
не применяется.

## 5. Внешний API (через core)

Полный контракт — `contracts/openapi/core.v1.yaml`. Правила:

- список — `?limit=&cursor=`, ответ `{"items":[...],"next_cursor":"..."}`
  со стабильной сортировкой;
- изменение — `expected_revision` в теле **или** `If-Match`; конфликт → 409/412;
- создание — `X-Idempotency-Key` (обязателен для POST, создающих сущность или
  дорогую операцию); повтор с тем же ключом возвращает тот же результат;
- 202 Accepted для длительных операций, тело — `{"job_id": "..."}`;
- удаление утверждённых версий запрещено (409), архивирование — PATCH.

## 6. Внутренний API (обязательные маршруты)

Каждый внутренний маршрут: `Bearer` служебный токен + tenant/actor контекст.

| Сервис | Маршруты |
|---|---|
| control | `POST /internal/v1/authorize`, `POST /internal/v1/sessions`, `POST /internal/v1/sessions/validate`, `POST /internal/v1/sessions/revoke`, `POST /internal/v1/quota/reservations`, `POST /internal/v1/quota/commit`, `POST /internal/v1/quota/release`, `GET /internal/v1/tenants/{id}`, `GET /internal/v1/entitlements` |
| market | `POST /internal/v1/search`, `POST /internal/v1/analytics`, `GET /internal/v1/observations/{id}`, `POST /internal/v1/imports`, `GET /internal/v1/imports/{id}`, `POST /internal/v1/imports/{id}/cancel`, `GET /internal/v1/imports/{id}/errors`, `GET /internal/v1/imports/{id}/manifest` |
| valuation | `GET /internal/v1/methods`, `GET /internal/v1/methods/{code}`, `POST /internal/v1/calculations`, `GET /internal/v1/calculations/{id}`, `POST /internal/v1/calculations/verify` |
| intelligence | `POST /internal/v1/knowledge/retrieve`, `POST /internal/v1/extract`, `POST /internal/v1/generate`, `POST /internal/v1/validate`, `GET /internal/v1/models`, `POST /internal/v1/inference` |
| report | `GET /internal/v1/templates`, `POST /internal/v1/reports`, `GET /internal/v1/reports/{id}`, `GET /internal/v1/reports/{id}/artifacts/{format}` |

Длительные операции запускаются **только** сообщением в брокер; HTTP-вызов и
публикация команды для одной операции одновременно не делаются.

## 7. События и задания

- Exchange `ocenka.events` (topic) — доменные события; `ocenka.commands`
  (direct) — команды; `ocenka.dlx` — мёртвые письма. Всё durable, сообщения
  persistent, publisher confirms, manual ack.
- Routing keys версионируются: `document.extract.requested.v1`,
  `document.extracted.v1`, `market.import.requested.v1`, `market.imported.v1`,
  `comparables.search.requested.v1`, `comparables.found.v1`,
  `valuation.requested.v1`, `valuation.completed.v1`,
  `generation.requested.v1`, `draft.generated.v1`,
  `validation.requested.v1`, `validation.completed.v1`,
  `report.requested.v1`, `report.draft.created.v1`, `report.finalized.v1`,
  `job.failed.v1`, `job.progress.v1`.
- Очереди: `<service>.commands` (свой `.retry` и `.dlq` объявляются
  библиотекой `libs/go/evt`). Core дополнительно объявляет `core.events`
  для результатов.
- Конверт — `contracts/events/envelope.v1.schema.json`. Payload — по
  `contracts/events/messages.v1.schema.json`.
- Публикация только через Transactional Outbox: доменное изменение и строка
  outbox — в одной транзакции; relay (`libs/go/outbox.Relay`) отправляет и
  помечает. Потребители дедуплицируют по `message_id` в таблице `<svc>.inbox`
  (`outbox.Seen`). At-least-once, не exactly-once.
- Отмена не удаляет историю: job переходит в `cancel_requested`, затем
  `cancelled`; результат отменённой задачи игнорируется.

## 8. Формат задания (jobs)

`jobs` принадлежит core: `id`, `tenant_id`, `project_id`, `type`, `status`
(`queued|running|succeeded|failed|cancel_requested|cancelled`), `progress`,
`input_revision`, `result_ref`, `error_code`, `error_detail`, `attempts`,
`correlation_id`, `created_at`, `updated_at`, `finished_at`.
Результат задачи со `input_revision` меньше текущей ревизии проекта
не применяется (409 + запись в аудит).

## 9. Тестирование (обязательный минимум на каждый сервис)

- `go test ./...` / `pytest -q`: unit-тесты доменной логики и валидации.
- Интеграционные тесты против реальных контейнеров (`tests/integration`):
  реальный PostgreSQL/ClickHouse/MinIO/RabbitMQ из `compose.test.yaml`,
  отдельные БД/очереди/бакеты. Никаких моков вместо инфраструктуры.
- Контрактные тесты: ответы соответствуют `contracts/openapi/*.yaml`.
- Тесты обязаны проверять отрицательные сценарии: чужой tenant, отсутствие
  прав, конфликт ревизий, повтор сообщения, недопустимый файл.
- Внешние платные API (LLM, OCR, платёжные) в тестах не вызываются:
  проверяется отсутствие модели/ключа и корректная честная деградация.

## 10. Dockerfile (Go)

```dockerfile
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY libs ./libs
COPY services/core ./services/core
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/core ./services/core/cmd/core

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/core /app/core
USER nonroot:nonroot
ENTRYPOINT ["/app/core"]
```

Python-сервисы: `python:3.13-slim`, непривилегированный пользователь,
`requirements.txt` с точными версиями (lock), установка без кеша pip,
`HEALTHCHECK` не требуется (задан в compose), `tini`/`--init` для сигналов.

## 11. Ограничения окружения (важно для агента)

- Go-кеш и кеш модулей **вне** рабочей папки недоступен для записи в песочнице.
  Все Go-команды запускаются с переменными:
  `GOCACHE=.cache/go-build`, `GOMODCACHE=.cache/gomod`, `GOPATH=.cache/gopath`,
  `GOTMPDIR=.cache/tmp` (см. `scripts/dev/goenv.ps1`, `scripts/dev/goenv.sh`).
- Сеть доступна только в полном режиме доступа; `go mod tidy` и `docker pull`
  выполняются явно, а не внутри тестов.
- Каталог `.git` недоступен для записи в ограниченном режиме.
