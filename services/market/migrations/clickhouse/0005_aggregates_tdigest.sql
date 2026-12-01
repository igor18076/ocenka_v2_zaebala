-- 0005_aggregates_tdigest.sql — компактные состояния квантилей.
--
-- quantileExact хранит все значения: на 10M наблюдений это ~210 МиБ состояний
-- на 4 тыс. строк витрины (и до 646 МиБ до дедупликации). Для дашбордов точность
-- ±1–2 % достаточна, поэтому используем quantileTDigest: состояние — единицы КБ,
-- merge дешёвый, ошибка на квантиле ограничена и документируется.
--
-- Таблица пересобирается из истории целиком (10M — один проход), затем
-- переименовывается.

CREATE TABLE IF NOT EXISTS market.market_aggregates_v3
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
    observations           SimpleAggregateFunction(sum, UInt64),
    listings               SimpleAggregateFunction(sum, UInt64),
    median_price           AggregateFunction(quantileTDigest(0.5), Float64),
    median_price_per_m2    AggregateFunction(quantileTDigest(0.5), Float64),
    p25_price_per_m2       AggregateFunction(quantileTDigest(0.25), Float64),
    p75_price_per_m2       AggregateFunction(quantileTDigest(0.75), Float64)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMM(month)
ORDER BY (scope_key, domain, region_id, city_id, property_type, deal_type, price_kind, currency, month)
SETTINGS index_granularity = 8192;

INSERT INTO market.market_aggregates_v3
SELECT
    scope_key, domain, region_id, city_id, property_type, deal_type, price_kind,
    currency, toDate(toStartOfMonth(observed_at)) AS month,
    toInt64(count()) AS observations,
    toInt64(uniqExact(listing_id)) AS listings,
    quantileTDigestState(0.5)(toFloat64(assumeNotNull(price))) AS median_price,
    quantileTDigestState(0.5)(toFloat64(assumeNotNull(price_per_m2))) AS median_price_per_m2,
    quantileTDigestState(0.25)(toFloat64(assumeNotNull(price_per_m2))) AS p25_price_per_m2,
    quantileTDigestState(0.75)(toFloat64(assumeNotNull(price_per_m2))) AS p75_price_per_m2
FROM market.listings_history FINAL
WHERE price IS NOT NULL AND price_per_m2 IS NOT NULL
GROUP BY scope_key, domain, region_id, city_id, property_type, deal_type,
         price_kind, currency, toStartOfMonth(observed_at);

RENAME TABLE market.market_aggregates TO market.market_aggregates_old,
             market.market_aggregates_v3 TO market.market_aggregates;

DROP TABLE market.market_aggregates_old;
