-- ClickHouse: история наблюдений рынка (append-only снимки).
--
-- Ключевые решения (обоснование — docs/architecture/MARKET_DATA_PLATFORM.md):
--  * MergeTree, не ReplacingMergeTree «по идентичности»: наблюдение — это
--    неизменяемый снимок, а не изменяемая сущность. Повторная запись того же
--    наблюдения даёт физический дубль ровно с тем же payload_sha256, поэтому
--    ReplacingMergeTree(ingested_at) с payload_sha256 в ключе сортировки
--    логически схлопывает дубли (FINAL/argMax) и не теряет конфликтующие
--    версии с тем же observation_id: они имеют разный payload_sha256 и остаются
--    разными строками. Конфликты при этом отсекаются ещё на импорте
--    (quarantine: observation_identity_conflict).
--  * PARTITION BY (region_code, toYYYYMM(observed_at)) — партиции по региону и
--    месяцу. Измерено (docs/performance/MARKET_BENCHMARK.md §12): при фильтре по
--    региону FINAL читает только его партиции — 16–19× меньше данных. Для уже
--    развёрнутых БД есть scripts/market-repartition.sh (ADR-0011).
--  * ORDER BY — стартовая гипотеза из ТЗ §4.3.2: scope, регион, город, тип,
--    сделка, время, объявление, наблюдение (+ payload_sha256 для корректной
--    дедупликации). Порядок проверяется benchmark/EXPLAIN, менять только с
--    измерением.
--  * Деньги — Decimal(18,2) с явной валютой (FixedString(3)); отсутствующие
--    значения — NULL, а не 0.
CREATE TABLE IF NOT EXISTS market.listings_history
(
    observation_id          String                 CODEC(ZSTD(1)),
    listing_id              String                 CODEC(ZSTD(1)),
    scope_key               LowCardinality(String),
    scope_kind              LowCardinality(String),
    tenant_id               UUID,
    domain                  LowCardinality(String),
    source_code             LowCardinality(String),
    external_id             String                 CODEC(ZSTD(1)),
    source_url              String                 CODEC(ZSTD(3)),
    observed_at             DateTime64(3, 'UTC'),
    published_at            Nullable(DateTime64(3, 'UTC')),
    ingested_at             DateTime64(3, 'UTC'),
    batch_id                UUID,
    schema_version          UInt16,
    normalization_version   UInt16,
    payload_sha256          String                 CODEC(ZSTD(1)),
    region_id               UInt32,
    region_code             LowCardinality(String),
    city_id                 UInt32,
    city                    LowCardinality(String),
    district                String                 CODEC(ZSTD(3)),
    address                 String                 CODEC(ZSTD(3)),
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
    description             String                 CODEC(ZSTD(3)),
    INDEX idx_observation_id observation_id TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_listing_id     listing_id     TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_h3_cell        h3_cell        TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_price          price          TYPE minmax GRANULARITY 4,
    INDEX idx_price_per_m2   price_per_m2   TYPE minmax GRANULARITY 4,
    INDEX idx_area_m2        area_m2        TYPE minmax GRANULARITY 4,
    INDEX idx_observed_at    observed_at    TYPE minmax GRANULARITY 1
)
ENGINE = ReplacingMergeTree(ingested_at)
PARTITION BY (region_code, toYYYYMM(observed_at))
ORDER BY (scope_key, region_id, city_id, property_type, deal_type,
          observed_at, listing_id, observation_id, payload_sha256)
SETTINGS index_granularity = 8192;

-- Текущая (последняя опубликованная) версия объявления.
--
-- Ключ идентичности объявления — (scope_key, domain, listing_id); изменяемые
-- характеристики в ключ НЕ входят. ReplacingMergeTree(version), где version =
-- observed_at в миллисекундах: чтение обязано использовать FINAL/argMax на
-- ограниченном наборе (см. chstore.Current*, документировано). Снятие
-- объявления — отдельное наблюдение с is_active = 0, а не удаление строки.
-- Одна партиция: current — одна строка на объявление, партиционирование не
-- даёт отсечения, но ломало бы схлопывание версий между партициями.
CREATE TABLE IF NOT EXISTS market.listings_current
(
    listing_id              String,
    observation_id          String,
    scope_key               LowCardinality(String),
    scope_kind              LowCardinality(String),
    tenant_id               UUID,
    domain                  LowCardinality(String),
    source_code             LowCardinality(String),
    external_id             String,
    observed_at             DateTime64(3, 'UTC'),
    version                 UInt64,
    price                   Nullable(Decimal(18, 2)),
    currency                FixedString(3),
    price_kind              LowCardinality(String),
    deal_type               LowCardinality(String),
    price_per_m2            Nullable(Decimal(18, 2)),
    area_m2                 Nullable(Decimal(14, 2)),
    property_type           LowCardinality(String),
    region_id               UInt32,
    region_code             LowCardinality(String),
    city_id                 UInt32,
    city                    LowCardinality(String),
    lat                     Nullable(Float64),
    lon                     Nullable(Float64),
    h3_cell                 UInt64,
    is_active               UInt8,
    batch_id                UUID,
    ingested_at             DateTime64(3, 'UTC')
)
ENGINE = ReplacingMergeTree(version)
PARTITION BY tuple()
ORDER BY (scope_key, domain, listing_id)
SETTINGS index_granularity = 8192;

-- Реестр стабильных идентичностей наблюдений: дешёвая проверка «уже
-- публиковали?» точечным поиском по observation_id и обнаружение конфликтов
-- (тот же observation_id с другим payload_sha256).
--
-- ORDER BY (observation_id), а не (scope_key, observation_id): observation_id —
-- sha256, включающий scope_key, поэтому глобально уникален. Точная проверка
-- набора из 10–50 тыс. id за chunk использует разреженный первичный индекс
-- (двоичный поиск по каждому id), а не скан всех строк scope.
CREATE TABLE IF NOT EXISTS market.observation_registry
(
    observation_id        String,
    scope_key             LowCardinality(String),
    payload_sha256        String,
    listing_id            String,
    batch_id              UUID,
    first_ingested_at     DateTime64(3, 'UTC'),
    schema_version        UInt16,
    normalization_version UInt16
)
ENGINE = ReplacingMergeTree(first_ingested_at)
PARTITION BY tuple()
ORDER BY (observation_id)
SETTINGS index_granularity = 8192;
