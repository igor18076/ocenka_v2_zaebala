-- Частичный функциональный индекс для оценки верхней границы backfill
-- (MAX(provider_id::bigint) по числовым provider_id). Без него запрос
-- updateBackfillUpper делал полный seq scan ads_versions (на 6,8 млн строк —
-- десятки секунд/минуты на HDD, при 210 млн — неприемлемо).
CREATE INDEX IF NOT EXISTS ads_versions_provider_num_idx
    ON ads_versions ((provider_id::numeric))
    WHERE provider_id ~ '^[0-9]+$';
