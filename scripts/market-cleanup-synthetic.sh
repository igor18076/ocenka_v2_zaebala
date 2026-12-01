#!/usr/bin/env bash
# Безопасная очистка СИНТЕТИЧЕСКИХ рыночных данных (Stage 2, §5.3).
#
# По умолчанию — только dry-run: показывает, что будет удалено и сколько места
# освободится. Реальное удаление требует трёх условий:
#   --apply
#   --confirm DELETE-SYNTHETIC
#   источники проходят проверку «это синтетика» (префикс syn*/scale-*/etl-recovery*/probe-*)
#
# Удаляется только рыночный слой синтетических источников:
#   ClickHouse: listings_history, listings_current (по source_code),
#               observation_registry, ingest_staging (по batch_id);
#   PostgreSQL (market): import_batches, import_queue, market_sources без партий;
#   S3: объекты, в ключе которых есть id синтетической партии (raw/parquet/quarantine);
#   временные каталоги генератора.
# НИКОГДА не удаляются проекты, объекты, документы, расчёты, отчёты, пользователи,
# организации, лицензии и данные немаркированных источников.
#
# Витрины market_aggregates/market_dimensions не удаляются (они общие по
# скоупу/месяцу) — после очистки их нужно пересобрать:
#   bash scripts/market-aggregates-backfill.sh
#   bash scripts/market-dimensions-backfill.sh
#
# Примеры:
#   bash scripts/market-cleanup-synthetic.sh
#   bash scripts/market-cleanup-synthetic.sh --sources syn100,syn160
#   bash scripts/market-cleanup-synthetic.sh --apply --confirm DELETE-SYNTHETIC
set -euo pipefail
export MSYS_NO_PATHCONV=1

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
set -a
# shellcheck disable=SC1091
source .env
set +a

APPLY=0
CONFIRM=""
SOURCES=""
INCLUDE_TEMP=1
while [[ $# -gt 0 ]]; do
  case "$1" in
    --apply) APPLY=1; shift ;;
    --confirm) CONFIRM="$2"; shift 2 ;;
    --sources) SOURCES="$2"; shift 2 ;;
    --keep-temp) INCLUDE_TEMP=0; shift ;;
    *) echo "неизвестный аргумент: $1" >&2; exit 2 ;;
  esac
done

ch() {
  docker compose exec -T clickhouse clickhouse-client \
    --user "$CLICKHOUSE_MIGRATOR_USER" --password "$CLICKHOUSE_MIGRATOR_PASSWORD" \
    --database market --query "$1" | tr -d '\r'
}
pg() {
  docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -tAc "$1" | tr -d '\r'
}
FREE_GB() { df -BG --output=avail "$ROOT" | tail -1 | tr -dc '0-9'; }

if [[ -z "$SOURCES" ]]; then
  # Источники берём из ДВУХ мест: PostgreSQL (штатный импорт) и ClickHouse
  # (наборы, вставленные SQL-ом для query-level испытаний — у них может не быть
  # записи в market_sources).
  SOURCES=$(pg "SELECT code FROM market_sources WHERE code LIKE 'syn%' OR code LIKE 'scale-%' OR code LIKE 'etl-recovery%' OR code LIKE 'probe-%' ORDER BY code" || true)
  FROM_CH=$(ch "SELECT DISTINCT source_code FROM market.listings_history WHERE source_code LIKE 'syn%' OR source_code LIKE 'scale-%' OR source_code LIKE 'etl-recovery%' OR source_code LIKE 'probe-%'")
  SOURCES=$(printf '%s\n%s\n' "$SOURCES" "$FROM_CH" | sed '/^$/d' | sort -u)
fi
SOURCES=$(echo "$SOURCES" | tr ',' '\n' | sed '/^$/d' | sort -u)
[[ -n "$SOURCES" ]] || { echo "Синтетических источников не найдено — очищать нечего."; exit 0; }

echo "== 1. Проверка маркировки источников =="
VERIFIED=()
for src in $SOURCES; do
  case "$src" in
    syn*|scale-*|etl-recovery*|probe-*)
      VERIFIED+=("$src"); echo "ok:   $src — синтетический набор" ;;
    *) echo "STOP: $src не маркирован как синтетика — пропускаю" ;;
  esac
done
[[ ${#VERIFIED[@]} -gt 0 ]] || { echo "FAIL: нет подтверждённых синтетических источников" >&2; exit 1; }
IN_LIST=$(printf "'%s'," "${VERIFIED[@]}"); IN_LIST="${IN_LIST%,}"

BATCH_IDS=$(pg "SELECT b.id FROM import_batches b JOIN market_sources s ON s.id=b.source_id WHERE s.code IN ($IN_LIST)")
BATCH_COUNT=$(echo "$BATCH_IDS" | sed '/^$/d' | wc -l | tr -d ' ')

echo
echo "== 2. План (dry-run) =="
printf '  %-22s %s\n' "источники:" "${VERIFIED[*]}"
printf '  %-22s %s\n' "партий импорта:" "$BATCH_COUNT"
for tbl in listings_history listings_current; do
  rows=$(ch "SELECT toInt64(count()) FROM market.$tbl WHERE source_code IN ($IN_LIST)")
  printf '  %-22s %s строк\n' "$tbl:" "$rows"
done
if [[ "$BATCH_COUNT" -gt 0 ]]; then
  IDS=$(echo "$BATCH_IDS" | sed "s/.*/'&'/" | paste -sd, -)
  for tbl in observation_registry ingest_staging; do
    rows=$(ch "SELECT toInt64(count()) FROM market.$tbl WHERE batch_id IN ($IDS)")
    printf '  %-22s %s строк\n' "$tbl:" "$rows"
  done
else
  IDS=""
fi
DISK=$(ch "SELECT formatReadableSize(sum(bytes_on_disk)) FROM system.parts WHERE database='market' AND active AND table IN ('listings_history','listings_current')")
printf '  %-22s %s\n' "history+current:" "$DISK"
printf '  %-22s %s ГиБ\n' "свободно сейчас:" "$(FREE_GB)"

if [[ "$INCLUDE_TEMP" -eq 1 ]]; then
  echo "  временные каталоги:"
  for dir in .cache/scale .cache/etl-recovery .cache/marketgen-100k; do
    [[ -d "$dir" ]] && printf '    %-24s %s\n' "$dir" "$(du -sh "$dir" 2>/dev/null | cut -f1)"
  done
fi
echo "  S3: объекты с id этих партий (raw/parquet/quarantine)"
echo "  витрины: НЕ удаляются, пересобрать после очистки"

if [[ "$APPLY" -ne 1 ]]; then
  echo
  echo "== dry-run завершён: ничего не удалено =="
  echo "Удаление: bash scripts/market-cleanup-synthetic.sh --apply --confirm DELETE-SYNTHETIC"
  exit 0
fi
if [[ "$CONFIRM" != "DELETE-SYNTHETIC" ]]; then
  echo "FAIL: для необратимого удаления нужен --confirm DELETE-SYNTHETIC" >&2
  exit 3
fi

echo
echo "== 3. Удаление (необратимо) =="
if [[ "$BATCH_COUNT" -gt 0 ]]; then
  for bucket in "$S3_BUCKET_MARKET_RAW" "$S3_BUCKET_MARKET_PARQUET" "$S3_BUCKET_MARKET_QUARANTINE"; do
    deleted=0
    while read -r batch; do
      [[ -n "$batch" ]] || continue
      keys=$(docker compose exec -T minio sh -c \
        "mc alias set local http://127.0.0.1:9000 '$S3_ACCESS_KEY' '$S3_SECRET_KEY' >/dev/null 2>&1; mc find local/$bucket --name '*$batch*' 2>/dev/null" | tr -d '\r' || true)
      while read -r key; do
        [[ -n "$key" ]] || continue
        docker compose exec -T minio mc rm --force "$key" >/dev/null 2>&1 && deleted=$((deleted+1)) || true
      done <<<"$keys"
    done <<<"$BATCH_IDS"
    echo "  $bucket: удалено объектов $deleted"
  done
fi

echo "  ClickHouse: history/current (синхронная мутация, может занять минуты)"
ch "ALTER TABLE market.listings_history DELETE WHERE source_code IN ($IN_LIST) SETTINGS mutations_sync = 1"
ch "ALTER TABLE market.listings_current DELETE WHERE source_code IN ($IN_LIST) SETTINGS mutations_sync = 1"

if [[ "$BATCH_COUNT" -gt 0 ]]; then
  ch "ALTER TABLE market.observation_registry DELETE WHERE batch_id IN ($IDS) SETTINGS mutations_sync = 1"
  ch "ALTER TABLE market.ingest_staging DELETE WHERE batch_id IN ($IDS) SETTINGS mutations_sync = 1"
  pg "DELETE FROM import_queue WHERE batch_id IN ($IDS)" >/dev/null
  pg "DELETE FROM import_batches WHERE id IN ($IDS)" >/dev/null
  pg "DELETE FROM market_sources WHERE code IN ($IN_LIST) AND id NOT IN (SELECT DISTINCT source_id FROM import_batches)" >/dev/null || true
  echo "  PostgreSQL: партии, очередь и осиротевшие источники удалены"
fi

if [[ "$INCLUDE_TEMP" -eq 1 ]]; then
  rm -rf .cache/scale .cache/etl-recovery .cache/marketgen-100k
  echo "  временные каталоги удалены"
fi

echo
echo "== Очистка завершена: свободно $(FREE_GB) ГиБ =="
echo "Пересоберите витрины:"
echo "  bash scripts/market-aggregates-backfill.sh"
echo "  bash scripts/market-dimensions-backfill.sh"
