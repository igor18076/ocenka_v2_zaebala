# Целевая архитектура

Источник требований — `docs/AGENT_SPEC_v2.md`. Решения зафиксированы в
`docs/adr/`. Схема данных — `DATA_OWNERSHIP.md`, правила реализации —
`SERVICE_CONVENTIONS.md`, границы — `SERVICE_BOUNDARIES.md`.

## 1. Шесть прикладных сервисов

```mermaid
flowchart TB
    U[Оценщик / администратор] --> W[Web UI + Caddy :8080]
    W --> C[core: Go / BFF / workflow]
    C --> CT[control: Go]
    C --> M[market: Go]
    C --> V[valuation: Go]
    C --> I[intelligence: Python]
    C --> R[report: Python]
    C <--> Q[RabbitMQ]
    Q <--> M
    Q <--> V
    Q <--> I
    Q <--> R
    CT --> P[(PostgreSQL: 6 БД, 6 ролей)]
    C --> P
    M --> P
    V --> P
    I --> P
    R --> P
    M --> CH[(ClickHouse: market)]
    M --> GIS[(PostGIS: geo_reference)]
    M --> LAKE[(S3: raw / parquet / quarantine)]
    C --> S[(S3: документы)]
    I --> S
    R --> S
    CT --> IDP[Dex: OIDC]
    I -. только при явном флаге .-> LLM[LLM provider]
```

Седьмой прикладной сервис не добавляется. Caddy, PostgreSQL/PostGIS,
ClickHouse, MinIO(S3), RabbitMQ и Dex — инфраструктура, а не прикладные сервисы.

## 2. Потоки

### 2.1 Аутентификация и авторизация

1. Браузер → `GET /api/v1/auth/login` (core): state + PKCE, redirect на Dex
   (`/dex/auth` через Caddy).
2. Dex → `GET /api/v1/auth/callback`: core проверяет ID token (issuer,
   audience, подпись, срок), создаёт сессию в control, ставит HttpOnly cookie.
3. Каждый запрос: core → `control /internal/v1/validate` → Principal
   (actor, tenant, roles, permissions, entitlement) → проверка прав и
   принадлежности объекта.
4. Внутренние вызовы — по изолированной сети с `Bearer $INTERNAL_SERVICE_TOKEN`.

### 2.2 Сквозной процесс оценки

```mermaid
stateDiagram-v2
    [*] --> DRAFT
    DRAFT --> EVIDENCE_REVIEW
    EVIDENCE_REVIEW --> COMPARABLE_REVIEW
    COMPARABLE_REVIEW --> CALCULATING
    CALCULATING --> CALCULATION_REVIEW
    CALCULATION_REVIEW --> DRAFTING
    DRAFTING --> VALIDATING
    VALIDATING --> REPORT_REVIEW
    VALIDATING --> DRAFTING
    REPORT_REVIEW --> DRAFTING
    REPORT_REVIEW --> FINALIZING
    FINALIZING --> FINALIZED
    FINALIZED --> [*]
```

Переходы принадлежат только core, атомарны (state + audit + outbox в одной
транзакции), проверяют ревизию и права. Утверждение расчёта требует
утверждённых фактов и аналогов той же ревизии; финализация — успешной проверки
именно этого текста/расчёта/шаблона.

### 2.3 Асинхронные задания

```mermaid
sequenceDiagram
    participant UI
    participant Core
    participant MQ as RabbitMQ
    participant Svc as market/valuation/intelligence/report
    UI->>Core: POST /projects/{id}/calculations (X-Idempotency-Key)
    Core->>Core: job=queued, outbox(valuation.requested.v1) в одной транзакции
    Core->>MQ: relay публикует команду
    MQ->>Svc: valuation.requested.v1 (снимок входа)
    Svc->>Svc: расчёт, сохранение результата (inbox дедуп)
    Svc->>MQ: valuation.completed.v1
    MQ->>Core: результат → job=succeeded, audit, notification
    UI->>Core: GET /jobs/{id} (polling)
```

## 3. Хранилища и ответственность

| Хранилище | Владелец | Что хранится обязательно |
|---|---|---|
| PostgreSQL `ocenka_control` | control | пользователи IdP, организации, членство, роли, лицензии, подписки, квоты/ledger, сессии |
| PostgreSQL `ocenka_core` | core | проекты/ревизии, объекты, задание, документы, факты, аналоги-снимки, расчёты-ссылки, черновики, проверки, задания, аудит, уведомления, outbox/inbox |
| PostgreSQL `ocenka_market` + PostGIS | market | источники, партии, checkpoints, манифесты, ошибки, геосправочник, watermark, outbox/inbox |
| ClickHouse `market` | market | наблюдения, current, агрегаты, staging |
| PostgreSQL `ocenka_valuation` | valuation | методики/версии, снимки входа, расчёты, шаги |
| PostgreSQL `ocenka_intelligence` | intelligence | знания/версии/чанки, извлечения, генерации, проверки, реестр моделей |
| PostgreSQL `ocenka_report` | report | шаблоны/версии, запуски, артефакты |
| S3 | по сервисам | raw/parquet/quarantine, документы, текст, артефакты отчётов |

## 4. Правила отказа

- Недоступность LLM/OCR не блокирует сквозной сценарий (детерминированная
  генерация, текстовый слой документов).
- Недоступность ClickHouse: Market API отвечает 503 с Problem Details,
  импорт приостанавливается; core продолжает работать (проекты/документы/факты).
- Недоступность RabbitMQ: команды не публикуются, задания остаются `queued`,
  outbox накапливается и досылается после восстановления.
- Нехватка диска/памяти при импорте: партия приостанавливается со статусом
  `failed/quarantined` и понятной причиной, Core не падает.
