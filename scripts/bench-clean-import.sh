#!/usr/bin/env bash
# Загрузка «чистого» 1M-датасета для нагрузочных профилей (LA18).
#
# Зачем: в рабочем ClickHouse уже лежат 160,6 млн синтетических строк с регионами
# SYN-01…05 от предыдущих испытаний. Поисковые профили фильтруются по region_code,
# и ClickHouse отсекает партиции по региону; поэтому датасет для нагрузочных
# замеров перекодируется в регионы BNC-01…05 — тогда узкий/широкий/гео/as_of
# профили читают ТОЛЬКО свои 1 млн строк, без удаления чужих данных.
#
# Скрипт:
#   1) копирует CSV из источника, заменяя коды и названия регионов SYN-* → BNC-*;
#   2) загружает партии через API market (тот же путь, что и приёмочный ETL);
#   3) ждёт публикации и сверяет счётчики.
#
# Использование:
#   bash scripts/bench-clean-import.sh --tenant <uuid> [--source DIR] [--keep]
set -euo pipefail
export MSYS_NO_PATHCONV=1

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
set -a
# shellcheck disable=SC1091
source .env
set +a

TENANT=""
SOURCE=".cache/marketgen-1m/scale-1000000-seed-11"
ACTOR="7f1b0d2c-1a1e-4b7e-9a2f-000000000004"
BASE="http://127.0.0.1:8083"
DATA_DIR=".cache/bench-clean"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --tenant) TENANT="$2"; shift 2 ;;
    --source) SOURCE="$2"; shift 2 ;;
    --data-dir) DATA_DIR="$2"; shift 2 ;;
    --actor) ACTOR="$2"; shift 2 ;;
    *) echo "неизвестный аргумент: $1" >&2; exit 2 ;;
  esac
done
[[ -n "$TENANT" ]] || { echo "нужен --tenant" >&2; exit 2; }
[[ -d "$SOURCE" ]] || { echo "нет каталога $SOURCE" >&2; exit 2; }

ch() {
  docker compose exec -T clickhouse clickhouse-client --user "$CLICKHOUSE_USER" \
    --password "$CLICKHOUSE_PASSWORD" --query "$1"
}
pg() {
  docker compose exec -T -e "PGPASSWORD=$MARKET_DB_OWNER_PASSWORD" postgres \
    psql -h 127.0.0.1 -U ocenka_market_owner -d ocenka_market -tAc "$1"
}

echo "== 1. Подготовка файлов =="
if [[ -n "${PREPARED_DIR:-}" ]]; then
  DATA_DIR="$PREPARED_DIR"
  echo "   использую заранее подготовленный каталог: $DATA_DIR"
else
  mkdir -p "$DATA_DIR"
  rm -f "$DATA_DIR"/*.csv "$DATA_DIR"/batches.txt
  files=("$SOURCE"/batch-*.csv)
  count=0
  for file in "${files[@]}"; do
    base="$(basename "$file")"
    [[ "$base" == *repeat* ]] && continue
    sed -e 's/;SYN-0\([0-9]\);/;BNC-0\1;/g' -e 's/;Синтетический регион \([0-9]\);/;Бенч-регион \1;/g' \
        "$file" >"$DATA_DIR/$base"
    count=$((count + 1))
  done
  echo "   файлов: $count"
fi

echo "== 2. Загрузка через API (тенант $TENANT) =="
RUN_ID="bench-clean-$(date -u +%Y%m%d%H%M%S)"
: >"$DATA_DIR/batches.txt"
idx=0
for file in "$DATA_DIR"/batch-*.csv; do
  idx=$((idx + 1))
  key="$RUN_ID-f$(printf '%03d' "$idx")"
  code=$(curl -s -o "$DATA_DIR/upload-$idx.json" -w '%{http_code}' -X POST "$BASE/internal/v1/imports" \
    -H "Authorization: Bearer $INTERNAL_SERVICE_TOKEN" \
    -H "X-Tenant-Id: $TENANT" -H "X-Actor-Id: $ACTOR" \
    -H "X-Caller-Service: core" -H "X-Roles: platform_admin" -H "X-Permissions: market.import" \
    -H "X-Idempotency-Key: $key" \
    -F "file=@$file" -F "source_code=$RUN_ID" -F "domain=real_estate" -F "scope=tenant")
  [[ "$code" == "202" || "$code" == "200" ]] || { echo "FAIL: $file -> HTTP $code"; cat "$DATA_DIR/upload-$idx.json"; exit 1; }
  batch=$(grep -o '"id":"[^"]*"' "$DATA_DIR/upload-$idx.json" | head -1 | cut -d'"' -f4)
  echo "$batch" >>"$DATA_DIR/batches.txt"
  echo "   загружен $(basename "$file") -> $batch"
done

echo "== 3. Ожидание публикации =="
for _ in $(seq 1 1800); do
  pending=$(pg "SELECT count(*) FROM import_batches WHERE idempotency_key LIKE '$RUN_ID-%' AND status NOT IN ('published','failed','cancelled')")
  [[ "${pending:-1}" -eq 0 ]] && break
  sleep 2
done
stats=$(pg "SELECT count(*) FILTER (WHERE status='published'), count(*) FILTER (WHERE status='failed'),
                  sum(rows_read), sum(rows_accepted), sum(rows_rejected), sum(rows_duplicate)
           FROM import_batches WHERE idempotency_key LIKE '$RUN_ID-%'")
IFS='|' read -r published failed rows_read rows_accepted rows_rejected rows_duplicate <<<"$stats"
echo "   партий: published=$published failed=$failed"
echo "   read=$rows_read accepted=$rows_accepted rejected=$rows_rejected duplicate=$rows_duplicate"
[[ "${failed:-1}" -eq 0 ]] || { echo "FAIL: есть упавшие партии"; exit 1; }

hist=$(ch "SELECT toInt64(count()) FROM market.listings_history WHERE tenant_id='$TENANT'")
reg=$(ch "SELECT toInt64(count()) FROM market.observation_registry WHERE scope_key='tenant:$TENANT'")
echo "   в ClickHouse: history=$hist registry=$reg"
[[ "$hist" -eq "$rows_accepted" ]] || { echo "FAIL: history=$hist != accepted=$rows_accepted"; exit 1; }

echo "TENANT=$TENANT"
echo "REGION=BNC-01"
echo "готово: чистый датасет 1 млн строк в регионах BNC-01…05"
