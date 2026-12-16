#!/usr/bin/env bash
# Ocenka server backup — tiered scheme for the large ADS dataset (~199M rows).
#
# Profiles:
#   core (default; daily timer ocenka-backup.timer)
#     - PostgreSQL: single logical pg_dumpall stream with bulk ADS table DATA
#       excluded (schemas, roles, all other tables and ADS metadata kept).
#       Bulk ADS tables are re-importable from the ADS API (CH is a projection).
#     - MinIO data dir, .env + Dex config, selected runtime configs.
#     - ClickHouse: schema + table list only (no data; projection rebuilt from
#       PG/ADS).
#     - Retention: 7 daily core backups.
#   full (weekly timer ocenka-backup-full.timer; also --full-postgres)
#     - Full pg_dumpall (all table data, including ADS bulk), MinIO, secrets,
#       configs, ClickHouse schema. Retention: 2 weekly full backups, with a
#       free-space preflight (prunes old weekly only when needed to make room;
#       skips full and raises a status alert if HDD space is insufficient).
#
# Storage: /mnt/ocenka-data/backups/ocenka (HDD, ext4 /mnt/ocenka-data).
#           Old pre-HDD backups in /opt/backups/ocenka are left untouched.
# State/alerting: state/status.env is read by netdata-backup-status.sh
#           (systemd ocenka-backup-status.timer), which feeds Netdata StatsD.
#
# Must run as root. Never enable `set -x`: credentials are read from .env and
# passed to ClickHouse via the container environment; no password is written
# to argv or output.

set -euo pipefail
set -o errtrace
umask 077

MODE="core"
for arg in "$@"; do
  case "$arg" in
    --full-postgres) MODE="full" ;;
    --core) MODE="core" ;;
    -h|--help)
      sed -n '2,32p' "$0"
      exit 0
      ;;
    *) echo "unknown argument: $arg" >&2; exit 2 ;;
  esac
done

BACKUP_ROOT="${OCENKA_BACKUP_ROOT:-/mnt/ocenka-data/backups/ocenka}"
KEEP_DAILY="${OCENKA_BACKUP_KEEP_DAILY:-7}"
KEEP_WEEKLY="${OCENKA_BACKUP_KEEP_WEEKLY:-2}"
FULL_MIN_FREE_GB="${OCENKA_BACKUP_FULL_MIN_FREE_GB:-180}"
FULL_HEADROOM_GB="${OCENKA_BACKUP_FULL_HEADROOM_GB:-50}"
CORE_MIN_FREE_GB="${OCENKA_BACKUP_CORE_MIN_FREE_GB:-2}"
TS="${OCENKA_BACKUP_TS:-$(date -u +%Y%m%dT%H%M%SZ)}"
# Bulk ADS tables whose DATA is excluded from the daily core dump. Schema and
# all other tables (including ADS metadata/scans/state) are kept.
EXCLUDED_ADS_TABLES="${OCENKA_BACKUP_EXCLUDED_ADS_TABLES:-ads_versions ads_listings ads_price_history ads_version_extras ads_actual_checks ads_api_requests}"

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="${OCENKA_REPO_DIR:-$(cd -- "$SCRIPT_DIR/../.." && pwd)}"
if [ ! -f "$REPO_DIR/compose.yaml" ] && [ -f /opt/ocenka/compose.yaml ]; then
  REPO_DIR="/opt/ocenka"
fi
ENV_FILE="$REPO_DIR/.env"
DEX_CONFIG="$REPO_DIR/infrastructure/identity/dex/config.generated.yaml"

if [ "$MODE" = "full" ]; then
  TARGET_ROOT="$BACKUP_ROOT/weekly"; KEEP_TARGET="$KEEP_WEEKLY"; LABEL="full"
else
  TARGET_ROOT="$BACKUP_ROOT/daily"; KEEP_TARGET="$KEEP_DAILY"; LABEL="core"
fi
STATE_DIR="$BACKUP_ROOT/state"
STATE_FILE="$STATE_DIR/status.env"
FINAL_DIR="$TARGET_ROOT/$TS"
WORK_DIR="$TARGET_ROOT/.tmp-$TS"
RUN_ERROR=""
STATE_WRITTEN=0
CONFIG_COUNT=0

log() { printf '[%s] %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"; }
die() { RUN_ERROR="$*"; log "ERROR: $*" >&2; exit 1; }

status_get() {
  local key="$1" default="${2:-}" line
  if [ -f "$STATE_FILE" ]; then
    line="$(grep -E "^${key}=" "$STATE_FILE" | tail -n 1 || true)"
    if [ -n "$line" ]; then printf '%s' "${line#*=}"; return 0; fi
  fi
  printf '%s' "$default"
}

CORE_LAST_SUCCESS_EPOCH="$(status_get CORE_LAST_SUCCESS_EPOCH 0)"
CORE_LAST_STATUS="$(status_get CORE_LAST_STATUS never)"
CORE_LAST_FINISHED_EPOCH="$(status_get CORE_LAST_FINISHED_EPOCH 0)"
CORE_LAST_PATH="$(status_get CORE_LAST_PATH '')"
FULL_LAST_SUCCESS_EPOCH="$(status_get FULL_LAST_SUCCESS_EPOCH 0)"
FULL_LAST_STATUS="$(status_get FULL_LAST_STATUS never)"
FULL_LAST_FINISHED_EPOCH="$(status_get FULL_LAST_FINISHED_EPOCH 0)"
FULL_LAST_PATH="$(status_get FULL_LAST_PATH '')"
FULL_LAST_ERROR="$(status_get FULL_LAST_ERROR '')"
LAST_RUN_MODE="$(status_get LAST_RUN_MODE '')"
LAST_RUN_STATUS="$(status_get LAST_RUN_STATUS '')"
LAST_RUN_FINISHED_EPOCH="$(status_get LAST_RUN_FINISHED_EPOCH 0)"
LAST_ERROR="$(status_get LAST_ERROR '')"

write_state() {
  install -d -m 0700 -o root -g root "$STATE_DIR" 2>/dev/null || true
  local tmp="$STATE_FILE.tmp.$$"
  {
    printf 'CORE_LAST_SUCCESS_EPOCH=%s\n' "$CORE_LAST_SUCCESS_EPOCH"
    printf 'CORE_LAST_STATUS=%s\n' "$CORE_LAST_STATUS"
    printf 'CORE_LAST_FINISHED_EPOCH=%s\n' "$CORE_LAST_FINISHED_EPOCH"
    printf 'CORE_LAST_PATH=%s\n' "$CORE_LAST_PATH"
    printf 'FULL_LAST_SUCCESS_EPOCH=%s\n' "$FULL_LAST_SUCCESS_EPOCH"
    printf 'FULL_LAST_STATUS=%s\n' "$FULL_LAST_STATUS"
    printf 'FULL_LAST_FINISHED_EPOCH=%s\n' "$FULL_LAST_FINISHED_EPOCH"
    printf 'FULL_LAST_PATH=%s\n' "$FULL_LAST_PATH"
    printf 'FULL_LAST_ERROR=%s\n' "$FULL_LAST_ERROR"
    printf 'LAST_RUN_MODE=%s\n' "$LAST_RUN_MODE"
    printf 'LAST_RUN_STATUS=%s\n' "$LAST_RUN_STATUS"
    printf 'LAST_RUN_FINISHED_EPOCH=%s\n' "$LAST_RUN_FINISHED_EPOCH"
    printf 'LAST_ERROR=%s\n' "$LAST_ERROR"
  } > "$tmp"
  chmod 0600 "$tmp" 2>/dev/null || true
  mv -f -- "$tmp" "$STATE_FILE" 2>/dev/null || true
}

cleanup() {
  local rc=$?
  if [ "$rc" -ne 0 ] && [ "$STATE_WRITTEN" = "0" ]; then
    local now; now="$(date +%s)"
    [ -z "$RUN_ERROR" ] && RUN_ERROR="backup failed (exit code $rc)"
    if [ "$MODE" = "full" ]; then
      FULL_LAST_STATUS="failed"; FULL_LAST_FINISHED_EPOCH="$now"; FULL_LAST_ERROR="$RUN_ERROR"
    else
      CORE_LAST_STATUS="failed"; CORE_LAST_FINISHED_EPOCH="$now"
    fi
    LAST_RUN_MODE="$MODE"; LAST_RUN_STATUS="failed"; LAST_RUN_FINISHED_EPOCH="$now"; LAST_ERROR="$RUN_ERROR"
    write_state
    log "Backup FAILED ($MODE, exit $rc): $RUN_ERROR" >&2
  fi
  rm -rf -- "$WORK_DIR" 2>/dev/null || true
}
trap cleanup EXIT
trap 'RUN_ERROR="command failed at line $LINENO"' ERR

## ---------------------------------------------------------------------------
## Preconditions
## ---------------------------------------------------------------------------

[ "$(id -u)" -eq 0 ] || die "must run as root (use sudo)"

for bin in docker gzip tar flock sha256sum find sort cp mv rm install stat awk grep date df git; do
  command -v "$bin" >/dev/null 2>&1 || die "required command not found: $bin"
done

[[ "$TS" =~ ^[0-9]{8}T[0-9]{6}Z$ ]] || die "invalid timestamp '$TS' (expected YYYYMMDDTHHMMSSZ)"
[[ "$BACKUP_ROOT" == /* && "$BACKUP_ROOT" != "/" ]] || die "invalid backup root '$BACKUP_ROOT'"
for v in KEEP_DAILY KEEP_WEEKLY FULL_MIN_FREE_GB FULL_HEADROOM_GB CORE_MIN_FREE_GB; do
  [[ "${!v}" =~ ^[0-9]+$ ]] || die "invalid numeric setting $v=${!v}"
done
[ "$KEEP_DAILY" -ge 1 ] || die "KEEP_DAILY must be >= 1"
[ "$KEEP_WEEKLY" -ge 1 ] || die "KEEP_WEEKLY must be >= 1"
[ -d "$REPO_DIR" ] || die "repository directory not found: $REPO_DIR"
[ -f "$REPO_DIR/compose.yaml" ] || die "compose.yaml not found in $REPO_DIR"
[ -f "$ENV_FILE" ] || die ".env not found: $ENV_FILE"
[ -f "$DEX_CONFIG" ] || die "Dex config not found: $DEX_CONFIG"
[ -e "$FINAL_DIR" ] && die "backup directory already exists: $FINAL_DIR"

read_env() {
  local key="$1" line val
  line="$(grep -E "^${key}=" "$ENV_FILE" | tail -n 1 || true)"
  [ -n "$line" ] || die "missing ${key} in ${ENV_FILE}"
  val="${line#*=}"; val="${val%$'\r'}"
  if [[ "$val" == \"*\" && "$val" == *\" ]]; then val="${val:1:${#val}-2}"; fi
  if [[ "$val" == \'*\' && "$val" == *\' ]]; then val="${val:1:${#val}-2}"; fi
  printf '%s' "$val"
}

POSTGRES_SUPERUSER="$(read_env POSTGRES_SUPERUSER)"
CLICKHOUSE_USER="$(read_env CLICKHOUSE_USER)"
CLICKHOUSE_PASSWORD="$(read_env CLICKHOUSE_PASSWORD)"
CLICKHOUSE_DB="$(read_env CLICKHOUSE_DB)"
[[ "$CLICKHOUSE_DB" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || die "unsafe ClickHouse database name"
[ -n "$POSTGRES_SUPERUSER" ] && [ -n "$CLICKHOUSE_USER" ] && [ -n "$CLICKHOUSE_PASSWORD" ] || die "empty database credential in .env"

cd "$REPO_DIR"

## ---------------------------------------------------------------------------
## Directories, lock, space preflight
## ---------------------------------------------------------------------------

BACKUP_PARENT="$(dirname "$BACKUP_ROOT")"
install -d -o root -g root -m 0700 "$BACKUP_PARENT"
install -d -o root -g root -m 0700 "$BACKUP_ROOT" "$TARGET_ROOT" "$STATE_DIR"
chown root:root "$BACKUP_PARENT" "$BACKUP_ROOT" "$TARGET_ROOT" "$STATE_DIR" 2>/dev/null || true
chmod 0700 "$BACKUP_PARENT" "$BACKUP_ROOT" "$TARGET_ROOT" "$STATE_DIR" 2>/dev/null || true

exec 9>"$BACKUP_ROOT/.backup.lock"
flock -n 9 || die "another backup is already running (lock $BACKUP_ROOT/.backup.lock)"

find "$TARGET_ROOT" -mindepth 1 -maxdepth 1 -type d -name '.tmp-*' -mtime +1 -exec rm -rf -- {} + 2>/dev/null || true

free_gb() { df -BG --output=avail "$BACKUP_ROOT" | tail -n 1 | tr -dc '0-9'; }

FULL_SKIPPED=0
if [ "$MODE" = "core" ]; then
  avail="$(free_gb)"
  [ "${avail:-0}" -ge "$CORE_MIN_FREE_GB" ] || die "insufficient free space for core backup: ${avail}G < ${CORE_MIN_FREE_GB}G"
else
  avail="$(free_gb)"
  prev_size="$(find "$TARGET_ROOT" -mindepth 1 -maxdepth 1 -type d -name '20*T*Z' -printf '%T@ %p\n' 2>/dev/null | sort -rn | head -n 1 | cut -d' ' -f2- || true)"
  prev_gb=0
  if [ -n "$prev_size" ] && [ -f "$prev_size/postgres/pg_dumpall.sql.gz" ]; then
    bytes="$(stat -c %s "$prev_size/postgres/pg_dumpall.sql.gz")"
    prev_gb=$(( (bytes + 1073741823) / 1073741824 ))
  fi
  if [ "$prev_gb" -gt 0 ]; then
    need_gb=$(( prev_gb * 125 / 100 + FULL_HEADROOM_GB ))
  else
    need_gb="$FULL_MIN_FREE_GB"
  fi
  [ "$need_gb" -ge "$FULL_MIN_FREE_GB" ] || need_gb="$FULL_MIN_FREE_GB"
  log "full preflight: free=${avail}G prev_full=${prev_gb}G required=${need_gb}G (headroom=${FULL_HEADROOM_GB}G min=${FULL_MIN_FREE_GB}G)"
  while [ "${avail:-0}" -lt "$need_gb" ]; do
    oldest="$(find "$TARGET_ROOT" -mindepth 1 -maxdepth 1 -type d -name '20*T*Z' -printf '%f\n' 2>/dev/null | sort | head -n 1 || true)"
    [ -n "$oldest" ] || break
    log "prune weekly for full: $oldest (to make room; old full backup removed)"
    rm -rf -- "$TARGET_ROOT/$oldest"
    avail="$(free_gb)"
  done
  if [ "${avail:-0}" -lt "$need_gb" ]; then
    now="$(date +%s)"
    FULL_LAST_STATUS="skipped_space"
    FULL_LAST_FINISHED_EPOCH="$now"
    FULL_LAST_ERROR="insufficient free space: free=${avail}G required=${need_gb}G"
    LAST_RUN_MODE="full"; LAST_RUN_STATUS="skipped_space"; LAST_RUN_FINISHED_EPOCH="$now"
    LAST_ERROR="$FULL_LAST_ERROR"
    STATE_WRITTEN=1
    write_state
    log "ERROR: full PostgreSQL backup skipped: $FULL_LAST_ERROR" >&2
    exit 1
  fi
fi

install -d -o root -g root -m 0700 "$WORK_DIR"
log "Starting ${MODE} backup ${TS} (root=${BACKUP_ROOT}, repo=${REPO_DIR})"

ch_query() {
  local query="$1"
  (
    cd "$REPO_DIR"
    CLICKHOUSE_USER="$CLICKHOUSE_USER" \
    CLICKHOUSE_PASSWORD="$CLICKHOUSE_PASSWORD" \
    CLICKHOUSE_DB="$CLICKHOUSE_DB" \
    docker compose exec -T \
      -e CLICKHOUSE_USER -e CLICKHOUSE_PASSWORD -e CLICKHOUSE_DB \
      clickhouse sh -c \
      'clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" --database "$CLICKHOUSE_DB" --query "$1"' \
      _ "$query" < /dev/null
  )
}

## ---------------------------------------------------------------------------
## 1. PostgreSQL
## ---------------------------------------------------------------------------

log "PostgreSQL: ${MODE} dump"
install -d -m 0700 "$WORK_DIR/postgres"
if [ "$MODE" = "full" ]; then
  (
    cd "$REPO_DIR"
    docker compose exec -T postgres pg_dumpall -U "$POSTGRES_SUPERUSER" < /dev/null
  ) | gzip -c > "$WORK_DIR/postgres/pg_dumpall.sql.gz"
else
  # Preserve pg_dumpall structure (roles, databases, schemas, non-bulk data)
  # and drop only COPY blocks for bulk ADS tables in ocenka_market.
  (
    cd "$REPO_DIR"
    docker compose exec -T postgres pg_dumpall -U "$POSTGRES_SUPERUSER" < /dev/null
  ) | awk -v exclusions="$EXCLUDED_ADS_TABLES" '
      BEGIN { n=split(exclusions, arr, " "); for (i=1; i<=n; i++) ex[arr[i]]=1 }
      /^\\connect / { db=$2; print; next }
      in_drop { if ($0 == "\\.") in_drop=0; next }
      /^COPY / {
        tbl=$2; gsub(/"/, "", tbl);
        name=tbl; sub(/^.*\./, "", name);
        if (db == "ocenka_market" && (name in ex)) { in_drop=1; next }
      }
      { print }
    ' | gzip -c > "$WORK_DIR/postgres/pg_dumpall.sql.gz"
fi
[ -s "$WORK_DIR/postgres/pg_dumpall.sql.gz" ] || die "PostgreSQL dump is empty"
gzip -t "$WORK_DIR/postgres/pg_dumpall.sql.gz" || die "PostgreSQL dump gzip check failed"
if [ "$MODE" = "full" ]; then
  PG_DB_COUNT="$(gzip -dc "$WORK_DIR/postgres/pg_dumpall.sql.gz" | grep -c '^CREATE DATABASE' || true)"
  PG_ROLE_COUNT="$(gzip -dc "$WORK_DIR/postgres/pg_dumpall.sql.gz" | grep -c '^CREATE ROLE' || true)"
  [ "$PG_DB_COUNT" -ge 6 ] || die "unexpected PostgreSQL database count in full dump: $PG_DB_COUNT"
  [ "$PG_ROLE_COUNT" -ge 1 ] || die "no roles found in full PostgreSQL dump"
  log "PostgreSQL full ok: ${PG_DB_COUNT} databases, ${PG_ROLE_COUNT} roles, $(stat -c %s "$WORK_DIR/postgres/pg_dumpall.sql.gz") bytes gz"
else
  # Core dump: bulk ADS COPY blocks must be absent (sanity check).
  if gzip -dc "$WORK_DIR/postgres/pg_dumpall.sql.gz" | grep -qE '^COPY public\.ads_(versions|listings|price_history|version_extras|actual_checks|api_requests) '; then
    die "core dump still contains excluded ADS bulk COPY block"
  fi
  PG_DB_COUNT="$(gzip -dc "$WORK_DIR/postgres/pg_dumpall.sql.gz" | grep -c '^CREATE DATABASE' || true)"
  PG_ROLE_COUNT="$(gzip -dc "$WORK_DIR/postgres/pg_dumpall.sql.gz" | grep -c '^CREATE ROLE' || true)"
  PG_CONNECT_COUNT="$(gzip -dc "$WORK_DIR/postgres/pg_dumpall.sql.gz" | grep -c '^\\connect ocenka_' || true)"
  [ "$PG_DB_COUNT" -ge 6 ] || die "unexpected PostgreSQL database count in core dump: $PG_DB_COUNT"
  [ "$PG_CONNECT_COUNT" -ge 6 ] || die "core dump lost \\connect database sections: $PG_CONNECT_COUNT"
  log "PostgreSQL core ok: ${PG_DB_COUNT} databases, ${PG_ROLE_COUNT} roles, ${PG_CONNECT_COUNT} \\connect sections, bulk ADS data excluded (${EXCLUDED_ADS_TABLES}), $(stat -c %s "$WORK_DIR/postgres/pg_dumpall.sql.gz") bytes gz"
fi

## ---------------------------------------------------------------------------
## 2. ClickHouse: schema and table list only (data is a projection)
## ---------------------------------------------------------------------------

log "ClickHouse: schema only (database ${CLICKHOUSE_DB}; data is a projection, not backed up)"
install -d -m 0700 "$WORK_DIR/clickhouse"
ch_query "SELECT name, engine, total_rows, total_bytes FROM system.tables WHERE database = currentDatabase() AND engine NOT LIKE '%View' ORDER BY name" \
  > "$WORK_DIR/clickhouse/tables.tsv"
mapfile -t CH_TABLES < <(awk -F'\t' '{print $1}' "$WORK_DIR/clickhouse/tables.tsv")
[ "${#CH_TABLES[@]}" -gt 0 ] || die "no ClickHouse tables found in ${CLICKHOUSE_DB}"
{
  echo "-- Ocenka ClickHouse schema backup (data intentionally not backed up)"
  echo "-- Database: ${CLICKHOUSE_DB}"
  echo "-- Timestamp: ${TS} UTC"
  echo "-- Data is a projection: rebuild from PostgreSQL/ADS replay; see SERVER_BACKUP.md."
  echo
  for table in "${CH_TABLES[@]}"; do
    [[ "$table" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || die "unexpected ClickHouse table name: $table"
    echo "-- Table: ${table}"
    ch_query "SHOW CREATE TABLE \`${CLICKHOUSE_DB}\`.\`${table}\` FORMAT TSVRaw"
    echo ";"
    echo
  done
} > "$WORK_DIR/clickhouse/schema.sql"
[ -s "$WORK_DIR/clickhouse/schema.sql" ] || die "ClickHouse schema dump is empty"
log "ClickHouse ok: $(wc -l < "$WORK_DIR/clickhouse/tables.tsv") tables, schema $(stat -c %s "$WORK_DIR/clickhouse/schema.sql") bytes, data excluded"

## ---------------------------------------------------------------------------
## 3. MinIO
## ---------------------------------------------------------------------------

log "MinIO: archive data directory"
install -d -m 0700 "$WORK_DIR/minio"
(
  cd "$REPO_DIR"
  docker compose exec -T minio sh -c 'tar -C "${MINIO_DATA_DIR:-/bitnami/minio/data}" -czf - .' < /dev/null
) > "$WORK_DIR/minio/minio-data.tar.gz"
[ -s "$WORK_DIR/minio/minio-data.tar.gz" ] || die "MinIO archive is empty"
gzip -t "$WORK_DIR/minio/minio-data.tar.gz" || die "MinIO archive gzip check failed"
MINIO_ENTRIES="$(tar -tzf "$WORK_DIR/minio/minio-data.tar.gz" | wc -l | tr -d ' ')"
[ "$MINIO_ENTRIES" -gt 0 ] || die "MinIO archive contains no entries"
log "MinIO ok: ${MINIO_ENTRIES} tar entries, $(stat -c %s "$WORK_DIR/minio/minio-data.tar.gz") bytes gz"

## ---------------------------------------------------------------------------
## 4. Secrets and runtime configuration
## ---------------------------------------------------------------------------

log "Secrets and configs"
install -d -m 0700 "$WORK_DIR/secrets" "$WORK_DIR/configs"
install -m 0600 -o root -g root "$ENV_FILE" "$WORK_DIR/secrets/env"
install -m 0600 -o root -g root "$DEX_CONFIG" "$WORK_DIR/secrets/dex-config.generated.yaml"
[ -s "$WORK_DIR/secrets/env" ] && [ -s "$WORK_DIR/secrets/dex-config.generated.yaml" ] || die "secret copy is empty"

copy_cfg() {
  local src="$1" rel="$2"
  if [ ! -f "$src" ]; then
    log "WARN config not found: $src"
    return 0
  fi
  install -d -m 0700 "$(dirname "$WORK_DIR/configs/$rel")"
  install -m 0600 -o root -g root "$src" "$WORK_DIR/configs/$rel"
  CONFIG_COUNT=$((CONFIG_COUNT + 1))
}
copy_cfg "$REPO_DIR/compose.yaml" "compose.yaml"
copy_cfg "$REPO_DIR/.env.example" "env.example"
copy_cfg "/etc/caddy/Caddyfile" "caddy/Caddyfile"
# Caddy веб-приложения (Docker): HTTP :8080 + HTTPS :8443 (tls internal).
# Системный Caddy для Netdata (:19998/:19997) лежит в caddy/Caddyfile выше.
copy_cfg "$REPO_DIR/infrastructure/caddy/Caddyfile" "caddy/ocenka-web.Caddyfile"
copy_cfg "/etc/netdata/netdata.conf" "netdata/netdata.conf"
copy_cfg "/etc/netdata/health_alarm_notify.conf" "netdata/health_alarm_notify.conf"
for f in /etc/netdata/health.d/*.conf; do [ -f "$f" ] && copy_cfg "$f" "netdata/health.d/$(basename "$f")"; done
for f in /etc/netdata/go.d/*.conf /etc/netdata/go.d/sd/*.conf; do [ -f "$f" ] && copy_cfg "$f" "netdata/go.d/${f#/etc/netdata/go.d/}"; done
copy_cfg "/etc/systemd/journald.conf.d/ocenka.conf" "systemd/journald.conf.d/ocenka.conf"
for f in /etc/systemd/system/ocenka-*.service /etc/systemd/system/ocenka-*.timer; do [ -f "$f" ] && copy_cfg "$f" "systemd/$(basename "$f")"; done
for f in "$REPO_DIR"/scripts/server/*; do [ -f "$f" ] && copy_cfg "$f" "scripts-server/$(basename "$f")"; done
log "Configs copied: ${CONFIG_COUNT} files"

## ---------------------------------------------------------------------------
## 5. Manifest, checksums, publish
## ---------------------------------------------------------------------------

GIT_COMMIT="$(git -c safe.directory="$REPO_DIR" -C "$REPO_DIR" rev-parse HEAD 2>/dev/null || echo unknown)"
{
  echo "ocenka_backup_timestamp_utc=${TS}"
  echo "created_at_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "hostname=$(hostname)"
  echo "repo_dir=${REPO_DIR}"
  echo "git_commit=${GIT_COMMIT}"
  echo "backup_mode=${MODE}"
  echo "postgres_mode=$([ "$MODE" = "full" ] && echo full || echo core-filtered)"
  echo "postgres_databases=${PG_DB_COUNT:-unknown}"
  echo "postgres_roles=${PG_ROLE_COUNT:-unknown}"
  if [ "$MODE" = "core" ]; then
    echo "postgres_excluded_ads_data=${EXCLUDED_ADS_TABLES}"
    echo "postgres_bulk_ads_note=bulk ADS table data excluded from core; schemas and ADS metadata kept; full weekly dump covers all data"
  else
    echo "postgres_excluded_ads_data="
  fi
  echo "clickhouse_database=${CLICKHOUSE_DB}"
  echo "clickhouse_mode=schema-only"
  echo "clickhouse_data_note=ClickHouse data is a projection (rebuilt from PG/ADS); only schema/tables list backed up"
  echo "clickhouse_tables=${CH_TABLES[*]}"
  echo "minio_entries=${MINIO_ENTRIES}"
  echo "configs_count=${CONFIG_COUNT}"
  echo "retention_daily=${KEEP_DAILY}"
  echo "retention_weekly_full=${KEEP_WEEKLY}"
  echo "warning=secrets/ and configs/ contain credentials/hashes; root-only 0600; keep off-host encrypted"
} > "$WORK_DIR/MANIFEST.txt"

(
  cd "$WORK_DIR"
  find . -type f ! -name 'SHA256SUMS' -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS
)
[ -s "$WORK_DIR/SHA256SUMS" ] || die "SHA256SUMS is empty"

mv -- "$WORK_DIR" "$FINAL_DIR"
log "Published: $FINAL_DIR ($(du -sh "$FINAL_DIR" | awk '{print $1}'))"

## ---------------------------------------------------------------------------
## 6. Retention
## ---------------------------------------------------------------------------

prune_target() {
  local base="$1" keep="$2" label="$3" name i
  local -a items=()
  mapfile -t items < <(find "$base" -mindepth 1 -maxdepth 1 -type d -name '[0-9]*T*Z' -printf '%f\n' 2>/dev/null | sort -r)
  for ((i = keep; i < ${#items[@]}; i++)); do
    name="${items[$i]}"
    [[ "$name" =~ ^[0-9]{8}T[0-9]{6}Z$ ]] || continue
    [ "$name" = "$TS" ] && continue
    log "Prune ${label}: $name"
    rm -rf -- "$base/$name"
  done
}
if [ "$MODE" = "full" ]; then
  prune_target "$TARGET_ROOT" "$KEEP_WEEKLY" "weekly-full"
else
  prune_target "$TARGET_ROOT" "$KEEP_DAILY" "daily-core"
fi

## ---------------------------------------------------------------------------
## 7. State for heartbeat/alerts
## ---------------------------------------------------------------------------

now="$(date +%s)"
if [ "$MODE" = "full" ]; then
  FULL_LAST_SUCCESS_EPOCH="$now"; FULL_LAST_STATUS="success"; FULL_LAST_FINISHED_EPOCH="$now"; FULL_LAST_PATH="$FINAL_DIR"; FULL_LAST_ERROR=""
else
  CORE_LAST_SUCCESS_EPOCH="$now"; CORE_LAST_STATUS="success"; CORE_LAST_FINISHED_EPOCH="$now"; CORE_LAST_PATH="$FINAL_DIR"
fi
LAST_RUN_MODE="$MODE"; LAST_RUN_STATUS="success"; LAST_RUN_FINISHED_EPOCH="$now"; LAST_ERROR=""
STATE_WRITTEN=1
write_state

log "Backup complete: ${FINAL_DIR} ($(du -sh "$FINAL_DIR" | awk '{print $1}'))"
find "$FINAL_DIR" -type f -printf '%12s  %P\n' | sort -k2
if [ "$MODE" = "full" ]; then
  log "Weekly full retained: $(find "$TARGET_ROOT" -mindepth 1 -maxdepth 1 -type d -name '[0-9]*T*Z' | wc -l | tr -d ' ') / ${KEEP_WEEKLY}; daily core retained: $(find "$BACKUP_ROOT/daily" -mindepth 1 -maxdepth 1 -type d -name '[0-9]*T*Z' 2>/dev/null | wc -l | tr -d ' ') / ${KEEP_DAILY}"
else
  log "Daily core retained: $(find "$TARGET_ROOT" -mindepth 1 -maxdepth 1 -type d -name '[0-9]*T*Z' | wc -l | tr -d ' ') / ${KEEP_DAILY}; weekly full retained: $(find "$BACKUP_ROOT/weekly" -mindepth 1 -maxdepth 1 -type d -name '[0-9]*T*Z' 2>/dev/null | wc -l | tr -d ' ') / ${KEEP_WEEKLY}"
fi
