-- Приоритетная полная выгрузка: регион + порядок категорий.
--
-- Одна категория может сканироваться сначала в приоритетном регионе
-- (например, Иркутская область), а затем по всем регионам. Состояние — по
-- (category_id, region); priority задаёт порядок обхода. Существующие строки
-- (region='') сохраняют курсор next_start_id и становятся all-region проходом;
-- running-статусы сбрасываются в pending, чтобы воркер перечитал план.
ALTER TABLE ads_backfill_scans ADD COLUMN IF NOT EXISTS region text NOT NULL DEFAULT '';
ALTER TABLE ads_backfill_scans ADD COLUMN IF NOT EXISTS priority int NOT NULL DEFAULT 100;

ALTER TABLE ads_backfill_scans DROP CONSTRAINT IF EXISTS ads_backfill_scans_pkey;
ALTER TABLE ads_backfill_scans ADD CONSTRAINT ads_backfill_scans_pkey PRIMARY KEY (category_id, region);

UPDATE ads_backfill_scans SET status = 'pending', updated_at = now() WHERE status = 'running';

CREATE INDEX IF NOT EXISTS ads_backfill_scans_priority_idx
    ON ads_backfill_scans (status, priority, category_id, region);
