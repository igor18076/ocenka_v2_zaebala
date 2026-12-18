-- 0019_analytics_current_v2.sql — агрегированная текущая витрина v2.
--
-- Строится из market.listings_latest (одна строка на объявление) по всем
-- измерениям сразу; нужна для быстрых overview/compare/meta (<3 c):
-- один скан 4.8M строк заменяется чтением ~десятков тысяч групп.
-- Условные t-digest состояния: quantileTDigestStateIf(0.5)(..., cond) —
-- агрегат того же типа, что хранится в колонках (проверено на CH 24.8).
-- Пересборка: market rebuild-analytics-v2 --current-only (или полный запуск).

CREATE TABLE IF NOT EXISTS market.analytics_current_v2
(
    scope_key              LowCardinality(String),
    domain                 LowCardinality(String),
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
    area_valid             UInt64,
    rooms_known            UInt64,
    year_built_known       UInt64,
    walls_known            UInt64,
    condition_known        UInt64,
    price_sample           UInt64,
    unit_price_sample      UInt64,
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
    first_observed_at      DateTime64(3, 'UTC'),
    last_observed_at       DateTime64(3, 'UTC'),
    rebuilt_at             DateTime64(3, 'UTC')
)
ENGINE = ReplacingMergeTree(rebuilt_at)
PARTITION BY tuple()
ORDER BY (scope_key, domain, region_id, city_id, district, property_type,
          deal_bucket, market_segment, price_unit, source_code, is_active, currency)
SETTINGS index_granularity = 8192;
