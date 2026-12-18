-- 0009_valuation_workflow.sql — рабочее место оценщика (18.12.2026):
--   * выбранная методика и момент завершения подбора хранятся в проекте;
--   * статусы аналогов: proposed / selected / approved / rejected /
--     not_used / excluded (вместо трёх);
--   * снятие утверждения (approved → selected) разрешено явно; неизменяемость
--     снимка сохраняется для всех когда-либо утверждённых аналогов.

ALTER TABLE projects
    ADD COLUMN IF NOT EXISTS selected_method_code text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS selected_method_version integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS method_parameters jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS selection_closed_at timestamptz;

ALTER TABLE comparable_snapshots DROP CONSTRAINT IF EXISTS comparable_status_chk;
ALTER TABLE comparable_snapshots
    ADD CONSTRAINT comparable_status_chk CHECK (status IN (
        'proposed', 'selected', 'approved', 'rejected', 'not_used', 'excluded'
    ));

CREATE OR REPLACE FUNCTION core_comparable_snapshot_immutable() RETURNS trigger
LANGUAGE plpgsql AS $fn$
BEGIN
    -- Снимок утверждённого (или когда-либо утверждавшегося) аналога не
    -- меняется. Снять утверждение можно (approved → selected/excluded), но
    -- подменить исходные данные уже выбранного аналога нельзя.
    IF (OLD.status = 'approved' OR OLD.approved_at IS NOT NULL)
       AND NEW.snapshot IS DISTINCT FROM OLD.snapshot THEN
        RAISE EXCEPTION 'approved comparable snapshot is immutable'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$fn$;

-- Быстрый поиск аналогов по проекту/статусу уже покрыт индексом
-- comparable_tenant_project_idx (tenant_id, project_id, status, rank, created_at).
