-- 0018_analytics_v2_latest_columns.sql — сужение listings_latest для
-- пересборки без OOM: в таблице только поля, нужные аналитике, и производные
-- признаки; attributes/description не хранятся (в базовом слое извлекаются
-- только три ключа attributes). 0017 уже применена на сервере с прежним
-- набором колонок, поэтому пересоздаём таблицу (данные витрины производные,
-- пересобираются rebuild-analytics-v2; исходная история не затрагивается).

DROP TABLE IF EXISTS market.listings_latest;

CREATE TABLE market.listings_latest
(
    scope_key              LowCardinality(String),
    domain                 LowCardinality(String),
    listing_id             String,
    observation_id         String,
    observed_at            DateTime64(3, 'UTC'),
    ingested_at            DateTime64(3, 'UTC'),
    source_code            LowCardinality(String),
    region_id              UInt32,
    region_code            LowCardinality(String),
    city_id                UInt32,
    city                   LowCardinality(String),
    district               LowCardinality(String),
    address_hash           UInt64,
    lat                    Nullable(Float64),
    lon                    Nullable(Float64),
    property_type          LowCardinality(String),
    deal_type              LowCardinality(String),
    rent_period            LowCardinality(String),
    deal_bucket            LowCardinality(String),
    market_segment         LowCardinality(String),
    price                  Nullable(Float64),
    currency               LowCardinality(String),
    area_m2                Nullable(Float64),
    rooms                  Nullable(UInt8),
    year_built             Nullable(UInt16),
    wall_material          LowCardinality(String),
    condition              LowCardinality(String),
    quality_flags          Array(String),
    is_active              UInt8,
    price_unit             LowCardinality(String),
    unit_price             Nullable(Float64),
    price_valid            UInt8,
    unit_price_valid       UInt8,
    iqr_outlier            UInt8,
    unit_price_clean       UInt8,
    rebuilt_at             DateTime64(3, 'UTC')
)
ENGINE = ReplacingMergeTree(rebuilt_at)
PARTITION BY tuple()
ORDER BY (scope_key, domain, listing_id)
SETTINGS index_granularity = 8192;
