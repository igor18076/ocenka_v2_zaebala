# Core Service (Application Core / BFF)

Сервис `services/core`, порт **8081**, единственный внешний HTTP API платформы
(`/api/v1/...`). Оркестрирует сквозной процесс оценки, владеет проектами,
объектами, заданиями, документами, фактами, аналогами, расчётами (как
метаданными версий), черновиками, проверками, отчётами (метаданные),
заданиями, аудитом и уведомлениями.

Связанные документы: `docs/AGENT_SPEC_v2.md` (§4.1, §5, §5.1, §7, §12),
`docs/architecture/SERVICE_CONVENTIONS.md`, `docs/architecture/DATA_OWNERSHIP.md`,
контракт — `contracts/openapi/core.v1.yaml`, события — `contracts/events/*.json`.

---

## 1. Состав и запуск

```text
services/core/
  cmd/core/main.go          # подкоманды: serve (default), migrate, healthcheck, seed-demo
  cmd/core/seed.go          # синтетический демо-проект (идемпотентно)
  internal/config           # конфигурация только из env
  internal/domain           # статусы/переходы, permissions, валидация, input_hash
  internal/store            # pgx: агрегаты, ревизии, задания, outbox/inbox, аудит
  internal/api              # маршруты, middleware, обработчики, BFF-прокси
  internal/clients          # control/market/valuation/intelligence/report, breaker
  internal/worker           # потребитель core.events
  internal/storage          # S3 (MinIO) для документов
  testsupport               # harness для интеграционных тестов
  migrations/0001..0004     # схема, RLS, append-only аудит, инварианты (embed)
  Dockerfile
```

```powershell
. .\scripts\dev\goenv.ps1
go build ./services/core/...
go test  ./services/core/...
# миграции (владелец схемы):
$env:MIGRATE_DB_URL = "postgres://ocenka_core_owner:...@127.0.0.1:5432/ocenka_core?sslmode=disable"
go run ./services/core/cmd/core migrate
# демо-данные (после control seed-demo), идемпотентно:
go run ./services/core/cmd/core seed-demo
```

В compose core запускается как `serve`; healthcheck — `/app/core healthcheck`
(GET `/readyz` на локальном порту).

### Переменные окружения

| Переменная | Обяз. | Назначение |
|---|---|---|
| `HTTP_PORT` | нет (8081) | порт HTTP |
| `DB_URL` | да | runtime-роль `ocenka_core` (RLS) |
| `MIGRATE_DB_URL` | для `migrate` | роль-владелец `ocenka_core_owner` |
| `INTERNAL_SERVICE_TOKEN` | да | Bearer для внутренних вызовов; из него же выводится ключ подписи cookie |
| `RABBITMQ_URL` | да | брокер |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`, `OIDC_REDIRECT_URL` | да | Dex |
| `PUBLIC_BASE_URL` | да | origin для CSRF-проверки и redirect |
| `SESSION_COOKIE_SECURE` | нет (false) | `Secure` у cookie |
| `SESSION_COOKIE_NAME` | нет (`ocenka_session`) | имя cookie |
| `CORE_DEFAULT_TENANT_ID` | нет | организация по умолчанию для `/auth/login` без `?tenant=` |
| `CONTROL_URL`, `MARKET_URL`, `VALUATION_URL`, `INTELLIGENCE_URL`, `REPORT_URL` | нет | внутренние адреса |
| `S3_ENDPOINT`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `S3_BUCKET_CORE` | да | документы |
| `CORE_MAX_UPLOAD_BYTES` | нет (50 МиБ) | лимит размера файла |
| `CORE_UPSTREAM_TIMEOUT` | нет (10s) | таймаут внутренних вызовов |
| `CORE_IDEMPOTENCY_TTL` | нет (24h) | срок хранения ключей идемпотентности |
| `CORE_OUTBOX_INTERVAL` | нет (2s) | период relay |
| `CORE_SEED_TENANT_ID`, `CORE_SEED_USER_ID` | нет | для `seed-demo` (по умолчанию демо-организация/оценщик control) |

Отсутствие обязательной переменной — ошибка старта (кроме `healthcheck`).

---

## 2. Аутентификация (OIDC Authorization Code + PKCE)

1. `GET /api/v1/auth/login?tenant=<uuid>&next=/path`
   - control создаёт сессию только в конкретной организации, поэтому `tenant`
     обязателен (иначе берётся `CORE_DEFAULT_TENANT_ID`; если и он пуст — 400
     `tenant_required`).
   - генерируются `state` и `code_verifier` (PKCE S256), кладутся в **подписанную**
     HttpOnly cookie `ocenka_oidc_state` (HMAC-SHA256, ключ = HMAC от
     `INTERNAL_SERVICE_TOKEN`, TTL 10 минут), пользователь уходит 302 на Dex.
2. `GET /api/v1/auth/callback?code&state`
   - проверка подписи и срока cookie, сверка `state`;
   - обмен кода (`oidcx.Exchange`): подпись, issuer, audience, срок ID token;
   - `POST control /internal/v1/sessions` → серверная сессия;
   - устанавливается cookie `ocenka_session` (**HttpOnly, SameSite=Lax, Secure по env,
     Path=/**), state-cookie удаляется, redirect на `next` (только относительный путь).
   - Токены **никогда** не попадают в URL.
3. `POST /api/v1/auth/logout` → `POST control /internal/v1/sessions/revoke {token}`,
   cookie удаляется, 204. Аудит `auth.logout`.
4. `GET /api/v1/me` собирается из ответа `sessions/validate`: пользователь,
   активная организация, членства, роли, permissions, статус лицензии.
5. `POST /api/v1/me/active-organization` → `sessions/active-tenant`; control
   **ротирует токен**, core заменяет cookie новым значением.

Сессия проверяется в control на **каждом** запросе (без кеша: отзыв доступа
действует немедленно). `validate` всегда отвечает 200; `valid=false` →
core отдаёт 401 `session_invalid` с причиной в `detail`.

### Авторизация

- Каждый маршрут объявляет permission (deny by default), проверка идёт по
  `permissions` из `validate`.
- Дополнительно на **изменяющие** запросы вызывается `POST control /internal/v1/authorize`
  (лицензия, подписка, членство, владение проектом). Отказ → 403 с `code = reason`.
- CSRF: `SameSite=Lax` + проверка `Origin`/`Sec-Fetch-Site` для POST/PUT/PATCH/DELETE;
  чужой Origin → 403 `csrf_rejected`.
- `X-Tenant-Id` из интернета не принимается: tenant берётся только из сессии.

---

## 3. Изоляция tenant (IDOR)

- Все tenant-owned таблицы: `tenant_id NOT NULL`, `ENABLE + FORCE ROW LEVEL SECURITY`,
  политика `tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid`.
  Контекст выставляется `pgdb.Tenant` внутри транзакции и не протекает через пул.
- Каждый объект дополнительно проверяется приложением: запрос чужого
  проекта/документа/задания возвращает **404** (не 403) — существование чужого
  объекта не раскрывается.
- Факт попытки пишется в `audit_events` (`action = <область>.not_found`,
  `result = denied`, `metadata.reason = not_found_or_foreign`, `request_id`, `ip`).
  Так как RLS скрывает чужие строки, «не найден» и «чужой» неразличимы — это
  осознанное решение, а не отсутствие проверки.

---

## 4. Данные

Миграции: `migrations/0001_init.sql` (схема), `0002_rls.sql` (RLS FORCE),
`0003_audit_append_only.sql` (GRANT только INSERT/SELECT + триггер), 
`0004_invariants.sql` (неизменяемость утверждённого снимка аналога и расчёта,
`updated_at`).

Таблицы: `projects`, `project_revisions`, `assets`, `assignments`, `documents`,
`document_extractions`, `evidence`, `evidence_conflicts`, `comparable_snapshots`,
`calculations`, `drafts`, `validations`, `reviews`, `jobs`, `job_events`,
`idempotency_keys`, `audit_events`, `notifications`, `outbox`, `inbox`,
`reports`, `report_artifacts`.

Композитные FK `(tenant_id, parent_id)` исключают межтенантные связи внутри БД.
Индексы начинаются с `tenant_id`; уникальности:
`projects(tenant_id, code)`, `project_revisions(project_id, revision)`,
`documents(project_id, sha256, kind)`, `assignments(project_id)`,
`comparable_snapshots(project_id, observation_id)`,
`evidence_conflicts(project_id, field_key) WHERE resolution='pending'`,
`report_artifacts(report_id, format)`.

> Отличие от `DATA_OWNERSHIP.md`: `reports`/`report_artifacts` в `ocenka_core`
> — это **проекция метаданных** отчётов (id, ревизия, статус, формат, sha256,
> размер, s3_key). Бинарные файлы принадлежат report service (bucket
> `ocenka-report`), core их не хранит и не изменяет. Без этой проекции
> невозможно отдать `GET /projects/{id}/reports` и проверить права до выдачи
> файла. Схема `ocenka_report` при этом остаётся источником истины у report.

### Ревизии

- `projects.revision` увеличивается на каждое значимое изменение входа:
  правка проекта, создание/изменение объекта, задание, загрузка документа,
  создание/решение по факту, создание/решение по аналогу, применение результата
  извлечения/поиска аналогов.
- На каждую ревизию пишется неизменяемый снимок `project_revisions.snapshot`
  (проект, объекты, задание, документы, факты, аналоги).
- Изменение входа после утверждения не удаляет старые результаты: расчёты
  прошлых ревизий остаются в истории (утверждённые не переписываются),
  `computed`/`pending` помечаются `superseded`.
- Все предварительные условия проверяются по `expected_revision` (тело) или
  `If-Match` (заголовок). `expected_revision` → **409**, `If-Match` → **412**.

---

## 5. Документы

`POST /projects/{id}/documents` (multipart, поле `file`, необязательное `kind`):

1. Allowlist MIME: pdf, docx, xlsx, png, jpg. Тип определяется **по магическим
   байтам**, расширение и клиентский Content-Type не учитываются; для OOXML
   проверяется наличие частей `word/`/`xl/`. Неизвестное → 415.
2. Чтение потоковое: первые 64 КиБ для sniffing, далее `io.MultiReader` +
   `limitedReader` (`CORE_MAX_UPLOAD_BYTES`, превышение → 413). S3-ключ
   строится из UUID: `tenant_id/project_id/document_id/filename(sanitized)`,
   поэтому path traversal невозможен.
3. `sha256` считается по потоку (`s3x.PutUnknownSize`), размер сверяется.
4. Строка БД создаётся как `pending`, затем в той же транзакции переходит в
   `available` (`verified_at`). При любой ошибке объект удаляется из S3.
5. Дедупликация: `UNIQUE(project_id, sha256, kind)` → 409 `document_duplicate`
   (в `detail` — id существующего документа), загруженный объект удаляется.
6. `rejected` + `rejection_reason` — для отказа после проверки
   (`Store.RejectDocument`); отказ не оставляет «мертвых» объектов.

`GET .../content` — только после проверки прав и статуса `available`; поток из
S3, `Content-Disposition: attachment`, `nosniff`, `Content-Security-Policy: sandbox`,
`ETag = sha256`.

`POST .../extract` (требует `X-Idempotency-Key`) → 202 `{job_id}` + outbox
`document.extract.requested.v1`.

---

## 6. Факты и конфликты

- Типизированное значение (`string|number|money|date|bool|enum`), единица,
  валюта, источник (`document|manual|market|calculation`), страница/фрагмент,
  confidence, автор/время, статус проверки.
- Новый факт по тому же `field_key` с **иным** значением не перезаписывает
  прежний: оба (и все прочие конфликтующие) переводятся в `conflict`,
  создаётся запись `evidence_conflicts` (`resolution=pending`,
  `evidence_ids`), пишется аудит `evidence.conflict_detected`.
- Разрешение обязательно экспертом (permission `evidence.approve`):
  утверждение одного факта фиксирует его, остальные участники отклоняются с
  `superseded_by`; конфликт переходит в `resolution=chosen`, `chosen_evidence_id`.
  Отклонение факта сужает список участников; пока есть `conflict`-факты,
  `requireApprovedEvidence` блокирует расчёт/переход.
- `GET /projects/{id}/evidence/conflicts` — список конфликтов для UI.
- Пока есть `proposed`/`conflict`, переход `EVIDENCE_REVIEW → COMPARABLE_REVIEW`
  не выполняется; он происходит автоматически, когда все факты рассмотрены.

---

## 7. Аналоги

- Поиск: `POST /projects/{id}/comparables/search` (202, job) → outbox
  `comparables.search.requested.v1`; результат `comparables.found.v1` создаёт
  кандидатов `proposed` с `rank`, `score`, `score_explanation` и полным
  `snapshot` исходных полей.
- Ручное добавление: `POST /projects/{id}/comparables` (`snapshot` обязателен).
- `PATCH /comparables/{id}` (permission `comparable.approve`): утверждение
  фиксирует **неизменяемый** снимок (`snapshot`, `source`, `source_url`,
  `observed_at`, `observation_id`, `selection_reason`, `approved_by/at`).
  Повторный импорт рынка снимок не меняет — это гарантирует триггер
  `comparable_snapshot_immutable` (UPDATE snapshot у `approved` → ошибка).
- Когда все кандидаты рассмотрены и есть ≥1 утверждённый, проект переходит
  `COMPARABLE_REVIEW → CALCULATING`.

---

## 8. Расчёт

`POST /projects/{id}/calculations` (permission `calculation.run`, обязательный
`X-Idempotency-Key`) требует: статус `CALCULATING`, утверждённые факты и
аналоги, заполненный объект.

Собирается **неизменяемый вход**: проект+ревизия, объект, задание, утверждённые
аналоги (snapshot, source, observed_at, observation_id, `adjustments` из
снимка), параметры методики и `overrides`, `valuation_date`, `method{code,version}`.
`input_hash` = sha256 канонического JSON (ключи отсортированы, числа без потери
точности — `domain.InputHash`). Вход хранится в `calculations.request_input` и
не меняется.

Событие `valuation.requested.v1`: `{calculation_request_id (id строки core),
method_code, method_version, input}`. Результат `valuation.completed.v1`
обновляет строку (status `computed`, `result`, `warnings`, внешний
`calculation_id`). При наличии `calculation_id` core дополнительно забирает
детальный результат из `GET valuation /internal/v1/calculations/{id}`
(если valuation недоступен — остаётся итог из события, без потери данных).

Утверждение `POST .../calculations/{id}/approve` (permission
`calculation.approve`): требует, чтобы `calculations.revision ==
projects.revision`, утверждённых фактов и аналогов **той же ревизии**; при
успехе пишется `reviews(subject_type=calculation)` и переход
`CALCULATION_REVIEW → DRAFTING`. Ручное изменение параметров — это новый
`POST /calculations` (новая версия), старая не переписывается (триггер
`calculation_immutable`).

---

## 9. Черновики, проверка, финализация, отчёты

- `POST /projects/{id}/drafts` (202) → `generation.requested.v1` с
  утверждёнными фактами и снимком расчёта. `draft.generated.v1` сохраняет
  секции и `evidence_refs`.
- `PATCH /projects/{id}/drafts/{draft_id}` — ручная правка: причина
  **обязательна** (422 `reason_required`), неизвестные `evidence_id`
  отклоняются (422 `unknown_evidence_refs`), пишется аудит `draft.edited`.
- `POST /projects/{id}/validations` (202) → `validation.requested.v1`.
  `validation.completed.v1` сохраняет протокол (`findings: code/severity/message/
  location/evidence_ids`). `failed` возвращает проект `VALIDATING → DRAFTING`.
- `POST /projects/{id}/reviews` фиксирует решение по объекту
  (`evidence|comparable|calculation|draft|report`); нужное permission зависит от
  типа. Утверждение `draft` требует успешной проверки именно этого черновика и
  переводит `VALIDATING → REPORT_REVIEW`; отклонение — `→ DRAFTING`.
- `POST /projects/{id}/reviews/finalize` (permission `report.finalize`):
  только из `REPORT_REVIEW`, при утверждённом расчёте текущей ревизии и
  успешной проверке текста; предупреждения (`status=warnings`) требуют явного
  `acknowledged_findings` (иначе 422 `warnings_require_decision`).
  `decision=approved` → `FINALIZING` + финальный отчёт (202);
  `decision=rejected` → `DRAFTING` (200 + Review).
- `POST /projects/{id}/reports` (stage `draft`) фиксирует снимок и публикует
  `report.requested.v1`; `report.finalized.v1` сохраняет метаданные артефактов
  и переводит `FINALIZING → FINALIZED` для `stage=final`. Старые отчёты
  сохраняются при новых ревизиях.
- `GET /projects/{id}/reports/{report_id}/artifacts/{format}` — проверка прав →
  поток из `GET report /internal/v1/reports/{report_id}/artifacts/{format}`.

---

## 10. Статусы проекта

Диаграмма §7 ТЗ: `DRAFT → EVIDENCE_REVIEW → COMPARABLE_REVIEW → CALCULATING →
CALCULATION_REVIEW → DRAFTING → VALIDATING → REPORT_REVIEW → FINALIZING →
FINALIZED`, плюс возвраты и `ARCHIVED`. Таблица переходов —
`internal/domain/workflow.go` (единственный источник истины, покрыт тестами).

| Событие | Переход |
|---|---|
| создан | `DRAFT` |
| загружен документ / создан факт | `DRAFT → EVIDENCE_REVIEW` |
| все факты рассмотрены | `EVIDENCE_REVIEW → COMPARABLE_REVIEW` |
| все аналоги рассмотрены, ≥1 утверждён | `COMPARABLE_REVIEW → CALCULATING` |
| расчёт завершён | `CALCULATING → CALCULATION_REVIEW` |
| расчёт утверждён | `CALCULATION_REVIEW → DRAFTING` |
| запущена проверка | `DRAFTING → VALIDATING` |
| проверка с ошибками | `VALIDATING → DRAFTING` |
| текст утверждён | `VALIDATING → REPORT_REVIEW` |
| текст отклонён / ревизия отклонена | `→ DRAFTING` |
| финализация | `REPORT_REVIEW → FINALIZING` |
| финальный отчёт готов | `FINALIZING → FINALIZED` |
| архивирование | любой → `ARCHIVED` (обратно — `status_before_archive`) |

Переход выполняется атомарно: `UPDATE ... WHERE status = <from>`, запись
`audit_events`, уведомление ответственному и outbox-событие
`project.status_changed.v1` в одной транзакции. Запрещённый переход → 409
`invalid_transition`.

> `project.status_changed.v1` — доменное событие core; другие сервисы его не
> потребляют (topic exchange, нет привязок). Payload-схему следует добавить в
> `contracts/events/messages.v1.schema.json` (файл вне зоны ответственности core).

---

## 11. Задания (jobs)

Модель: `id, tenant_id, project_id, type, status, progress, input_revision,
result_ref, error_code, error_detail, attempts, correlation_id, created_at,
updated_at, finished_at` — плюс `request_type`/`request_payload` для повтора.

- Состояния: `queued | running | succeeded | failed | cancel_requested | cancelled`.
- `POST /jobs/{id}/retry` — только `failed|cancelled`: повторно публикует
  сохранённую команду (новый `message_id`), `attempts+1`, статус `queued`.
- `POST /jobs/{id}/cancel` — `queued → cancelled`, `running → cancel_requested`;
  результат отменённой задачи игнорируется. История не удаляется.
- `input_revision` фиксируется при создании. Если в момент применения
  результата `input_revision < projects.revision`, результат **не применяется**:
  задание → `failed/stale_revision`, аудит `*.stale_revision` (`result=rejected`),
  уведомление инициатору. HTTP-аналог — 409 `stale_calculation`.
- Дубликаты сообщений отсекаются `inbox(message_id)` в той же транзакции, что
  и применение; повтор не создаёт фактов/аналогов/расчётов дважды.

---

## 12. События и интеграция (точные поля)

Публикация — только через Transactional Outbox (`outbox`, relay
`libs/go/outbox.Relay`, интервал `CORE_OUTBOX_INTERVAL`). Команды идут в
exchange `ocenka.commands` (direct), routing key = тип события.

| Routing key | Payload (ровно по `messages.v1.schema.json`) |
|---|---|
| `document.extract.requested.v1` | `document_id, s3_bucket, s3_key, mime, sha256` |
| `comparables.search.requested.v1` | `search_id (=job_id), asset{kind, area_m2, region_code?, city?, lat?, lon?, valuation_date?}, filters{price_min?, price_max?, area_min?, area_max?, radius_m?, limit?}, allow_future_observations=false` |
| `valuation.requested.v1` | `calculation_request_id (=id строки core), method_code, method_version, input{project, asset, assignment?, comparables[], method, parameters, valuation_date}` |
| `generation.requested.v1` | `draft_request_id (=id черновика), template_code, facts[], calculation{id,input_hash,method_code,method_version,result}, context{revision,evidence_ids}, allow_llm` |
| `validation.requested.v1` | `validation_request_id (=id проверки), draft{id,revision,generator,sections}, calculation{id,input_hash,method_code,method_version,result}, evidence_ids[], template_code` |
| `report.requested.v1` | `report_request_id (=id отчёта), template_code, format_list[docx,pdf,xlsx], artifact_stage(draft\|final), payload{снимок проекта/объекта/задания/фактов/аналогов/расчёта/текста/проверки}` |

Конверт — `contracts/events/envelope.v1.schema.json`; core заполняет
`schema_version=1`, `message_id`, `type`, `occurred_at`, `tenant_id`, `actor_id`,
`project_id`, `project_revision`, `job_id`, `correlation_id`.

Потребитель `core.events` (`internal/worker`) обрабатывает:

| Событие | Действие |
|---|---|
| `document.extracted.v1` | `document_extractions` + факты (`source_type=document`, `proposed`, конфликты), job succeeded, уведомление |
| `market.imported.v1` | обновление задания импорта (если core его создавал), аудит, уведомление |
| `comparables.found.v1` | кандидаты `proposed`, job succeeded, уведомление |
| `valuation.completed.v1` | `calculations.result/status`, `CALCULATING → CALCULATION_REVIEW` |
| `draft.generated.v1` | секции черновика, evidence_refs, job succeeded |
| `validation.completed.v1` | протокол, при `failed` → `VALIDATING → DRAFTING` |
| `report.finalized.v1`, `report.draft.created.v1` | метаданные отчёта и артефактов; `final+ready` → `FINALIZED` |
| `job.failed.v1` | задание `failed`, аудит, уведомление |
| `job.progress.v1` | `progress` + `job_events` |

Очередь: `core.events` (durable, DLQ/retry через `libs/go/evt`).
At-least-once, не exactly-once.

### Внутренние вызовы (core → другие сервисы)

Заголовки: `Authorization: Bearer $INTERNAL_SERVICE_TOKEN`, `X-Caller-Service: core`,
`X-Actor-Id`, `X-Tenant-Id`, `X-Roles`, `X-Permissions`, `X-Request-Id`,
`X-Correlation-Id`. Таймаут `CORE_UPSTREAM_TIMEOUT`, bounded retry (только GET),
circuit breaker (5 ошибок → 15 c быстрого отказа), `502/503` без утечки деталей.

| Назначение | Внутренний маршрут |
|---|---|
| проверка сессии | `POST control /internal/v1/sessions/validate` |
| создание/отзыв/смена организации | `POST control /internal/v1/sessions`, `/sessions/revoke`, `/sessions/active-tenant` |
| авторизация операции | `POST control /internal/v1/authorize` |
| организации/членство/лицензии/подписка/usage | `/internal/v1/tenants...` (прокси как есть) |
| market | `GET|POST /internal/v1/imports`, `GET /internal/v1/imports/{id}`, `/errors`, `POST /cancel`, `/resume`, `POST /internal/v1/search`, `/analytics` (прокси как есть) |
| knowledge | `GET intelligence /internal/v1/knowledge/documents`, `/knowledge/rules`; `GET valuation /internal/v1/methods` |
| детали расчёта | `GET valuation /internal/v1/calculations/{id}` |
| артефакт отчёта | `GET report /internal/v1/reports/{id}/artifacts/{format}` |

Тело multipart-загрузки market (`POST /api/v1/market/imports`) передаётся
потоком без разбора (тот же `Content-Type` с boundary).

---

## 13. Идемпотентность

`X-Idempotency-Key` (8…200 символов) + таблица `idempotency_keys`
(`scope = METHOD + route pattern`, `tenant_id`, `request_hash`). Повтор с тем же
ключом и тем же телом возвращает сохранённый статус/тело и заголовок
`Idempotent-Replayed: true`; другое тело → 409 `idempotency_key_reuse`;
параллельный повтор до завершения → 409 `idempotency_in_progress`.
Ответы 5xx освобождают ключ (повтор возможен).

Обязателен для дорогих операций: `extract`, `comparables/search`,
`calculations`, `drafts`, `validations`, `reviews/finalize`, `reports`.
Для простых созданий — необязателен (дедупликация документов идёт по sha256).

---

## 14. Аудит и уведомления

`audit_events` — append-only: `GRANT INSERT/SELECT` для runtime-роли и триггер,
запрещающий UPDATE/DELETE даже владельцу. Поля: `tenant_id, actor_id,
project_id, action, target_type, target_id, result, correlation_id, request_id,
ip inet, metadata jsonb, created_at`. Секреты, токены и содержимое документов
не пишутся. `GET /api/v1/audit` (permission `audit.read`), keyset-пагинация.

Уведомления (`notifications`) создаются на переходах статуса и результаты
заданий; `GET /api/v1/notifications` — polling.

---

## 15. Наблюдаемость и эксплуатация

- `/healthz` — живость; `/readyz` — PostgreSQL + TCP-доступность RabbitMQ +
  доступность S3-bucket; `/metrics` — Prometheus (`obs.Run`).
- JSON-логи с `request_id`, `service=core`; graceful shutdown по SIGTERM.
- Подкоманды: `serve`, `migrate`, `healthcheck`, `seed-demo`.

---

## 16. Тесты

- Unit: `internal/domain` (переходы, валидация, permissions, канонический хеш),
  `internal/api` (маршруты, permissions, CSRF/401/403/idempotency middleware,
  sniffing MIME, лимит размера, санитизация имён, `safeNext`),
  `internal/store` (наборы ключей payload-ов событий).
- Contract: `internal/api/router_test.go` сверяет таблицу маршрутов с
  `contracts/openapi/core.v1.yaml` в обе стороны.
- Интеграционные: `tests/integration/core_test.go` (build tag `integration`,
  реальный PostgreSQL через `CORE_TEST_DSN`): создание проекта, документ+checksum,
  дедупликация, чужой tenant → 404 + аудит, конфликт ревизий (409/412),
  идемпотентность, конфликт фактов, дубликат сообщения (inbox), устаревшая
  ревизия, запрет UPDATE/DELETE аудита.
  ```powershell
  $env:CORE_TEST_DSN = "postgres://ocenka_core_owner:...@127.0.0.1:5432/ocenka_core_test?sslmode=disable"
  go test -tags=integration ./tests/integration/ -run 'TestProject|TestTenant|TestDocument|TestEvidence|TestEvent|TestState|TestAudit'
  ```
  S3 в интеграционных тестах заменён in-memory реализацией `BlobStore`
  (PostgreSQL — реальный); это единственный double, и он не имитирует
  production-функцию, а подменяет внешнее хранилище.

---

## 17. Известные ограничения

1. `seed-demo` создаёт документ только при доступном S3; иначе предупреждает и
   не создаёт фиктивных метаданных.
2. `project.status_changed.v1` не описан в `contracts/events` (см. §10).
3. Вход требует выбора организации (`?tenant=` или `CORE_DEFAULT_TENANT_ID`),
   потому что control создаёт сессию только в конкретном tenant.
4. Состояние гонок между репликами ограничено блокировкой строки проекта
   (`SELECT ... FOR UPDATE`) и уникальными индексами; отдельного распределённого
   лока нет.
5. `authorize` вызывается на изменяющих операциях; для GET достаточно
   permissions из `validate` (снижение нагрузки без потери контроля).
6. Партиционирование/ретенция `audit_events` не реализованы (append-only,
   удаление запрещено); ретенция — отдельный административный шаг.
