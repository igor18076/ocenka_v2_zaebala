-- 0003_audit_append_only.sql — запрет UPDATE/DELETE на audit_events.
-- Два независимых уровня:
--   1) права runtime-роли (GRANT только INSERT/SELECT);
--   2) триггер, который блокирует изменение строк даже для владельца таблицы.
-- Ретенция выполняется только через партиционирование/административный шаг,
-- а не удалением строк приложением.

CREATE OR REPLACE FUNCTION core_audit_deny_mutation() RETURNS trigger
LANGUAGE plpgsql AS $fn$
BEGIN
    RAISE EXCEPTION 'audit_events is append-only: % is not allowed', TG_OP
        USING ERRCODE = 'insufficient_privilege';
END
$fn$;

DROP TRIGGER IF EXISTS audit_events_append_only ON audit_events;
CREATE TRIGGER audit_events_append_only
    BEFORE UPDATE OR DELETE ON audit_events
    FOR EACH ROW EXECUTE FUNCTION core_audit_deny_mutation();

-- Runtime-роль ocenka_core существует в compose-окружении; в тестовой БД
-- может отсутствовать — тогда шаг пропускается без ошибки.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ocenka_core') THEN
        EXECUTE 'REVOKE UPDATE, DELETE, TRUNCATE ON audit_events FROM ocenka_core';
        EXECUTE 'GRANT SELECT, INSERT ON audit_events TO ocenka_core';
    END IF;
END $$;
