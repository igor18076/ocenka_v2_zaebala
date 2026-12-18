-- 0021_analytics_current_month.sql — месяц последнего наблюдения в current-витрине.
--
-- 0019 агрегировала listings_latest по измерениям без времени; фильтр периода
-- по max(observed_at) группы включал/исключал группы целиком (неверно для
-- «за 12 месяцев»). Добавляем observed_month (месяц последнего наблюдения
-- объявления) в ключ и группировку: период фильтрует объявления по их
-- последнему месяцу (границы периода округляются до месяца — это согласовано
-- с месячными счётчиками/трендами; точные даты остаются в listings_latest).
-- Витрина производная и пересобирается --current-only.

DROP TABLE IF EXISTS market.analytics_current_v2;

CREATE TABLE market.analytics_current_v2
(
    scope_key              LowCardinality(String),
    domain                 LowCardinality(String),
    observed_month         Date,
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
ORDER BY (scope_key, domain, observed_month, region_id, city_id, district, property_type,
          deal_bucket, market_segment, price_unit, source_code, is_active, currency)
SETTINGS index_granularity = 8192;
