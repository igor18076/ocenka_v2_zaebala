-- 0003_import_queue.sql — персистентная очередь импорта.
--
-- Очередь в market — in-memory канал с backpressure; после рестарта партии в
-- статусе queued/running оставались без обработчика, а resume для статуса queued
-- недоступен. Таблица хранит только идентификаторы партии и организации: этого
-- достаточно, чтобы при старте вернуть партию в очередь, и она не раскрывает
-- содержимое партий. RLS намеренно нет (служебная таблица сервиса).

CREATE TABLE IF NOT EXISTS import_queue (
    batch_id    uuid PRIMARY KEY,
    tenant_id   uuid NOT NULL,
    enqueued_at timestamptz NOT NULL DEFAULT now(),
    attempts    integer NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS import_queue_order_idx ON import_queue (enqueued_at);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ocenka_market') THEN
        EXECUTE 'GRANT SELECT, INSERT, UPDATE, DELETE ON import_queue TO ocenka_market';
    END IF;
END $$;
