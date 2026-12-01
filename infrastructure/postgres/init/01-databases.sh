#!/bin/bash
# Создание шести логических БД и ролей с минимальными правами.
# На каждую БД: роль-владелец (миграции) и роль приложения (runtime, без BYPASSRLS).
# Пароли приходят из окружения контейнера (см. compose.yaml), значения по умолчанию
# отсутствуют: без .env база не инициализируется.
set -euo pipefail

psql_admin() {
  psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname postgres "$@"
}

: "${CONTROL_DB_PASSWORD:?}" "${CORE_DB_PASSWORD:?}" "${MARKET_DB_PASSWORD:?}"
: "${VALUATION_DB_PASSWORD:?}" "${INTELLIGENCE_DB_PASSWORD:?}" "${REPORT_DB_PASSWORD:?}"
: "${CONTROL_DB_OWNER_PASSWORD:?}" "${CORE_DB_OWNER_PASSWORD:?}" "${MARKET_DB_OWNER_PASSWORD:?}"
: "${VALUATION_DB_OWNER_PASSWORD:?}" "${INTELLIGENCE_DB_OWNER_PASSWORD:?}" "${REPORT_DB_OWNER_PASSWORD:?}"

create_service_db() {
  local svc="$1" app_pass="$2" owner_pass="$3"
  local db="ocenka_${svc}"
  local owner="ocenka_${svc}_owner"
  local app="ocenka_${svc}"

  psql_admin <<SQL
DO \$\$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${owner}') THEN
    CREATE ROLE ${owner} LOGIN PASSWORD '${owner_pass}' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${app}') THEN
    CREATE ROLE ${app} LOGIN PASSWORD '${app_pass}' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;
  END IF;
END
\$\$;
SQL

  if ! psql_admin -tAc "SELECT 1 FROM pg_database WHERE datname='${db}'" | grep -q 1; then
    psql_admin -c "CREATE DATABASE ${db} OWNER ${owner} ENCODING 'UTF8' TEMPLATE template0"
  fi

  psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$db" <<SQL
REVOKE ALL ON DATABASE ${db} FROM PUBLIC;
GRANT CONNECT, TEMPORARY ON DATABASE ${db} TO ${owner};
GRANT CONNECT ON DATABASE ${db} TO ${app};

ALTER SCHEMA public OWNER TO ${owner};
REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT USAGE, CREATE ON SCHEMA public TO ${owner};
GRANT USAGE ON SCHEMA public TO ${app};
ALTER ROLE ${app} SET search_path = public;
ALTER ROLE ${owner} SET search_path = public;
ALTER ROLE ${app} SET timezone = 'UTC';
ALTER ROLE ${owner} SET timezone = 'UTC';

-- runtime-роль не создаёт объекты: только чтение/запись строк
ALTER DEFAULT PRIVILEGES FOR ROLE ${owner} IN SCHEMA public
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO ${app};
ALTER DEFAULT PRIVILEGES FOR ROLE ${owner} IN SCHEMA public
  GRANT USAGE, SELECT ON SEQUENCES TO ${app};
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO ${app};
SQL
}

create_service_db control "$CONTROL_DB_PASSWORD" "$CONTROL_DB_OWNER_PASSWORD"
create_service_db core "$CORE_DB_PASSWORD" "$CORE_DB_OWNER_PASSWORD"
create_service_db market "$MARKET_DB_PASSWORD" "$MARKET_DB_OWNER_PASSWORD"
create_service_db valuation "$VALUATION_DB_PASSWORD" "$VALUATION_DB_OWNER_PASSWORD"
create_service_db intelligence "$INTELLIGENCE_DB_PASSWORD" "$INTELLIGENCE_DB_OWNER_PASSWORD"
create_service_db report "$REPORT_DB_PASSWORD" "$REPORT_DB_OWNER_PASSWORD"

# PostGIS — только в БД market (справочные геометрии и пространственные операции).
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname ocenka_market \
  -c "CREATE EXTENSION IF NOT EXISTS postgis" \
  -c "CREATE EXTENSION IF NOT EXISTS pgcrypto" \
  -c "GRANT SELECT ON spatial_ref_sys TO ocenka_market"

# pgcrypto нужен control (генерация токенов) и core (UUID по умолчанию).
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname ocenka_control -c "CREATE EXTENSION IF NOT EXISTS pgcrypto"
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname ocenka_core -c "CREATE EXTENSION IF NOT EXISTS pgcrypto"

echo "postgres init: six logical databases, roles, postgis ready"
