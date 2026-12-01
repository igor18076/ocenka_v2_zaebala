-- 0011_history_region_partition.sql — партиционирование только по региону.
--
-- Было: PARTITION BY (region_code, toYYYYMM(observed_at)). Регион в ключе даёт
-- отсечение чужих партиций (ADR-0011), но месяцы дробят данные: одна партия
-- импорта (~100 тыс. строк за 39 месяцев × 5 регионов) создаёт ~195 партов на
-- каждый INSERT. На 30M это дало ~185 с на партию и ~2 тыс. строк/с.
--
-- Стало: PARTITION BY region_code. Один INSERT создаёт до 5 партов, регион
-- по-прежнему отсекается, а месяц фильтруется гранулами (order by содержит
-- observed_at после региона/города/типа). Проверяется бенчмарком после миграции.

-- Остатки прошлых попыток миграции не должны мешать.
DROP TABLE IF EXISTS market.listings_history_old;
DROP TABLE IF EXISTS market.listings_history_v2;

CREATE TABLE IF NOT EXISTS market.listings_history_v2 AS market.listings_history
ENGINE = ReplacingMergeTree(ingested_at)
PARTITION BY region_code
ORDER BY (scope_key, region_id, city_id, property_type, deal_type,
          observed_at, listing_id, observation_id, payload_sha256);

INSERT INTO market.listings_history_v2 SELECT * FROM market.listings_history;

RENAME TABLE market.listings_history TO market.listings_history_old,
             market.listings_history_v2 TO market.listings_history;

-- Старая таблица (listings_history_old) удаляется вручную после сверки count():

DROP TABLE IF EXISTS market.listings_history_old;