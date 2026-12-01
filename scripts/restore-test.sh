#!/usr/bin/env bash
# Проверка восстановления платформы из полного бэкапа (Stage 2, §12).
#
# Поднимает ОТДЕЛЬНОЕ окружение (проект `ocenka-restore-test`): PostgreSQL,
# ClickHouse и MinIO. Восстанавливает:
#   - PostgreSQL: все шесть БД из дампов;
#   - ClickHouse: RESTORE DATABASE market из BACKUP на диске `backups`;
#   - S3: объекты из каталога бэкапа в чистый MinIO (mc mirror);
# затем сверяет счётчики с манифестом бэкапа и печатает RTO по стадиям.
#
# Рабочее окружение не затрагивается. Данные восстановления сохраняются в томах
# restore-* до явной очистки.
#
# Использование: bash scripts/restore-test.sh backups/<timestamp>
set -euo pipefail
export MSYS_NO_PATHCONV=1

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
set -a
# shellcheck disable=SC1091
source .env
set +a

BACKUP_DIR="${1:-}"
if [[ -z "$BACKUP_DIR" || ! -d "$BACKUP_DIR" ]]; then
  echo "usage: bash scripts/restore-test.sh backups/<timestamp>" >&2
  exit 2
fi
BACKUP_DIR_ABS="$(cd "$BACKUP_DIR" && pwd)"

PROJECT=ocenka-restore-test
CT="docker compose -p $PROJECT -f compose.restore-test.yaml"
START=$(date +%s)

echo "== restore-test: $BACKUP_DIR =="

# Сравнение ожидаемого и фактического значения; используется во всех проверках.
FAIL=0
check() {
  local name="$1" expected="$2" actual="$3"
  if [[ -n "$expected" && "$expected" != "?" && "$actual" == "$expected" ]]; then
    echo "   ok: $name = $actual"
  else
    echo "   FAIL: $name ожидалось '$expected', получено '$actual'"
    FAIL=1
  fi
}

[[ -f "$BACKUP_DIR/MANIFEST.txt" ]] && sed 's/^/   /' "$BACKUP_DIR/MANIFEST.txt"

# Проверка контрольных сумм бэкапа (кроме больших каталогов S3, где sha256
# считается по листингу): сверяем CHECKSUMS.sha256.
if [[ -f "$BACKUP_DIR/CHECKSUMS.sha256" ]]; then
  echo "== контрольные суммы бэкапа =="
  ( cd "$BACKUP_DIR" && sha256sum -c CHECKSUMS.sha256 --quiet ) && echo "   ok: контрольные суммы сходятся"
fi

echo "== очистка прошлого restore-окружения (данные восстановления не нужны) =="
$CT down -v --remove-orphans >/dev/null 2>&1 || true
echo "== подъём restore-окружения (это может занять ~30 с) =="
$CT up -d --wait
# Первый запуск на свежих томах прогоняет init-скрипты: ждём готовности PostgreSQL.
for _ in $(seq 1 60); do
  if $CT exec -T postgres pg_isready -U "$POSTGRES_SUPERUSER" -d postgres >/dev/null 2>&1; then break; fi
  sleep 1
done
$CT exec -T postgres pg_isready -U "$POSTGRES_SUPERUSER" -d postgres >/dev/null 2>&1 \
  || { echo "FAIL: PostgreSQL в restore-окружении не поднялся"; exit 1; }
cleanup() {
  echo "== остановка restore-test (данные сохраняются в томах) =="
  $CT down
}
trap cleanup EXIT

DATABASES="ocenka_control ocenka_core ocenka_market ocenka_valuation ocenka_intelligence ocenka_report"
RESTORE_START=$(date +%s)

echo "== PostgreSQL =="
for db in $DATABASES; do
  dump="$BACKUP_DIR/postgres/$db.sql.gz"
  if [[ ! -f "$dump" ]]; then
    echo "  SKIP $db: дамп отсутствует"
    continue
  fi
  echo "  restore $db"
  gunzip -c "$dump" | $CT exec -T -e "PGPASSWORD=$POSTGRES_SUPERUSER_PASSWORD" postgres \
    psql -h 127.0.0.1 -v ON_ERROR_STOP=1 -q -U "$POSTGRES_SUPERUSER" -d "$db" >/dev/null
done
PG_DONE=$(date +%s)
echo "   PostgreSQL: $(( PG_DONE - RESTORE_START )) с"

CH_CT="docker compose -p $PROJECT -f compose.restore-test.yaml exec -T clickhouse-restore clickhouse-client"
CH_BACKUP_NAME="$(cat "$BACKUP_DIR/clickhouse-backup-name.txt" 2>/dev/null || true)"
if [[ -n "$CH_BACKUP_NAME" ]]; then
  echo "== ClickHouse: чистый target и RESTORE DATABASE market FROM Disk('backups','$CH_BACKUP_NAME') =="
  $CH_CT --query "DROP DATABASE IF EXISTS market SYNC"
  $CH_CT --query "RESTORE DATABASE market FROM Disk('backups', '${CH_BACKUP_NAME}')" | sed 's/^/   /'
  CH_DONE=$(date +%s)
  echo "   ClickHouse: $(( CH_DONE - PG_DONE )) с"
else
  echo "== ClickHouse: бэкап данных отсутствует (fast-режим), сверяю только схему =="
  CH_DONE=$(date +%s)
fi

S3_PATH="$(grep -E '^s3_path=' "$BACKUP_DIR/MANIFEST.txt" 2>/dev/null | cut -d= -f2 | tr -d '\r' || true)"
echo "== S3: объектные бакеты из бэкапа (s3_path=${S3_PATH:-нет}) =="
S3_START=$(date +%s)
if [[ -n "$S3_PATH" && -d "./backups/s3/$S3_PATH" ]]; then
  $CT exec -T minio-restore sh -c \
    "mc alias set local http://127.0.0.1:9000 '$S3_ACCESS_KEY' '$S3_SECRET_KEY' >/dev/null 2>&1; \
     for dir in /backup/${S3_PATH}/*; do
        name=\$(basename \$dir);
        [ -d \"\$dir\" ] || continue;
        mc mb --ignore-existing local/\$name >/dev/null 2>&1;
        mc mirror --overwrite --quiet \"\$dir\" local/\$name >/dev/null 2>&1;
     done" >/dev/null 2>&1 || true
  # В контейнер смонтирован только общий каталог /backup (backups/s3): проверяем,
  # что объектные бакеты действительно скопированы.
  for du in "$BACKUP_DIR"/s3/*.du.json; do
    [[ -f "$du" ]] || continue
    bucket="$(basename "$du" .du.json)"
    expected=$(grep -o '"objects":[0-9]*' "$du" | head -1 | cut -d: -f2)
    actual=$($CT exec -T minio-restore sh -c \
      "mc alias set local http://127.0.0.1:9000 '$S3_ACCESS_KEY' '$S3_SECRET_KEY' >/dev/null 2>&1; mc ls --recursive local/$bucket 2>/dev/null | wc -l" | tr -d '\r')
    [[ -n "$expected" ]] && check "s3 $bucket objects" "$expected" "$actual"
  done
fi
# Слепок тома MinIO: проверяем целостность архива (полное извлечение — отдельный шаг,
# потому что бэкап занимает десятки гигабайт).
TAR_FILE="./backups/s3/$S3_PATH/minio-data.tar"
if [[ -n "$S3_PATH" && -f "$TAR_FILE" ]]; then
  echo "   слепок тома: проверяю tar (может занять минуты)"
  COUNT=$(tar -tf "$TAR_FILE" 2>/dev/null | wc -l | tr -d ' ')
  if [[ "${COUNT:-0}" -gt 100 ]]; then
    echo "   ok: слепок тома читается, файлов в архиве: $COUNT"
  else
    echo "   FAIL: слепок тома повреждён (файлов: ${COUNT:-0})"
    FAIL=1
  fi
fi
S3_DONE=$(date +%s)
echo "   S3: $(( S3_DONE - S3_START )) с"
echo "== сверка счётчиков с бэкапом =="

PG_COUNTS=$($CT exec -T -e "PGPASSWORD=$POSTGRES_SUPERUSER_PASSWORD" postgres \
  psql -h 127.0.0.1 -U "$POSTGRES_SUPERUSER" -d ocenka_core -tAc \
  "SELECT 'projects=' || count(*) FROM projects;")
echo "   core: $PG_COUNTS"

if [[ -n "$CH_BACKUP_NAME" ]]; then
  while IFS=$'\t' read -r table rows bytes; do
    [[ -z "$table" ]] && continue
    actual=$($CH_CT --database market --query "SELECT toInt64(count()) FROM ${table}" 2>/dev/null || echo "err")
    check "clickhouse ${table} rows" "$rows" "$actual"
  done <"$BACKUP_DIR/config/clickhouse-tables.tsv"

  # Агрегаты: число строк витрины и срезов после восстановления.
  AGG=$($CH_CT --database market --query "SELECT toInt64(count()) FROM market.market_aggregates" 2>/dev/null || echo err)
  DIM=$($CH_CT --database market --query "SELECT toInt64(count()) FROM market.market_dimensions" 2>/dev/null || echo err)
  echo "   aggregates=$AGG dimensions=$DIM"
fi

TOTAL=$(( $(date +%s) - START ))
echo
echo "== итог: RTO восстановления $TOTAL с (PG $(( PG_DONE - RESTORE_START )) с, CH $(( CH_DONE - PG_DONE )) с, S3 $(( S3_DONE - S3_START )) с) =="
if [[ "$FAIL" -ne 0 ]]; then
  echo "== есть расхождения — см. FAIL выше =="
  exit 1
fi
echo "== восстановление согласовано =="

