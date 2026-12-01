#!/usr/bin/env bash
# Полное резервное копирование платформы (Stage 2, §12).
#
# По умолчанию копирует ФАКТИЧЕСКИЕ данные:
#   - PostgreSQL: все шесть БД (pg_dump --clean --if-exists);
#   - ClickHouse: BACKUP DATABASE market на диск `backups` (данные, не только DDL);
#   - S3: mc mirror содержимого бакетов (raw/parquet/quarantine/документы/отчёты);
#   - конфигурацию (compose + Caddy/Dex/ClickHouse configs) и манифест.
#
# Использование:
#   bash scripts/backup.sh                     # полный бэкап (PG + ClickHouse + S3 + config)
#   bash scripts/backup.sh --fast              # PG + ClickHouse DDL + листинг S3 (быстро, неполно)
#   bash scripts/backup.sh --out backups/xxx   # свой каталог
#   bash scripts/backup.sh --skip-s3           # без копирования объектов S3
#
# RPO: момент создания бэкапа (расписание задаётся эксплуатацией; локально — вручную).
# Каталог backups/ лежит на том же диске: для защиты от потери сервера его нужно
# реплицировать во внешнее хранилище (см. docs/runbooks/BACKUP_RESTORE.md).
set -euo pipefail
export MSYS_NO_PATHCONV=1

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
set -a
# shellcheck disable=SC1091
source .env
set +a

FAST=0
SKIP_S3=0
OUT=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --fast) FAST=1; shift ;;
    --skip-s3) SKIP_S3=1; shift ;;
    --out) OUT="$2"; shift 2 ;;
    *) echo "неизвестный аргумент: $1" >&2; exit 2 ;;
  esac
done

TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT="${OUT:-backups/$TS}"
mkdir -p "$OUT/postgres" "$OUT/config" "$OUT/s3"
START=$(date +%s)

echo "== backup: $OUT (fast=$FAST, skip_s3=$SKIP_S3) =="

# --- 1. PostgreSQL ---------------------------------------------------------
DATABASES="ocenka_control ocenka_core ocenka_market ocenka_valuation ocenka_intelligence ocenka_report"
for db in $DATABASES; do
  echo "  postgres $db"
  docker compose exec -T postgres \
    pg_dump --clean --if-exists --no-owner --no-acl \
    -U "$POSTGRES_SUPERUSER" -d "$db" | gzip -9 >"$OUT/postgres/$db.sql.gz"
done

# --- 2. ClickHouse ---------------------------------------------------------
CH() {
  docker compose exec -T clickhouse clickhouse-client \
    --user "$CLICKHOUSE_MIGRATOR_USER" --password "$CLICKHOUSE_MIGRATOR_PASSWORD" "$@"
}
echo "  clickhouse: схема + счётчики"
CH --database market --query "SELECT name, create_table_query FROM system.tables WHERE database='market' FORMAT TSVRaw" >"$OUT/config/clickhouse-schema.tsv"
CH --database market --query "SELECT table, sum(rows), sum(bytes_on_disk) FROM system.parts WHERE database='market' AND active GROUP BY table ORDER BY table FORMAT TSV" >"$OUT/config/clickhouse-tables.tsv"

if [[ "$FAST" -eq 0 ]]; then
  BACKUP_NAME="ch-${TS}"
  echo "  clickhouse: BACKUP DATABASE market -> disk 'backups' ($BACKUP_NAME), это может занять минуты"
  CH --query "BACKUP DATABASE market TO Disk('backups', '${BACKUP_NAME}')" >"$OUT/clickhouse-backup.txt"
  echo "    $(cat "$OUT/clickhouse-backup.txt")"
  du -sh "backups/clickhouse/${BACKUP_NAME}" | awk '{print "    размер бэкапа ClickHouse: "$1}' | tee -a "$OUT/clickhouse-backup.txt"
  echo "$BACKUP_NAME" >"$OUT/clickhouse-backup-name.txt"
fi

# --- 3. S3 ----------------------------------------------------------------
if [[ "$SKIP_S3" -eq 0 ]]; then
  echo "  s3: объектные бакеты + слепок тома MinIO"
  # 1) Объектный уровень: небольшое и критичное (документы, отчёты, quarantine).
  #    Крупные raw/parquet копируются слепком тома (tar без сжатия: gzip 34 ГБ\n  #    занимает десятки минут и не даёт выигрыша, объекты уже сжаты). mc mirror на больших объектах
  #    упирается в память контейнера ("cannot allocate memory"), а слепок тома
  #    полный и проверяется восстановлением в чистый MinIO.
  mkdir -p "backups/s3/$TS"
  for bucket in "$S3_BUCKET_CORE" "$S3_BUCKET_REPORT" "${S3_BUCKET_INTELLIGENCE:-ocenka-intelligence}" "$S3_BUCKET_MARKET_QUARANTINE"; do
    if [[ "$FAST" -eq 1 ]]; then
      docker compose exec -T minio sh -c \
        "mc alias set local http://127.0.0.1:9000 '$S3_ACCESS_KEY' '$S3_SECRET_KEY' >/dev/null 2>&1; mc ls --recursive local/$bucket" \
        >"$OUT/s3/${bucket}.list" 2>/dev/null || true
      continue
    fi
    docker compose exec -T minio sh -c \
      "mc alias set local http://127.0.0.1:9000 '$S3_ACCESS_KEY' '$S3_SECRET_KEY' >/dev/null 2>&1; mc mirror --overwrite --quiet local/$bucket /backup/$TS/$bucket" \
      >/dev/null 2>>"$OUT/s3/${bucket}.err" || echo "    WARN: bucket $bucket скопирован частично"
    docker compose exec -T minio sh -c \
      "mc du --json local/$bucket 2>/dev/null | head -1" >"$OUT/s3/${bucket}.du.json" || true
    echo "    $bucket: $(cat "$OUT/s3/${bucket}.du.json" 2>/dev/null || echo '?')"
  done

  if [[ "$FAST" -eq 0 ]]; then
    # 2) Полный слепок тома MinIO (включает raw и parquet без пообъектного копирования).
    VOLUME="$(docker inspect ocenka-minio --format '{{range .Mounts}}{{if eq .Destination "/bitnami/minio/data"}}{{.Name}}{{end}}{{end}}')"
    echo "    слепок тома $VOLUME -> backups/s3/$TS/minio-data.tar"
    docker run --rm -v "${VOLUME}:/data:ro" -v "$PWD/backups/s3/$TS:/backup" alpine:3.20 \
      sh -c "tar cf /backup/minio-data.tar -C /data ." || echo "    WARN: слепок тома MinIO не создан"
    ls -lh "backups/s3/$TS/minio-data.tar" 2>/dev/null | awk '{print "    размер слепка: "$5}'
  fi
  fi
# --- 4. Конфигурация ------------------------------------------------------
echo "  config: compose, caddy, clickhouse, dex"
cp compose.yaml "$OUT/config/" 2>/dev/null || true
cp compose.production.yaml "$OUT/config/" 2>/dev/null || true
cp compose.monitoring.yaml "$OUT/config/" 2>/dev/null || true
cp infrastructure/caddy/Caddyfile "$OUT/config/Caddyfile.dev" 2>/dev/null || true
cp infrastructure/caddy/Caddyfile.production "$OUT/config/Caddyfile.production" 2>/dev/null || true
cp infrastructure/clickhouse/config/config.xml "$OUT/config/clickhouse-config.xml" 2>/dev/null || true
[[ -f infrastructure/identity/dex/config.generated.yaml ]] && \
  cp infrastructure/identity/dex/config.generated.yaml "$OUT/config/dex-config.yaml" 2>/dev/null || true
docker compose ps --format '{{.Service}} {{.Status}}' >"$OUT/config/services.txt" 2>/dev/null || true
git rev-parse HEAD >"$OUT/config/git-sha.txt" 2>/dev/null || echo unknown >"$OUT/config/git-sha.txt"

# --- 5. Контрольные суммы и манифест --------------------------------------
echo "  checksums"
( cd "$OUT" && find . -type f ! -name MANIFEST.txt ! -name CHECKSUMS.sha256 -print0 \
    | sort -z | xargs -0 sha256sum >CHECKSUMS.sha256 )
SIZE=$(du -sh "$OUT" | cut -f1)
DURATION=$(( $(date +%s) - START ))
cat >"$OUT/MANIFEST.txt" <<EOF
created_at_utc=$TS
git_sha=$(cat "$OUT/config/git-sha.txt")
databases=$DATABASES
clickhouse_backup=$(cat "$OUT/clickhouse-backup-name.txt" 2>/dev/null || echo "schema-only")
clickhouse_tables_file=config/clickhouse-tables.tsv
s3_buckets=${S3_BUCKET_MARKET_RAW},${S3_BUCKET_MARKET_PARQUET},${S3_BUCKET_MARKET_QUARANTINE},${S3_BUCKET_CORE},${S3_BUCKET_REPORT},${S3_BUCKET_INTELLIGENCE:-ocenka-intelligence}
s3_copied=$([[ "$SKIP_S3" -eq 1 ]] && echo no || echo yes)
s3_path=$TS
s3_volume_snapshot=backups/s3/$TS/minio-data.tar
fast_mode=$FAST
size=$SIZE
duration_seconds=$DURATION
rpo_note=момент создания бэкапа; для регулярного RPO нужно расписание и внешнее хранилище
restore_hint=bash scripts/restore-test.sh <этот каталог>
EOF

echo "== backup завершён за ${DURATION}s, размер $SIZE =="
echo "   манифест: $OUT/MANIFEST.txt"
