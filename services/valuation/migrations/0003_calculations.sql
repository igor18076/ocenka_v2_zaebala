-- 0003_calculations.sql — расчёты и их шаги.
--
-- Расчёт идемпотентен: уникальность (tenant_id, method_code, method_version,
-- input_hash). Повторная публикация того же снимка возвращает существующий
-- расчёт, а не создаёт новый. Записи не изменяются и не удаляются.
--
-- calculation_steps.tenant_id — расширение схемы DATA_OWNERSHIP (там таблица без
-- tenant_id): нужно для RLS, иначе шаги можно было бы читать в обход политики
-- родительского расчёта.

CREATE TABLE IF NOT EXISTS calculations (
    id                uuid PRIMARY KEY,
    tenant_id         uuid NOT NULL,
    project_id        uuid,
    input_snapshot_id uuid NOT NULL REFERENCES input_snapshots (id) ON DELETE RESTRICT,
    method_code       text NOT NULL,
    method_version    integer NOT NULL,
    input_hash        text NOT NULL CHECK (input_hash ~ '^[a-f0-9]{64}$'),
    status            text NOT NULL CHECK (status IN ('computed', 'failed')),
    result            jsonb,
    warnings          jsonb NOT NULL DEFAULT '[]'::jsonb,
    error_code        text,
    duration_ms       integer NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    created_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT calculations_method_fk
        FOREIGN KEY (method_code, method_version)
        REFERENCES method_versions (method_code, version) ON DELETE RESTRICT,
    CONSTRAINT calculations_computed_has_result
        CHECK (status <> 'computed' OR result IS NOT NULL),
    CONSTRAINT calculations_failed_has_error
        CHECK (status <> 'failed' OR error_code IS NOT NULL),
    UNIQUE (tenant_id, method_code, method_version, input_hash)
);

CREATE INDEX IF NOT EXISTS calculations_tenant_project_idx
    ON calculations (tenant_id, project_id, created_at DESC);

CREATE TABLE IF NOT EXISTS calculation_steps (
    id             bigserial PRIMARY KEY,
    tenant_id      uuid NOT NULL,
    calculation_id uuid NOT NULL REFERENCES calculations (id) ON DELETE CASCADE,
    step_no        integer NOT NULL CHECK (step_no > 0),
    code           text NOT NULL,
    label          text NOT NULL,
    formula        text NOT NULL DEFAULT '',
    inputs         jsonb NOT NULL DEFAULT '{}'::jsonb,
    output         numeric(30, 6),
    unit           text NOT NULL DEFAULT '',
    note           text NOT NULL DEFAULT '',
    UNIQUE (calculation_id, step_no)
);

CREATE INDEX IF NOT EXISTS calculation_steps_calculation_idx
    ON calculation_steps (calculation_id, step_no);

ALTER TABLE calculations ENABLE ROW LEVEL SECURITY;
ALTER TABLE calculations FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON calculations;
CREATE POLICY tenant_isolation ON calculations
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);

ALTER TABLE calculation_steps ENABLE ROW LEVEL SECURITY;
ALTER TABLE calculation_steps FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON calculation_steps;
CREATE POLICY tenant_isolation ON calculation_steps
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);

COMMENT ON TABLE calculations IS 'Версии расчёта. Не изменяются после записи; ручная правка параметров создаёт новый расчёт.';
COMMENT ON COLUMN calculations.input_hash IS 'sha256 канонического JSON входа; idempotency key вместе с методикой и версией.';
COMMENT ON COLUMN calculations.result IS 'Результат (Result): value, value_per_m2, components, intermediates, rounding, warnings, result_hash.';
COMMENT ON TABLE calculation_steps IS 'Полный список шагов расчёта: code, label, formula, inputs, output, unit.';
