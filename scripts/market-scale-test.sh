#!/usr/bin/env bash
# Масштабный прогон Market Data Service: генерация → импорт → бенчмарк → отчёт.
#
# Назначение — воспроизводимый сценарий для AC28/AC29: одна команда на стенде
# (включая 160M) должна дать отчёт с числами, а не «примерно работает».
#
# Использование:
#   bash scripts/market-scale-test.sh --scale 1000000            # 1M
#   bash scripts/market-scale-test.sh --scale 10000000 --workers 2
#   bash scripts/market-scale-test.sh --scale 160000000 --skip-generate-host-check
#
# Скрипт не меняет схему и не чистит данные: он импортирует партии с отдельным
# source_code, поэтому прогоны разных масштабов сосуществуют.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

set -a
# shellcheck disable=SC1091
source .env
set +a

SCALE=1000000
SEED=13
WORKERS=2
ITERATIONS=30
TENANT="${CORE_DEFAULT_TENANT_ID:-11111111-1111-4111-8111-111111111111}"
OUT_DIR=".cache/scale"
REPORT=""
SOURCE_OVERRIDE=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --scale) SCALE="$2"; shift 2 ;;
    --seed) SEED="$2"; shift 2 ;;
    --workers) WORKERS="$2"; shift 2 ;;
    --iterations) ITERATIONS="$2"; shift 2 ;;
    --tenant) TENANT="$2"; shift 2 ;;
    --out) OUT_DIR="$2"; shift 2 ;;
    --report) REPORT="$2"; shift 2 ;;
    --source) SOURCE_OVERRIDE="$2"; shift 2 ;;
    *) echo "неизвестный аргумент: $1" >&2; exit 2 ;;
  esac
done

REPORT="${REPORT:-docs/performance/market-scale-$SCALE.json}"
mkdir -p "$OUT_DIR"
STARTED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

echo "== масштаб: $SCALE строк, seed=$SEED, workers=$WORKERS =="

# 1. Генерация (файлы на host через bind-mount)
GEN_DIR="$OUT_DIR/gen-$SCALE"
mkdir -p "$GEN_DIR"
if compgen -G "$GEN_DIR/*/batch-*.csv" > /dev/null; then
  echo "  данные уже сгенерированы: $GEN_DIR"
else
  echo "== генерация =="
  LARGE_FLAG=""
  if [[ "$SCALE" -gt 10000000 ]]; then LARGE_FLAG="-allow-large"; fi
  MSYS_NO_PATHCONV=1 docker compose run --rm --entrypoint /app/market-gen \
    -v "$ROOT/$GEN_DIR:/data" market \
    -scale "$SCALE" -seed "$SEED" -concurrency 8 -format csv -out /data $LARGE_FLAG \
    | tail -2
fi

GEN_JSON="$GEN_DIR/scale-$SCALE-seed-$SEED/generation.json"
if [[ -f "$GEN_JSON" ]]; then
  echo "  generation.json: $(tr -d '\n' < "$GEN_JSON" | cut -c1-200)"
fi

# 2. Импорт партиями
# Детерминированный source позволяет повторно запустить сценарий без дублей:
# market дедуплицирует файл по checksum внутри source.
SOURCE="${SOURCE_OVERRIDE:-scale-$SCALE-$SEED}"
TOKEN="$INTERNAL_SERVICE_TOKEN"
ACTOR="${SCALE_ACTOR_ID:-7f1b0d2c-1a1e-4b7e-9a2f-000000000001}"
IMPORT_STARTED="$(date +%s)"
IDS=()
shopt -s nullglob
for file in "$GEN_DIR"/*/batch-*.csv; do
  [[ "$file" == *repeat* ]] && continue
  # Детерминированный ключ: повторный запуск скрипта возвращает ту же партию
  # (resume после сбоя не создаёт дублей).
  idem="scale-${SCALE}-${SEED}-$(basename "$file" .csv)"
  attempt=0
  while :; do
    http_code="$(curl -sS -o "$OUT_DIR/.upload.json" -w '%{http_code}' -X POST http://127.0.0.1:8083/internal/v1/imports \
      -H "Authorization: Bearer $TOKEN" \
      -H "X-Tenant-Id: $TENANT" \
      -H "X-Actor-Id: $ACTOR" \
      -H "X-Caller-Service: core" \
      -H "X-Roles: appraiser" \
      -H "X-Permissions: market.import" \
      -H "X-Idempotency-Key: $idem" \
      -F "file=@$file" -F "source_code=$SOURCE" -F "domain=real_estate" -F "scope=tenant")"
    response="$(cat "$OUT_DIR/.upload.json")"
    if [[ "$http_code" == "503" ]]; then
      # Очередь импорта заполнена: ждём, пока воркеры разгребут (backpressure).
      attempt=$((attempt+1))
      if [[ $attempt -gt 240 ]]; then
        echo "FAIL: очередь импорта не освободилась за 240 попыток ($file)" >&2
        exit 1
      fi
      sleep 5
      continue
    fi
    if [[ "$http_code" != "200" && "$http_code" != "201" && "$http_code" != "202" ]]; then
      echo "FAIL: импорт $file: HTTP $http_code $response" >&2
      exit 1
    fi
    break
  done
  batch_id="$(printf '%s' "$response" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')"
  if [[ -z "$batch_id" ]]; then
    echo "FAIL: импорт $file: $response" >&2
    exit 1
  fi
  IDS+=("$batch_id")
  echo "  загружено $(basename "$file") -> $batch_id"
done
echo "  партий: ${#IDS[@]}"

# 3. Ожидание публикации
deadline=$(( $(date +%s) + 14400 ))
while :; do
  pending=0
  accepted=0
  for id in "${IDS[@]}"; do
    status_json="$(curl -sS "http://127.0.0.1:8083/internal/v1/imports/$id" \
      -H "Authorization: Bearer $TOKEN" -H "X-Tenant-Id: $TENANT" \
      -H "X-Actor-Id: $ACTOR" -H "X-Caller-Service: core" \
      -H "X-Roles: appraiser" -H "X-Permissions: market.read")"
    state="$(printf '%s' "$status_json" | sed -n 's/.*"status":"\([^"]*\)".*/\1/p')"
    [[ "$state" != "published" && "$state" != "failed" ]] && pending=$((pending+1))
    n="$(printf '%s' "$status_json" | sed -n 's/.*"rows_accepted":\([0-9]*\).*/\1/p')"
    accepted=$((accepted + ${n:-0}))
  done
  echo "  ожидание: pending=$pending accepted=$accepted"
  [[ "$pending" -eq 0 ]] && break
  [[ $(date +%s) -gt $deadline ]] && { echo "FAIL: таймаут ожидания публикации" >&2; exit 1; }
  sleep 15
done
IMPORT_SECONDS=$(( $(date +%s) - IMPORT_STARTED ))

# 4. Бенчмарк
echo "== бенчмарк =="
mkdir -p "$OUT_DIR/bench"
MSYS_NO_PATHCONV=1 docker compose run --rm --entrypoint /app/market-bench \
  -v "$ROOT/$OUT_DIR/bench:/data" market \
  -base-url http://market:8083 -tenant "$TENANT" -token "$TOKEN" \
  -scale "$SCALE" -iterations "$ITERATIONS" -warmup 5 \
  -out "/data/bench-$SCALE.json" | tee "$OUT_DIR/bench-$SCALE.log"

# 5. Статистика ClickHouse и отчёт
CH_ARGS=(--user "$CLICKHOUSE_MIGRATOR_USER" --password "$CLICKHOUSE_MIGRATOR_PASSWORD" --database market)
ch() { docker compose exec -T clickhouse clickhouse-client "${CH_ARGS[@]}" --query "$1" | tr -d '\r'; }

ROWS="$(ch "SELECT count() FROM listings_history")"
UNIQ="$(ch "SELECT uniqExact(observation_id) FROM listings_history")"
DISK="$(ch "SELECT formatReadableSize(sum(bytes_on_disk)) FROM system.parts WHERE database='market' AND active")"
PARTS="$(ch "SELECT count() FROM system.parts WHERE database='market' AND table='listings_history' AND active")"
PARTITIONS="$(ch "SELECT count(DISTINCT partition) FROM system.parts WHERE database='market' AND table='listings_history' AND active")"
AGG_ROWS="$(ch "SELECT count() FROM market_aggregates")"

cat > "$REPORT" <<JSON
{
  "scale_requested": $SCALE,
  "seed": $SEED,
  "generated_at": "$STARTED_AT",
  "import": {
    "batches": ${#IDS[@]},
    "source_code": "$SOURCE",
    "accepted_rows": $accepted,
    "wall_seconds": $IMPORT_SECONDS,
    "rows_per_second": $(( accepted / (IMPORT_SECONDS > 0 ? IMPORT_SECONDS : 1) ))
  },
  "clickhouse": {
    "history_rows": $ROWS,
    "history_unique_observation_ids": $UNIQ,
    "history_bytes_on_disk": "$DISK",
    "history_active_parts": $PARTS,
    "history_partitions": $PARTITIONS,
    "aggregates_rows": $AGG_ROWS
  },
  "benchmark_file": "$OUT_DIR/bench-$SCALE.json"
}
JSON

echo "== отчёт: $REPORT =="
cat "$REPORT"
echo "== готово =="
