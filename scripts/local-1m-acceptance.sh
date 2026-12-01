#!/usr/bin/env bash
# Локальная приёмка: полный ETL 1 000 000 синтетических наблюдений через штатный
# pipeline (Stage 2, §15.2). Никаких прямых SQL-вставок: только API импорта.
#
# Что делает:
#   1) генерирует набор (seed 42, потоково) в .cache/accept-1m;
#   2) загружает все файлы в ОТДЕЛЬНЫЙ тенант (чистые агрегаты, без удаления данных);
#   3) ждёт терминальных состояний, снимает docker stats и тайминги стадий;
#   4) проверяет согласованность (история/реестр/staging/счётчики);
#   5) пишет JSON-отчёт docs/performance/local-1m-import.json.
#
# Использование:
#   bash scripts/local-1m-acceptance.sh [--tenant UUID] [--seed 42] [--rows 1000000]
set -euo pipefail
export MSYS_NO_PATHCONV=1

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
set -a
# shellcheck disable=SC1091
source .env
set +a

TENANT="${TENANT_1M:-a81a56c1-2245-48c1-b789-92bac95bc438}"
SEED=42
ROWS=1000000
while [[ $# -gt 0 ]]; do
  case "$1" in
    --tenant) TENANT="$2"; shift 2 ;;
    --seed) SEED="$2"; shift 2 ;;
    --rows) ROWS="$2"; shift 2 ;;
    *) echo "неизвестный аргумент: $1" >&2; exit 2 ;;
  esac
done

ACTOR=7f1b0d2c-1a1e-4b7e-9a2f-000000000004
BASE=http://127.0.0.1:8083
DATA_DIR=".cache/accept-1m"
OUT="docs/performance/local-1m-import.json"
mkdir -p "$DATA_DIR" docs/performance

ch() {
  docker compose exec -T clickhouse clickhouse-client \
    --user "$CLICKHOUSE_MIGRATOR_USER" --password "$CLICKHOUSE_MIGRATOR_PASSWORD" \
    --database market --query "$1" | tr -d '\r'
}
pg() {
  docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -tAc "$1" | tr -d '\r'
}
now_ms() { date +%s%3N; }

echo "== 1. Генерация набора: ${ROWS} строк, seed=${SEED} =="
if ! compgen -G "$DATA_DIR/*/*.csv" >/dev/null; then
  GEN_START=$(now_ms)
  docker compose run --rm --entrypoint /app/market-gen \
    -v "$PWD/$DATA_DIR:/data" market \
    -scale "$ROWS" -seed "$SEED" -concurrency 4 -format csv -out /data >/dev/null
  GEN_MS=$(( $(now_ms) - GEN_START ))
else
  GEN_MS=0
  echo "   файлы уже сгенерированы (повторно не генерирую)"
fi
read -r FILE_COUNT RAW_BYTES <<<"$(find "$DATA_DIR" -name '*.csv' -printf '%s\n' | awk '{n++; s+=$1} END {print n, s}')"
echo "   файлов: $FILE_COUNT, объём: $(( RAW_BYTES / 1024 / 1024 )) МиБ"

echo "== 2. Импорт через API (тенант $TENANT) =="
RUN_ID="accept-1m-$(date -u +%Y%m%d%H%M%S)"
HIST_BEFORE=$(ch "SELECT toInt64(count()) FROM market.listings_history WHERE tenant_id='$TENANT'")
REG_BEFORE=$(ch "SELECT toInt64(count()) FROM market.observation_registry WHERE scope_key='tenant:$TENANT'")
DISK_BEFORE=$(ch "SELECT toInt64(sum(bytes_on_disk)) FROM system.parts WHERE database='market' AND active AND table='listings_history'")

IMPORT_START=$(now_ms)
: >"$DATA_DIR/batches.txt"
idx=0
for file in $(find "$DATA_DIR" -name '*.csv' | sort); do
  idx=$((idx + 1))
  key="$RUN_ID-f$(printf '%03d' "$idx")"
  code=$(curl -s -o "$DATA_DIR/upload-$idx.json" -w '%{http_code}' -X POST "$BASE/internal/v1/imports" \
    -H "Authorization: Bearer $INTERNAL_SERVICE_TOKEN" \
    -H "X-Tenant-Id: $TENANT" -H "X-Actor-Id: $ACTOR" \
    -H "X-Caller-Service: core" -H "X-Roles: platform_admin" -H "X-Permissions: market.import" \
    -H "X-Idempotency-Key: $key" \
    -F "file=@$file" -F "source_code=$RUN_ID" -F "domain=real_estate" -F "scope=tenant")
  [[ "$code" == "202" || "$code" == "200" ]] || { echo "FAIL: загрузка $file -> HTTP $code"; exit 1; }
  batch=$(grep -o '"id":"[^"]*"' "$DATA_DIR/upload-$idx.json" | head -1 | cut -d'"' -f4)
  echo "$batch" >>"$DATA_DIR/batches.txt"
  echo "   загружен $(basename "$file") -> $batch"
done

MAX_RSS_MB=0
TERMINAL=0
for _ in $(seq 1 1800); do
  # docker stats отдаёт "1.467GiB / 15.58GiB": приводим к МиБ.
  mem_mib() {
    docker stats --no-stream --format '{{.Name}};{{.MemUsage}}' 2>/dev/null \
      | awk -F';' -v name="$1" '$1 ~ name {
          split($2, a, " ");
          v = a[1];
          if (v ~ /GiB/) { gsub(/GiB/, "", v); v = v * 1024 }
          else if (v ~ /MiB/) { gsub(/MiB/, "", v) }
          else if (v ~ /KiB/) { gsub(/KiB/, "", v); v = v / 1024 }
          printf "%d", v
        }'
  }
  for v in "$(mem_mib ocenka-market)" "$(mem_mib ocenka-clickhouse)"; do
    [[ -n "$v" && "$v" -gt "$MAX_RSS_MB" ]] && MAX_RSS_MB=$v
  done
  pending=$(pg "SELECT count(*) FROM import_batches WHERE idempotency_key LIKE '$RUN_ID-%' AND status NOT IN ('published','failed','cancelled')")
  [[ "${pending:-1}" -eq 0 ]] && { TERMINAL=1; break; }
  sleep 2
done
[[ "$TERMINAL" -eq 1 ]] || { echo "FAIL: импорт не завершился за отведённое время"; exit 1; }
IMPORT_MS=$(( $(now_ms) - IMPORT_START ))

echo "== 3. Согласованность =="
STATS=$(pg "SELECT count(*) FILTER (WHERE status='published'), count(*) FILTER (WHERE status='failed'),
                   sum(rows_read), sum(rows_accepted), sum(rows_rejected), sum(rows_duplicate)
            FROM import_batches WHERE idempotency_key LIKE '$RUN_ID-%'")
IFS='|' read -r PUBLISHED FAILED ROWS_READ ROWS_ACCEPTED ROWS_REJECTED ROWS_DUPLICATE <<<"$STATS"
echo "   партий: published=$PUBLISHED failed=$FAILED"
echo "   read=$ROWS_READ accepted=$ROWS_ACCEPTED rejected=$ROWS_REJECTED duplicate=$ROWS_DUPLICATE"
[[ "${FAILED:-1}" -eq 0 ]] || { echo "FAIL: есть упавшие партии"; exit 1; }
[[ "$((ROWS_READ))" -eq "$((ROWS_ACCEPTED + ROWS_REJECTED + ROWS_DUPLICATE))" ]] || {
  echo "FAIL: счётчики не сходятся"; exit 1; }

HIST_AFTER=$(ch "SELECT toInt64(count()) FROM market.listings_history WHERE tenant_id='$TENANT'")
REG_AFTER=$(ch "SELECT toInt64(count()) FROM market.observation_registry WHERE scope_key='tenant:$TENANT'")
DISK_AFTER=$(ch "SELECT toInt64(sum(bytes_on_disk)) FROM system.parts WHERE database='market' AND active AND table='listings_history'")
HIST_DELTA=$((HIST_AFTER - HIST_BEFORE))
REG_DELTA=$((REG_AFTER - REG_BEFORE))
echo "   история: +$HIST_DELTA, реестр: +$REG_DELTA (accepted=$ROWS_ACCEPTED)"
[[ "$HIST_DELTA" -eq "$((ROWS_ACCEPTED))" ]] || { echo "FAIL: история не совпадает с accepted"; exit 1; }
[[ "$REG_DELTA" -eq "$((ROWS_ACCEPTED))" ]] || { echo "FAIL: реестр не совпадает с accepted"; exit 1; }

STAGING=$(ch "SELECT toInt64(count()) FROM market.ingest_staging WHERE scope_key='tenant:$TENANT'")
BATCH_AVG_S=$(pg "SELECT coalesce(round(avg(extract(epoch from (finished_at-started_at)))::numeric,2),0) FROM import_batches WHERE idempotency_key LIKE '$RUN_ID-%'")
UNIQ=$(ch "SELECT toInt64(uniqExact(observation_id)) FROM market.listings_history WHERE tenant_id='$TENANT'")
echo "   уникальных observation_id: $UNIQ, staging: $STAGING"
[[ "$UNIQ" -eq "$HIST_AFTER" ]] || { echo "FAIL: есть дубликаты observation_id"; exit 1; }
[[ "$STAGING" -eq 0 ]] || { echo "FAIL: staging не очищен"; exit 1; }

RATE=$(awk -v r="$ROWS_ACCEPTED" -v ms="$IMPORT_MS" 'BEGIN{printf "%.1f", r/(ms/1000)}')
echo "== 4. Итог =="
echo "   импорт: $((IMPORT_MS / 1000)) с, ${RATE} строк/с, peak RSS ~${MAX_RSS_MB} МиБ"
echo "   история тенанта: $HIST_AFTER строк"
echo "   ClickHouse: +$(( (DISK_AFTER - DISK_BEFORE) / 1024 / 1024 )) МиБ"

cat >"$OUT" <<EOF
{
  "generated_at": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "run_id": "$RUN_ID",
  "tenant_id": "$TENANT",
  "rows_requested": $ROWS,
  "seed": $SEED,
  "files": $FILE_COUNT,
  "raw_bytes": $RAW_BYTES,
  "generation_ms": $GEN_MS,
  "import_ms": $IMPORT_MS,
  "rows_per_second": $RATE,
  "batches_published": $PUBLISHED,
  "batches_failed": $FAILED,
  "rows_read": $ROWS_READ,
  "rows_accepted": $ROWS_ACCEPTED,
  "rows_rejected": $ROWS_REJECTED,
  "rows_duplicate": $ROWS_DUPLICATE,
  "history_rows_after": $HIST_AFTER,
  "history_rows_added": $HIST_DELTA,
  "registry_rows_added": $REG_DELTA,
  "unique_observation_ids": $UNIQ,
  "staging_rows_left": $STAGING,
  "clickhouse_bytes_added": $((DISK_AFTER - DISK_BEFORE)),
  "peak_container_rss_mib": $MAX_RSS_MB,
  "avg_batch_seconds": $BATCH_AVG_S,
  "warehouses_enabled": "${MARKET_AGGREGATES_ENABLED}/${MARKET_DIMENSIONS_ENABLED}",
  "note": "полный ETL через штатный API; отдельный тенант, данные не смешаны с остальными наборами"
}
EOF
echo "== отчёт: $OUT =="
