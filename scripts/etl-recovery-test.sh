#!/usr/bin/env bash
# Fault-injection проверка восстановления ETL (LA12/LA13).
#
# Цикл: загрузить CSV → оборвать market посреди обработки (docker restart) →
# дождаться терминального состояния → проверить согласованность:
#   - партия published, ошибок нет;
#   - rows_read == rows_accepted + rows_rejected + rows_duplicate;
#   - в истории ровно rows_accepted уникальных observation_id;
#   - в реестре наблюдений ровно столько же строк по этой партии;
#   - staging очищен;
#   - повторная загрузка того же файла не добавляет строк (дедупликация).
#
# Использование:
#   bash scripts/etl-recovery-test.sh [--scale 100000] [--cycles 3]
set -euo pipefail
# Git Bash на Windows иначе превращает /app/market-gen и /data в C:/...
export MSYS_NO_PATHCONV=1

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

set -a
# shellcheck disable=SC1091
source .env
set +a

SCALE=100000
CYCLES=3
while [[ $# -gt 0 ]]; do
  case "$1" in
    --scale) SCALE="$2"; shift 2 ;;
    --cycles) CYCLES="$2"; shift 2 ;;
    *) echo "неизвестный аргумент: $1" >&2; exit 2 ;;
  esac
done

TENANT=11111111-1111-4111-8111-111111111111
ACTOR=7f1b0d2c-1a1e-4b7e-9a2f-000000000001
TOKEN="$INTERNAL_SERVICE_TOKEN"
BASE=http://127.0.0.1:8083
RUN_ID="etl-recovery-$(date -u +%Y%m%d%H%M%S)"
DATA_DIR=".cache/etl-recovery/$RUN_ID"
mkdir -p "$DATA_DIR"

ch() {
  docker compose exec -T clickhouse clickhouse-client \
    --user "$CLICKHOUSE_MIGRATOR_USER" --password "$CLICKHOUSE_MIGRATOR_PASSWORD" \
    --database market --query "$1" | tr -d '\r'
}
pg() {
  docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -tAc "$1" | tr -d '\r'
}

fail() { echo "FAIL: $1"; exit 1; }
ok() { echo "ok:   $1"; }

echo "== ETL recovery: scale=$SCALE cycles=$CYCLES run=$RUN_ID =="

# Генератор в контейнере market (потоковый, фиксированный seed).
docker compose run --rm --entrypoint /app/market-gen \
  -v "$PWD/$DATA_DIR:/data" market \
  -scale "$SCALE" -seed 4242 -concurrency 4 -format csv -out /data >/dev/null
CSV="$(find "$DATA_DIR" -name "*.csv" | sort | head -1)"
[[ -n "$CSV" && -f "$CSV" ]] || fail "генератор не создал CSV в $DATA_DIR"
echo "   файл: $(du -h "$CSV" | cut -f1)"

upload() {
  local key="$1" source="$2"
  curl -s -o "$DATA_DIR/upload.json" -w '%{http_code}' -X POST "$BASE/internal/v1/imports" \
    -H "Authorization: Bearer $TOKEN" \
    -H "X-Tenant-Id: $TENANT" -H "X-Actor-Id: $ACTOR" \
    -H "X-Caller-Service: core" -H "X-Roles: appraiser" -H "X-Permissions: market.import" \
    -H "X-Idempotency-Key: $key" \
    -F "file=@$CSV" -F "source_code=$source" -F "domain=real_estate" -F "scope=tenant"
}

wait_terminal() {
  local batch="$1" limit="${2:-180}"
  for _ in $(seq 1 "$limit"); do
    local status
    status=$(pg "SELECT status FROM import_batches WHERE id='$batch'")
    case "$status" in
      published|failed|cancelled) echo "$status"; return 0 ;;
    esac
    sleep 1
  done
  echo "timeout"
}

for cycle in $(seq 1 "$CYCLES"); do
  echo
  echo "== цикл $cycle/$CYCLES =="
  source_code="$RUN_ID-c$cycle"
  key="$RUN_ID-c$cycle"

  code=$(upload "$key" "$source_code")
  [[ "$code" == "202" ]] || fail "загрузка вернула HTTP $code"
  batch=$(python -c "import json,sys;print(json.load(open(sys.argv[1]))['id'])" "$DATA_DIR/upload.json" 2>/dev/null || \
          grep -o '"id":"[^"]*"' "$DATA_DIR/upload.json" | head -1 | cut -d'"' -f4)
  ok "партия $batch принята (202)"

  # Обрыв посреди обработки: задержка случайна в пределах 1..3 с.
  delay=$(( (RANDOM % 3) + 1 ))
  sleep "$delay"
  docker compose restart market >/dev/null 2>&1
  ok "market перезапущен через ${delay}s после старта импорта"

  # Ждём, пока воркер поднимется и партия завершится.
  sleep 5
  status=$(wait_terminal "$batch")
  [[ "$status" == "published" ]] || fail "партия $batch в статусе $status (ожидался published)"

  IFS='|' read -r rows_read rows_acc rows_rej rows_dup err <<<"$(pg "SELECT rows_read, rows_accepted, rows_rejected, rows_duplicate, coalesce(error_code,'') FROM import_batches WHERE id='$batch'")"
  [[ "$err" == "" ]] || fail "партия $batch завершилась с ошибкой $err"
  [[ "$((rows_read))" -eq "$((rows_acc + rows_rej + rows_dup))" ]] || \
    fail "счётчики не сходятся: read=$rows_read accepted=$rows_acc rejected=$rows_rej duplicate=$rows_dup"
  ok "счётчики сходятся: read=$rows_read accepted=$rows_acc rejected=$rows_rej duplicate=$rows_dup"

  hist=$(ch "SELECT toInt64(count()), toInt64(uniqExact(observation_id)) FROM market.listings_history WHERE batch_id='$batch'" | tr '\t' ' ')
  hist_rows=$(echo "$hist" | cut -d' ' -f1)
  hist_uniq=$(echo "$hist" | cut -d' ' -f2)
  [[ "$hist_rows" -eq "$hist_uniq" ]] || fail "в истории $hist_rows строк, уникальных $hist_uniq (дубликаты)"
  [[ "$hist_uniq" -eq "$((rows_acc))" ]] || fail "история $hist_uniq строк != accepted $rows_acc"
  ok "история: $hist_rows строк, все уникальны, совпадает с accepted"

  reg=$(ch "SELECT toInt64(count()) FROM market.observation_registry WHERE batch_id='$batch'")
  [[ "$reg" -eq "$((rows_acc))" ]] || fail "реестр $reg строк != accepted $rows_acc"
  ok "реестр наблюдений: $reg строк"

  staging=$(ch "SELECT toInt64(count()) FROM market.ingest_staging WHERE batch_id='$batch'")
  [[ "$staging" -eq 0 ]] || fail "staging не очищен: $staging строк"
  ok "staging очищен"

  # Повторная загрузка того же файла тем же источником: сервис обязан вернуть
  # существующую партию (дедупликация по checksum), а история не вырасти.
  # Наблюденческая дедупликация внутри партии уже видна выше: rows_duplicate>0.
  before=$(ch "SELECT toInt64(count()) FROM market.listings_history")
  code=$(upload "$RUN_ID-c$cycle-same" "$source_code")
  [[ "$code" == "202" || "$code" == "200" ]] || fail "повторная загрузка вернула HTTP $code"
  batch2=$(grep -o '"id":"[^"]*"' "$DATA_DIR/upload.json" | head -1 | cut -d'"' -f4)
  [[ "$batch2" == "$batch" ]] || fail "повторная загрузка создала новую партию $batch2 вместо $batch"
  after=$(ch "SELECT toInt64(count()) FROM market.listings_history")
  [[ "$after" -eq "$before" ]] || fail "повторная загрузка добавила строк: $before -> $after"
  ok "повторная загрузка вернула ту же партию, история не выросла ($before)"
done
echo
echo "== ETL recovery: все $CYCLES циклов пройдены; артефакты в $DATA_DIR =="
