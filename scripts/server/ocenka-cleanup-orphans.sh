#!/usr/bin/env bash
# Ocenka — безопасная очистка осиротевших ads_listings (без версий и extras).
#
# Причина появления: до исправления UpsertChecks (checkfeed) проверка
# актуальности создавала listing-заглушку для неизвестного объявления;
# если версия не приходила, оставался listing без версий. Теперь проверка
# сохраняется с listing_id=NULL и listing не создаёт; скрипт — разовая/страховочная
# очистка уже накопленных записей.
#
# Безопасность:
#   - сначала экспорт всех удаляемых строк в CSV (root-only) + SHA256;
#   - удаляются только listings без ads_versions и без ads_version_extras;
#   - ads_actual_checks.listing_id имеет ON DELETE SET NULL — история проверок
#     сохраняется;
#   - всё в одной транзакции; при ошибке — rollback.
#
# Запуск: sudo ./scripts/server/ocenka-cleanup-orphans.sh [--dry-run]
set -euo pipefail
cd /opt/ocenka
set -a; . ./.env; set +a

DRY_RUN=0
[ "${1:-}" = "--dry-run" ] && DRY_RUN=1

PSQL=(docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -v ON_ERROR_STOP=1 -tA -F '|')
pg() { "${PSQL[@]}" -c "$1" </dev/null; }
ORPHAN_SQL="SELECT l.* FROM ads_listings l WHERE NOT EXISTS (SELECT 1 FROM ads_versions v WHERE v.source_id=l.source_id AND v.avitoid=l.avitoid) AND NOT EXISTS (SELECT 1 FROM ads_version_extras e WHERE e.source_id=l.source_id AND e.avitoid=l.avitoid) ORDER BY l.source_id, l.avitoid"

count="$(pg "SELECT count(*) FROM ads_listings l WHERE NOT EXISTS (SELECT 1 FROM ads_versions v WHERE v.source_id=l.source_id AND v.avitoid=l.avitoid) AND NOT EXISTS (SELECT 1 FROM ads_version_extras e WHERE e.source_id=l.source_id AND e.avitoid=l.avitoid);")"
count="${count:-0}"
echo "orphans_to_clean=$count"
[ "$count" -eq 0 ] && { echo "nothing to do"; exit 0; }

DIR=/mnt/ocenka-data/backups/ocenka/state/orphans
TS="$(date -u +%Y%m%dT%H%M%SZ)"
CSV="$DIR/orphans-$TS.csv"
mkdir -p "$DIR"
chmod 0700 "$DIR"
docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -c "COPY ($ORPHAN_SQL) TO STDOUT WITH CSV HEADER" </dev/null > "$CSV"
chmod 0600 "$CSV"
lines="$(wc -l < "$CSV")"
sha="$(sha256sum "$CSV" | awk '{print $1}')"
echo "exported=$CSV lines=$lines sha256=$sha"
[ "$lines" -eq $((count + 1)) ] || { echo "ERROR: exported lines $lines != $((count + 1))" >&2; exit 1; }
if [ "$DRY_RUN" -eq 1 ]; then echo "dry-run: export only, no delete"; exit 0; fi

pg "SET statement_timeout='6min'; BEGIN; CREATE TEMP TABLE tmp_orphans AS SELECT l.id FROM ads_listings l WHERE NOT EXISTS (SELECT 1 FROM ads_versions v WHERE v.source_id=l.source_id AND v.avitoid=l.avitoid) AND NOT EXISTS (SELECT 1 FROM ads_version_extras e WHERE e.source_id=l.source_id AND e.avitoid=l.avitoid); DELETE FROM ads_listings l USING tmp_orphans t WHERE l.id=t.id; COMMIT;" >/dev/null
left="$(pg "SELECT count(*) FROM ads_listings l WHERE NOT EXISTS (SELECT 1 FROM ads_versions v WHERE v.source_id=l.source_id AND v.avitoid=l.avitoid);")"
echo "deleted=$count remaining_orphans=$left"
[ "$left" -eq 0 ] || { echo "ERROR: orphans remain: $left" >&2; exit 1; }
echo "done"
