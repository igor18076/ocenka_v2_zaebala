-- 0004_publish_stages.sql — учёт стадий публикации партии.
--
-- Публикация в ClickHouse состоит из трёх независимых вставок (история, реестр
-- наблюдений, текущее состояние). Общей транзакции между ClickHouse и
-- PostgreSQL нет, поэтому при падении процесса партия могла оказаться
-- опубликованной наполовину: история записана, реестр — нет. Повторный запуск
-- после этого давал reconcile_mismatch или дубликаты в реестре.
--
-- Теперь каждая стадия отмечается в PostgreSQL (источник истины для оркестрации)
-- и повторный запуск пропускает уже выполненные стадии. Вставки в ClickHouse
-- дополнительно идемпотентны через insert_deduplication_token.

ALTER TABLE import_batches
    ADD COLUMN IF NOT EXISTS published_history_at  timestamptz,
    ADD COLUMN IF NOT EXISTS published_registry_at timestamptz,
    ADD COLUMN IF NOT EXISTS published_current_at  timestamptz;
