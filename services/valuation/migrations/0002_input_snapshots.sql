-- 0002_input_snapshots.sql — неизменяемые снимки входа расчёта.
--
-- Отклонение от docs/architecture/DATA_OWNERSHIP.md (там unique(input_hash)):
-- уникальность сделана по (tenant_id, input_hash). Причина: RLS скрывает чужие
-- строки, и глобальный unique(input_hash) позволил бы (а) конфликт вставки у
-- другого тенанта, (б) утечку факта существования снимка через код ошибки.
-- Идемпотентность расчёта при этом сохраняется в пределах тенанта.

CREATE TABLE IF NOT EXISTS input_snapshots (
    id         uuid PRIMARY KEY,
    tenant_id  uuid NOT NULL,
    project_id uuid,
    input_hash text NOT NULL CHECK (input_hash ~ '^[a-f0-9]{64}$'),
    payload    jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, input_hash)
);

CREATE INDEX IF NOT EXISTS input_snapshots_tenant_project_idx
    ON input_snapshots (tenant_id, project_id, created_at DESC);

ALTER TABLE input_snapshots ENABLE ROW LEVEL SECURITY;
ALTER TABLE input_snapshots FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON input_snapshots;
CREATE POLICY tenant_isolation ON input_snapshots
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);

COMMENT ON TABLE input_snapshots IS 'Неизменяемый снимок входа расчёта. payload = канонический Input (decimal строкой).';
COMMENT ON COLUMN input_snapshots.input_hash IS 'sha256 канонического JSON входа, не зависит от порядка ключей запроса.';
