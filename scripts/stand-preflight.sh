#!/usr/bin/env bash
# Preflight для локальных испытаний (Stage 2, §15.1).
#
# Проверяет ресурсы хоста и контейнеров, состояние ClickHouse и объём уже
# загруженных данных, подбирает безопасный параллелизм и размеры партий, затем
# (по желанию) запускает соответствующий профиль.
#
# Профили (ТЗ §5.1):
#   smoke        10 000    — быстрая проверка работоспособности
#   integration  100 000   — регрессия
#   local        1 000 000 — полная локальная приёмка (по умолчанию)
#   scale160m    160 000 000 — только с --allow-large и явным подтверждением
#   scale1b      1 000 000 000 — только с --allow-large и подтверждением
#
# Примеры:
#   bash scripts/stand-preflight.sh                      # проверка профиля local
#   bash scripts/stand-preflight.sh --profile smoke
#   bash scripts/stand-preflight.sh --run                # проверка + прогон 1M
#   bash scripts/stand-preflight.sh --profile scale160m --allow-large --run
set -euo pipefail
export MSYS_NO_PATHCONV=1

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
set -a
# shellcheck disable=SC1091
source .env
set +a

PROFILE=local
RUN=0
ALLOW_LARGE=0
while [[ $# -gt 0 ]]; do
  case "$1" in
    --profile) PROFILE="$2"; shift 2 ;;
    --run) RUN=1; shift ;;
    --allow-large) ALLOW_LARGE=1; shift ;;
    *) echo "неизвестный аргумент: $1" >&2; exit 2 ;;
  esac
done

case "$PROFILE" in
  smoke)       SCALE=10000;     MIN_CORES=2;  MIN_RAM_GB=4;  MIN_DISK_GB=5 ;;
  integration) SCALE=100000;    MIN_CORES=2;  MIN_RAM_GB=4;  MIN_DISK_GB=6 ;;
  local)       SCALE=1000000;   MIN_CORES=4;  MIN_RAM_GB=8;  MIN_DISK_GB=10 ;;
  scale160m)   SCALE=160000000; MIN_CORES=16; MIN_RAM_GB=64; MIN_DISK_GB=1000 ;;
  scale1b)     SCALE=1000000000;MIN_CORES=32; MIN_RAM_GB=128;MIN_DISK_GB=2000 ;;
  *) echo "FAIL: неизвестный профиль $PROFILE" >&2; exit 2 ;;
esac

if [[ "$SCALE" -gt 1000000 && "$ALLOW_LARGE" -ne 1 ]]; then
  echo "FAIL: профиль $PROFILE (${SCALE} наблюдений) требует --allow-large и отдельного разрешения" >&2
  exit 3
fi

FAILED=0
fail() { echo "FAIL: $1"; FAILED=1; }
ok() { echo "ok:   $1"; }

# --- ресурсы хоста ---------------------------------------------------------
CORES=$(nproc 2>/dev/null || echo 0)
RAM_GB=$(awk '/MemTotal/ {printf "%d", $2/1024/1024}' /proc/meminfo 2>/dev/null || echo 0)
DATA_DIR="${STAND_DATA_DIR:-$ROOT}"
FREE_GB=$(df -BG --output=avail "$DATA_DIR" 2>/dev/null | tail -1 | tr -dc '0-9' || echo 0)
FREE_GB=${FREE_GB:-0}

echo "== профиль: $PROFILE (${SCALE} наблюдений) =="
echo "== хост: ${CORES} ядер, ${RAM_GB} ГиБ RAM, ${FREE_GB} ГиБ свободно ($DATA_DIR) =="
[[ "$CORES" -ge "$MIN_CORES" ]] && ok "ядер ≥ ${MIN_CORES}" || fail "ядер ${CORES} < ${MIN_CORES} для профиля $PROFILE"
[[ "$RAM_GB" -ge "$MIN_RAM_GB" ]] && ok "RAM ≥ ${MIN_RAM_GB} ГиБ" || fail "RAM ${RAM_GB} ГиБ < ${MIN_RAM_GB}"
[[ "$FREE_GB" -ge "$MIN_DISK_GB" ]] && ok "диска ≥ ${MIN_DISK_GB} ГиБ" || fail "диска ${FREE_GB} ГиБ < ${MIN_DISK_GB}"

# --- лимиты контейнера ClickHouse -----------------------------------------
CH_LIMIT=$(docker inspect ocenka-clickhouse --format '{{.HostConfig.Memory}}' 2>/dev/null || echo 0)
CH_LIMIT_GB=$(( ${CH_LIMIT:-0} / 1024 / 1024 / 1024 ))
if [[ "$CH_LIMIT_GB" -gt 0 ]]; then
  ok "лимит памяти ClickHouse: ${CH_LIMIT_GB} ГиБ"
  [[ "$CH_LIMIT_GB" -ge 4 ]] || fail "контейнеру ClickHouse нужно ≥ 4 ГиБ"
else
  ok "лимит памяти ClickHouse не задан (используется весь хост)"
fi

# --- конфигурация ----------------------------------------------------------
for var in CLICKHOUSE_MIGRATOR_PASSWORD S3_ACCESS_KEY S3_SECRET_KEY RABBITMQ_PASSWORD OIDC_DEV_USER_PASSWORD INTERNAL_SERVICE_TOKEN; do
  if [[ -z "${!var:-}" || "${!var}" == "change-me" ]]; then fail "переменная ${var} не задана"; else ok "${var} задан"; fi
done

# --- сервисы ---------------------------------------------------------------
if ! docker compose ps --format '{{.Service}} {{.Status}}' >/dev/null 2>&1; then
  fail "docker compose недоступен"
else
  unhealthy=$(docker compose ps --format '{{.Service}} {{.Status}}' | grep -v 'healthy\|Up' || true)
  [[ -z "$unhealthy" ]] && ok "все контейнеры подняты" || fail "не все контейнеры здоровы: ${unhealthy//$'\n'/; }"
fi

CH() {
  docker compose exec -T clickhouse clickhouse-client \
    --user "$CLICKHOUSE_MIGRATOR_USER" --password "$CLICKHOUSE_MIGRATOR_PASSWORD" \
    --database market --query "$1" 2>/dev/null | tr -d '\r'
}
VERSION=$(CH "SELECT version()" || true)
[[ -n "$VERSION" ]] && ok "ClickHouse доступен ($VERSION)" || fail "ClickHouse недоступен"

APPLIED=$(CH "SELECT count() FROM market.schema_migrations" || echo 0)
[[ "${APPLIED:-0}" -ge 11 ]] && ok "миграции ClickHouse применены ($APPLIED)" || fail "миграций $APPLIED < 11"

# --- объём данных ----------------------------------------------------------
CURRENT_ROWS=$(CH "SELECT toInt64(count()) FROM market.listings_history" || echo 0)
echo "== данных в истории: ${CURRENT_ROWS} наблюдений =="
if [[ "$CURRENT_ROWS" -gt $(( SCALE * 3 )) ]]; then
  echo "WARN: в истории уже ${CURRENT_ROWS} строк — ожидаемые счётчики профиля будут смешаны с остатками."
  echo "      Для чистого прогона сначала: bash scripts/market-cleanup-synthetic.sh (dry-run), затем --apply."
fi

# --- безопасный параллелизм ------------------------------------------------
if [[ "$CORES" -lt 6 ]]; then
  WORKERS=1
elif [[ "$CORES" -lt 12 ]]; then
  WORKERS=2
else
  WORKERS=4
fi
BATCH_ROWS=$(( SCALE / 20 ))
[[ "$BATCH_ROWS" -gt 100000 ]] && BATCH_ROWS=100000
[[ "$BATCH_ROWS" -lt 5000 ]] && BATCH_ROWS=5000
CHUNK_MB=$(( 64 ))
[[ "$RAM_GB" -lt 12 ]] && CHUNK_MB=32

echo "== рекомендуемые параметры =="
echo "   MARKET_IMPORT_WORKERS=$WORKERS (ядер $CORES)"
echo "   MARKET_CH_INSERT_BATCH_ROWS=$BATCH_ROWS"
echo "   MARKET_CHUNK_TARGET_BYTES=$(( CHUNK_MB * 1024 * 1024 ))"
echo "   партий в профиле: ~$(( (SCALE + BATCH_ROWS - 1) / BATCH_ROWS ))"

# --- ожидания --------------------------------------------------------------
RATE=$(( WORKERS * 5000 ))
SECONDS_EST=$(( SCALE / RATE ))
DISK_EST_MB=$(( SCALE / 1000000 * 160 ))
echo "== оценка профиля =="
echo "   скорость (по замерам ~8–15 тыс/с на dev): ~${RATE}/с → ~$(( SECONDS_EST / 60 )) мин"
echo "   данные ClickHouse: ~${DISK_EST_MB} МиБ; raw CSV + Parquet: ~$(( DISK_EST_MB * 2 )) МиБ"

if [[ "$FAILED" -ne 0 ]]; then
  echo
  echo "== ОСТАНОВ: профиль $PROFILE на этом хосте не пройдёт предполётную проверку =="
  echo "   уменьшите профиль (--profile smoke|integration) или освободите ресурсы"
  exit 1
fi

echo
echo "== предполётная проверка пройдена =="
if [[ "$RUN" -eq 1 ]]; then
  echo "== запуск профиля $PROFILE (${SCALE}) =="
  exec bash scripts/market-scale-test.sh --scale "$SCALE" --seed 42 --iterations 50 \
    --report "docs/performance/market-scale-${SCALE}.json"
fi
echo "запуск: bash scripts/stand-preflight.sh --profile $PROFILE --run"
