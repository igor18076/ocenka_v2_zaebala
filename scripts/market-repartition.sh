#!/usr/bin/env bash
# Перепартиционирование market.listings_history по региону и месяцу.
#
# Зачем: `FINAL` без партиционирования по региону читает все партиции и все
# колонки (на 1M — 337 MiB на запрос). После перехода на
# PARTITION BY (region_code, toYYYYMM(observed_at)) и настройки
# do_not_merge_across_partitions_select_final=1 чтение падает в 16–19 раз
# (измерено: docs/performance/MARKET_BENCHMARK.md §12).
#
# Скрипт идемпотентен по результату: если таблица уже партиционирована
# корректно — выходим. Данные копируются, затем таблицы меняются местами
# атомарным RENAME. Старая таблица удаляется только после сверки count().
#
# Использование: bash scripts/market-repartition.sh [--dry-run]
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

set -a
# shellcheck disable=SC1091
source .env
set +a

DRY_RUN=0
[[ "${1:-}" == "--dry-run" ]] && DRY_RUN=1

ch() {
  docker compose exec -T clickhouse clickhouse-client \
    --user "$CLICKHOUSE_MIGRATOR_USER" --password "$CLICKHOUSE_MIGRATOR_PASSWORD" \
    --database market --query "$1" | tr -d '\r'
}

CURRENT_PARTITION="$(ch "SELECT partition_key FROM system.tables WHERE database='market' AND name='listings_history'")"
echo "== текущий partition_key: ${CURRENT_PARTITION:-<none>} =="
if [[ "$CURRENT_PARTITION" == *"region_code"* ]]; then
  echo "таблица уже партиционирована по региону — изменений не требуется"
  exit 0
fi

ROWS_BEFORE="$(ch "SELECT count() FROM market.listings_history")"
echo "  строк до: $ROWS_BEFORE"

NEW_TABLE="listings_history_new"
echo "== создаю $NEW_TABLE (PARTITION BY region_code, toYYYYMM(observed_at)) =="
ch "DROP TABLE IF EXISTS market.$NEW_TABLE"
ch "CREATE TABLE market.$NEW_TABLE AS market.listings_history
    ENGINE = ReplacingMergeTree(ingested_at)
    PARTITION BY (region_code, toYYYYMM(observed_at))
    ORDER BY (scope_key, region_id, city_id, property_type, deal_type,
              observed_at, listing_id, observation_id, payload_sha256)"

echo "== копирую по регионам (лимит партиций на INSERT обходим по одному региону) =="
for region in $(ch "SELECT DISTINCT region_code FROM market.listings_history ORDER BY region_code"); do
  [[ -z "$region" ]] && continue
  echo "  $region"
  ch "INSERT INTO market.$NEW_TABLE
      SELECT * FROM market.listings_history WHERE region_code = '$region'
      SETTINGS max_partitions_per_insert_block = 1000"
done

ROWS_AFTER="$(ch "SELECT count() FROM market.$NEW_TABLE")"
echo "  строк в новой таблице: $ROWS_AFTER"
if [[ "$ROWS_AFTER" != "$ROWS_BEFORE" ]]; then
  echo "FAIL: количество строк не совпало ($ROWS_BEFORE != $ROWS_AFTER); старая таблица не тронута" >&2
  exit 1
fi

if [[ "$DRY_RUN" -eq 1 ]]; then
  echo "--dry-run: сверка прошла, таблицы не меняю; новая таблица оставлена для проверки"
  exit 0
fi

STAMP="$(date +%Y%m%d%H%M%S)"
echo "== атомарная замена таблиц (старая: listings_history_old_$STAMP) =="
ch "RENAME TABLE market.listings_history TO market.listings_history_old_$STAMP,
              market.$NEW_TABLE TO market.listings_history"

echo "== проверка после замены =="
FINAL_ROWS="$(ch "SELECT count() FROM market.listings_history")"
echo "  строк после: $FINAL_ROWS"
if [[ "$FINAL_ROWS" != "$ROWS_BEFORE" ]]; then
  echo "FAIL: после замены строк $FINAL_ROWS вместо $ROWS_BEFORE; откатываю" >&2
  ch "RENAME TABLE market.listings_history TO market.$NEW_TABLE,
                market.listings_history_old_$STAMP TO market.listings_history"
  exit 1
fi

echo "== удаляю старую таблицу =="
ch "DROP TABLE market.listings_history_old_$STAMP"

echo "== готово. Проверка чтения по региону: =="
ch "SELECT count() FROM market.listings_history FINAL WHERE region_code = 'SYN-01' SETTINGS do_not_merge_across_partitions_select_final = 1"
