# Control Service (`control`)

Внутренний сервис платформы Ocenka: **источник истины** по организациям,
пользователям, членству, ролям, лицензиям, подпискам, квотам и сессиям.
Порт `8082`, внутренний API `/internal/v1/...`, наружу не публикуется.

- ТЗ: `docs/AGENT_SPEC_v2.md` §4.2, критерии AC02, AC03, AC04, AC15.
- Соглашения: `docs/architecture/SERVICE_CONVENTIONS.md`.
- Владение данными: `docs/architecture/DATA_OWNERSHIP.md` (`ocenka_control`).
- Контракт: `contracts/openapi/internal/control.v1.yaml`.

## 1. Границы ответственности

| Отвечает | Не отвечает |
|---|---|
| OIDC-сессия (создание/проверка/отзыв), выбор активной организации | OIDC Authorization Code + PKCE, проверка подписи ID token — это `core` (`libs/go/oidcx`) |
| Пользователи, членство, приглашения, роли, матрица разрешений | Проекты, документы, факты, расчёты, отчёты — `core` и другие сервисы |
| Лицензии (именованные рабочие места), лимит мест, подписки и тарифы | Платёжные интеграции (не реализованы и не заявлены) |
| Квоты: атомарное резервирование, подтверждение, освобождение, ledger | Исполнение дорогих операций (импорт, LLM, рендер) |
| Проверка действия на каждом защищённом запросе (`authorize`) | Авторизация внутри `market`/`valuation`/`report` (сервисы доверяют контексту от `core`, но проверяют свои permission) |
| Аудит платформенных действий (append-only) | Прикладной аудит проектов (`core.audit_events`) |

`core` — единственный, кто принимает cookie `ocenka_session`; он вызывает
`POST /internal/v1/sessions/validate`, получает `actor_id`, `tenant_id`, роли и
разрешения и передаёт их другим сервисам. `control` проверяет только
служебный токен `INTERNAL_SERVICE_TOKEN` и заголовки контекста.

## 2. Структура кода

```text
services/control/
  cmd/control/            serve | migrate | healthcheck | seed-demo
  internal/api/           HTTP-слой, RFC 9457, маршруты, defense-in-depth
  internal/service/       прикладная логика (сессии, authorize, лицензии, квоты, аудит)
  internal/policy/        матрица ролей/разрешений, чистая функция решения allow/deny
  internal/model/         доменные структуры и константы
  internal/db/            транзакции с tenant-контекстом, decimal/nullable-хелперы
  internal/config/        конфигурация из env
  internal/seed/          идемпотентный демо-seed
  internal/ratelimit/     окно попыток входа (in-memory)
  internal/token/         генерация и sha256-хеширование токенов
  migrations/             0001_init.sql, 0002_catalog.sql (embed + pgdb.Migrate)
  testkit/                фасад для tests/integration (Go internal-правило)
  Dockerfile
tests/integration/control_test.go   //go:build integration
```

## 3. Схема БД `ocenka_control`

Таблицы соответствуют `DATA_OWNERSHIP.md`: `idp_subjects`, `users`,
`user_idp_subjects`, `tenants`, `memberships`, `roles`, `permissions`,
`role_permissions`, `membership_roles`, `plans`, `subscriptions`, `licenses`,
`quota_reservations`, `usage_ledger`, `sessions`, `login_failures`,
`audit_events`.

Дополнительно (не ломает контракт владения):

- `plans.currency`, `plans.price_month` — ручные тарифы, без платежей;
- `licenses.revoked_by` — кто отозвал лицензию;
- `quota_reservations.committed_units`, `settled_at` — частичное подтверждение;
- `usage_ledger.actor_id` — исполнитель операции (без ПДн);
- `sessions.revoke_reason` — причина отзыва (`logout`, `expired`,
  `tenant_switch`, `membership_disabled`, `tenant_suspended`, ...);
- `login_failures.reason` — код причины.

Ограничения и индексы:

- составные уникальные: `memberships(tenant_id,user_id)`,
  `quota_reservations(tenant_id,idempotency_key)`,
  `idp_subjects(issuer,subject)`, `subscriptions(tenant_id)`,
  `sessions(token_hash)`;
- частичный уникальный `licenses(tenant_id,user_id) WHERE status='assigned'` —
  одно активное место на пользователя;
- индексы с `tenant_id`: членство, лицензии, подписки, резервирования,
  ledger, сессии, аудит, `login_failures`;
- FK на `tenants(id)`, `users(id)`, `plans(id)`, `quota_reservations(id)`;
- `usage_ledger` и `audit_events` — append-only: триггер `reject_mutation()`
  запрещает `UPDATE`/`DELETE` на уровне БД.

### 3.1. RLS

`ENABLE` + `FORCE ROW LEVEL SECURITY` включены для `memberships`, `licenses`,
`subscriptions`, `quota_reservations`, `usage_ledger`, `sessions`,
`audit_events`. Политика `tenant_isolation`:

```sql
USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
```

Контекст выставляется только внутри транзакции (`pgdb.Tenant` /
`db.InTenant`), поэтому он не протекает между запросами пула. Если контекст не
задан, политика не возвращает ни одной строки (fail-closed).

Осознанные узкие политики (документированы, проверены тестами):

| Политика | Зачем |
|---|---|
| `memberships_self_read` (`user_id = app.user_id`) | `validate` отдаёт список членств пользователя во всех организациях для `/me` и выбора активной организации |
| `licenses_self_read` (`user_id = app.user_id`) | статус собственной лицензии в `/me` и `entitlements` |
| `sessions_token_lookup` (`app.session_lookup='on'`, только `SELECT`) | сессия ищется по sha256-хешу до того, как известен tenant. Токен — 256-битный секрет, выборка дополнительно фильтруется по `token_hash`, флаг ставится только внутри транзакции validate/revoke |

`tenants`, `users`, `idp_subjects`, `user_idp_subjects`, `roles`,
`permissions`, `role_permissions`, `plans`, `login_failures` — глобальные
(не tenant-owned) и без RLS.

### 3.2. Отличие от `DATA_OWNERSHIP.md`

`users.email` — `text` с уникальным индексом `lower(email)` вместо `citext`:
расширение `citext` не гарантирует права на создание при миграции под
ролью-владельцем, а семантика регистронезависимой уникальности сохранена.
Это единственное отклонение; поле и уникальность эквивалентны.

## 4. Роли и разрешения

Каталог разрешений (`SERVICE_CONVENTIONS §4`):
`profile.read`, `profile.write`, `client.read`, `client.write`,
`project.read`, `project.write`, `document.write`, `evidence.write`,
`evidence.approve`, `comparable.write`, `comparable.approve`,
`calculation.run`, `calculation.approve`, `draft.write`, `validation.run`,
`report.finalize`, `report.read`, `org.manage`, `license.manage`,
`market.import`, `market.read`, `market.ads`, `knowledge.manage`,
`audit.read`, `platform.admin`.

Ролей ровно три: `platform_admin`, `org_admin`, `appraiser`. Роль `reviewer`
удалена миграцией `0006_three_roles.sql`.

| Разрешение | platform_admin | org_admin | appraiser |
|---|:--:|:--:|:--:|
| profile.read | — | ✓ | ✓ |
| profile.write | — | ✓ | ✓ |
| client.read | — | ✓ | ✓ |
| client.write | — | ✓ | ✓ |
| project.read | — | ✓ | ✓ |
| project.write | — | ✓ | ✓ |
| document.write | — | ✓ | ✓ |
| evidence.write | — | ✓ | ✓ |
| evidence.approve | — | ✓ | ✓ |
| comparable.write | — | ✓ | ✓ |
| comparable.approve | — | ✓ | ✓ |
| calculation.run | — | ✓ | ✓ |
| calculation.approve | — | ✓ | ✓ |
| draft.write | — | ✓ | ✓ |
| validation.run | — | ✓ | ✓ |
| report.finalize | — | ✓ | ✓ |
| report.read | — | ✓ | ✓ |
| org.manage | ✓ | ✓ | — |
| license.manage | ✓ | ✓ | — |
| market.import | — | ✓ | — |
| market.read | — | ✓ | ✓ |
| market.ads | ✓ | ✓ | — |
| knowledge.manage | — | — | — |
| audit.read | ✓ | ✓ | — |
| platform.admin | ✓ | — | — |

Правила:

- **deny by default**: разрешение выдаётся только явной записью матрицы;
- **platform_admin не имеет доступа к содержимому клиентских проектов** (нет
  `project.*`, `evidence.*`, `calculation.*`, `report.*`, `market.*`) и не
  получает `project.write`;
- **appraiser один проходит цикл проекта**: создаёт проект, утверждает факты
  (`evidence.approve`) и аналоги (`comparable.approve`), запускает и утверждает
  расчёт (`calculation.run`/`calculation.approve`), готовит черновик, проходит
  проверку и финализирует ревизию (`report.finalize`), читает отчёты;
- appraiser **не** получает `org.manage`, `license.manage`, `market.import`,
  `market.ads`, `audit.read`, `platform.admin`; org_admin сохраняет свои
  административные права и права оценщика;
- правило `project_owner`: если передан `project_owner_id`, отличный от
  исполнителя, действие над проектом в **своей** организации разрешено
  `org_admin` и `appraiser` (оценщик наследует возможность reviewer утверждать
  и финализировать проекты коллег); изоляция организаций сохраняется —
  чужой tenant отсекается членством и RLS. Сейчас core передаёт
  `project_owner_id=nil`, поэтому на уровне API это правило фактически не
  применяется;
- роль `reviewer` удалена: миграция `0006_three_roles.sql` переносит
  `membership_roles(reviewer)` на `appraiser` (с `ON CONFLICT DO NOTHING`),
  выдаёт appraiser права reviewer и удаляет reviewer из `role_permissions` и
  `roles`; пользователи, членства и лицензии не удаляются;
- `knowledge.manage` не выдан ни одной роли (нет потребителя в P0) —
  включается миграцией при появлении сценария;
- матрица в коде (`internal/policy.Matrix`) — эталон для тестов и документации;
  runtime читает `role_permissions` из БД, поэтому изменение матрицы применяется
  без перезапуска. Соответствие БД и кода проверяет интеграционный тест
  `TestControlRolesMatrixMatchesDatabase`.

## 5. Лицензии и подписки

- Лицензия — именованное рабочее место (`licenses.status = assigned|revoked`).
- Лимит мест берётся из тарифа подписки (`plans.seats`).
- Назначение выполняется под `pg_advisory_xact_lock` по организации: проверка
  лимита и вставка атомарны. Превышение — `409 seat_limit_exceeded`, запись не
  создаётся.
- Защищённые (операционные) разрешения требуют **назначенной лицензии** и
  действующей подписки: иначе `authorize` возвращает `license_required` или
  `subscription_inactive`. Исключения (`org.manage`, `license.manage`,
  `audit.read`, `platform.admin`) лицензию не требуют.
- Отключение сотрудника (`PATCH .../members/{user_id}` со `status=disabled`)
  немедленно отзывает все его сессии в организации и аннулирует активную
  лицензию (место освобождается).
- Тарифы (3, `0002_catalog.sql`): `trial` (2 места), `standard` (5),
  `enterprise` (25). Подписка — одна на организацию (`unique(tenant_id)`),
  статусы `trial|active|past_due|cancelled`, срок `period_start..period_end`.
- Ручное изменение плана/статуса/срока — `PATCH /internal/v1/tenants/{id}/subscription`
  только для `platform.admin`, с аудитом `subscription.update` (снимок
  before/after). **Платёжных интеграций нет**, автоматическое списание денег не
  выполняется и не заявляется.

## 6. Сессии (OIDC)

1. `core` выполняет Authorization Code + PKCE у Dex и проверяет ID token
   (подпись, issuer, audience, срок) через `libs/go/oidcx`.
2. `core` вызывает `POST /internal/v1/sessions` с `issuer`, `subject`, `email`,
   `name`, выбранным `tenant_id`.
3. `control` сверяет `issuer` с `OIDC_ISSUER` (защита от подмены провайдера),
   делает upsert `idp_subjects(issuer,subject)`, связывает с пользователем:
   сначала по `(issuer,subject)`, иначе по `email`, иначе создаёт нового.
4. Проверяются: активность пользователя, наличие и статус членства
   (`invited` → активируется первым подтверждённым входом), роли.
5. Создаётся сессия: `token` = 32 случайных байта base64url, в БД —
   `sha256(token)` в `sessions.token_hash`. TTL — `SESSION_TTL` (default `8h`).
   Открытый токен возвращается один раз.
6. `POST /internal/v1/sessions/validate` находит сессию по хешу, проверяет
   срок/отзыв/пользователя/членство/организацию, обновляет `last_seen_at`,
   возвращает роли, разрешения, `license_status` и список членств. Невалидные
   сессии отзываются; истёкшие отзывает и janitor (каждые 5 минут).
   Роли и разрешения пересчитываются из `membership_roles`/`role_permissions`
   на каждом `validate`; в токене/сессии они не кешируются. Поэтому после
   миграции прав или ролей перелогин не требуется — изменения действуют со
   следующего запроса (SPA достаточно обновить страницу, чтобы заново
   загрузить `/api/v1/me`).
7. `POST /internal/v1/sessions/revoke` — отзыв по токену, `session_id` или
   пользователю; идемпотентно.
8. `POST /internal/v1/sessions/active-tenant` — смена активной организации.
   Сессия **ротируется** (старая отзывается, создаётся новая), потому что
   `tenant_id` входит в tenant-политику RLS и менять его «на месте» небезопасно.
   `core` обязан заменить cookie новым `token`.

Защита входа: in-memory лимитер по ключу `email|ip`
(`LOGIN_RATE_LIMIT_MAX`, `LOGIN_RATE_LIMIT_WINDOW`), журнал неудач в
`login_failures` (email, ip, reason, время; retention 30 дней), метрика
`control_login_failures_total`. Токены, пароли и содержимое запросов в логи не
пишутся.

## 7. `authorize` — проверка на каждую операцию

Порядок (deny by default):

1. `permission` есть в каталоге, иначе `422 unknown_permission` (ошибка
   вызывающей стороны);
2. организация существует, пользователь существует и активен;
3. платформенные разрешения (`platform.admin`, `org.manage`,
   `license.manage`, `audit.read`) доступны администратору платформы в любой
   организации без членства; содержимое проектов так не открывается;
4. организация активна, членство `active`, роли назначены;
5. эффективные разрешения членства (из `role_permissions`) содержат требуемое;
6. для защищённых операций — активная лицензия и действующая подписка;
7. `project_owner_id`: если задан и не равен `actor_id`, действие разрешено
   `org_admin` и `appraiser` (оценщик наследует возможность reviewer работать
   с проектами коллег в своей организации); иначе `not_project_owner`.
   Изоляция организаций по-прежнему обеспечивается членством и RLS. Core
   сейчас передаёт `project_owner_id=nil`, поэтому в API правило не
   срабатывает.

Ответ всегда `200` с `allow: true|false` и `reason`; отказ пишется в
`audit_events` (`action=authorize.deny`, `result=deny`, `reason=<код>`).
Причины: `ok`, `tenant_not_found`, `tenant_suspended`, `user_not_found`,
`user_disabled`, `membership_required`, `membership_invited`,
`membership_disabled`, `permission_denied`, `license_required`,
`subscription_inactive`, `not_project_owner`.

## 8. Квоты

- Лимиты — `plans.quota` (jsonb: операция → decimal-строка за период
  подписки). Примеры операций: `market.import.rows`, `llm.tokens`,
  `report.render`, `valuation.calculation`.
- `POST /internal/v1/quota/reservations`:
  `pg_advisory_xact_lock(hash(tenant:operation))` → проверка
  `used (commit за период) + reserved (активные резервы) + units <= limit` →
  вставка резерва и события `reserve` в `usage_ledger`. Превышение — `409
  quota_exceeded`, без изменений.
- `idempotency_key` уникален в рамках организации: повтор возвращает то же
  резервирование (`idempotent_replay=true`, HTTP 200) и **не** списывает
  повторно; второго события в ledger нет.
- `POST /internal/v1/quota/commit` — подтверждение (полное или частичное,
  `units <= reserved`); повтор идемпотентен; освобождённый резерв подтвердить
  нельзя (`409 reservation_released`).
- `POST /internal/v1/quota/release` — освобождение при окончательной ошибке;
  идемпотентно; подтверждённый резерв освободить нельзя
  (`409 reservation_committed`).
- `usage_ledger` — append-only (`reserve|commit|release`), триггер запрещает
  `UPDATE/DELETE`. `GET .../usage` и `GET /internal/v1/entitlements` считают
  `used` по commit-событиям за период подписки и `reserved` по активным резервам.

Семантика: «used» — подтверждённое потребление за текущий период подписки;
«reserved» — зарезервированное, ещё не подтверждённое; «remaining» — не меньше
нуля.

## 9. Аудит (AC15)

`audit_events` — append-only, поля: `tenant_id`, `actor_id`, `action`,
`target_type`, `target_id`, `result` (`success|failure|deny`), `reason`,
`correlation_id`, `request_id` (trace), `ip`, `metadata` (jsonb, без ПДн и
секретов), `created_at`.

Пишутся: `session.create`, `session.revoke`, `session.revoke_user`,
`session.switch_tenant`, `authorize.deny`, `tenant.create`, `member.invite`,
`member.roles_update`, `member.update`, `license.assign`, `license.revoke`,
`subscription.update`, `quota.reserve|commit|release`.

Чтение — `GET /internal/v1/audit?tenant_id=&limit=&before_id=` (permission
`audit.read`). `metadata` не содержит токенов, email, имени пользователя или
содержимого документов — только идентификаторы и числовые параметры.

## 10. Маршруты и поля для интеграции с core

Полный контракт: `contracts/openapi/internal/control.v1.yaml`.
Заголовки всех вызовов: `Authorization: Bearer $INTERNAL_SERVICE_TOKEN`,
`X-Actor-Id`, `X-Tenant-Id`, `X-Roles`, `X-Permissions`, `X-Caller-Service`,
`X-Request-Id`, `X-Correlation-Id`. Для административных маршрутов `control`
дополнительно проверяет разрешение из `X-Permissions` (defense-in-depth) и
совпадение `X-Tenant-Id` с организацией запроса (`tenant_mismatch`).

| Метод и путь | Назначение |
|---|---|
| `POST /internal/v1/sessions` | создать сессию по OIDC-контексту |
| `POST /internal/v1/sessions/validate` | проверить токен, получить actor/tenant/roles/permissions |
| `POST /internal/v1/sessions/revoke` | отозвать сессию |
| `POST /internal/v1/sessions/active-tenant` | сменить активную организацию (ротация токена) |
| `POST /internal/v1/authorize` | проверить действие |
| `POST /internal/v1/quota/reservations` | резервировать квоту |
| `POST /internal/v1/quota/commit` | подтвердить квоту |
| `POST /internal/v1/quota/release` | освободить квоту |
| `GET /internal/v1/tenants` | список организаций (`platform_admin`) |
| `POST /internal/v1/tenants` | создать организацию (`platform_admin`) |
| `GET /internal/v1/tenants/{id}` | организация: подписка, места, членство, квоты |
| `GET/POST /internal/v1/tenants/{id}/members` | сотрудники / приглашение и роли |
| `PATCH /internal/v1/tenants/{id}/members/{user_id}` | роли и статус (disable → отзыв сессий) |
| `GET/POST /internal/v1/tenants/{id}/licenses` | список / назначение лицензии |
| `DELETE /internal/v1/tenants/{id}/licenses/{license_id}` | отзыв лицензии |
| `GET/PATCH /internal/v1/tenants/{id}/subscription` | подписка / ручное изменение |
| `GET /internal/v1/tenants/{id}/usage` | квоты и потребление |
| `GET /internal/v1/entitlements?tenant_id=&user_id=` | план, лицензия, места, квоты |
| `GET /internal/v1/audit?tenant_id=&limit=&before_id=` | журнал платформенных действий |

### 10.1. Точные поля ответов (для core)

`POST /sessions` → 201:
`session_id`, `token`, `expires_at`, `user{id,email,display_name}`,
`tenant{id,slug,name,status,created_at,plan_code,seats}`, `roles[]`,
`permissions[]`, `license_status` (`assigned|revoked|none`),
`memberships[{membership_id,tenant_id,tenant_slug,tenant_name,tenant_status,status,roles[],license_status,created_at}]`.

`POST /sessions/validate` → 200:
`valid`, `reason`, `session_id`, `actor_id`, `user_id`, `tenant_id`, `email`,
`display_name`, `roles[]`, `permissions[]`, `license_status`,
`tenant{...}`, `memberships[...]`, `expires_at`, `last_seen_at`.

`POST /sessions/revoke` → 200: `revoked` (int64).
`POST /sessions/active-tenant` → 200: как `SessionView` (новый `token` —
обязательно заменить cookie).

`POST /authorize` → 200: `allow`, `reason`, `detail`, `actor_id`, `user_id`,
`tenant_id`, `roles[]`, `permissions[]`, `license_status`, `permission`.

`POST /quota/reservations` → 201 (или 200 при повторе):
`reservation_id`, `tenant_id`, `operation`, `units`, `committed_units`,
`state` (`reserved|committed|released`), `idempotency_key`,
`idempotent_replay`, `quota{operation,limit,used,reserved,remaining,period_start,period_end}`,
`created_at`, `settled_at`. `commit`/`release` → 200, та же схема.

`GET /entitlements` → 200: `tenant_id`,
`tenant{id,slug,name,status,created_at,plan_code,seats}`,
`plan{code,name,price_month,currency,seats}`,
`subscription{tenant_id,plan_code,plan_name,status,seats,currency,price_month,period_start,period_end}`,
`license{status,license_id,assigned_at}`,
`licenses{assigned,limit,available}`, `quotas[...]`.

`GET /tenants/{id}` → 200: `id`, `slug`, `name`, `status`, `created_at`,
`plan_code`, `seats`, `subscription{...}`, `licenses{assigned,limit,available}`,
`members{active,invited,total}`, `quotas[...]`.

`GET/POST members` → `Member`: `id` (= user_id), `email`, `display_name`,
`roles[]`, `status`, `license_status`, `created_at`.
`GET/POST licenses` → `License`: `id`, `tenant_id`, `user_id`,
`user_email`, `user_display_name`, `status`, `assigned_at`, `assigned_by`,
`revoked_at`, `revoked_by`.

`PATCH subscription` → `Subscription`: `tenant_id`, `plan_code`, `plan_name`,
`status`, `seats`, `currency`, `price_month`, `period_start`, `period_end`.

`GET /audit` → `{items:[{id,tenant_id,actor_id,action,target_type,target_id,result,reason,correlation_id,request_id,metadata,created_at}]}`.

Деньги и decimal — **строками** (`"9990.00"`, `"150000"`). Время — UTC ISO
8601. UUID — строкой. Списки — `{"items":[...]}`.

### 10.2. Что должен делать core

1. После OIDC вызвать `POST /sessions` с issuer/subject/email/name и выбранным
   tenant; положить `token` в HttpOnly cookie `ocenka_session`.
2. На каждый запрос — `POST /sessions/validate`; при `valid=false` удалить cookie
   и вернуть 401 (reason — в `detail`).
3. На каждую защищённую операцию — `POST /authorize` с actor/tenant/permission
   (и `project_owner_id`, если операция над конкретным проектом); при
   `allow=false` — 403 Problem с `code=reason`.
4. Для дорогих операций — reserve → commit/release квоты; ключ идемпотентности
   должен быть стабильным для повторов (например, `job_id`).
5. Передавать `X-Actor-Id`, `X-Tenant-Id`, `X-Roles`, `X-Permissions`,
   `X-Request-Id`, `X-Correlation-Id` во все внутренние вызовы.
6. `/me` собирать из validate: `user`, `tenant`, `memberships`, `permissions`,
   `license.status`.
7. Смена организации — `POST /sessions/active-tenant`, заменить cookie новым
   `token`.

## 11. Конфигурация

| Переменная | Обязательна | Default | Смысл |
|---|---|---|---|
| `DB_URL` | да (serve/seed) | — | DSN runtime-роли `ocenka_control` |
| `MIGRATE_DB_URL` | для migrate | `DB_URL` | DSN роли-владельца |
| `INTERNAL_SERVICE_TOKEN` | да (serve) | — | служебный токен внутренней сети |
| `OIDC_ISSUER` | для сессий | `http://localhost:8080/dex` | ожидаемый issuer |
| `SESSION_TTL` | нет | `8h` | время жизни сессии |
| `LOGIN_RATE_LIMIT_MAX` | нет | `10` | попыток на окно |
| `LOGIN_RATE_LIMIT_WINDOW` | нет | `10m` | окно лимита |
| `MAX_BODY_BYTES` | нет | `65536` | предел тела запроса |
| `DB_MAX_CONNS` | нет | `10` | размер пула |
| `HTTP_PORT` | нет | `8082` | порт |
| `LOG_LEVEL` | нет | `info` | уровень логов |
| `ENV` | нет | `dev` | `production` запрещает `seed-demo` |

`MIGRATE_DB_URL` в compose-сервисе приложения не задаётся: миграции
выполняются `docker compose run --rm -e MIGRATE_DB_URL=... control migrate`.

## 12. Команды

```powershell
# Go-окружение (в песочнице кеш Go лежит в .cache/)
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force
. .\scripts\dev\goenv.ps1

go build ./services/control/...
go test ./services/control/...
go test -tags integration ./tests/integration/...   # нужен CONTROL_TEST_DSN

go run ./services/control/cmd/control migrate
go run ./services/control/cmd/control seed-demo
go run ./services/control/cmd/control serve
```

Docker: `docker compose run --rm -e MIGRATE_DB_URL=... control migrate`,
`docker compose run --rm control seed-demo`,
`docker compose run --rm control healthcheck`.

## 13. Seed-demo

Идемпотентно (детерминированные UUID, `ON CONFLICT DO NOTHING`) создаёт:

- системную организацию `00000000-0000-0000-0000-000000000000`
  (`platform`, «Платформа Ocenka») и `platform@ocenka.local` с ролью
  `platform_admin` — только для платформенных действий;
- «Оценка-Столица» (`11111111-...`, slug `ocenka-stolica`, тариф `standard`,
  подписка active на 365 дней): `appraiser@` (appraiser + лицензия),
  `reviewer@` (appraiser + лицензия; учётка бывшего рецензента сохранена),
  `orgadmin@` (org_admin, без лицензии);
- «БалтЭксперт» (`22222222-...`, slug `baltexpert`, тариф `enterprise`,
  подписка active): `appraiser2@` (appraiser + лицензия), `reviewer@`
  (appraiser + лицензия) — демонстрация пользователя в двух организациях;
  после `0006_three_roles.sql` роль reviewer не создаётся;
- `idp_subjects` с `subject` = userID из `infrastructure/identity/dex/config.yaml.tmpl`
  и issuer из `OIDC_ISSUER`; при другом subject вход сопоставит пользователя по email.

Пользователи и организации синтетические, помечены «(демо)». При
`ENV=production` команда отказывает. Повторный запуск не создаёт дублей и не
перезаписывает изменённые вручную подписки/лицензии.

## 14. Тесты

Unit (`go test ./services/control/...`):

- `internal/policy`: три роли и матрица разрешений, deny by default, полный
  цикл appraiser без reviewer, отсутствие доступа platform_admin к содержимому,
  лицензионные исключения, `project_owner`, полный разбор решений `Decide`
  (все причины отказа);
- `internal/service`: разбор `units`, арифметика квот (`used+reserved+units >
  limit`, остаток не отрицателен), формат операций, slug/email, соответствие
  идентификаторов seed;
- `internal/ratelimit`: окно, сброс, sweep, nil-лимитер;
- `internal/token`: генерация/хеш/форма/`Bearer`/TTL;
- `internal/api`: разбор `X-Forwarded-For`, tenant из query/заголовка,
  проверка permission, конвертация 404/405 в Problem Details, конверт списков.

Интеграционные (`//go:build integration`, реальный PostgreSQL через
`CONTROL_TEST_DSN`, отдельная БД):

- соответствие `role_permissions` матрице;
- идемпотентность seed;
- полный жизненный цикл сессии (хеш в БД, validate, отзыв, повтор, активация
  приглашения), ротация при смене организации, истечение с отзывом;
- немедленный отзыв сессий при отключении сотрудника и освобождение лицензии;
- запрет чужого tenant (`authorize` и `tenant_mismatch` на маршрутах),
  правило `project_owner`, отсутствие доступа platform_admin к проектам;
- лимит мест: атомарный 409, отсутствие частичных изменений, повторное
  назначение, освобождение места;
- обязательность лицензии для защищённых операций;
- квоты: двойное списание при retry, commit-идемпотентность, превышение
  лимита, release, подтверждение освобождённого резерва;
- entitlements, аудит (actor/tenant/request_id) и append-only триггеры.

## 15. Ограничения и непроверенное

- **Интеграционные тесты не запускались в этой среде**: Docker и сеть
  недоступны, локальный PostgreSQL на `127.0.0.1:5432` отсутствует, `psql` не
  установлен, `CONTROL_TEST_DSN` не задан. Тесты компилируются
  (`go vet -tags integration ./tests/integration/...`) и при наличии отдельной
  БД запускаются командой из §12. Результат выполнения не заявляется.
- **Сквозной OIDC (Dex) не проверялся**: нет запущенного Dex. Проверка
  ID token — ответственность core (`oidcx`); control проверяет issuer и
  доверяет подтверждённому контексту.
- **RLS и триггеры проверены только статически** (SQL-миграция компилируется
  сервером при `migrate`); реальное выполнение политик проверит интеграционный
  тест на живой БД.
- Платёжных интеграций нет — изменение подписки ручное и аудируемое.
- `knowledge.manage` в матрице присутствует, но не выдан ролям (нет
  потребителя в P0).
- Лимитер входа in-memory: при нескольких репликах лимит действует на
  реплику; журнал неудач в БД общий.
- `GET /internal/v1/tenants/{id}`, `/entitlements` не требуют отдельного
  permission: доступ ограничен служебным токеном и совпадением `X-Tenant-Id`;
  окончательная проверка прав — в core через `authorize`.
- Ревизия `plans.quota` — jsonb без миграции исторических значений: изменение
  тарифа влияет на текущий период подписки.
