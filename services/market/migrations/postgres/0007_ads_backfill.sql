-- Полная выгрузка истории ADS API через startid (обход 30-минутной задержки
-- ленты и лимита 1000 записей на временное окно).
--
-- API хранит версии объявлений по месяцам; у всех версий одного объявления
-- одинаковый id, поэтому при чтении страницы по startid=last_id граничная
-- группа версий возвращается повторно и обрабатывается идемпотентно.
-- Одна строка на категорию: курсор next_start_id, счётчики и статус.
CREATE TABLE IF NOT EXISTS ads_backfill_scans (
    category_id    int PRIMARY KEY REFERENCES ads_categories (category_id),
    status         text NOT NULL DEFAULT 'pending'
                   CHECK (status IN ('pending', 'running', 'done', 'failed')),
    next_start_id  bigint NOT NULL DEFAULT 1,
    pages          bigint NOT NULL DEFAULT 0,
    rows_received  bigint NOT NULL DEFAULT 0,
    rows_new       bigint NOT NULL DEFAULT 0,
    rows_updated   bigint NOT NULL DEFAULT 0,
    rows_skipped   bigint NOT NULL DEFAULT 0,
    rows_rejected  bigint NOT NULL DEFAULT 0,
    last_error     text NOT NULL DEFAULT '',
    started_at     timestamptz,
    finished_at    timestamptz,
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ads_backfill_scans_status_idx ON ads_backfill_scans (status, category_id);
