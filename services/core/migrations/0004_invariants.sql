-- 0004_invariants.sql — инварианты, которые нельзя обеспечить только в Go:
--   * снимок утверждённого аналога неизменяем (повторный импорт рынка его не трогает);
--   * updated_at поддерживается триггером, а не надеждой на каждый UPDATE.

CREATE OR REPLACE FUNCTION core_comparable_snapshot_immutable() RETURNS trigger
LANGUAGE plpgsql AS $fn$
BEGIN
    IF OLD.status = 'approved' AND NEW.snapshot IS DISTINCT FROM OLD.snapshot THEN
        RAISE EXCEPTION 'approved comparable snapshot is immutable'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF OLD.status = 'approved' AND OLD.approved_at IS NOT NULL AND NEW.approved_at IS NULL THEN
        RAISE EXCEPTION 'approved comparable cannot be un-approved implicitly'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$fn$;

DROP TRIGGER IF EXISTS comparable_snapshot_immutable ON comparable_snapshots;
CREATE TRIGGER comparable_snapshot_immutable
    BEFORE UPDATE ON comparable_snapshots
    FOR EACH ROW EXECUTE FUNCTION core_comparable_snapshot_immutable();

CREATE OR REPLACE FUNCTION core_touch_updated_at() RETURNS trigger
LANGUAGE plpgsql AS $fn$
BEGIN
    NEW.updated_at := now();
    RETURN NEW;
END
$fn$;

DO $$
DECLARE
    t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['projects', 'assets', 'assignments', 'comparable_snapshots', 'drafts', 'jobs'] LOOP
        EXECUTE format('DROP TRIGGER IF EXISTS %I_touch_updated_at ON %I', t, t);
        EXECUTE format(
            'CREATE TRIGGER %I_touch_updated_at BEFORE UPDATE ON %I '
            'FOR EACH ROW EXECUTE FUNCTION core_touch_updated_at()', t, t);
    END LOOP;
END $$;

-- Утверждённый расчёт нельзя переписать: результат и вход фиксируются.
CREATE OR REPLACE FUNCTION core_calculation_immutable() RETURNS trigger
LANGUAGE plpgsql AS $fn$
BEGIN
    IF OLD.status = 'approved' AND (
        NEW.request_input IS DISTINCT FROM OLD.request_input
        OR NEW.input_hash IS DISTINCT FROM OLD.input_hash
        OR NEW.result IS DISTINCT FROM OLD.result
        OR NEW.method_code IS DISTINCT FROM OLD.method_code
        OR NEW.method_version IS DISTINCT FROM OLD.method_version
    ) THEN
        RAISE EXCEPTION 'approved calculation is immutable'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$fn$;

DROP TRIGGER IF EXISTS calculation_immutable ON calculations;
CREATE TRIGGER calculation_immutable
    BEFORE UPDATE ON calculations
    FOR EACH ROW EXECUTE FUNCTION core_calculation_immutable();
