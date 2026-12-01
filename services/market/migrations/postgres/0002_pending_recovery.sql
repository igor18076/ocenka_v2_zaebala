-- 0005_pending_recovery.sql — восстановление очереди импорта после рестарта.
--
-- Очередь импорта в market — in-memory канал с backpressure. Если сервис
-- перезапустить, партии в статусе queued/running остаются в БД, но никто их не
-- обрабатывает: задания «висят». Функция отдаёт такие партии без tenant-контекста
-- (RLS FORCE), чтобы сервис при старте вернул их в очередь.
--
-- SECURITY DEFINER + узкий контракт: только чтение пары (tenant_id, id), без
-- доступа к содержимому партий. Право выдаётся runtime-роли.

CREATE OR REPLACE FUNCTION market_pending_batches(limit_rows integer DEFAULT 500)
RETURNS TABLE(tenant_id uuid, batch_id uuid)
LANGUAGE sql
SECURITY DEFINER
SET search_path = public
AS $fn$
    SELECT b.tenant_id, b.id
    FROM import_batches b
    WHERE b.status IN ('queued', 'running')
    ORDER BY b.created_at
    LIMIT greatest(1, least(coalesce(limit_rows, 500), 5000));
$fn$;

REVOKE ALL ON FUNCTION market_pending_batches(integer) FROM PUBLIC;
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ocenka_market') THEN
        EXECUTE 'GRANT EXECUTE ON FUNCTION market_pending_batches(integer) TO ocenka_market';
    END IF;
END $$;
