-- 0016_history_dedup_month.sql — один observation_id = одна строка истории
-- независимо от смены региона/города/типа внутри месяца.
--
-- 0015 убрала observed_at из ORDER BY, но таблица партиционировалась по
-- region_code, а ORDER BY включал region_id/city_id/property_type/deal_type.
-- Инкрементальная загрузка обновляет ADS-объявление: у одного observation_id
-- (source+avitoid+version_month, месяц по Москве) меняется город/регион
-- (например, «Москва» -> «Новая Москва»; на 03:10 UTC 17.12 — 47 групп
-- house/sale). Старая строка остаётся в старой партиции, новая — в новой;
-- FINAL не схлопывает их, поиск/аналитика видят дубль, а verify/финализатор
-- требуют 0 дублей observation_id. PG хранит одну каноническую версию месяца.
--
-- Решение: партиции по месяцу версии (МСК, как ObservationID) и
-- ORDER BY (scope_key, observation_id): одна строка на observation_id,
-- побеждает последняя по ingested_at (ReplacingMergeTree); при копировании
-- дедупликация по observation_id с приоритетом observed_at DESC, ingested_at DESC.
-- Фильтры region_code/city/property_type/deal_type/source_code и
-- region_id/city_id теперь обслуживаются bloom-индексами.
-- Применять при остановленном импорте ADS (market остановлен).

DROP TABLE IF EXISTS market.listings_history_new;
CREATE TABLE market.listings_history_new
(
    `observation_id` String CODEC(ZSTD(1)),
    `listing_id` String CODEC(ZSTD(1)),
    `scope_key` LowCardinality(String),
    `scope_kind` LowCardinality(String),
    `tenant_id` UUID,
    `domain` LowCardinality(String),
    `source_code` LowCardinality(String),
    `external_id` String CODEC(ZSTD(1)),
    `source_url` String CODEC(ZSTD(3)),
    `observed_at` DateTime64(3, 'UTC'),
    `published_at` Nullable(DateTime64(3, 'UTC')),
    `ingested_at` DateTime64(3, 'UTC'),
    `batch_id` UUID,
    `schema_version` UInt16,
    `normalization_version` UInt16,
    `payload_sha256` String CODEC(ZSTD(1)),
    `region_id` UInt32,
    `region_code` LowCardinality(String),
    `city_id` UInt32,
    `city` LowCardinality(String),
    `district` String CODEC(ZSTD(3)),
    `address` String CODEC(ZSTD(3)),
    `lat` Nullable(Float64),
    `lon` Nullable(Float64),
    `h3_cell` UInt64,
    `property_type` LowCardinality(String),
    `deal_type` LowCardinality(String),
    `price_kind` LowCardinality(String),
    `price` Nullable(Decimal(18, 2)),
    `currency` FixedString(3),
    `price_per_m2` Nullable(Decimal(18, 2)),
    `price_per_m2_derived` UInt8,
    `area_m2` Nullable(Decimal(14, 2)),
    `area_unit` LowCardinality(String),
    `rooms` Nullable(UInt8),
    `floor` Nullable(UInt16),
    `floors_total` Nullable(UInt16),
    `year_built` Nullable(UInt16),
    `wall_material` LowCardinality(String),
    `condition` LowCardinality(String),
    `attributes` Map(String, String),
    `quality_score` UInt8,
    `quality_flags` Array(String),
    `is_active` UInt8,
    `description` String CODEC(ZSTD(3)),
    INDEX idx_observation_id observation_id TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_listing_id listing_id TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_h3_cell h3_cell TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_price price TYPE minmax GRANULARITY 4,
    INDEX idx_price_per_m2 price_per_m2 TYPE minmax GRANULARITY 4,
    INDEX idx_area_m2 area_m2 TYPE minmax GRANULARITY 4,
    INDEX idx_observed_at observed_at TYPE minmax GRANULARITY 1,
    INDEX idx_region_code region_code TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_city city TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_region_id region_id TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_city_id city_id TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_property_type property_type TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_deal_type deal_type TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_source_code source_code TYPE bloom_filter(0.01) GRANULARITY 4
)
ENGINE = ReplacingMergeTree(ingested_at)
PARTITION BY toYYYYMM(observed_at, 'Europe/Moscow')
ORDER BY (scope_key, observation_id)
SETTINGS index_granularity = 8192;

INSERT INTO market.listings_history_new
SELECT *
FROM market.listings_history
ORDER BY observation_id, observed_at DESC, ingested_at DESC
LIMIT 1 BY observation_id;

RENAME TABLE market.listings_history TO market.listings_history_old,
             market.listings_history_new TO market.listings_history;
DROP TABLE market.listings_history_old;