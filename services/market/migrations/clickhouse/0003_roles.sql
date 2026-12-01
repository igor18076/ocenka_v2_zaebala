-- ClickHouse: роли и права Market Service.
--
-- Роли создаются здесь же (access management включён у пользователя-мигратора),
-- чтобы миграция была самодостаточной и не зависела от init-скриптов образа.
--
-- Разделение прав:
--   market_reader   — только SELECT (поиск/аналитика/экспорт);
--   market_importer — INSERT + SELECT на рынок и ALTER DELETE только на staging
--                     (очистка буфера партии), без DDL и без изменения истории.
-- Append-only история обеспечивается отсутствием грантов на изменение
-- listings_history: у importer есть только INSERT/SELECT.
CREATE ROLE IF NOT EXISTS market_reader;
CREATE ROLE IF NOT EXISTS market_importer;

-- Роли создаются здесь же (IF NOT EXISTS): на чистом окружении
-- инфраструктурный init-скрипт может быть не применён, а выдача прав не должна
-- зависеть от порядка инициализации контейнера.
CREATE ROLE IF NOT EXISTS market_importer;
CREATE ROLE IF NOT EXISTS market_reader;

GRANT SELECT ON market.* TO market_reader;
GRANT INSERT, SELECT ON market.* TO market_importer;
GRANT ALTER DELETE ON market.ingest_staging TO market_importer;

-- runtime-пользователь market_app описан в users.xml (read-only storage),
-- поэтому его права заданы там же через <grants> (эквивалент обеих ролей).
-- Приложение роли не назначает: SQL-команда GRANT ... TO market_app невозможна.
SELECT 'roles and grants applied' AS status;
