-- 0010_market_dimensions_filters.sql — тип объекта и сделки в срезах.
--
-- Срезы (MKT-10) фильтруются теми же параметрами, что и KPI аналитики
-- (тип объекта, тип сделки). Раньше market_dimensions этих колонок не имела,
-- поэтому фильтрованный запрос падал с Unknown identifier. Добавляем колонки и
-- заполняем их при пересборке.
--
-- ALTER ADD COLUMN дописывает поля в конец — во всех INSERT используется явный
-- список колонок (см. MARKET_BENCHMARK §17).

ALTER TABLE market.market_dimensions
    ADD COLUMN IF NOT EXISTS property_type LowCardinality(String) DEFAULT '',
    ADD COLUMN IF NOT EXISTS deal_type LowCardinality(String) DEFAULT '';
