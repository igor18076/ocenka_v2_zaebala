#!/usr/bin/env bash
# Replay-тест market: повторная публикация уже загруженной партии из Parquet
# не должна увеличивать ни число физических строк истории, ни число уникальных
# наблюдений (AC23/AC27).
#
# Использование: bash scripts/market-replay-test.sh [batch_id]
# Требует запущенного dev-окружения (`make up`) и хотя бы одной партии импорта.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

set -a
# shellcheck disable=SC1091
source .env
set +a

ch() {
  docker compose exec -T clickhouse clickhouse-client \
    --user "$CLICKHOUSE_MIGRATOR_USER" --password "$CLICKHOUSE_MIGRATOR_PASSWORD" \
    --database market --query "$1" | tr -d '\r'
}

BATCH_ID="${1:-}"
if [[ -z "$BATCH_ID" ]]; then
  read -r BATCH_ID TENANT_ID <<<"$(docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" \
    -d ocenka_market -tAc "SELECT id || ' ' || tenant_id FROM import_batches WHERE status='published' ORDER BY created_at DESC LIMIT 1" | tr -d '\r')"
fi
if [[ -z "${BATCH_ID:-}" ]]; then
  echo "SKIP: нет опубликованных партий; выполните импорт (например через E2E)" >&2
  exit 0
fi
if [[ -z "${TENANT_ID:-}" ]]; then
  TENANT_ID="$(docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -tAc \
    "SELECT tenant_id FROM import_batches WHERE id = '$BATCH_ID'" | tr -d '\r')"
fi

echo "== партия $BATCH_ID (tenant $TENANT_ID) =="
BEFORE_ROWS=$(ch "SELECT count() FROM market.listings_history")
BEFORE_UNIQ=$(ch "SELECT uniqExact(observation_id) FROM market.listings_history")
echo "  до replay: rows=$BEFORE_ROWS unique_observation_ids=$BEFORE_UNIQ"

for i in 1 2; do
  echo "  replay #$i"
  MSYS_NO_PATHCONV=1 docker compose run --rm --entrypoint /app/market market replay "$BATCH_ID" "$TENANT_ID" \
    | grep -E '"msg":"batch replayed' || true
done

AFTER_ROWS=$(ch "SELECT count() FROM market.listings_history")
AFTER_UNIQ=$(ch "SELECT uniqExact(observation_id) FROM market.listings_history")
echo "  после replay: rows=$AFTER_ROWS unique_observation_ids=$AFTER_UNIQ"

STATUS=0
if [[ "$AFTER_ROWS" -ne "$BEFORE_ROWS" ]]; then
  echo "FAIL: число физических строк изменилось ($BEFORE_ROWS -> $AFTER_ROWS)" >&2
  STATUS=1
fi
if [[ "$AFTER_UNIQ" -ne "$BEFORE_UNIQ" ]]; then
  echo "FAIL: число уникальных observation_id изменилось ($BEFORE_UNIQ -> $AFTER_UNIQ)" >&2
  STATUS=1
fi

echo "== watermark =="
docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -c \
  "SELECT scope_key, batch_id, watermark_at FROM published_watermarks ORDER BY scope_key"

if [[ "$STATUS" -eq 0 ]]; then
  echo "PASS: replay не создал дублей (ни физических, ни логических)"
fi
exit "$STATUS"
