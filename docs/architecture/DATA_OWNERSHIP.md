# Владение данными

Один PostgreSQL, шесть логических БД и шесть runtime-ролей + шесть ролей-владельцев.
Никаких cross-db JOIN и распределённых транзакций. Все межсервисные ссылки —
UUID и снимки (snapshots), согласованность через события и компенсирующие действия.
ClickHouse принадлежит только `market`. S3-бакеты разделены по владельцу.

Системный scope: `tenant_id = '00000000-0000-0000-0000-000000000000'` (общие
рыночные/нормативные данные). Обычные tenant-owned строки всегда содержат
реальный `tenant_id NOT NULL`.

## `ocenka_control` (владелец: control)

| Таблица | Ключевые поля |
|---|---|
| `idp_subjects` | `id uuid pk`, `issuer`, `subject`, `email`, `name`, `created_at`; unique(`issuer`,`subject`) |
| `users` | `id uuid pk`, `email citext unique`, `display_name`, `status` (`active|disabled`), `created_at`, `last_login_at` |
| `user_idp_subjects` | `user_id`, `idp_subject_id` |
| `tenants` | `id uuid pk`, `slug unique`, `name`, `status` (`active|suspended`), `created_at` |
| `memberships` | `id uuid pk`, `tenant_id`, `user_id`, `status` (`invited|active|disabled`), `created_at`; unique(`tenant_id`,`user_id`) |
| `roles` | `key text pk` (`platform_admin`,`org_admin`,`appraiser`; роль `reviewer` удалена миграцией 0006), `name` |
| `permissions` | `key text pk` |
| `role_permissions` | `role_key`, `permission_key`, pk(оба) |
| `membership_roles` | `membership_id`, `role_key`, pk(оба) |
| `plans` | `id uuid pk`, `code unique`, `name`, `price_month numeric`, `currency char(3)`, `seats int`, `quota jsonb` |
| `subscriptions` | `id uuid pk`, `tenant_id`, `plan_id`, `status` (`trial|active|past_due|cancelled`), `period_start`, `period_end`, `created_at` |
| `licenses` | `id uuid pk`, `tenant_id`, `user_id`, `status` (`assigned|revoked`), `assigned_at`, `assigned_by`, `revoked_at` |
| `quota_reservations` | `id uuid pk`, `tenant_id`, `operation`, `units numeric`, `idempotency_key`, `state` (`reserved|committed|released`), `created_at`, `settled_at`; unique(`tenant_id`,`idempotency_key`) |
| `usage_ledger` | `id bigserial pk`, `tenant_id`, `operation`, `units numeric`, `reservation_id`, `event` (`reserve|commit|release`), `created_at`; append-only |
| `sessions` | `id uuid pk`, `user_id`, `tenant_id`, `token_hash bytea unique`, `oidc_subject`, `expires_at`, `revoked_at`, `created_at`, `last_seen_at`, `ip inet`, `user_agent text` |
| `login_failures` | `id bigserial`, `email`, `ip`, `occurred_at` |
| `audit_events` | см. core (журнал контрольных действий дублируется сюда только для платформенных операций) |

Правило `project_owner` (не RLS, проверяется в `authorize` при переданном
`project_owner_id`): действие над проектом коллеги в **своей** организации
разрешено `org_admin` и `appraiser` — после удаления `reviewer` оценщик
унаследовал его возможность утверждать/финализировать проекты коллег.
Изоляция tenant'ов сохраняется: чужой `tenant_id` закрыт членством и RLS.
Core сейчас передаёт `project_owner_id=nil`.

## `ocenka_core` (владелец: core)

| Таблица | Ключевые поля |
|---|---|
| `projects` | `id uuid pk`, `tenant_id`, `code`, `title`, `status` (`DRAFT…FINALIZED`, `ARCHIVED`), `stage`, `revision int not null default 1`, `assignee_id`, `created_by`, `created_at`, `updated_at`, `archived_at`; unique(`tenant_id`,`code`) |
| `project_revisions` | `id uuid pk`, `tenant_id`, `project_id`, `revision int`, `snapshot jsonb`, `created_at`, `created_by`; unique(`project_id`,`revision`) |
| `assets` | `id uuid pk`, `tenant_id`, `project_id`, `kind` (`residential_house|apartment|commercial|land|other`), `address`, `region`, `city`, `cadastral_no`, `area_m2 numeric(14,2)`, `floors int`, `year_built int`, `walls`, `condition`, `lat numeric(9,6)`, `lon numeric(9,6)`, `attributes jsonb`, `created_at`, `updated_at` |
| `assignments` | `id uuid pk`, `tenant_id`, `project_id` unique, `purpose` (цель оценки), `value_type`, `valuation_date date`, `customer`, `restrictions`, `basis`, `created_at`, `updated_at` |
| `documents` | `id uuid pk`, `tenant_id`, `project_id`, `filename`, `mime`, `size_bytes bigint`, `sha256`, `kind`, `status` (`pending|available|rejected`), `rejection_reason`, `s3_bucket`, `s3_key`, `version int`, `uploaded_by`, `uploaded_at`, `verified_at`; unique(`project_id`,`sha256`,`kind`) |
| `document_extractions` | `id uuid pk`, `tenant_id`, `document_id`, `job_id`, `status`, `text_key`, `pages int`, `warnings jsonb`, `created_at` |
| `evidence` | `id uuid pk`, `tenant_id`, `project_id`, `code`, `field_key`, `label`, `value_type` (`string|number|money|date|bool|enum`), `value_text`, `value_num numeric(20,6)`, `value_date date`, `value_bool`, `unit`, `currency`, `source_type` (`document|manual|market|calculation`), `source_document_id`, `source_page int`, `source_fragment text`, `source_observation_id`, `confidence numeric(4,3)`, `review_status` (`proposed|approved|rejected|conflict`), `reviewed_by`, `reviewed_at`, `superseded_by`, `created_at`, `created_by` |
| `evidence_conflicts` | `id uuid pk`, `tenant_id`, `project_id`, `field_key`, `evidence_ids uuid[]`, `resolution` (`pending|chosen`), `chosen_evidence_id`, `resolved_by`, `resolved_at`, `note` |
| `comparable_snapshots` | `id uuid pk`, `tenant_id`, `project_id`, `status` (`proposed|approved|rejected`), `rank int`, `score numeric(6,4)`, `score_explanation jsonb`, `observation_id`, `source`, `source_url`, `observed_at`, `snapshot jsonb not null` (неизменяемые поля), `selection_reason`, `approved_by`, `approved_at`, `created_at`; уникальность по (`project_id`,`observation_id`) |
| `calculations` | `id uuid pk`, `tenant_id`, `project_id`, `revision int`, `calculation_id uuid` (id в valuation), `method_code`, `method_version`, `input_hash`, `result jsonb`, `status` (`computed|approved|superseded`), `created_at`, `approved_by`, `approved_at` |
| `drafts` | `id uuid pk`, `tenant_id`, `project_id`, `revision int`, `status` (`draft|approved`), `sections jsonb`, `evidence_refs uuid[]`, `generator` (`deterministic|llm`), `model_version`, `created_at`, `updated_at` |
| `validations` | `id uuid pk`, `tenant_id`, `project_id`, `revision int`, `draft_id`, `status` (`passed|failed|warnings`), `protocol jsonb`, `created_at` |
| `reviews` | `id uuid pk`, `tenant_id`, `project_id`, `revision int`, `subject_type` (`evidence|comparable|calculation|draft|report`), `subject_id uuid`, `decision` (`approved|rejected`), `comment`, `reviewer_id`, `created_at` |
| `jobs` | см. `SERVICE_CONVENTIONS.md §8` |
| `job_events` | `id bigserial`, `job_id`, `status`, `message`, `progress`, `created_at` |
| `idempotency_keys` | `scope text`, `idempotency_key text`, `tenant_id`, `request_hash text`, `response jsonb`, `status_code int`, `created_at`, `expires_at`; pk(`scope`,`idempotency_key`) |
| `audit_events` | `id bigserial`, `tenant_id`, `actor_id`, `project_id`, `action`, `target_type`, `target_id`, `result`, `correlation_id`, `request_id`, `ip inet`, `metadata jsonb`, `created_at`; append-only (нет UPDATE/DELETE) |
| `notifications` | `id uuid pk`, `tenant_id`, `user_id`, `type`, `title`, `body`, `project_id`, `job_id`, `read_at`, `created_at` |
| `outbox` | см. контракт `libs/go/outbox` |
| `inbox` | `message_id uuid pk`, `consumer text`, `processed_at` |

## `ocenka_market` (владелец: market) + ClickHouse + S3

PostgreSQL: только метаданные, состояния партий, манифесты, outbox. **Полного
массива наблюдений в PostgreSQL нет.**

| Таблица | Ключевые поля |
|---|---|
| `market_sources` | `id uuid pk`, `code unique`, `name`, `kind` (`csv|jsonl|parquet|api`), `domain` (`real_estate|vehicle|equipment|machinery`), `license_note`, `scope` (`system|tenant`), `tenant_id`, `created_at` |
| `import_batches` | `id uuid pk`, `tenant_id`, `source_id`, `domain`, `object_ref`, `schema_version`, `adapter_version`, `status` (`queued|running|normalizing|writing|published|failed|cancelled|quarantined`), `idempotency_key`, `raw_bucket`, `raw_key`, `raw_sha256`, `raw_bytes bigint`, `rows_read bigint`, `rows_accepted bigint`, `rows_rejected bigint`, `rows_duplicate bigint`, `rows_updated bigint`, `error_summary jsonb`, `watermark_at`, `created_at`, `started_at`, `finished_at`; unique(`tenant_id`,`idempotency_key`) |
| `batch_checkpoints` | `id bigserial`, `batch_id`, `chunk_index int`, `parquet_key`, `parquet_sha256`, `rows bigint`, `status` (`written|inserted|verified`), `created_at`; unique(`batch_id`,`chunk_index`) |
| `manifests` | `id uuid pk`, `batch_id`, `kind` (`parquet|raw`), `key`, `sha256`, `rows bigint`, `min_observed_at`, `max_observed_at`, `meta jsonb`, `created_at` |
| `import_error_summaries` | `id bigserial`, `batch_id`, `error_code`, `count bigint`, `sample_row int`, `sample_reason text`, `quarantine_key`, `updated_at`; unique(`batch_id`,`error_code`) |
| `geo_reference` | `id uuid pk`, `tenant_id`, `level` (`country|region|city|district`), `code`, `name`, `parent_id`, `geom geometry(MultiPolygon,4326)`, `centroid geometry(Point,4326)`; GiST по `geom` |
| `published_watermarks` | `id uuid pk`, `scope_key text unique`, `batch_id`, `watermark_at timestamptz`, `published_at`, `manifest_id` |
| `outbox`, `inbox` | контракт outbox/inbox |

ClickHouse (БД `market`), см. `docs/architecture/MARKET_DATA_PLATFORM.md`:
`listings_history` (наблюдения), `listings_current` (последняя версия),
`market_aggregates` (витрины), `ingest_staging` (неопубликованные партии).

S3: `raw/` (неизменяемые исходники), `parquet/` (нормализованный архив),
`quarantine/` (отклонённые строки), `media/` (фото — не в ClickHouse).

## `ocenka_valuation` (владелец: valuation)

| Таблица | Ключевые поля |
|---|---|
| `methods` | `code text pk`, `name`, `domain`, `approach` (`comparative|income|cost`), `status` (`active|deprecated`) |
| `method_versions` | `id uuid pk`, `method_code`, `version int`, `spec jsonb`, `source_note`, `checksum`, `effective_from`, `created_at`; unique(`method_code`,`version`) |
| `input_snapshots` | `id uuid pk`, `tenant_id`, `project_id`, `input_hash`, `payload jsonb`, `created_at`; unique(`input_hash`) |
| `calculations` | `id uuid pk`, `tenant_id`, `project_id`, `input_snapshot_id`, `method_code`, `method_version`, `input_hash`, `status` (`computed|failed`), `result jsonb`, `warnings jsonb`, `error_code`, `duration_ms int`, `created_at` |
| `calculation_steps` | `id bigserial`, `calculation_id`, `step_no int`, `code`, `label`, `formula`, `inputs jsonb`, `output decimal`, `unit`, `note` |
| `outbox`, `inbox` | контракт outbox/inbox |

## `ocenka_intelligence` (владелец: intelligence)

| Таблица | Ключевые поля |
|---|---|
| `knowledge_documents` | `id uuid pk`, `tenant_id`, `scope` (`system|tenant`), `title`, `jurisdiction`, `kind` (`normative|methodology|template|rule|other`), `status` (`draft|published|archived`), `created_at` |
| `knowledge_versions` | `id uuid pk`, `document_id`, `version int`, `effective_from date`, `effective_to date`, `approval_status` (`pending|approved|rejected`), `s3_key`, `sha256`, `text_key`, `created_at`; unique(`document_id`,`version`) |
| `knowledge_chunks` | `id uuid pk`, `version_id`, `chunk_no int`, `content text`, `page_from int`, `page_to int`, `embedding vector(1536)` nullable (pgvector опционален) |
| `extraction_runs` | `id uuid pk`, `tenant_id`, `document_id`, `job_id`, `status`, `pages int`, `engine` (`text_layer|ocr|llm`), `result jsonb`, `warnings jsonb`, `created_at` |
| `generation_runs` | `id uuid pk`, `tenant_id`, `project_id`, `job_id`, `status`, `generator` (`deterministic|llm`), `model_version`, `prompt_hash`, `result jsonb`, `warnings jsonb`, `created_at` |
| `validation_runs` | `id uuid pk`, `tenant_id`, `project_id`, `job_id`, `status`, `rules_version`, `result jsonb`, `created_at` |
| `model_versions` | `id uuid pk`, `code`, `version`, `kind` (`ranking|extraction|generation|validation`), `status` (`registered|active|retired`), `metrics jsonb`, `artifact_key`, `created_at`; unique(`code`,`version`) |
| `outbox`, `inbox` | контракт outbox/inbox |

Без эмбеддингов `knowledge_chunks.embedding IS NULL`, гибридный поиск честно
сообщает `insufficient_evidence`/`lexical_only`.

## `ocenka_report` (владелец: report)

| Таблица | Ключевые поля |
|---|---|
| `templates` | `id uuid pk`, `tenant_id`, `scope` (`system|tenant`), `code`, `name`, `kind` (`docx|xlsx`), `status` (`draft|active|archived`), `created_at`; unique(`tenant_id`,`code`) |
| `template_versions` | `id uuid pk`, `template_id`, `version int`, `s3_key`, `sha256`, `status` (`requires_review|verified|deprecated`), `created_at`; unique(`template_id`,`version`) |
| `report_runs` | `id uuid pk`, `tenant_id`, `project_id`, `revision int`, `job_id`, `status` (`queued|rendering|ready|failed`), `template_version_id`, `input_hash`, `created_at`, `finished_at` |
| `artifacts` | `id uuid pk`, `tenant_id`, `report_run_id`, `project_id`, `revision int`, `format` (`docx|pdf|xlsx`), `s3_key`, `mime`, `size_bytes`, `sha256`, `status` (`draft|final`), `created_at`; unique(`report_run_id`,`format`) |
| `outbox`, `inbox` | контракт outbox/inbox |

## Доступ к S3

| Bucket | Владелец | Содержимое |
|---|---|---|
| `ocenka-market-raw` | market | оригинальные выгрузки, immutable |
| `ocenka-market-parquet` | market | нормализованные Parquet chunks + manifests |
| `ocenka-market-quarantine` | market | отклонённые строки |
| `ocenka-core` | core | документы проектов (immutable по версии) |
| `ocenka-intelligence` | intelligence | извлечённый текст, артефакты моделей |
| `ocenka-report` | report | шаблоны и артефакты отчётов |

Ключи формируются из UUID (`tenant_id/project_id/uuid/filename`), не из
пользовательских имён. Проверка прав — до выдачи presigned URL; TTL ≤ 5 минут.
