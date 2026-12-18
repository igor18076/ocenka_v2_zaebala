-- 0020_analytics_counts_v2.sql — месячные счётчики всех наблюдений ADS (v2).
--
-- analytics_monthly_v2 хранит только clean-выборку для цен/квантилей (одна
-- версия объявления в месяце после исключения аномалий). Для «Количество
-- версий» и «Количество уникальных объявлений» нужны ВСЕ наблюдения, включая
-- записи без цены/площади. Таблица агрегирует сырые observation_id по месяцам
-- и тем же измерениям, что и v2-фильтры. Пересобирается в
-- rebuild-analytics-v2 (вместе с месячным срезом; --counts-only — только она).

CREATE TABLE IF NOT EXISTS market.analytics_monthly_counts_v2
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
    currency               LowCardinality(String),
    versions               UInt64,
    listings               UInt64,
    rebuilt_at             DateTime64(3, 'UTC')
)
ENGINE = ReplacingMergeTree(rebuilt_at)
PARTITION BY toYYYYMM(month)
ORDER BY (scope_key, domain, month, region_id, city_id, district, property_type,
          deal_bucket, market_segment, source_code, is_active, currency)
SETTINGS index_granularity = 8192;
