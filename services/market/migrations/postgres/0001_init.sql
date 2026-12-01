-- Market Data Service: PostgreSQL-метаданные рынка.
--
-- В PostgreSQL НЕТ полного массива наблюдений: только источники, партии,
-- checkpoint'ы, манифесты, агрегаты ошибок, watermark публикации, справочник
-- территорий (PostGIS), реестр ML-датасетов, outbox/inbox.
-- Наблюдения, история цен и current-состояние живут в ClickHouse
-- (см. services/market/migrations/clickhouse/*.sql).

-- gen_random_uuid() доступен из pgcrypto (установлен infra-скриптом).

-- ---------------------------------------------------------------------------
-- Источники рынка
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS market_sources (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL,
    code          text NOT NULL,
    name          text NOT NULL,
    kind          text NOT NULL CHECK (kind IN ('csv', 'jsonl', 'parquet', 'api')),
    domain        text NOT NULL CHECK (domain IN ('real_estate', 'vehicle', 'equipment', 'machinery')),
    scope_kind    text NOT NULL CHECK (scope_kind IN ('system', 'tenant', 'licensed')),
    license_note  text NOT NULL DEFAULT '',
    parse_config  jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, code)
);

-- ---------------------------------------------------------------------------
-- Партии импорта
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS import_batches (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL,
    scope_key        text NOT NULL,
    scope_kind       text NOT NULL,
    source_id        uuid NOT NULL REFERENCES market_sources (id) ON DELETE RESTRICT,
    domain           text NOT NULL,
    object_ref       text NOT NULL DEFAULT '',
    schema_version   int  NOT NULL DEFAULT 1,
    adapter_version  int  NOT NULL DEFAULT 1,
    status           text NOT NULL CHECK (status IN
                        ('queued', 'running', 'normalizing', 'writing', 'published',
                         'failed', 'cancelled', 'quarantined')),
    cancel_requested boolean NOT NULL DEFAULT false,
    idempotency_key  text NOT NULL,
    dry_run          boolean NOT NULL DEFAULT false,
    raw_bucket       text NOT NULL DEFAULT '',
    raw_key          text NOT NULL DEFAULT '',
    raw_sha256       text NOT NULL DEFAULT '',
    raw_bytes        bigint NOT NULL DEFAULT 0,
    format           text NOT NULL DEFAULT '',
    encoding         text NOT NULL DEFAULT '',
    delimiter        text NOT NULL DEFAULT '',
    rows_read        bigint NOT NULL DEFAULT 0,
    rows_accepted    bigint NOT NULL DEFAULT 0,
    rows_rejected    bigint NOT NULL DEFAULT 0,
    rows_duplicate   bigint NOT NULL DEFAULT 0,
    rows_updated     bigint NOT NULL DEFAULT 0,
    error_summary    jsonb NOT NULL DEFAULT '{}'::jsonb,
    error_code       text NOT NULL DEFAULT '',
    error_detail     text NOT NULL DEFAULT '',
    watermark_at     timestamptz,
    lease_owner      text NOT NULL DEFAULT '',
    lease_epoch      bigint NOT NULL DEFAULT 0,
    lease_expires_at timestamptz,
    created_by       uuid,
    created_at       timestamptz NOT NULL DEFAULT now(),
    started_at       timestamptz,
    finished_at      timestamptz,
    UNIQUE (tenant_id, idempotency_key)
);

CREATE INDEX IF NOT EXISTS import_batches_tenant_created_idx
    ON import_batches (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS import_batches_status_idx
    ON import_batches (status) WHERE status IN ('queued', 'running', 'normalizing', 'writing');
CREATE INDEX IF NOT EXISTS import_batches_raw_sha_idx
    ON import_batches (tenant_id, source_id, raw_sha256);

-- ---------------------------------------------------------------------------
-- Checkpoint'ы и манифесты
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS batch_checkpoints (
    id              bigserial PRIMARY KEY,
    batch_id        uuid NOT NULL REFERENCES import_batches (id) ON DELETE CASCADE,
    tenant_id       uuid NOT NULL,
    chunk_index     int  NOT NULL,
    offset_bytes    bigint NOT NULL DEFAULT 0,
    rows            bigint NOT NULL DEFAULT 0,
    parquet_key     text NOT NULL DEFAULT '',
    parquet_sha256  text NOT NULL DEFAULT '',
    min_observed_at timestamptz,
    max_observed_at timestamptz,
    status          text NOT NULL CHECK (status IN ('written', 'inserted', 'verified')),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (batch_id, chunk_index)
);

CREATE TABLE IF NOT EXISTS manifests (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id        uuid NOT NULL REFERENCES import_batches (id) ON DELETE CASCADE,
    tenant_id       uuid NOT NULL,
    kind            text NOT NULL CHECK (kind IN ('raw', 'parquet', 'dataset', 'quarantine', 'manifest')),
    chunk_index     int  NOT NULL DEFAULT 0,
    key             text NOT NULL,
    sha256          text NOT NULL,
    rows            bigint NOT NULL DEFAULT 0,
    bytes           bigint NOT NULL DEFAULT 0,
    min_observed_at timestamptz,
    max_observed_at timestamptz,
    scope_key       text NOT NULL DEFAULT '',
    meta            jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (batch_id, kind, chunk_index)
);

CREATE INDEX IF NOT EXISTS manifests_batch_idx ON manifests (batch_id, kind, chunk_index);

CREATE TABLE IF NOT EXISTS import_error_summaries (
    id             bigserial PRIMARY KEY,
    batch_id       uuid NOT NULL REFERENCES import_batches (id) ON DELETE CASCADE,
    tenant_id      uuid NOT NULL,
    error_code     text NOT NULL,
    count          bigint NOT NULL DEFAULT 0,
    sample_row     int NOT NULL DEFAULT 0,
    sample_reason  text NOT NULL DEFAULT '',
    quarantine_key text NOT NULL DEFAULT '',
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (batch_id, error_code)
);

-- ---------------------------------------------------------------------------
-- Watermark опубликованных данных (единственный источник истины о видимости)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS published_watermarks (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    scope_key     text NOT NULL UNIQUE,
    batch_id      uuid NOT NULL,
    watermark_at  timestamptz NOT NULL,
    published_at  timestamptz NOT NULL DEFAULT now(),
    manifest_id   uuid,
    rows_accepted bigint NOT NULL DEFAULT 0
);

-- ---------------------------------------------------------------------------
-- Геосправочник (PostGIS). Наблюдения здесь НЕ хранятся.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS geo_reference (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    level        text NOT NULL CHECK (level IN ('country', 'region', 'city', 'district')),
    code         text NOT NULL,
    name         text NOT NULL,
    parent_id    uuid REFERENCES geo_reference (id) ON DELETE SET NULL,
    geom         geometry(MultiPolygon, 4326),
    centroid     geometry(Point, 4326),
    is_synthetic boolean NOT NULL DEFAULT false,
    meta         jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (level, code)
);

CREATE INDEX IF NOT EXISTS geo_reference_geom_idx ON geo_reference USING GIST (geom);
CREATE INDEX IF NOT EXISTS geo_reference_centroid_idx ON geo_reference USING GIST (centroid);
CREATE INDEX IF NOT EXISTS geo_reference_level_name_idx ON geo_reference (level, name);

-- ---------------------------------------------------------------------------
-- Явные ACL лицензированных scope
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS market_scope_grants (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    scope_key  text NOT NULL,
    tenant_id  uuid NOT NULL,
    granted_by uuid,
    expires_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (scope_key, tenant_id)
);

-- ---------------------------------------------------------------------------
-- Реестр ML-датасетов (версионированные Parquet-манифесты). Обучение моделей
-- не выполняется: только интерфейс экспорта и реестр.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS market_datasets (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             uuid NOT NULL,
    scope_keys            text[] NOT NULL,
    domain                text NOT NULL,
    requested_by          uuid,
    status                text NOT NULL CHECK (status IN ('queued', 'running', 'ready', 'failed')),
    filters               jsonb NOT NULL DEFAULT '{}'::jsonb,
    cutoff                timestamptz,
    feature_schema_version int NOT NULL DEFAULT 1,
    schema_json           jsonb NOT NULL DEFAULT '{}'::jsonb,
    rows                  bigint NOT NULL DEFAULT 0,
    bytes                 bigint NOT NULL DEFAULT 0,
    key                   text NOT NULL DEFAULT '',
    sha256                text NOT NULL DEFAULT '',
    manifest_key          text NOT NULL DEFAULT '',
    manifest_sha256       text NOT NULL DEFAULT '',
    error_code            text NOT NULL DEFAULT '',
    error_detail          text NOT NULL DEFAULT '',
    created_at            timestamptz NOT NULL DEFAULT now(),
    finished_at           timestamptz
);

CREATE INDEX IF NOT EXISTS market_datasets_tenant_idx ON market_datasets (tenant_id, created_at DESC);

-- ---------------------------------------------------------------------------
-- Outbox / Inbox (контракт libs/go/outbox)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS outbox (
    id           uuid PRIMARY KEY,
    tenant_id    uuid,
    exchange     text NOT NULL,
    routing_key  text NOT NULL,
    envelope     jsonb NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    attempts     int NOT NULL DEFAULT 0,
    last_error   text
);

CREATE INDEX IF NOT EXISTS outbox_unpublished_idx
    ON outbox (created_at) WHERE published_at IS NULL;

CREATE TABLE IF NOT EXISTS inbox (
    message_id   uuid PRIMARY KEY,
    consumer     text NOT NULL,
    processed_at timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------------------
-- RLS: tenant-owned таблицы. Системный scope — tenant_id = нулевой UUID,
-- а не NULL (конвенция платформы).
-- ---------------------------------------------------------------------------
DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY[
      'market_sources', 'import_batches', 'batch_checkpoints', 'manifests',
      'import_error_summaries', 'market_scope_grants', 'market_datasets'
  ] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    -- DROP и CREATE — отдельными EXECUTE: EXECUTE выполняет одну команду и не
    -- принимает несколько инструкций в строке.
    EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', t);
    EXECUTE format(
      'CREATE POLICY tenant_isolation ON %I '
      'USING (tenant_id = nullif(current_setting(''app.tenant_id'', true), '''')::uuid) '
      'WITH CHECK (tenant_id = nullif(current_setting(''app.tenant_id'', true), '''')::uuid)',
      t);
  END LOOP;
END
$$;

-- published_watermarks, geo_reference, outbox, inbox — технические/справочные
-- таблицы без tenant-owned содержимого. watermarks индексируются по scope_key
-- (scope уже кодирует tenant), справочник территорий общий.
