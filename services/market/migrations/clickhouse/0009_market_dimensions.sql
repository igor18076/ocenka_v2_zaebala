-- 0009_market_dimensions.sql — срезы аналитики по качественным измерениям.
--
-- Legacy MKT-10 показывал графики по классу, эпохе дома, стенам и состоянию.
-- Витрина market_aggregates хранит только географию/тип/сделку, поэтому для
-- этих срезов добавляется отдельная таблица: измерение (walls/condition/era/
-- rooms) × значение × месяц. Состояния квантилей — t-digest, как в основной
-- витрине; чтение через FINAL берёт последнюю пересборку месяца.
--
-- Пересборка INSERT-only (ALTER у runtime-пользователя нет, см. ADR-0011).

CREATE TABLE IF NOT EXISTS market.market_dimensions
(
    scope_key              LowCardinality(String),
    domain                 LowCardinality(String),
    dimension              LowCardinality(String),
    value                  LowCardinality(String),
    month                  Date,
    observations           UInt64,
    ppm_sum                Float64,
    median_price_per_m2    AggregateFunction(quantileTDigest(0.5), Float64),
    rebuilt_at             DateTime64(3, 'UTC')
)
ENGINE = ReplacingMergeTree(rebuilt_at)
PARTITION BY toYYYYMM(month)
ORDER BY (scope_key, domain, dimension, value, month)
SETTINGS index_granularity = 8192;
