#!/usr/bin/env bash
# Ocenka server backup.
#
# Backs up:
#   - PostgreSQL: full pg_dumpall (roles + all application databases), gzip;
#   - ClickHouse: all tables of the market database except ingest_staging,
#     Native format (gzip) + SHOW CREATE TABLE schema;
#   - MinIO: tar.gz of the MinIO data directory from inside the container;
#   - secrets: .env and Dex config.generated.yaml (root-only, 0600).
#
# Storage: /opt/backups/ocenka/{daily,weekly}/<UTC timestamp>/
# Rotation: 7 daily backups, 4 weekly copies (weekly copy is made on Sunday runs).
#
# Must run as root (Docker volumes, /opt/backups and .env are root-only).
# Intended invocation: /opt/ocenka/scripts/server/backup.sh
# (systemd unit: ocenka-backup.service / ocenka-backup.timer).
#
# Never enable `set -x`: the script handles ClickHouse credentials from .env.
# No password is written to argv or to the output.

set -euo pipefail
umask 077

BACKUP_ROOT="${OCENKA_BACKUP_ROOT:-/opt/backups/ocenka}"
KEEP_DAILY="${OCENKA_BACKUP_KEEP_DAILY:-7}"
KEEP_WEEKLY="${OCENKA_BACKUP_KEEP_WEEKLY:-4}"
TS="${OCENKA_BACKUP_TS:-$(date -u +%Y%m%dT%H%M%SZ)}"

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="${OCENKA_REPO_DIR:-$(cd -- "$SCRIPT_DIR/../.." && pwd)}"
# If the script is copied outside the repository, fall back to the server checkout.
if [ ! -f "$REPO_DIR/compose.yaml" ] && [ -f /opt/ocenka/compose.yaml ]; then
  REPO_DIR="/opt/ocenka"
fi
ENV_FILE="$REPO_DIR/.env"
DEX_CONFIG="$REPO_DIR/infrastructure/identity/dex/config.generated.yaml"

DAILY_DIR="$BACKUP_ROOT/daily"
WEEKLY_DIR="$BACKUP_ROOT/weekly"
FINAL_DIR="$DAILY_DIR/$TS"
WORK_DIR="$DAILY_DIR/.tmp-$TS"

log() {
  printf '[%s] %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"
}

die() {
  log "ERROR: $*" >&2
  exit 1
}

cleanup() {
  local rc=$?
  if [ "$rc" -ne 0 ]; then
    log "Backup FAILED (exit code $rc); removing partial work directory: $WORK_DIR" >&2
    rm -rf -- "$WORK_DIR" 2>/dev/null || true
  fi
}
trap cleanup EXIT

## ---------------------------------------------------------------------------
## Preconditions and input validation
## ---------------------------------------------------------------------------

[ "$(id -u)" -eq 0 ] || die "must run as root (use sudo)"

for bin in docker gzip tar flock sha256sum find sort cp mv rm install stat awk grep date; do
  command -v "$bin" >/dev/null 2>&1 || die "required command not found: $bin"
done

[[ "$TS" =~ ^[0-9]{8}T[0-9]{6}Z$ ]] || die "invalid timestamp '$TS' (expected YYYYMMDDTHHMMSSZ)"
[[ "$BACKUP_ROOT" == /* && "$BACKUP_ROOT" != "/" ]] || die "invalid backup root '$BACKUP_ROOT'"
[[ "$KEEP_DAILY" =~ ^[0-9]+$ ]] || die "invalid OCENKA_BACKUP_KEEP_DAILY"
[[ "$KEEP_WEEKLY" =~ ^[0-9]+$ ]] || die "invalid OCENKA_BACKUP_KEEP_WEEKLY"

[ -d "$REPO_DIR" ] || die "repository directory not found: $REPO_DIR"
[ -f "$REPO_DIR/compose.yaml" ] || die "compose.yaml not found in $REPO_DIR"
[ -f "$ENV_FILE" ] || die ".env not found: $ENV_FILE"
[ -f "$DEX_CONFIG" ] || die "Dex config not found: $DEX_CONFIG"
[ -e "$FINAL_DIR" ] && die "backup directory already exists: $FINAL_DIR"

# Read only the required values from .env; do not source the whole file and do
# not print values that may be secret.
read_env() {
  local key="$1" line val
  line="$(grep -E "^${key}=" "$ENV_FILE" | tail -n 1 || true)"
  [ -n "$line" ] || die "missing ${key} in ${ENV_FILE}"
  val="${line#*=}"
  val="${val%$'\r'}"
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
## Directories and lock
## ---------------------------------------------------------------------------

install -d -o root -g root -m 0700 /opt/backups "$BACKUP_ROOT" "$DAILY_DIR" "$WEEKLY_DIR"
chown root:root /opt/backups "$BACKUP_ROOT" "$DAILY_DIR" "$WEEKLY_DIR"
chmod 0700 /opt/backups "$BACKUP_ROOT" "$DAILY_DIR" "$WEEKLY_DIR"

exec 9>"$BACKUP_ROOT/.backup.lock"
flock -n 9 || die "another backup is already running (lock $BACKUP_ROOT/.backup.lock)"

# A crashed previous run may leave a .tmp-* directory; it is never a valid backup.
find "$DAILY_DIR" -mindepth 1 -maxdepth 1 -type d -name '.tmp-*' -mtime +1 -exec rm -rf -- {} + 2>/dev/null || true

install -d -o root -g root -m 0700 "$WORK_DIR"
log "Starting backup ${TS} (root=${BACKUP_ROOT}, repo=${REPO_DIR})"

# ClickHouse jobs are executed inside the container; docker compose copies these
# variables from its environment into the container (-e NAME without value), so
# the password never appears in host argv or in logs.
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
## 1. PostgreSQL: roles, globals and all databases (pg_dumpall)
## ---------------------------------------------------------------------------

log "PostgreSQL: pg_dumpall"
install -d -m 0700 "$WORK_DIR/postgres"
(
  cd "$REPO_DIR"
  docker compose exec -T postgres pg_dumpall -U "$POSTGRES_SUPERUSER" < /dev/null
) | gzip -c > "$WORK_DIR/postgres/pg_dumpall.sql.gz"
[ -s "$WORK_DIR/postgres/pg_dumpall.sql.gz" ] || die "PostgreSQL dump is empty"
gzip -t "$WORK_DIR/postgres/pg_dumpall.sql.gz" || die "PostgreSQL dump gzip check failed"
PG_DB_COUNT="$(gzip -dc "$WORK_DIR/postgres/pg_dumpall.sql.gz" | grep -c '^CREATE DATABASE' || true)"
PG_ROLE_COUNT="$(gzip -dc "$WORK_DIR/postgres/pg_dumpall.sql.gz" | grep -c '^CREATE ROLE' || true)"
[ "$PG_DB_COUNT" -ge 6 ] || die "unexpected PostgreSQL database count in dump: $PG_DB_COUNT"
[ "$PG_ROLE_COUNT" -ge 1 ] || die "no roles found in PostgreSQL dump"
log "PostgreSQL ok: ${PG_DB_COUNT} databases, ${PG_ROLE_COUNT} roles, $(stat -c %s "$WORK_DIR/postgres/pg_dumpall.sql.gz") bytes gz"

## ---------------------------------------------------------------------------
## 2. ClickHouse: market tables (Native) + schema
## ---------------------------------------------------------------------------

log "ClickHouse: definitions and Native data for database ${CLICKHOUSE_DB}"
install -d -m 0700 "$WORK_DIR/clickhouse"

ch_query "SELECT name, engine, total_rows, total_bytes FROM system.tables WHERE database = currentDatabase() AND engine NOT LIKE '%View' ORDER BY name" \
  > "$WORK_DIR/clickhouse/tables.tsv"

mapfile -t CH_TABLES < <(
  awk -F'\t' '$1 != "ingest_staging" {print $1}' "$WORK_DIR/clickhouse/tables.tsv"
)
[ "${#CH_TABLES[@]}" -gt 0 ] || die "no ClickHouse tables found in ${CLICKHOUSE_DB}"

{
  echo "-- Ocenka ClickHouse schema backup"
  echo "-- Database: ${CLICKHOUSE_DB}"
  echo "-- Timestamp: ${TS} UTC"
  echo "-- ingest_staging is intentionally excluded (temporary staging buffer)."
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

: > "$WORK_DIR/clickhouse/row-counts.tsv"
for table in "${CH_TABLES[@]}"; do
  rows="$(ch_query "SELECT count() FROM \`${CLICKHOUSE_DB}\`.\`${table}\`")"
  [[ "$rows" =~ ^[0-9]+$ ]] || die "unexpected row count for ${table}: ${rows}"
  ch_query "SELECT * FROM \`${CLICKHOUSE_DB}\`.\`${table}\` FORMAT Native" \
    | gzip -c > "$WORK_DIR/clickhouse/${table}.native.gz"
  gzip -t "$WORK_DIR/clickhouse/${table}.native.gz" || die "ClickHouse native gzip check failed: ${table}"
  [ -s "$WORK_DIR/clickhouse/${table}.native.gz" ] || die "ClickHouse native backup is empty: ${table}"
  printf '%s\t%s\t%s\n' "$table" "$rows" "$(stat -c %s "$WORK_DIR/clickhouse/${table}.native.gz")" >> "$WORK_DIR/clickhouse/row-counts.tsv"
  log "ClickHouse table ${table}: rows=${rows}, gz=$(stat -c %s "$WORK_DIR/clickhouse/${table}.native.gz") bytes"
done
if awk -F'\t' '$1 == "ingest_staging" {found=1} END {exit !found}' "$WORK_DIR/clickhouse/tables.tsv"; then
  log "ClickHouse: ingest_staging excluded as temporary"
fi

## ---------------------------------------------------------------------------
## 3. MinIO: data directory archive from inside the container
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
## 4. Secrets and generated configuration (restricted copies)
## ---------------------------------------------------------------------------

log "Secrets: .env and Dex generated config"
install -d -m 0700 "$WORK_DIR/secrets"
install -m 0600 -o root -g root "$ENV_FILE" "$WORK_DIR/secrets/env"
install -m 0600 -o root -g root "$DEX_CONFIG" "$WORK_DIR/secrets/dex-config.generated.yaml"
[ -s "$WORK_DIR/secrets/env" ] && [ -s "$WORK_DIR/secrets/dex-config.generated.yaml" ] || die "secret copy is empty"

## ---------------------------------------------------------------------------
## 5. Manifest and checksums
## ---------------------------------------------------------------------------

GIT_COMMIT="$(git -c safe.directory="$REPO_DIR" -C "$REPO_DIR" rev-parse HEAD 2>/dev/null || echo unknown)"
DOW="$(date -u -d "${TS:0:8}" +%u)"
WEEKLY_PLANNED="no"
[ "$DOW" = "7" ] && WEEKLY_PLANNED="yes"

{
  echo "ocenka_backup_timestamp_utc=${TS}"
  echo "created_at_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "hostname=$(hostname)"
  echo "repo_dir=${REPO_DIR}"
  echo "git_commit=${GIT_COMMIT}"
  echo "postgres_databases=${PG_DB_COUNT}"
  echo "postgres_roles=${PG_ROLE_COUNT}"
  echo "clickhouse_database=${CLICKHOUSE_DB}"
  echo "clickhouse_tables=${CH_TABLES[*]}"
  echo "clickhouse_excluded=ingest_staging"
  echo "minio_entries=${MINIO_ENTRIES}"
  echo "retention_daily=${KEEP_DAILY}"
  echo "retention_weekly=${KEEP_WEEKLY}"
  echo "weekly_copy_planned=${WEEKLY_PLANNED}"
  echo "warning=secrets/ contains credentials; pg_dumpall contains role password hashes; keep backups root-only (0600) and off-host encrypted"
} > "$WORK_DIR/MANIFEST.txt"

(
  cd "$WORK_DIR"
  find . -type f ! -name 'SHA256SUMS' -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS
)
[ -s "$WORK_DIR/SHA256SUMS" ] || die "SHA256SUMS is empty"

# Publish atomically within the daily directory.
mv -- "$WORK_DIR" "$FINAL_DIR"
log "Daily backup published: $FINAL_DIR"

## ---------------------------------------------------------------------------
## 6. Weekly copy (Sunday runs) and retention
## ---------------------------------------------------------------------------

if [ "$WEEKLY_PLANNED" = "yes" ]; then
  rm -rf -- "$WEEKLY_DIR/$TS"
  cp -a -- "$FINAL_DIR" "$WEEKLY_DIR/$TS"
  log "Weekly copy created: $WEEKLY_DIR/$TS"
fi

prune_backups() {
  local base="$1" keep="$2" label="$3" name i
  local -a items=()
  mapfile -t items < <(
    find "$base" -mindepth 1 -maxdepth 1 -type d -name '[0-9]*T*Z' -printf '%f\n' | sort -r
  )
  for ((i = keep; i < ${#items[@]}; i++)); do
    name="${items[$i]}"
    [[ "$name" =~ ^[0-9]{8}T[0-9]{6}Z$ ]] || continue
    [ "$name" = "$TS" ] && continue
    log "Prune ${label}: $name"
    rm -rf -- "$base/$name"
  done
}

prune_backups "$DAILY_DIR" "$KEEP_DAILY" "daily"
prune_backups "$WEEKLY_DIR" "$KEEP_WEEKLY" "weekly"

## ---------------------------------------------------------------------------
## 7. Final report
## ---------------------------------------------------------------------------

log "Backup complete: ${FINAL_DIR} ($(du -sh "$FINAL_DIR" | awk '{print $1}'))"
find "$FINAL_DIR" -type f -printf '%10s  %P\n' | sort -k2
log "Daily retained: $(find "$DAILY_DIR" -mindepth 1 -maxdepth 1 -type d -name '[0-9]*T*Z' | wc -l | tr -d ' ') / ${KEEP_DAILY}; weekly retained: $(find "$WEEKLY_DIR" -mindepth 1 -maxdepth 1 -type d -name '[0-9]*T*Z' | wc -l | tr -d ' ') / ${KEEP_WEEKLY}"
