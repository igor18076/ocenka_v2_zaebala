-- 0017_analytics_v2.sql — витрины аналитики рынка v2 (18.12.2026).
--
-- Три производные таблицы, пересобираемые CLI `market rebuild-analytics-v2`:
--   * market.listings_latest      — текущий срез: последняя версия на listing_id,
--     все поля + производные deal_bucket/rent_period/market_segment/price_unit/
--     unit_price/price_valid/unit_price_valid/iqr_outlier; IQR считается внутри
--     сопоставимого сегмента (region_id, property_type, deal_bucket,
--     market_segment, price_unit, currency), n>=8 и IQR>0.
--   * market.analytics_monthly_v2 — месячный кросс-срез по listing_id (одна
--     последняя версия объявления в месяце) × сегмент/гео/источник/активность/
--     единицу/валюту; t-digest состояния для P10/P25/P50/P75/P90 цены и
--     удельной цены; суммы/количества для средних; только «чистые» строки
--     (валидная цена/единица и не IQR-выброс) — исходные данные не удаляются.
--   * market.listing_lifecycle    — одна строка на объявление: первое/последнее
--     наблюдение, число наблюдений, первая/последняя/мин/макс цена, число
--     изменений и снижений цены, максимальное снижение %; для ликвидности и
--     новых объявлений.
--
-- Все таблицы — ReplacingMergeTree(rebuilt_at): пересборка INSERT-only,
-- чтение с FINAL берёт последнюю сборку; DDL/DELETE в runtime не нужны.
-- Партиции: monthly — по месяцу; latest/lifecycle — tuple().

CREATE TABLE IF NOT EXISTS market.analytics_monthly_v2
(
    scope_key              LowCardinality(String),
    domain                 LowCardinality(String),
    month                  Date,
    region_id              UInt32,
    region_code            LowCardinality(String),
    city_id                UInt32,
    city                   LowCardinality(String),
    district               LowCardinality(String),
    property_type          LowCardinality(String),
    deal_bucket            LowCardinality(String),
    rent_period            LowCardinality(String),
    market_segment         LowCardinality(String),
    source_code            LowCardinality(String),
    is_active              UInt8,
    price_unit             LowCardinality(String),
    currency               LowCardinality(String),
    listings               UInt64,
    priced                 UInt64,
    price_sum              Float64,
    price_n                UInt64,
    unit_price_sum         Float64,
    unit_price_n           UInt64,
    area_sum               Float64,
    area_n                 UInt64,
    median_price           AggregateFunction(quantileTDigest(0.5), Float64),
    p10_price              AggregateFunction(quantileTDigest(0.1), Float64),
    p25_price              AggregateFunction(quantileTDigest(0.25), Float64),
    p75_price              AggregateFunction(quantileTDigest(0.75), Float64),
    p90_price              AggregateFunction(quantileTDigest(0.9), Float64),
    median_unit_price      AggregateFunction(quantileTDigest(0.5), Float64),
    p10_unit_price         AggregateFunction(quantileTDigest(0.1), Float64),
    p25_unit_price         AggregateFunction(quantileTDigest(0.25), Float64),
    p75_unit_price         AggregateFunction(quantileTDigest(0.75), Float64),
    p90_unit_price         AggregateFunction(quantileTDigest(0.9), Float64),
    rebuilt_at             DateTime64(3, 'UTC')
)
ENGINE = ReplacingMergeTree(rebuilt_at)
PARTITION BY toYYYYMM(month)
ORDER BY (scope_key, domain, month, region_id, city_id, district, property_type,
          deal_bucket, market_segment, price_unit, source_code, is_active, currency)
SETTINGS index_granularity = 8192;

CREATE TABLE IF NOT EXISTS market.listings_latest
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

CREATE TABLE IF NOT EXISTS market.listing_lifecycle
(
    scope_key              LowCardinality(String),
    domain                 LowCardinality(String),
    listing_id             String,
    property_type          LowCardinality(String),
    deal_type              LowCardinality(String),
    rent_period            LowCardinality(String),
    deal_bucket            LowCardinality(String),
    market_segment         LowCardinality(String),
    region_id              UInt32,
    region_code            LowCardinality(String),
    city_id                UInt32,
    city                   LowCardinality(String),
    district               LowCardinality(String),
    source_code            LowCardinality(String),
    currency               LowCardinality(String),
    first_observed_at      DateTime64(3, 'UTC'),
    last_observed_at       DateTime64(3, 'UTC'),
    observations           UInt64,
    first_price            Nullable(Float64),
    last_price             Nullable(Float64),
    min_price              Nullable(Float64),
    max_price              Nullable(Float64),
    price_changes          UInt32,
    price_cuts             UInt32,
    max_cut_pct            Float64,
    rooms                  Nullable(UInt8),
    last_area_m2           Nullable(Float64),
    last_is_active         UInt8,
    last_observation_id    String,
    rebuilt_at             DateTime64(3, 'UTC')
)
ENGINE = ReplacingMergeTree(rebuilt_at)
PARTITION BY tuple()
ORDER BY (scope_key, domain, listing_id)
SETTINGS index_granularity = 8192;
