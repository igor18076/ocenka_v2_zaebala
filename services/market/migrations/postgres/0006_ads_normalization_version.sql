-- Версия нормализации ADS-версий: позволяет безопасно переобработать
-- сохранённые исходные данные (raw) после изменения правил нормализации, не
-- удаляя и не перезагружая объявления из внешнего API.
ALTER TABLE ads_versions
    ADD COLUMN IF NOT EXISTS normalization_version int NOT NULL DEFAULT 1;

CREATE INDEX IF NOT EXISTS ads_versions_normalization_idx
    ON ads_versions (normalization_version);
