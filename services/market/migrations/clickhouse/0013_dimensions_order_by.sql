-- 0013_dimensions_order_by.sql — корректный ключ сортировки market_dimensions.
--
-- 0010 добавила property_type/deal_type, 0012 — currency, но ORDER BY остался
-- (scope_key, domain, dimension, value, month). ReplacingMergeTree FINAL
-- схлопывал строки с разными свойством/сделкой/валютой в одну, из-за чего
-- срезы теряли наблюдения, а фильтры по типу/сделке работали некорректно.
-- Пересоздаём таблицу с полным ключом; данные срезов пересобираются из
-- listings_history (производная витрина).
DROP TABLE IF EXISTS market.market_dimensions_new;
CREATE TABLE market.market_dimensions_new
(
    scope_key              LowCardinality(String),
    domain                 LowCardinality(String),
    dimension              LowCardinality(String),
    value                  LowCardinality(String),
    month                  Date,
    observations           UInt64,
    ppm_sum                Float64,
    median_price_per_m2    AggregateFunction(quantileTDigest(0.5), Float64),
    rebuilt_at             DateTime64(3, 'UTC'),
    property_type          LowCardinality(String) DEFAULT '',
    deal_type              LowCardinality(String) DEFAULT '',
    min_price_per_m2       AggregateFunction(min, Float64),
    max_price_per_m2       AggregateFunction(max, Float64),
    currency               LowCardinality(String) DEFAULT ''
)
ENGINE = ReplacingMergeTree(rebuilt_at)
PARTITION BY toYYYYMM(month)
ORDER BY (scope_key, domain, dimension, value, month, currency, property_type, deal_type)
SETTINGS index_granularity = 8192;

RENAME TABLE market.market_dimensions TO market.market_dimensions_old,
             market.market_dimensions_new TO market.market_dimensions;
DROP TABLE market.market_dimensions_old;
