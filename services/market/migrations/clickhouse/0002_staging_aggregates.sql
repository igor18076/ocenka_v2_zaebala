-- ClickHouse: staging неопубликованных данных и агрегированные витрины.
--
-- ingest_staging — буфер партии. Поиск и аналитика читают ТОЛЬКО
-- listings_history, поэтому неопубликованные партии физически невидимы без
-- JOIN и без фильтра по batch_id: видимость = факт переноса строк в
-- listings_history на шаге publish после сверки счётчиков. Это дешевле
-- фильтра по «множеству опубликованных batch_id» и исключает тяжёлый JOIN на
-- каждом запросе (обоснование и замеры — docs/architecture/MARKET_DATA_PLATFORM.md).
CREATE TABLE IF NOT EXISTS market.ingest_staging
(
    observation_id          String,
    listing_id              String,
    scope_key               LowCardinality(String),
    scope_kind              LowCardinality(String),
    tenant_id               UUID,
    domain                  LowCardinality(String),
    source_code             LowCardinality(String),
    external_id             String,
    source_url              String,
    observed_at             DateTime64(3, 'UTC'),
    published_at            Nullable(DateTime64(3, 'UTC')),
    ingested_at             DateTime64(3, 'UTC'),
    batch_id                UUID,
    chunk_index             UInt16,
    schema_version          UInt16,
    normalization_version   UInt16,
    payload_sha256          String,
    region_id               UInt32,
    region_code             LowCardinality(String),
    city_id                 UInt32,
    city                    LowCardinality(String),
    district                String,
    address                 String,
    lat                     Nullable(Float64),
    lon                     Nullable(Float64),
    h3_cell                 UInt64,
    property_type           LowCardinality(String),
    deal_type               LowCardinality(String),
    price_kind              LowCardinality(String),
    price                   Nullable(Decimal(18, 2)),
    currency                FixedString(3),
    price_per_m2            Nullable(Decimal(18, 2)),
    price_per_m2_derived    UInt8,
    area_m2                 Nullable(Decimal(14, 2)),
    area_unit               LowCardinality(String),
    rooms                   Nullable(UInt8),
    floor                   Nullable(UInt16),
    floors_total            Nullable(UInt16),
    year_built              Nullable(UInt16),
    wall_material           LowCardinality(String),
    condition               LowCardinality(String),
    attributes              Map(String, String),
    quality_score           UInt8,
    quality_flags           Array(String),
    is_active               UInt8,
    description             String
)
ENGINE = MergeTree
PARTITION BY toYYYYMM(observed_at)
ORDER BY (batch_id, chunk_index, observation_id)
SETTINGS index_granularity = 8192;

-- Измеряемые витрины по месяцам. Агрегаты пересобираются после публикации
-- партии для затронутых месяцев из дедуплицированного среза истории
-- (argMax по observation_id / FINAL на ограниченном наборе), поэтому двойного
-- учёта при повторной публикации нет. Чтение витрин — через *Merge с FINAL
-- (ReplacingMergeTree(rebuilt_at) хранит последнюю сборку группы).
CREATE TABLE IF NOT EXISTS market.market_aggregates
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
    median_price           AggregateFunction(quantileExact(0.5), Decimal(18, 2)),
    median_price_per_m2    AggregateFunction(quantileExact(0.5), Decimal(18, 2)),
    p25_price_per_m2       AggregateFunction(quantileExact(0.25), Decimal(18, 2)),
    p75_price_per_m2       AggregateFunction(quantileExact(0.75), Decimal(18, 2)),
    rebuilt_at             DateTime64(3, 'UTC')
)
ENGINE = ReplacingMergeTree(rebuilt_at)
PARTITION BY toYYYYMM(month)
ORDER BY (scope_key, domain, region_id, city_id, property_type, deal_type, price_kind, currency, month)
SETTINGS index_granularity = 8192;
