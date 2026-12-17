#!/usr/bin/env bash
# Ocenka — автоматическая финализация полной выгрузки ADS (после 16/16 задач).
#
# Запускается systemd-таймером раз в 5 минут (ocenka-backfill-finalize.timer)
# и безопасен для повторных запусков:
#   1) пока план не завершён (есть pending/running/failed) — тихо выходит 0;
#   2) когда все 16 задач done, но ocenka-backfill-verify.sh ещё не COMPLETE
#      (идёт полная пересборка витрин) — пишет «waiting» и выходит 0;
#   3) когда verify COMPLETE — финализирует:
#        - возвращает скоростной режим: ADS_INCREMENTAL_INTERVAL_MINUTES=5;
#        - добавляет 22 (транспорт) в ADS_CATEGORIES для инкремента;
#        - пересоздаёт market, ждёт healthy;
#        - ждёт завершения нового incremental-задания (created_at >= запуска);
#        - повторно проверяет verify и снимает data quality;
#        - запускает core-бэкап (ocenka-backup.service);
#        - пишет state/finalize/finalize.env + логи.
#   При сбое шага выходит 1 — таймер повторит; уже применённые шаги (env,
#   market) идемпотентно пропускаются. Таймер после успеха остаётся активным
#   и просто мгновенно выходит по FINALIZE_STATUS=success.
#
# Ручной запуск (от root):  ./scripts/server/ocenka-backfill-finalize.sh
# Только посмотреть план:   ./scripts/server/ocenka-backfill-finalize.sh --dry-run
#
# Скоростной режим включается вручную (runbook); сюда же вынесено только его
# возвращение. Полный бэкап/off-host остаются на штатных таймерах (weekly/off-host).
set -uo pipefail
umask 077

MODE="run"
[ "${1:-}" = "--dry-run" ] && MODE="dry-run"

REPO="/opt/ocenka"
STATE_DIR="/mnt/ocenka-data/backups/ocenka/state"
FINAL_DIR="$STATE_DIR/finalize"
ENV_FILE="$REPO/.env"
LOCK="/run/ocenka-backfill-finalize.lock"
STATE_FILE="$FINAL_DIR/finalize.env"
LOG_FILE="$FINAL_DIR/finalize.log"

cd "$REPO" || exit 2
mkdir -p "$FINAL_DIR"

if [ "$MODE" = "run" ]; then
  if [ "$(id -u)" -ne 0 ]; then
    echo "ocenka-backfill-finalize: запускайте от root (sudo) или с --dry-run" >&2
    exit 2
  fi
  exec 9>"$LOCK"
  if ! flock -n 9; then
    echo "[$(date -u +%FT%TZ)] already running; skip"
    exit 0
  fi
fi

log() {
  local line="[$(date -u +%FT%TZ)] $*"
  echo "$line"
  [ "$MODE" = "run" ] && echo "$line" >>"$LOG_FILE"
}

# shellcheck disable=SC1090
if [ "$MODE" = "run" ]; then
  set -a; . "$ENV_FILE"; set +a
else
  # dry-run тоже читает .env, но ничего не пишет
  set -a; . "$ENV_FILE"; set +a
fi

psql_m() {
  docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -tA -F '|' -c "$1" </dev/null 2>/dev/null
}

plan="$(psql_m "select count(*)||'|'||count(*) filter (where status='done')||'|'||count(*) filter (where status in ('pending','running'))||'|'||count(*) filter (where status='failed') from ads_backfill_scans;")"
IFS='|' read -r total done active failed <<<"${plan:-0|0|0|0}"
if [ -z "${total:-}" ] || [ "$total" -eq 0 ] 2>/dev/null; then
  log "cannot read ads_backfill_scans plan (total=${total:-empty})"
  exit 1
fi

if [ "$done" -lt "$total" ] || [ "$active" -gt 0 ] || [ "$failed" -gt 0 ]; then
  if [ "$MODE" = "dry-run" ]; then
    echo "plan: total=$total done=$done active=$active failed=$failed — not complete; nothing to finalize"
  fi
  exit 0
fi

if [ "$MODE" = "run" ] && grep -q '^FINALIZE_STATUS=success$' "$STATE_FILE" 2>/dev/null; then
  exit 0
fi

verify_run() {
  local out="$1"
  "$REPO/scripts/server/ocenka-backfill-verify.sh" >"$out" 2>&1
  echo $?
}

VERIFY_LOG="$FINAL_DIR/verify.log"
vrc="$(verify_run "$VERIFY_LOG")"
if [ "$vrc" -ne 0 ]; then
  log "plan done ($done/$total), verify not COMPLETE yet (rc=$vrc) — waiting for aggregates/land/CH checks"
  if [ "$MODE" = "dry-run" ]; then
    tail -6 "$VERIFY_LOG" 2>/dev/null || true
  fi
  exit 0
fi
log "plan done ($done/$total), verify COMPLETE"

cur_int="$(grep -E '^ADS_INCREMENTAL_INTERVAL_MINUTES=' "$ENV_FILE" | tail -1 | cut -d= -f2- | tr -d '"')"
cur_cats="$(grep -E '^ADS_CATEGORIES=' "$ENV_FILE" | tail -1 | cut -d= -f2- | tr -d '"')"
cats_has_22=0
case ",$cur_cats," in *,22,*) cats_has_22=1 ;; esac
env_applied_line="$(grep -E '^ENV_APPLIED=' "$STATE_FILE" 2>/dev/null | tail -1 | cut -d= -f2- || true)"
env_ready=0
if [ "$cur_int" = "5" ] && [ "$cats_has_22" -eq 1 ]; then env_ready=1; fi

if [ "$MODE" = "dry-run" ]; then
  echo "DRY RUN: verify=COMPLETE; env_ready=$env_ready (incremental=${cur_int:-?}, categories=${cur_cats:-?})"
  if [ "$env_ready" -ne 1 ]; then
    echo "DRY RUN: would back up .env, set ADS_INCREMENTAL_INTERVAL_MINUTES=5 and add 22 to ADS_CATEGORIES, recreate market, wait healthy, wait incremental job, verify, data-quality, core backup"
  else
    echo "DRY RUN: env already finalized; would ensure market healthy, wait incremental, verify, data-quality, core backup"
  fi
  exit 0
fi

# --- 1. env + market (идемпотентно) ---------------------------------------
restart_market=0
if [ "$env_ready" -ne 1 ]; then
  if [ ! -f "$FINAL_DIR/env.before-finalize" ]; then
    cp -p "$ENV_FILE" "$FINAL_DIR/env.before-finalize" 2>/dev/null || cp "$ENV_FILE" "$FINAL_DIR/env.before-finalize"
    chmod 600 "$FINAL_DIR/env.before-finalize"
    log "saved .env backup: $FINAL_DIR/env.before-finalize"
  fi
  sed -i -E 's/^ADS_INCREMENTAL_INTERVAL_MINUTES=.*/ADS_INCREMENTAL_INTERVAL_MINUTES=5/' "$ENV_FILE"
  if [ "$cats_has_22" -ne 1 ]; then
    if grep -qE '^ADS_CATEGORIES="' "$ENV_FILE"; then
      sed -i -E 's/^ADS_CATEGORIES="(.*)"$/ADS_CATEGORIES="\1,22"/' "$ENV_FILE"
    else
      sed -i -E 's/^ADS_CATEGORIES=(.*)$/ADS_CATEGORIES=\1,22/' "$ENV_FILE"
    fi
  fi
  set -a; . "$ENV_FILE"; set +a
  cur_int="$(grep -E '^ADS_INCREMENTAL_INTERVAL_MINUTES=' "$ENV_FILE" | tail -1 | cut -d= -f2- | tr -d '"')"
  cur_cats="$(grep -E '^ADS_CATEGORIES=' "$ENV_FILE" | tail -1 | cut -d= -f2- | tr -d '"')"
  log "env updated: ADS_INCREMENTAL_INTERVAL_MINUTES=$cur_int; ADS_CATEGORIES=$cur_cats"
  restart_market=1
  ENV_APPLIED_EPOCH="$(date +%s)"
  {
    echo "ENV_APPLIED=1"
    echo "ENV_APPLIED_AT=$(date -u +%FT%TZ)"
    echo "ENV_APPLIED_AT_EPOCH=$ENV_APPLIED_EPOCH"
    echo "INCREMENTAL_INTERVAL_MINUTES=$cur_int"
    echo "ADS_CATEGORIES=$cur_cats"
  } >"$STATE_FILE"
fi
ENV_APPLIED_EPOCH="$(grep -E '^ENV_APPLIED_AT_EPOCH=' "$STATE_FILE" 2>/dev/null | tail -1 | cut -d= -f2- || true)"
if [ -z "${ENV_APPLIED_EPOCH:-}" ]; then
  ENV_APPLIED_EPOCH="$(date +%s)"
  printf 'ENV_APPLIED=1\nENV_APPLIED_AT=%s\nENV_APPLIED_AT_EPOCH=%s\n' "$(date -u +%FT%TZ)" "$ENV_APPLIED_EPOCH" >"$STATE_FILE"
fi

market_health() {
  docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}nohealth{{end}}' ocenka-market 2>/dev/null || true
}
wait_market_healthy() {
  local i st
  for i in $(seq 1 60); do
    st="$(market_health)"
    [ "$st" = "healthy" ] && return 0
    sleep 3
  done
  return 1
}

# Всегда вызываем compose up: это идемпотентно (если контейнер уже соответствует
# .env — recreate не будет) и закрывает случай сбоя после записи .env, но до
# пересоздания market: следующий запуск гарантированно применит новый env.
if ! docker compose up -d --no-deps market >"$FINAL_DIR/market-up.log" 2>&1; then
  log "market recreate failed; see $FINAL_DIR/market-up.log"
  exit 1
fi
if ! wait_market_healthy; then
  log "market is not healthy (status=$(market_health)); see $FINAL_DIR/market-up.log"
  exit 1
fi
if [ "$restart_market" -eq 1 ]; then
  log "market recreated and healthy (env applied at epoch $ENV_APPLIED_EPOCH)"
else
  log "market ensured up to date (idempotent compose up); healthy"
fi

# --- 2. новый incremental job (проверка возврата инкремента) --------------
inc_query="select id||'|'||status||'|'||extract(epoch from created_at)::bigint from ads_import_jobs where kind='incremental' and created_at >= to_timestamp($ENV_APPLIED_EPOCH) order by created_at desc limit 1;"
inc_ok=0
inc_seen=""
for i in $(seq 1 60); do
  inc_seen="$(psql_m "$inc_query")"
  case "$inc_seen" in
    *'|done|'*) inc_ok=1; break ;;
    *'|failed|'*) log "incremental job failed: $inc_seen"; break ;;
  esac
  sleep 10
done
if [ "$inc_ok" -ne 1 ]; then
  log "incremental job not done after wait (latest: ${inc_seen:-none}); retry on next timer"
  exit 1
fi
INC_JOB_ID="${inc_seen%%|*}"
log "incremental job done: $inc_seen"
{
  echo "INCREMENTAL_JOB_ID=$INC_JOB_ID"
  echo "INCREMENTAL_JOB_CHECKED_AT=$(date -u +%FT%TZ)"
} >>"$STATE_FILE"

# --- 3. verify после возврата инкремента -----------------------------------
vrc="$(verify_run "$FINAL_DIR/verify-after.log")"
if [ "$vrc" -ne 0 ]; then
  log "verify after restart failed (rc=$vrc); retry on next timer"
  exit 1
fi
log "verify after restart: COMPLETE"

# --- 4. data quality -------------------------------------------------------
"$REPO/scripts/server/ocenka-data-quality.sh" >"$FINAL_DIR/data-quality.log" 2>&1
DQ_RC=$?
log "data quality snapshot rc=$DQ_RC -> $FINAL_DIR/data-quality.log"

# --- 5. core backup --------------------------------------------------------
gate="$(grep -E '^FINALIZE_STATUS=success$' "$STATE_FILE" 2>/dev/null || true)"
if [ -z "$gate" ]; then
  systemctl start ocenka-backup.service >/dev/null 2>&1 || true
  for i in $(seq 1 120); do
    st="$(systemctl is-active ocenka-backup.service 2>/dev/null || true)"
    [ "$st" = "inactive" ] || [ "$st" = "failed" ] && break
    sleep 5
  done
  bk_state="$(sudo -n cat "$STATE_DIR/status.env" 2>/dev/null || cat "$STATE_DIR/status.env" 2>/dev/null || true)"
  bk_last="$(printf '%s\n' "$bk_state" | grep -E '^CORE_LAST_PATH=' | tail -1 | cut -d= -f2- || true)"
  bk_status="$(printf '%s\n' "$bk_state" | grep -E '^CORE_LAST_STATUS=' | tail -1 | cut -d= -f2- || true)"
  log "core backup: status=${bk_status:-unknown} path=${bk_last:-unknown}"
  if [ "${bk_status:-}" != "success" ]; then
    log "core backup did not report success; retry on next timer"
    exit 1
  fi
  {
    echo "CORE_BACKUP_STATUS=$bk_status"
    echo "CORE_BACKUP_PATH=$bk_last"
  } >>"$STATE_FILE"
fi

# --- 6. success ------------------------------------------------------------
{
  echo "FINALIZE_STATUS=success"
  echo "FINALIZED_AT=$(date -u +%FT%TZ)"
  echo "VERIFY=COMPLETE"
  echo "DATA_QUALITY_RC=$DQ_RC"
  echo "MARKET_HEALTH=healthy"
} >>"$STATE_FILE"
log "FINALIZATION SUCCESS (state=$STATE_FILE)"
exit 0
