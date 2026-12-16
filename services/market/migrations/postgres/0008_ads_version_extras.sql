-- Дополнительные версии объявления за тот же месяц.
--
-- API обычно хранит одну версию объявления в месяц, но иногда возвращает
-- несколько записей с одинаковым (source_id, avitoid, version_month) и разным
-- временем/содержимым (по замерам — около 1% строк). Каноническая таблица
-- ads_versions по-прежнему хранит одну (самую свежую) версию месяца для
-- поиска/оценки, а все остальные записи API сохраняются здесь без потерь.
-- Сырьё (raw) уже очищено от персональных контактов.
CREATE TABLE IF NOT EXISTS ads_version_extras (
    id            bigserial PRIMARY KEY,
    source_id     int NOT NULL,
    avitoid       text NOT NULL,
    provider_id   text NOT NULL DEFAULT '',
    version_month date NOT NULL,
    observed_at   timestamptz NOT NULL,
    api_time      text NOT NULL DEFAULT '',
    raw_sha256    text NOT NULL,
    raw           jsonb NOT NULL DEFAULT '{}'::jsonb,
    quality_score int NOT NULL DEFAULT 0,
    quality_flags text[] NOT NULL DEFAULT '{}',
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source_id, avitoid, provider_id, observed_at, raw_sha256)
);
CREATE INDEX IF NOT EXISTS ads_version_extras_listing_idx ON ads_version_extras (source_id, avitoid, observed_at DESC);
CREATE INDEX IF NOT EXISTS ads_version_extras_month_idx ON ads_version_extras (version_month, source_id);
