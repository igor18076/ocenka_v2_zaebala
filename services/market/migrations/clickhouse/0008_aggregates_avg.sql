-- 0008_aggregates_avg.sql — средняя цена в витрине (legacy MKT-09).
--
-- Медианы и квартили хранятся состояниями t-digest, а средней в витрине не было.
-- Для неё достаточно сумм и числа наблюдений: avg = sum(price)/count. Суммы
-- кладём обычными Float64 — витрина на ReplacingMergeTree, чтение берёт последнюю
-- пересборку месяца через FINAL, поэтому двойного учёта нет.
--
-- Заполнение старых строк: 0 (средняя станет доступна после ближайшей
-- пересборки месяца; бэкфилл — scripts/market-aggregates-backfill.sh).

ALTER TABLE market.market_aggregates
    ADD COLUMN IF NOT EXISTS price_sum Float64 DEFAULT 0,
    ADD COLUMN IF NOT EXISTS ppm_sum Float64 DEFAULT 0;
