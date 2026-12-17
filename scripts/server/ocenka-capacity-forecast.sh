#!/usr/bin/env bash
# Ocenka — прогноз ёмкости дисков при росте ADS до 210 млн версий (и 150/250/300 млн).
#
# ТОЛЬКО ЧТЕНИЕ: SELECT-запросы к PostgreSQL/ClickHouse, df/du, docker system df,
# чтение каталогов бэкапов. Единственная запись — state/capacity-forecast.env
# (по умолчанию /mnt/ocenka-data/backups/ocenka/state/capacity-forecast.env).
#
# Запуск на сервере от root:
#   sudo /opt/ocenka/scripts/server/ocenka-capacity-forecast.sh
#   (или из git-репозитория: ./scripts/server/ocenka-capacity-forecast.sh)
#
# Единицы: GB в ключах и таблицах = GiB (1024^3), как в `df -h`; это же
# используется в docs/audit/CAPACITY_FORECAST_20261217.md. В комментариях
# байты — точные.
#
# Методика (кратко; подробно — в отчёте):
#   * PG: фактический размер каталога PG на HDD + прирост (TARGET - VERSIONS)
#     × bytes/version, где bytes/version = pg_database_size('ocenka_market') /
#     count(ads_versions) (включает heap + TOAST + все индексы + остальные ADS
#     таблицы). WAL ограничен max_wal_size; добавляется резерв до max_wal_size+1GiB.
#   * Full-бэкап: pg_dumpall.sql.gz; консервативно — последний фактический full
#     масштабируется на TARGET / версии_на_момент_бэкапа (created_at <= ts бэкапа).
#     Дополнительно считается маржинальная оценка по двум full (если их два) —
#     она обычно ниже; для capacity берётся максимум.
#   * HDD: PG + 2 weekly full + 7 daily core + прочее + резерв; пик при записи
#     нового full до удаления старого = 3 full. Проверяется preflight backup.sh
#     (нужно free >= max(180, 1.25×full + 50) GiB).
#   * CH (на / SSD): фактические system.tables (market) → bytes/version, рост
#     market-таблиц × 1.15 (merge/дубли) + 8 GiB резерв (system/logs/temp).
#     Текущий объём тома CH берётся из du тома ocenka_clickhouse-data; рост
#     тома = рост таблиц. Текущий / уже включает старые Docker-тома; их
#     reclaimable считается через docker system df и показывается отдельно
#     (очистка не выполняется).
#   * /: текущий used + прирост CH-тома + 5 GiB резерв (логи/кэш/образы).
#     SAFE=1 при 210M: HDD steady/peak в пределах guard 85%/90%, free под
#     preflight, / forecast <= 85%. Порог 85% — действующий ocenka-disk-guard.
#
# Секреты не печатаются: .env читается, пароли передаются только процессам
# docker compose/clickhouse-client (как в остальных scripts/server).

set -uo pipefail
umask 077

REPO_DIR="${OCENKA_REPO_DIR:-/opt/ocenka}"
if [ ! -f "$REPO_DIR/compose.yaml" ]; then
  REPO_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." 2>/dev/null && pwd || true)"
fi
[ -f "$REPO_DIR/compose.yaml" ] || { echo "ERROR: compose.yaml not found (REPO_DIR=$REPO_DIR)" >&2; exit 2; }
cd "$REPO_DIR" || exit 2
set -a; . ./.env; set +a

TARGET="${OCENKA_CAPACITY_TARGET:-210000000}"
SCENARIOS="${OCENKA_CAPACITY_SCENARIOS:-150000000 210000000 250000000 300000000}"
STATE_DIR="${OCENKA_STATE_DIR:-/mnt/ocenka-data/backups/ocenka/state}"
OUT_FILE="${OCENKA_CAPACITY_OUT:-$STATE_DIR/capacity-forecast.env}"
BACKUP_ROOT="${OCENKA_BACKUP_ROOT:-/mnt/ocenka-data/backups/ocenka}"
PG_DATA_DIR="${OCENKA_PG_DATA_DIR:-/mnt/ocenka-data/postgres}"
HDD_MOUNT="${OCENKA_HDD_MOUNT:-/mnt/ocenka-data}"
ROOT_MOUNT="${OCENKA_ROOT_MOUNT:-/}"
SAFE_PCT="${OCENKA_SAFE_PCT:-85}"
PEAK_SAFE_PCT="${OCENKA_PEAK_SAFE_PCT:-90}"
# Допущения модели (переопределяемы для сценариев «что если»).
CH_GROWTH_FACTOR="${OCENKA_CH_GROWTH_FACTOR:-1.15}"
CH_RESERVE_GIB="${OCENKA_CH_RESERVE_GIB:-8}"
ROOT_GROWTH_RESERVE_GIB="${OCENKA_ROOT_GROWTH_RESERVE_GIB:-5}"
HDD_RESERVE_GIB="${OCENKA_HDD_RESERVE_GIB:-2}"
FULL_KEEP="${OCENKA_BACKUP_KEEP_WEEKLY:-2}"
CORE_KEEP="${OCENKA_BACKUP_KEEP_DAILY:-7}"
GIB=1073741824

TMPDIR="$(mktemp -d /tmp/ocenka-capacity.XXXXXX)" || exit 2
trap 'rm -rf "$TMPDIR"' EXIT

PSQL=(docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -X -tA -F '|')
CH=(docker compose exec -T clickhouse clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" -q)

pg() {
  local out
  if ! out="$("${PSQL[@]}" -c "$1" </dev/null 2>"$TMPDIR/pg.err")"; then
    echo "PG ERROR: $(head -c 400 "$TMPDIR/pg.err" | tr '\n' ' ')" >&2
    return 1
  fi
  printf '%s\n' "$out"
}
chq() {
  local out
  if ! out="$("${CH[@]}" "$1" </dev/null 2>"$TMPDIR/ch.err")"; then
    echo "CH ERROR: $(head -c 400 "$TMPDIR/ch.err" | tr '\n' ' ')" >&2
    return 1
  fi
  printf '%s\n' "$out"
}
epoch() { date +%s.%N; }
gib() { awk -v b="$1" 'BEGIN{printf "%.2f", b/1073741824}'; }
gib_bytes() { awk -v g="$1" 'BEGIN{printf "%.0f", g*1073741824}'; }
pct() { awk -v a="$1" -v b="$2" 'BEGIN{if(b>0) printf "%.2f", a*100.0/b; else print "0.00"}'; }
maxf() { awk -v a="$1" -v b="$2" 'BEGIN{print (a>b?a:b)}'; }
# Размер из вывода docker system df ("56.59GB (82%)") → байты (десятичные единицы Docker).
size_to_bytes() {
  local s="$1" num unit mult
  num="$(printf '%s' "$s" | sed -E 's/^([0-9.]+).*/\1/')"
  unit="$(printf '%s' "$s" | sed -E 's/^[0-9.]+ *([A-Za-z]+).*/\1/')"
  case "$unit" in
    B) mult=1 ;; kB|KB) mult=1000 ;; MB) mult=1000000 ;; GB) mult=1000000000 ;; TB) mult=1000000000000 ;;
    KiB) mult=1024 ;; MiB) mult=1048576 ;; GiB) mult=1073741824 ;; TiB) mult=1099511627776 ;;
    *) mult=1 ;;
  esac
  awk -v n="$num" -v m="$mult" 'BEGIN{printf "%.0f", n*m}'
}

echo "== Ocenka capacity forecast =="
echo "UTC: $(date -u '+%Y-%m-%dT%H:%M:%SZ')   host: $(hostname)   user: $(id -un)"
echo

# ---------------------------------------------------------------------------
# 1. Файловые системы
# ---------------------------------------------------------------------------
read -r HDD_TOTAL HDD_USED HDD_AVAIL < <(df -B1 --output=size,used,avail "$HDD_MOUNT" | tail -n 1 | awk '{print $1, $2, $3}')
read -r ROOT_TOTAL ROOT_USED ROOT_AVAIL < <(df -B1 --output=size,used,avail "$ROOT_MOUNT" | tail -n 1 | awk '{print $1, $2, $3}')
[ -n "${HDD_TOTAL:-}" ] && [ -n "${ROOT_TOTAL:-}" ] || { echo "ERROR: df failed" >&2; exit 2; }

# ---------------------------------------------------------------------------
# 2. PostgreSQL: размеры, WAL, счётчики, backfill
# ---------------------------------------------------------------------------
PG_DB_BYTES="$(pg "SELECT pg_database_size('ocenka_market');")"
IFS='|' read -r VERSIONS LISTINGS EXTRAS PRICE_ROWS ACTUAL_CHECKS API_REQUESTS IMPORT_JOBS <<<"$(pg "SELECT (SELECT count(*) FROM ads_versions), (SELECT count(*) FROM ads_listings), (SELECT count(*) FROM ads_version_extras), (SELECT count(*) FROM ads_price_history), (SELECT count(*) FROM ads_actual_checks), (SELECT count(*) FROM ads_api_requests), (SELECT count(*) FROM ads_import_jobs);")"
[ "${VERSIONS:-0}" -gt 0 ] 2>/dev/null || { echo "ERROR: cannot count ads_versions" >&2; exit 2; }
PG_BPV="$(awk -v b="$PG_DB_BYTES" -v v="$VERSIONS" 'BEGIN{printf "%.0f", b/v}')"

if [ -d "$PG_DATA_DIR" ]; then
  PG_DIR_BYTES="$(du -s -B1 "$PG_DATA_DIR" 2>/dev/null | awk '{print $1}')"
else
  PG_DIR_BYTES=""
fi
[ -n "${PG_DIR_BYTES:-}" ] || PG_DIR_BYTES="$(awk -v db="$PG_DB_BYTES" 'BEGIN{printf "%.0f", db*1.08}')"

WAL_BYTES="$(pg "SELECT coalesce(sum(size),0) FROM pg_ls_waldir();")"
WAL_FILES="$(pg "SELECT count(*) FROM pg_ls_waldir();")"
MAX_WAL_MB="$(pg "SELECT setting FROM pg_settings WHERE name='max_wal_size';")"
ARCHIVE_MODE="$(pg "SELECT setting FROM pg_settings WHERE name='archive_mode';")"
WAL_RESERVE_BYTES="$(awk -v m="${MAX_WAL_MB:-4096}" -v w="${WAL_BYTES:-0}" 'BEGIN{r=m*1024*1024+1073741824-w; if(r<0)r=0; printf "%.0f", r}')"

# ads_* таблицы: total / heap / toast / indexes / reltuples
PG_TABLES_TSV="$TMPDIR/pg_tables.tsv"
pg "SELECT c.relname, pg_total_relation_size(c.oid), pg_relation_size(c.oid),
           CASE WHEN c.reltoastrelid<>0 THEN pg_relation_size(c.reltoastrelid) ELSE 0 END,
           pg_indexes_size(c.oid), c.reltuples::bigint
    FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
    WHERE n.nspname='public' AND c.relkind='r' AND c.relname LIKE 'ads_%'
    ORDER BY pg_total_relation_size(c.oid) DESC;" > "$PG_TABLES_TSV"

# backfill plan (для контекста/скорости)
BACKFILL_PLAN="$(pg "SELECT count(*)||'|'||count(*) FILTER (WHERE status='done')||'|'||count(*) FILTER (WHERE status='running')||'|'||count(*) FILTER (WHERE status='pending')||'|'||count(*) FILTER (WHERE status='failed')||'|'||coalesce(sum(pages),0)||'|'||coalesce(sum(rows_received),0) FROM ads_backfill_scans;")"
IFS='|' read -r BF_TOTAL BF_DONE BF_RUNNING BF_PENDING BF_FAILED BF_PAGES BF_ROWS <<<"$BACKFILL_PLAN"
BACKFILL_PCT="$(awk -v r="${BF_ROWS:-0}" -v t="$TARGET" 'BEGIN{printf "%.2f", r*100.0/t}')"

# ---------------------------------------------------------------------------
# 3. ClickHouse: размеры market-таблиц и тома
# ---------------------------------------------------------------------------
read -r CH_FINAL_ROWS CH_UNIQ_OBS CH_UNIQ_LISTINGS <<<"$(chq "SELECT count(), uniqExact(observation_id), uniqExact(listing_id) FROM market.listings_history FINAL;")"
CH_TABLES_TSV="$TMPDIR/ch_tables.tsv"
chq "SELECT name, total_rows, total_bytes FROM system.tables WHERE database='market' AND engine NOT LIKE '%View' ORDER BY total_bytes DESC FORMAT TSV;" > "$CH_TABLES_TSV"
CH_MARKET_BYTES="$(awk -F'\t' '{s+=$3} END{printf "%.0f", s+0}' "$CH_TABLES_TSV")"
CH_HISTORY_BYTES="$(awk -F'\t' '$1=="listings_history"{print $3}' "$CH_TABLES_TSV")"
CH_BPV="$(awk -v b="$CH_MARKET_BYTES" -v v="$CH_FINAL_ROWS" 'BEGIN{if(v>0) printf "%.0f", b/v; else print 0}')"

CH_VOL_DIR="$(docker volume inspect -f '{{.Mountpoint}}' ocenka_clickhouse-data 2>/dev/null || true)"
if [ -n "${CH_VOL_DIR:-}" ] && [ -d "$CH_VOL_DIR" ]; then
  CH_VOLUME_BYTES="$(du -s -B1 "$CH_VOL_DIR" 2>/dev/null | awk '{print $1}')"
else
  CH_VOLUME_BYTES=""
fi
[ -n "${CH_VOLUME_BYTES:-}" ] || CH_VOLUME_BYTES="$(awk -v b="$CH_MARKET_BYTES" 'BEGIN{printf "%.0f", b*1.2}')"

# ---------------------------------------------------------------------------
# 4. Бэкапы на HDD и Docker reclaimable
# ---------------------------------------------------------------------------
WEEKLY_TSV="$TMPDIR/weekly.tsv"
: > "$WEEKLY_TSV"
for d in "$BACKUP_ROOT"/weekly/20*T*Z; do
  [ -d "$d" ] || continue
  f="$d/postgres/pg_dumpall.sql.gz"
  [ -f "$f" ] || continue
  sz="$(stat -c %s "$f")"
  base="$(basename "$d")"
  # 20261217T125256Z → 2026-12-17 12:52:56+00
  ts="$(printf '%s' "$base" | sed -E 's/^([0-9]{4})([0-9]{2})([0-9]{2})T([0-9]{2})([0-9]{2})([0-9]{2})Z$/\1-\2-\3 \4:\5:\6+00/')"
  printf '%s\t%s\t%s\n' "$base" "$ts" "$sz" >> "$WEEKLY_TSV"
done
sort -k1,1 "$WEEKLY_TSV" -o "$WEEKLY_TSV"
WEEKLY_COUNT="$(wc -l < "$WEEKLY_TSV" | tr -d ' ')"
FULL_LATEST_BYTES=0; FULL_LATEST_BASE=""; FULL_LATEST_TS=""
FULL_PREV_BYTES=0; FULL_PREV_TS=""
if [ "$WEEKLY_COUNT" -ge 1 ]; then
  FULL_LATEST_BASE="$(tail -n 1 "$WEEKLY_TSV" | cut -f1)"
  FULL_LATEST_TS="$(tail -n 1 "$WEEKLY_TSV" | cut -f2)"
  FULL_LATEST_BYTES="$(tail -n 1 "$WEEKLY_TSV" | cut -f3)"
fi
if [ "$WEEKLY_COUNT" -ge 2 ]; then
  FULL_PREV_TS="$(tail -n 2 "$WEEKLY_TSV" | head -n 1 | cut -f2)"
  FULL_PREV_BYTES="$(tail -n 2 "$WEEKLY_TSV" | head -n 1 | cut -f3)"
fi

V_AT_LATEST=0; V_AT_PREV=0
[ -n "$FULL_LATEST_TS" ] && V_AT_LATEST="$(pg "SELECT count(*) FROM ads_versions WHERE created_at <= '$FULL_LATEST_TS'::timestamptz;")"
[ -n "$FULL_PREV_TS" ] && V_AT_PREV="$(pg "SELECT count(*) FROM ads_versions WHERE created_at <= '$FULL_PREV_TS'::timestamptz;")"
# Консервативная оценка full: последний full / версии на момент full.
FULL_DIRECT_BPV="$(awk -v f="$FULL_LATEST_BYTES" -v v="${V_AT_LATEST:-0}" 'BEGIN{if(v>0) printf "%.2f", f/v; else print 0}')"
FULL_INTERCEPT_BYTES=0; FULL_SLOPE_BPV=0; FULL_MARGINAL_VALID=0
if [ "${V_AT_PREV:-0}" -gt 0 ] && [ "${V_AT_LATEST:-0}" -gt "${V_AT_PREV}" ] && [ "${FULL_PREV_BYTES:-0}" -gt 0 ] && [ "${FULL_LATEST_BYTES:-0}" -gt "${FULL_PREV_BYTES}" ]; then
  read -r FULL_INTERCEPT_BYTES FULL_SLOPE_BPV <<<"$(awk -v f1="$FULL_PREV_BYTES" -v f2="$FULL_LATEST_BYTES" -v v1="$V_AT_PREV" -v v2="$V_AT_LATEST" 'BEGIN{sl=(f2-f1)/(v2-v1); ic=f1-v1*sl; if(ic<0)ic=0; printf "%.0f %.4f", ic, sl}')"
  FULL_MARGINAL_VALID=1
fi
if [ "${FULL_LATEST_BYTES:-0}" -gt 0 ] && [ "${FULL_DIRECT_BPV:-0}" != "0" ]; then
  : # ok
else
  echo "WARN: weekly full backup not found; fallback full = 16% of PG DB" >&2
  FULL_LATEST_BYTES="$(awk -v db="$PG_DB_BYTES" 'BEGIN{printf "%.0f", db*0.16}')"
  FULL_DIRECT_BPV="$(awk -v f="$FULL_LATEST_BYTES" -v v="$VERSIONS" 'BEGIN{printf "%.2f", f/v}')"
  FULL_LATEST_TS="$(date -u '+%Y-%m-%d %H:%M:%S+00')"
  V_AT_LATEST="$VERSIONS"
fi

# daily core: суммарный размер последних CORE_KEEP каталогов и последнего
CORE_BYTES_TOTAL=0; CORE_COUNT=0; CORE_LATEST_BYTES=0
for d in $(ls -1d "$BACKUP_ROOT"/daily/20*T*Z 2>/dev/null | sort); do
  [ -d "$d" ] || continue
  CORE_COUNT=$((CORE_COUNT + 1))
  sz="$(du -s -B1 "$d" 2>/dev/null | awk '{print $1}')"
  CORE_BYTES_TOTAL=$((CORE_BYTES_TOTAL + ${sz:-0}))
  CORE_LATEST_BYTES="${sz:-0}"
done
# Если daily больше retention — берём только последние CORE_KEEP (сейчас их <=7).
if [ "$CORE_COUNT" -gt "$CORE_KEEP" ]; then
  CORE_BYTES_TOTAL=0
  for d in $(ls -1d "$BACKUP_ROOT"/daily/20*T*Z 2>/dev/null | sort | tail -n "$CORE_KEEP"); do
    sz="$(du -s -B1 "$d" 2>/dev/null | awk '{print $1}')"
    CORE_BYTES_TOTAL=$((CORE_BYTES_TOTAL + ${sz:-0}))
  done
fi
BACKUP_CURRENT_BYTES="$(du -s -B1 "$BACKUP_ROOT" 2>/dev/null | awk '{print $1}')"
[ -n "${BACKUP_CURRENT_BYTES:-}" ] || BACKUP_CURRENT_BYTES=$((CORE_BYTES_TOTAL + FULL_LATEST_BYTES))

# Docker reclaimable (только отчёт/сценарий очистки; ничего не удаляем).
DOCKER_DF="$TMPDIR/docker_df.tsv"
docker system df --format '{{.Type}}|{{.Size}}|{{.Reclaimable}}' > "$DOCKER_DF" 2>/dev/null || : > "$DOCKER_DF"
reclaim_field() { awk -F'|' -v t="$1" '$1==t{print $3}' "$DOCKER_DF"; }
DOCKER_RECLAIM_VOL_BYTES="$(size_to_bytes "$(reclaim_field 'Local Volumes')")"
DOCKER_RECLAIM_IMG_BYTES="$(size_to_bytes "$(reclaim_field 'Images')")"
DOCKER_RECLAIM_CACHE_BYTES="$(size_to_bytes "$(reclaim_field 'Build Cache')")"
DOCKER_RECLAIM_ALL_BYTES=$(( ${DOCKER_RECLAIM_VOL_BYTES:-0} + ${DOCKER_RECLAIM_IMG_BYTES:-0} + ${DOCKER_RECLAIM_CACHE_BYTES:-0} ))

# Прочее на HDD (не PG и не backups) + резерв; не меньше 0.
HDD_OTHER_BYTES="$(awk -v u="$HDD_USED" -v p="$PG_DIR_BYTES" -v b="$BACKUP_CURRENT_BYTES" 'BEGIN{x=u-p-b; if(x<0)x=0; printf "%.0f", x}')"
HDD_RESERVE_BYTES="$(gib_bytes "$HDD_RESERVE_GIB")"
ROOT_GROWTH_BYTES="$(gib_bytes "$ROOT_GROWTH_RESERVE_GIB")"
CH_RESERVE_BYTES="$(gib_bytes "$CH_RESERVE_GIB")"

# ---------------------------------------------------------------------------
# 5. Расчёт сценариев
# ---------------------------------------------------------------------------
ENV_TMP="$TMPDIR/capacity-forecast.env"
: > "$ENV_TMP"
emit() { printf '%s=%s\n' "$1" "$2" >> "$ENV_TMP"; }

# Общие коэффициенты для пересечений порогов.
CROSS="$TMPDIR/cross.env"
awk \
  -v V="$VERSIONS" -v pg_dir="$PG_DIR_BYTES" -v pg_bpv="$PG_BPV" -v wal_res="$WAL_RESERVE_BYTES" \
  -v hdd_total="$HDD_TOTAL" -v hdd_other="$HDD_OTHER_BYTES" -v hdd_res="$HDD_RESERVE_BYTES" -v core="$CORE_BYTES_TOTAL" \
  -v direct="$FULL_DIRECT_BPV" -v root_used="$ROOT_USED" -v root_total="$ROOT_TOTAL" \
  -v ch_bpv="$CH_BPV" -v ch_market="$CH_MARKET_BYTES" -v ch_res="$CH_RESERVE_BYTES" -v ch_factor="$CH_GROWTH_FACTOR" \
  -v root_growth="$ROOT_GROWTH_BYTES" -v reclaim="$DOCKER_RECLAIM_ALL_BYTES" \
  -v safe_pct="$SAFE_PCT" '
BEGIN {
  GiB=1073741824;
  base_hdd = pg_dir - V*pg_bpv + wal_res + hdd_other + hdd_res + core;
  slope_steady = pg_bpv + 2*direct;
  slope_peak = pg_bpv + 3*direct;
  thr85 = hdd_total*safe_pct/100.0;
  thr90 = hdd_total*90/100.0;
  v_steady85 = (slope_steady>0) ? (thr85-base_hdd)/slope_steady : 0;
  v_peak85 = (slope_peak>0) ? (thr85-base_hdd)/slope_peak : 0;
  v_peak90 = (slope_peak>0) ? (thr90-base_hdd)/slope_peak : 0;
  need_const_gib = 180; need_const = need_const_gib*GiB;
  need_per_v = 1.25*direct; need_const2 = 50*GiB;
  # free >= max(180GiB, 1.25F+50): на больших V активна вторая ветка.
  v_preflight = (slope_steady+need_per_v>0) ? (hdd_total - base_hdd - need_const2)/(slope_steady+need_per_v) : 0;
  base_root = root_used - ch_market*ch_factor + ch_res + root_growth;
  slope_root = ch_bpv*ch_factor;
  v_root85 = (slope_root>0) ? (root_total*safe_pct/100.0 - base_root)/slope_root : 0;
  rused_clean = root_used - reclaim; if (rused_clean<0) rused_clean=0;
  base_root_clean = rused_clean - ch_market*ch_factor + ch_res + root_growth;
  v_root85_clean = (slope_root>0) ? (root_total*safe_pct/100.0 - base_root_clean)/slope_root : 0;
  printf "HDD_85PCT_STEADY_VERSIONS=%.0f\nHDD_85PCT_PEAK_VERSIONS=%.0f\nHDD_90PCT_PEAK_VERSIONS=%.0f\nHDD_PREFLIGHT_LIMIT_VERSIONS=%.0f\nROOT_85PCT_VERSIONS=%.0f\nROOT_85PCT_AFTER_CLEANUP_VERSIONS=%.0f\n", v_steady85, v_peak85, v_peak90, v_preflight, v_root85, v_root85_clean;
}' > "$CROSS"

# Заголовочная часть env (факты).
emit "GENERATED_UTC" "$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
emit "HOST" "$(hostname)"
emit "VERSIONS" "$VERSIONS"
emit "TARGET" "$TARGET"
emit "TARGETS" "\"$SCENARIOS\""
emit "PG_DB_BYTES" "$PG_DB_BYTES"
emit "PG_DB_GB" "$(gib "$PG_DB_BYTES")"
emit "PG_DIR_BYTES" "$PG_DIR_BYTES"
emit "PG_DIR_GB" "$(gib "$PG_DIR_BYTES")"
emit "PG_BYTES_PER_VERSION" "$PG_BPV"
emit "LISTINGS" "$LISTINGS"
emit "EXTRAS" "$EXTRAS"
emit "PRICE_HISTORY_ROWS" "$PRICE_ROWS"
emit "ACTUAL_CHECKS" "$ACTUAL_CHECKS"
emit "API_REQUESTS" "$API_REQUESTS"
emit "IMPORT_JOBS" "$IMPORT_JOBS"
emit "WAL_BYTES" "$WAL_BYTES"
emit "WAL_GB" "$(gib "$WAL_BYTES")"
emit "WAL_FILES" "$WAL_FILES"
emit "MAX_WAL_SIZE_MB" "${MAX_WAL_MB:-0}"
emit "ARCHIVE_MODE" "$ARCHIVE_MODE"
emit "WAL_RESERVE_GB" "$(gib "$WAL_RESERVE_BYTES")"
emit "CH_FINAL_ROWS" "$CH_FINAL_ROWS"
emit "CH_UNIQ_OBSERVATIONS" "$CH_UNIQ_OBS"
emit "CH_UNIQ_LISTINGS" "$CH_UNIQ_LISTINGS"
emit "CH_MARKET_BYTES" "$CH_MARKET_BYTES"
emit "CH_MARKET_GB" "$(gib "$CH_MARKET_BYTES")"
emit "CH_HISTORY_BYTES" "$CH_HISTORY_BYTES"
emit "CH_HISTORY_GB" "$(gib "$CH_HISTORY_BYTES")"
emit "CH_BYTES_PER_VERSION" "$CH_BPV"
emit "CH_VOLUME_BYTES" "$CH_VOLUME_BYTES"
emit "CH_VOLUME_GB" "$(gib "$CH_VOLUME_BYTES")"
emit "CH_GROWTH_FACTOR" "$CH_GROWTH_FACTOR"
emit "CH_RESERVE_GB" "$CH_RESERVE_GIB"
emit "FULL_BACKUP_COUNT" "$WEEKLY_COUNT"
emit "FULL_BACKUP_LATEST_DIR" "$FULL_LATEST_BASE"
emit "FULL_BACKUP_LATEST_BYTES" "$FULL_LATEST_BYTES"
emit "FULL_BACKUP_LATEST_GB" "$(gib "$FULL_LATEST_BYTES")"
emit "FULL_BACKUP_LATEST_VERSIONS" "$V_AT_LATEST"
emit "FULL_BACKUP_PREV_BYTES" "$FULL_PREV_BYTES"
emit "FULL_BACKUP_PREV_VERSIONS" "$V_AT_PREV"
emit "FULL_DIRECT_BYTES_PER_VERSION" "$FULL_DIRECT_BPV"
emit "FULL_MARGINAL_VALID" "$FULL_MARGINAL_VALID"
emit "FULL_MARGINAL_BYTES_PER_VERSION" "$FULL_SLOPE_BPV"
emit "CORE_BACKUP_COUNT" "$CORE_COUNT"
emit "CORE_BACKUP_TOTAL_GB" "$(gib "$CORE_BYTES_TOTAL")"
emit "CORE_BACKUP_LATEST_BYTES" "$CORE_LATEST_BYTES"
emit "HDD_TOTAL_GB" "$(gib "$HDD_TOTAL")"
emit "HDD_USED_GB" "$(gib "$HDD_USED")"
emit "HDD_AVAIL_GB" "$(gib "$HDD_AVAIL")"
emit "HDD_OTHER_GB" "$(gib "$HDD_OTHER_BYTES")"
emit "HDD_RESERVE_GB" "$HDD_RESERVE_GIB"
emit "ROOT_TOTAL_GB" "$(gib "$ROOT_TOTAL")"
emit "ROOT_USED_GB" "$(gib "$ROOT_USED")"
emit "ROOT_AVAIL_GB" "$(gib "$ROOT_AVAIL")"
emit "ROOT_GROWTH_RESERVE_GB" "$ROOT_GROWTH_RESERVE_GIB"
emit "DOCKER_RECLAIM_VOLUMES_GB" "$(gib "$DOCKER_RECLAIM_VOL_BYTES")"
emit "DOCKER_RECLAIM_IMAGES_GB" "$(gib "$DOCKER_RECLAIM_IMG_BYTES")"
emit "DOCKER_RECLAIM_BUILD_CACHE_GB" "$(gib "$DOCKER_RECLAIM_CACHE_BYTES")"
emit "DOCKER_RECLAIM_ALL_GB" "$(gib "$DOCKER_RECLAIM_ALL_BYTES")"
emit "BACKFILL_DONE" "$BF_DONE"
emit "BACKFILL_RUNNING" "$BF_RUNNING"
emit "BACKFILL_PENDING" "$BF_PENDING"
emit "BACKFILL_FAILED" "$BF_FAILED"
emit "BACKFILL_ROWS_RECEIVED" "$BF_ROWS"
emit "BACKFILL_PROGRESS_PCT" "$BACKFILL_PCT"
emit "SAFE_PCT" "$SAFE_PCT"
emit "PEAK_SAFE_PCT" "$PEAK_SAFE_PCT"
grep -v '^#' "$CROSS" | sed '/^$/d' >> "$ENV_TMP" || true

echo "-- Файловые системы (df; 1 GiB = 1024^3) --"
printf '%-18s %10s %10s %10s %8s\n' "mount" "size_GiB" "used_GiB" "avail_GiB" "used%"
printf '%-18s %10s %10s %10s %8s\n' "$HDD_MOUNT" "$(gib "$HDD_TOTAL")" "$(gib "$HDD_USED")" "$(gib "$HDD_AVAIL")" "$(pct "$HDD_USED" "$HDD_TOTAL")"
printf '%-18s %10s %10s %10s %8s\n' "$ROOT_MOUNT" "$(gib "$ROOT_TOTAL")" "$(gib "$ROOT_USED")" "$(gib "$ROOT_AVAIL")" "$(pct "$ROOT_USED" "$ROOT_TOTAL")"
echo

echo "-- PostgreSQL (ocenka_market) --"
echo "versions=$VERSIONS listings=$LISTINGS extras=$EXTRAS price_history=$PRICE_ROWS checks=$ACTUAL_CHECKS api_requests=$API_REQUESTS import_jobs=$IMPORT_JOBS"
echo "db=$(gib "$PG_DB_BYTES") GiB  pg_dir=$(gib "$PG_DIR_BYTES") GiB  WAL=$(gib "$WAL_BYTES") GiB ($WAL_FILES files)  bytes/version(DB)=$PG_BPV"
printf '%-22s %10s %10s %10s %10s %10s\n' "relation" "total_GiB" "heap_GiB" "toast_GiB" "idx_GiB" "rows_est"
while IFS='|' read -r name total heap toast idx est; do
  [ -n "${name:-}" ] || continue
  printf '%-22s %10s %10s %10s %10s %10s\n' "$name" "$(gib "$total")" "$(gib "$heap")" "$(gib "$toast")" "$(gib "$idx")" "${est:-0}"
done < "$PG_TABLES_TSV"
echo

echo "-- ClickHouse (market; FINAL) --"
echo "rows=$CH_FINAL_ROWS uniq_obs=$CH_UNIQ_OBS uniq_listings=$CH_UNIQ_LISTINGS  market=$(gib "$CH_MARKET_BYTES") GiB  volume=$(gib "$CH_VOLUME_BYTES") GiB  bytes/version=$CH_BPV"
printf '%-24s %12s %12s %10s\n' "table" "rows" "size_GiB" "bytes/row"
while IFS=$'\t' read -r name rows bytes; do
  [ -n "${name:-}" ] || continue
  bpr="$(awk -v b="${bytes:-0}" -v r="${rows:-0}" 'BEGIN{if(r>0) printf "%.1f", b/r; else print "0"}')"
  printf '%-24s %12s %12s %10s\n' "$name" "${rows:-0}" "$(gib "${bytes:-0}")" "$bpr"
done < "$CH_TABLES_TSV"
echo

echo "-- Бэкапы на HDD --"
echo "weekly full: count=$WEEKLY_COUNT latest=${FULL_LATEST_BASE:-none} $(gib "$FULL_LATEST_BYTES") GiB (dump gz; versions_at_backup=$V_AT_LATEST); direct=$FULL_DIRECT_BPV B/v; marginal_valid=$FULL_MARGINAL_VALID ($FULL_SLOPE_BPV B/v)"
echo "daily core: count=$CORE_COUNT total=$(gib "$CORE_BYTES_TOTAL") GiB latest=$(gib "$CORE_LATEST_BYTES") B; backups_total=$(gib "$BACKUP_CURRENT_BYTES") GiB"
echo "Docker reclaimable: volumes=$(gib "$DOCKER_RECLAIM_VOL_BYTES") images=$(gib "$DOCKER_RECLAIM_IMG_BYTES") build_cache=$(gib "$DOCKER_RECLAIM_CACHE_BYTES") total=$(gib "$DOCKER_RECLAIM_ALL_BYTES") GiB (не удаляется)"
echo "off-host: инвентарь D:\\ocenka-offhost с сервера недоступен; задайте OCENKA_OFFHOST_FREE_GB для проверки (см. отчёт)"
echo

echo "-- Прогноз (GiB; GB=GiB; full — консервативный max(direct, marginal)) --"
printf '%-8s %8s %8s %8s %8s %8s %9s %8s %8s %9s %8s %6s\n' "target" "PG_GiB" "full_GiB" "2full" "CHvol" "HDDused%" "HDDfree" "HDDpk%" "ROOT%" "ROOTclean" "ROOTclean%" "SAFE"
SCENARIO_ENV="$TMPDIR/scenarios.env"
: > "$SCENARIO_ENV"
for t in $SCENARIOS; do
  tag="$(awk -v v="$t" 'BEGIN{printf "%dM", v/1000000}')"
  eval "$(awk \
    -v target="$t" -v tag="$tag" -v V="$VERSIONS" -v pg_dir="$PG_DIR_BYTES" -v pg_bpv="$PG_BPV" -v wal_res="$WAL_RESERVE_BYTES" \
    -v hdd_total="$HDD_TOTAL" -v hdd_other="$HDD_OTHER_BYTES" -v hdd_res="$HDD_RESERVE_BYTES" -v core="$CORE_BYTES_TOTAL" \
    -v direct="$FULL_DIRECT_BPV" -v inter="$FULL_INTERCEPT_BYTES" -v slope="$FULL_SLOPE_BPV" -v mvalid="$FULL_MARGINAL_VALID" \
    -v ch_bpv="$CH_BPV" -v ch_market="$CH_MARKET_BYTES" -v ch_vol="$CH_VOLUME_BYTES" -v ch_factor="$CH_GROWTH_FACTOR" -v ch_res="$CH_RESERVE_BYTES" \
    -v root_used="$ROOT_USED" -v root_total="$ROOT_TOTAL" -v root_growth="$ROOT_GROWTH_BYTES" -v reclaim="$DOCKER_RECLAIM_ALL_BYTES" \
    -v safe_pct="$SAFE_PCT" -v peak_safe="$PEAK_SAFE_PCT" '
  BEGIN {
    GiB=1073741824;
    delta = target - V; if (delta<0) delta=0;
    pg_future = pg_dir + delta*pg_bpv + wal_res;
    full = direct*target;
    if (mvalid==1) { m = inter + slope*target; if (m>full) full=m; }
    hdd_steady = pg_future + 2*full + core + hdd_other + hdd_res;
    hdd_peak = pg_future + 3*full + core + hdd_other + hdd_res;
    hdd_free = hdd_total - hdd_steady;
    hdd_pct = (hdd_total>0) ? hdd_steady*100/hdd_total : 100;
    hdd_peak_pct = (hdd_total>0) ? hdd_peak*100/hdd_total : 100;
    preflight_need = 1.25*full + 50*GiB; if (preflight_need < 180*GiB) preflight_need = 180*GiB;
    hdd_safe = (hdd_pct <= safe_pct && hdd_peak_pct <= peak_safe && hdd_free >= preflight_need) ? 1 : 0;
    ch_tables = ch_bpv*target;
    ch_vol_future = ch_vol + (ch_tables - ch_market)*ch_factor + ch_res;
    root_future = root_used + (ch_vol_future - ch_vol) + root_growth;
    root_pct = (root_total>0) ? root_future*100/root_total : 100;
    clean_used = root_used - reclaim; if (clean_used<0) clean_used=0;
    root_clean_future = clean_used + (ch_vol_future - ch_vol) + root_growth;
    root_clean_pct = (root_total>0) ? root_clean_future*100/root_total : 100;
    root_safe = (root_pct <= safe_pct) ? 1 : 0;
    scen_safe = (hdd_safe==1 && root_safe==1) ? 1 : 0;
    printf "S_PG=%.2f\nS_FULL=%.2f\nS_HDD_STEADY=%.2f\nS_HDD_PEAK=%.2f\nS_HDD_FREE=%.2f\nS_HDD_PCT=%.2f\nS_HDD_PEAK_PCT=%.2f\nS_PREFLIGHT=%.2f\nS_HDD_SAFE=%d\nS_CH_VOL=%.2f\nS_ROOT=%.2f\nS_ROOT_PCT=%.2f\nS_ROOT_CLEAN_PCT=%.2f\nS_ROOT_SAFE=%d\nS_SAFE=%d\n", pg_future/GiB, full/GiB, hdd_steady/GiB, hdd_peak/GiB, hdd_free/GiB, hdd_pct, hdd_peak_pct, preflight_need/GiB, hdd_safe, ch_vol_future/GiB, root_future/GiB, root_pct, root_clean_pct, root_safe, scen_safe;
  }')"
  printf '%-8s %8.1f %8.1f %8.1f %8.1f %8.1f %9.1f %8.1f %8.1f %9.1f %8.1f %6d\n' \
    "$tag" "$S_PG" "$S_FULL" "$(awk -v f="$S_FULL" 'BEGIN{print 2*f}')" "$S_CH_VOL" "$S_HDD_PCT" "$S_HDD_FREE" "$S_HDD_PEAK_PCT" "$S_ROOT_PCT" "$S_ROOT" "$S_ROOT_CLEAN_PCT" "$S_SAFE"
  {
    echo "SCENARIO_TAG_$tag=T"
    echo "PG_FORECAST_GB_$tag=$S_PG"
    echo "PROJECTED_FULL_BACKUP_GB_$tag=$S_FULL"
    echo "PROJECTED_TWO_FULL_BACKUPS_GB_$tag=$(awk -v f="$S_FULL" 'BEGIN{printf "%.2f", 2*f}')"
    echo "CH_VOLUME_FORECAST_GB_$tag=$S_CH_VOL"
    echo "HDD_FORECAST_USED_GB_$tag=$S_HDD_STEADY"
    echo "HDD_FORECAST_PEAK_USED_GB_$tag=$S_HDD_PEAK"
    echo "HDD_FORECAST_USED_PCT_$tag=$S_HDD_PCT"
    echo "HDD_FORECAST_PEAK_USED_PCT_$tag=$S_HDD_PEAK_PCT"
    echo "HDD_FREE_GB_$tag=$S_HDD_FREE"
    echo "FULL_PREFLIGHT_NEED_GB_$tag=$S_PREFLIGHT"
    echo "HDD_SAFE_$tag=$S_HDD_SAFE"
    echo "ROOT_FORECAST_USED_GB_$tag=$S_ROOT"
    echo "ROOT_FORECAST_USED_PCT_$tag=$S_ROOT_PCT"
    echo "ROOT_FORECAST_USED_PCT_AFTER_CLEANUP_$tag=$S_ROOT_CLEAN_PCT"
    echo "ROOT_SAFE_$tag=$S_ROOT_SAFE"
    echo "SCENARIO_SAFE_$tag=$S_SAFE"
  } >> "$SCENARIO_ENV"
  if [ "$t" = "$TARGET" ]; then
    TARGET_TAG="$tag"; SAFE="$S_SAFE"; S_HDD_SAFE_TARGET="$S_HDD_SAFE"; S_ROOT_SAFE_TARGET="$S_ROOT_SAFE"
    TARGET_ROOT_PCT="$S_ROOT_PCT"; TARGET_ROOT_CLEAN_PCT="$S_ROOT_CLEAN_PCT"
    TARGET_HDD_PCT="$S_HDD_PCT"; TARGET_HDD_PEAK_PCT="$S_HDD_PEAK_PCT"; TARGET_HDD_FREE="$S_HDD_FREE"
    TARGET_FULL="$S_FULL"; TARGET_PG="$S_PG"; TARGET_CH_VOL="$S_CH_VOL"; TARGET_PREFLIGHT="$S_PREFLIGHT"
  fi
done

# Добавляем сценарные ключи в env и общий SAFE.
cat "$SCENARIO_ENV" >> "$ENV_TMP"
emit "SAFE" "${SAFE:-0}"
emit "SAFE_LIMIT" "$(if [ "${SAFE:-0}" = 1 ]; then echo "none"; elif [ "${S_ROOT_SAFE_TARGET:-0}" = 0 ]; then echo "root"; else echo "hdd"; fi)"
echo
echo "-- Выводы --"
if [ "${SAFE:-0}" = 1 ]; then
  echo "SAFE=1: на ${TARGET_TAG:-${TARGET}} версий обе ФС в пределах guard: HDD steady=${TARGET_HDD_PCT}% (peak ${TARGET_HDD_PEAK_PCT}% при 3 full), /=${TARGET_ROOT_PCT}%."
  echo "  HDD free=${TARGET_HDD_FREE} GiB (preflight нужно ${TARGET_PREFLIGHT} GiB); полный бэкап ~${TARGET_FULL} GiB."
  echo "  / без очистки: ${TARGET_ROOT_PCT}% (очистка Docker reclaimable $(gib "$DOCKER_RECLAIM_ALL_BYTES") GiB → ${TARGET_ROOT_CLEAN_PCT}%)."
else
  echo "SAFE=0: на ${TARGET_TAG:-${TARGET}} версий прогноз выходит за guard (HDD_safe=${S_HDD_SAFE_TARGET:-?}, ROOT_safe=${S_ROOT_SAFE_TARGET:-?})."
  echo "  HDD steady=${TARGET_HDD_PCT}% peak=${TARGET_HDD_PEAK_PCT}% free=${TARGET_HDD_FREE} GiB; /=${TARGET_ROOT_PCT}% (после очистки ${TARGET_ROOT_CLEAN_PCT}%)."
fi
while IFS='=' read -r k v; do
  [ -n "$k" ] || continue
  echo "  $k=$v"
done < "$CROSS"
echo
echo "Запись состояния: $OUT_FILE"
if [ "$(id -u)" = "0" ]; then
  mkdir -p "$STATE_DIR" && chmod 0700 "$STATE_DIR" 2>/dev/null || true
  tmp_out="$(mktemp "$STATE_DIR/.capacity-forecast.XXXXXX")" || { echo "ERROR: cannot create temp in $STATE_DIR" >&2; exit 2; }
  { echo "# Ocenka capacity forecast state (read-only measurements; no secrets)"; echo "# generated: $(date -u '+%Y-%m-%dT%H:%M:%SZ')"; cat "$ENV_TMP"; } > "$tmp_out"
  chmod 0600 "$tmp_out"
  mv -f "$tmp_out" "$OUT_FILE" || { echo "ERROR: cannot write $OUT_FILE" >&2; exit 2; }
  echo "OK: $OUT_FILE ($(wc -l < "$OUT_FILE" | tr -d ' ') lines, mode 0600)"
else
  echo "WARN: запуск не от root — state-файл не записан (нужен root)." >&2
fi
echo "DONE"
exit 0
