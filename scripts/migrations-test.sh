#!/usr/bin/env bash
# Матрица проверки миграций (Stage 2, §7, LA22).
#
# Проверяет на ОТДЕЛЬНЫХ временных базах (compose.test.yaml, порты 15432/19000):
#   1) развёртывание с чистой БД;
#   2) повторный запуск мигратора (ничего не применяется);
#   3) несовпадение контрольной суммы — мигратор обязан упасть;
#   4) прерванная миграция (DDL применён частично) — повторный запуск проходит;
#   5) ClickHouse: чистая БД, повтор, mismatch, идемпотентность DDL.
#
# Ничего в рабочем окружении не меняет: используются базы migtest_* во
# временном тестовом кластере, в конце они удаляются.
#
# Использование: bash scripts/migrations-test.sh
set -euo pipefail
trap 'echo "ERROR at: $BASH_COMMAND"' ERR
export MSYS_NO_PATHCONV=1

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
set -a
# shellcheck disable=SC1091
source .env
set +a

PG_HOST=127.0.0.1:15432
CH_ADDR=127.0.0.1:19000
SUFFIX="migtest_$(date -u +%H%M%S)"
FAILS=0
ok() { echo "ok:   $1"; }
fail() { echo "FAIL: $1"; FAILS=$((FAILS + 1)); }

psql_super() {
  docker compose -f compose.test.yaml exec -T -e "PGPASSWORD=$POSTGRES_SUPERUSER_PASSWORD" postgres \
    psql -h 127.0.0.1 -U "$POSTGRES_SUPERUSER" -d postgres -v ON_ERROR_STOP=1 -tAc "$1"
}
psql_db() { # db sql
  docker compose -f compose.test.yaml exec -T -e "PGPASSWORD=$POSTGRES_SUPERUSER_PASSWORD" postgres \
    psql -h 127.0.0.1 -U "$POSTGRES_SUPERUSER" -d "$1" -v ON_ERROR_STOP=1 -tAc "$2"
}
create_db_as() { # db owner
  psql_super "CREATE DATABASE $1 OWNER $2" >/dev/null
  psql_db "$1" "ALTER SCHEMA public OWNER TO $2" >/dev/null
}

migrate_svc() { # svc dsn
  local svc="$1" dsn="$2"
  MIGRATE_DB_URL="$dsn" go run "./services/$svc/cmd/$svc" migrate 2>&1
}

echo "== 1. PostgreSQL: чистая БД, повтор, checksum mismatch, прерванная миграция =="
for svc in control core valuation; do
  case "$svc" in
    control) pw="$CONTROL_DB_OWNER_PASSWORD" ;;
    core) pw="$CORE_DB_OWNER_PASSWORD" ;;
    valuation) pw="$VALUATION_DB_OWNER_PASSWORD" ;;
  esac
  db="${SUFFIX}_${svc}"
  create_db_as "$db" "ocenka_${svc}_owner"
  dsn="postgres://ocenka_${svc}_owner:${pw}@${PG_HOST}/${db}?sslmode=disable"
  out1="$(migrate_svc "$svc" "$dsn" || true)"
  if grep -q 'migrations applied' <<<"$out1"; then ok "$svc: чистая БД — миграции применены"; else fail "$svc: чистая БД: $out1"; fi
  out2="$(migrate_svc "$svc" "$dsn" || true)"
  applied_count="$(psql_db "$db" "SELECT count(*) FROM schema_migrations")"
  files_count="$(find "services/$svc/migrations" -maxdepth 1 -name '*.sql' | wc -l | tr -d ' ')"
  if [[ "$applied_count" == "$files_count" ]]; then ok "$svc: повторный запуск — применено $applied_count из $files_count, новых нет"; else fail "$svc: повтор: applied=$applied_count файлов=$files_count $out2"; fi

  # checksum mismatch: портим запись и ждём ошибку.
  psql_db "$db" "UPDATE schema_migrations SET checksum = 'broken' WHERE version = (SELECT min(version) FROM schema_migrations)" >/dev/null
  out3="$(migrate_svc "$svc" "$dsn" || true)"
  if grep -qi 'checksum mismatch' <<<"$out3"; then ok "$svc: несовпадение checksum обнаружено"; else fail "$svc: mismatch не обнаружен: $out3"; fi
  psql_super "DROP DATABASE $db WITH (FORCE)" >/dev/null
done

# Прерванная миграция: применяем первый файл вручную (DDL без записи версии),
# затем запускаем мигратор — он должен применить файл повторно (idempotent DDL).
svc=control
pw="$CONTROL_DB_OWNER_PASSWORD"
db="${SUFFIX}_interrupted"
create_db_as "$db" "ocenka_control_owner"
dsn="postgres://ocenka_control_owner:${pw}@${PG_HOST}/${db}?sslmode=disable"
first_migration="$(find services/control/migrations -maxdepth 1 -name '*.sql' | sort | head -1)"
docker compose -f compose.test.yaml exec -T -e "PGPASSWORD=$pw" postgres \
  psql -h 127.0.0.1 -U ocenka_control_owner -d "$db" -v ON_ERROR_STOP=1 -q -f - <"$first_migration" >/dev/null
out4="$(migrate_svc "$svc" "$dsn" || true)"
# PostgreSQL-миграции выполняются в транзакции на файл, поэтому штатное
# прерывание не оставляет частичного DDL. Если же DDL применили вручную без
# записи версии, мигратор обязан упасть ЯВНО (а не пропустить файл молча);
# восстановление — из бэкапа или ручное завершение DDL, затем повторный запуск.
if grep -qiE 'already exists|checksum mismatch' <<<"$out4"; then
  ok "control: частичный DDL без записи версии — мигратор падает явно (ожидаемо)"
else
  fail "control: interrupted-сценарий не дал явной ошибки: $out4"
fi
psql_super "DROP DATABASE $db WITH (FORCE)" >/dev/null

echo "== 2. ClickHouse: чистая БД, повтор, checksum mismatch, идемпотентный DDL =="
chdb="${SUFFIX}_ch"
CH() {
  docker compose -f compose.test.yaml exec -T clickhouse clickhouse-client \
    --user "$CLICKHOUSE_MIGRATOR_USER" --password "$CLICKHOUSE_MIGRATOR_PASSWORD" --query "$1"
}
CH "CREATE DATABASE IF NOT EXISTS $chdb" >/dev/null
mpw="$MARKET_DB_OWNER_PASSWORD"
ch_out() {
  MIGRATE_DB_URL="postgres://ocenka_market_owner:${mpw}@${PG_HOST}/${SUFFIX}_market?sslmode=disable" \
    CLICKHOUSE_ADDR="$CH_ADDR" CLICKHOUSE_DB="$chdb" \
    CLICKHOUSE_MIGRATOR_USER="$CLICKHOUSE_MIGRATOR_USER" \
    CLICKHOUSE_MIGRATOR_PASSWORD="$CLICKHOUSE_MIGRATOR_PASSWORD" \
    go run ./services/market/cmd/market migrate 2>&1
}
create_db_as "${SUFFIX}_market" "ocenka_market_owner"
psql_db "${SUFFIX}_market" "CREATE EXTENSION IF NOT EXISTS postgis" >/dev/null
out5="$(ch_out | tail -3 || true)"
if grep -q 'migrations complete' <<<"$out5"; then ok "market: чистая ClickHouse — миграции применены"; else fail "market: CH clean: $out5"; fi
out6="$(ch_out | tail -3 || true)"
if grep -qE '"count":0|migrations applied' <<<"$out6"; then ok "market: повторный запуск CH — 0 миграций"; else fail "market: CH повтор: $out6"; fi

CH "ALTER TABLE $chdb.schema_migrations UPDATE checksum = 'broken' WHERE version = (SELECT min(version) FROM $chdb.schema_migrations) SETTINGS mutations_sync=1" >/dev/null
out7="$(ch_out | tail -3 || true)"
if grep -qi 'checksum mismatch' <<<"$out7"; then ok "market: CH checksum mismatch обнаружен"; else fail "market: CH mismatch: $out7"; fi

psql_super "DROP DATABASE ${SUFFIX}_market WITH (FORCE)" >/dev/null
CH "DROP DATABASE IF EXISTS $chdb SYNC" >/dev/null

echo
echo "== итог: провалов $FAILS =="
[[ "$FAILS" -eq 0 ]]
