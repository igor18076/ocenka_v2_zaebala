-- 0012_dimensions_districts.sql — районы и min/max в витрине срезов.
--
-- Диапазоны по районам считались по истории (43.5M строк): с FINAL запрос
-- упирался в память, без FINAL — 0.8 с и возможные дубли. Переносим районы в
-- market_dimensions: добавляем измерение district и состояния min/max, а также
-- валюту (иначе рубли и доллары смешивались бы в одном срезе).
--
-- Чтение: minMerge/maxMerge/quantileTDigestMerge по FINAL-строкам последней
-- пересборки месяца.

ALTER TABLE market.market_dimensions
    ADD COLUMN IF NOT EXISTS min_price_per_m2 AggregateFunction(min, Float64),
    ADD COLUMN IF NOT EXISTS max_price_per_m2 AggregateFunction(max, Float64),
    ADD COLUMN IF NOT EXISTS currency LowCardinality(String) DEFAULT '';