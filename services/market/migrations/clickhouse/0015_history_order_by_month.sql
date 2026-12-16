-- 0015_history_order_by_month.sql — один observation_id = одна строка истории.
--
-- 0014 убрала payload_sha256 из ORDER BY, но observed_at остался. ADS за один
-- месяц отдаёт несколько записей одного объявления с разными датами; у них
-- одинаковый observation_id (хеш source+avitoid+version_month), но разный
-- observed_at, поэтому после 0014 они снова не схлопывались FINAL (на 20:56
-- UTC — 30 групп, ingested_at одинаковый). В PG каноническая версия месяца
-- одна (самая свежая по observed_at). Исключаем observed_at из ключа: теперь
-- ReplacingMergeTree хранит последнюю версию месяца по ingested_at/observed_at,
-- как PG; фильтры поиска применяются к ней. Пересоздание таблицы с
-- дедупликацией по observation_id (последняя по observed_at, ingested_at).
-- Применять при остановленном импорте ADS.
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
    INDEX idx_observed_at observed_at TYPE minmax GRANULARITY 1
)
ENGINE = ReplacingMergeTree(ingested_at)
PARTITION BY region_code
ORDER BY (scope_key, region_id, city_id, property_type, deal_type, listing_id, observation_id)
SETTINGS index_granularity = 8192;

INSERT INTO market.listings_history_new
SELECT *
FROM market.listings_history
ORDER BY observation_id, observed_at DESC, ingested_at DESC
LIMIT 1 BY observation_id;

RENAME TABLE market.listings_history TO market.listings_history_old,
             market.listings_history_new TO market.listings_history;
DROP TABLE market.listings_history_old;