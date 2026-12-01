-- Representative EXPLAIN plans for Market Data Service.
--
-- Запуск (ClickHouse 24.8):
--   docker compose exec -T clickhouse clickhouse-client --multiquery < scripts/market/explain.sql
-- или:
--   clickhouse-client --queries-file scripts/market/explain.sql
--
-- Замените плейсхолдеры:
--   'tenant:11111111-1111-1111-1111-111111111111' — видимый scope_key
--   'SYN-01' — регион синтетического справочника
--   даты — окно наблюдений
--
-- EXPLAIN indexes = 1 показывает, какие индексы и партиции использует запрос.
-- Планы сохраняйте вместе с результатами benchmark (docs/performance/).

-- 1. Узкий поиск аналогов: scope + регион + тип + период, ограниченный набор.
EXPLAIN indexes = 1, json = 1
SELECT observation_id, listing_id, observed_at, price, price_per_m2, area_m2, lat, lon
FROM market.listings_history FINAL
WHERE scope_key IN ('system', 'tenant:11111111-1111-1111-1111-111111111111')
  AND domain = 'real_estate'
  AND region_id = 0
  AND property_type = 'apartment'
  AND deal_type = 'sale'
  AND observed_at >= toDateTime64('2023-01-01 00:00:00', 3, 'UTC')
  AND observed_at <= toDateTime64('2026-01-01 00:00:00', 3, 'UTC')
  AND price IS NOT NULL
  AND price_per_m2 IS NOT NULL
ORDER BY observed_at DESC, observation_id DESC
LIMIT 2000;

-- 2. Геопоиск: H3 + bbox предфильтр, точное расстояние считается в приложении.
EXPLAIN indexes = 1, json = 1
SELECT observation_id, lat, lon, price_per_m2
FROM market.listings_history FINAL
WHERE scope_key = 'system'
  AND domain = 'real_estate'
  AND observed_at <= now64(3)
  AND lat BETWEEN 55.70 AND 55.80 AND lon BETWEEN 37.55 AND 37.70
  AND h3_cell IN (0)
LIMIT 2000;

-- 3. Аналитика: count/median/p25/p75 + уникальные объявления.
EXPLAIN indexes = 1, json = 1
SELECT count() AS c,
       uniqExact(listing_id) AS unique_listings,
       quantileExactIf(0.5)(price, price IS NOT NULL) AS median_price,
       quantileExactIf(0.5)(price_per_m2, price_per_m2 IS NOT NULL) AS median_ppm,
       quantileExactIf(0.25)(price_per_m2, price_per_m2 IS NOT NULL) AS p25,
       quantileExactIf(0.75)(price_per_m2, price_per_m2 IS NOT NULL) AS p75
FROM market.listings_history FINAL
WHERE scope_key = 'system' AND domain = 'real_estate' AND region_id = 0
  AND observed_at >= toDateTime64('2024-01-01 00:00:00', 3, 'UTC');

-- 4. Чтение current: одна версия объявления (FINAL по ключу идентичности).
EXPLAIN indexes = 1, json = 1
SELECT listing_id, observation_id, observed_at, price, is_active
FROM market.listings_current FINAL
WHERE scope_key = 'system' AND domain = 'real_estate'
ORDER BY observed_at DESC
LIMIT 100;

-- 5. Проверка дедупликации при импорте: точечный lookup реестра по списку id.
EXPLAIN indexes = 1
SELECT observation_id, payload_sha256
FROM market.observation_registry FINAL
WHERE observation_id IN (
    SELECT observation_id FROM market.listings_history FINAL
    WHERE scope_key = 'system' AND domain = 'real_estate'
    ORDER BY observed_at DESC LIMIT 100
);

-- 6. Размер и байт/строка по таблицам (sizing, не EXPLAIN).
SELECT table,
       sum(rows) AS rows,
       formatReadableSize(sum(bytes_on_disk)) AS on_disk,
       round(sum(bytes_on_disk) / nullIf(sum(rows), 0), 1) AS bytes_per_row
FROM system.parts
WHERE database = 'market' AND active
GROUP BY table
ORDER BY sum(bytes_on_disk) DESC;
