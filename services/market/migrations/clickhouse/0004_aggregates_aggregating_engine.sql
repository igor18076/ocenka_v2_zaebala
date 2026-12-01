-- 0004_aggregates_aggregating_engine.sql — витрина на AggregatingMergeTree.
--
-- Было: ReplacingMergeTree(rebuilt_at), каждая партия дописывала полную
-- пересборку месяца (состояния квантилей ~50 КБ на строку). На 10M это дало
-- 646 МиБ на 12 691 строку, 123 парта и ~1 с на запрос медиан: чтение с FINAL
-- сливало состояния всех партов.
--
-- Стало: AggregatingMergeTree без rebuilt_at. Пересборка месяца теперь идёт
-- через DROP PARTITION + INSERT (см. RebuildAggregates), поэтому дублей нет,
-- состояния сливаются при merge, чтение без FINAL.

CREATE TABLE IF NOT EXISTS market.market_aggregates_v2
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
    median_price           AggregateFunction(quantileExact(0.5), Decimal(18, 2)),
    median_price_per_m2    AggregateFunction(quantileExact(0.5), Decimal(18, 2)),
    p25_price_per_m2       AggregateFunction(quantileExact(0.25), Decimal(18, 2)),
    p75_price_per_m2       AggregateFunction(quantileExact(0.75), Decimal(18, 2))
)
ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMM(month)
ORDER BY (scope_key, domain, region_id, city_id, property_type, deal_type, price_kind, currency, month)
SETTINGS index_granularity = 8192;

-- Переносим существующие состояния (FINAL убирает дубли прежних пересборок).
INSERT INTO market.market_aggregates_v2
SELECT
    scope_key, domain, region_id, city_id, property_type, deal_type, price_kind,
    currency, month, observations, listings,
    median_price, median_price_per_m2, p25_price_per_m2, p75_price_per_m2
FROM market.market_aggregates FINAL;

RENAME TABLE market.market_aggregates TO market.market_aggregates_old,
             market.market_aggregates_v2 TO market.market_aggregates;

DROP TABLE market.market_aggregates_old;
