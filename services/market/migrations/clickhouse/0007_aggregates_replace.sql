-- 0007_aggregates_replace.sql — витрина без DDL в runtime.
--
-- Пересборка месяца через DROP PARTITION требует ALTER, а пользователь market_app
-- описан в users.xml (read-only storage) — выдать право нельзя. Поэтому витрина
-- возвращается к ReplacingMergeTree(rebuilt_at): каждая пересборка добавляет
-- строки, чтение с FINAL берёт последнюю. Состояния квантилей — t-digest
-- (единицы КБ), поэтому дубли пересборок стоят дёшево: на 10M это ~18 МиБ на
-- 4 тыс. строк вместо 646 МиБ с quantileExact.

CREATE TABLE IF NOT EXISTS market.market_aggregates_v4
(
    scope_key              LowCardinality(String),
    domain                 LowCardinality(String),
    region_id              UInt32,
    city_id                UInt32,
    property_type          LowCardinality(String),
    deal_type              LowCardinality(String),
    price_kind             LowCardinality(String),
    currency               FixedString(3),
    month                  Date,
    observations           UInt64,
    listings               UInt64,
    median_price           AggregateFunction(quantileTDigest(0.5), Float64),
    median_price_per_m2    AggregateFunction(quantileTDigest(0.5), Float64),
    p25_price_per_m2       AggregateFunction(quantileTDigest(0.25), Float64),
    p75_price_per_m2       AggregateFunction(quantileTDigest(0.75), Float64),
    rebuilt_at             DateTime64(3, 'UTC')
)
ENGINE = ReplacingMergeTree(rebuilt_at)
PARTITION BY toYYYYMM(month)
ORDER BY (scope_key, domain, region_id, city_id, property_type, deal_type, price_kind, currency, month)
SETTINGS index_granularity = 8192;

INSERT INTO market.market_aggregates_v4
SELECT
    scope_key, domain, region_id, city_id, property_type, deal_type, price_kind,
    currency, month, observations, listings,
    median_price, median_price_per_m2, p25_price_per_m2, p75_price_per_m2,
    now64(3) AS rebuilt_at
FROM market.market_aggregates;

RENAME TABLE market.market_aggregates TO market.market_aggregates_old,
             market.market_aggregates_v4 TO market.market_aggregates;

DROP TABLE market.market_aggregates_old;