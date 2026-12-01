-- 0008_legacy_imports.sql — контролируемый импорт данных старого приложения (AC16/LA21).
--
-- Пользователь загружает JSON-экспорт старого приложения через UI. Сервис
-- сохраняет исходный файл в S3, фиксирует sha256 и отчёт о результате, а проекты
-- создаёт идемпотентно (детерминированные UUID от tenant+legacy id). Повторная
-- загрузка того же файла возвращает ранее сформированный отчёт и ничего не
-- дублирует.
--
-- В таблице хранится только отчёт и ссылка на исходник: сами данные попадают в
-- projects/assets, а неподдерживаемые сущности остаются в исходном файле.

CREATE TABLE IF NOT EXISTS legacy_imports (
    id            uuid PRIMARY KEY,
    tenant_id     uuid NOT NULL,
    source_sha256 text NOT NULL,
    schema        text NOT NULL,
    source_key    text NOT NULL DEFAULT '',
    report        jsonb NOT NULL,
    created_by    uuid NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);

-- Один и тот же файл в организации импортируется один раз (идемпотентность).
CREATE UNIQUE INDEX IF NOT EXISTS legacy_imports_tenant_sha_uidx
    ON legacy_imports (tenant_id, source_sha256);

ALTER TABLE legacy_imports ENABLE ROW LEVEL SECURITY;
ALTER TABLE legacy_imports FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON legacy_imports;
CREATE POLICY tenant_isolation ON legacy_imports
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ocenka_core') THEN
        EXECUTE 'GRANT SELECT, INSERT ON legacy_imports TO ocenka_core';
    END IF;
END $$;
