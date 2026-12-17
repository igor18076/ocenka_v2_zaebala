#!/usr/bin/env bash
# Watch ADS full backfill progress and publish stall/heartbeat gauges to Netdata.
# Runs from ocenka-ads-backfill-watch.timer every minute.
#
# Condition: market_ads_backfill_active == 1 AND progress < 100 AND
# market_ads_backfill_pages has not changed for N seconds. Stall seconds are
# accumulated in a root-only state file and sent to StatsD; the Netdata alarm
# ocenka_ads_backfill_stalled (health.d/ocenka-backfill.conf) warns at 30 min
# and criticals at 60 min. When backfill is paused/done or pages advance, the
# stall counter resets to 0 (no false positive on a deliberate pause).
#
# Also publishes derived gauges:
#   ocenka.ads.backfill_failed             — число failed-задач (alarm >0);
#   ocenka.ads.backfill_inactive_incomplete — active=0, но done<total
#   (alarm: «выгрузка не активна, но не завершена» — ловит failed/пустой план);
#   ocenka.ads.finalize_status             — 0 не начата, 1 env применён/ждёт,
#   2 success (из state/finalize/finalize.env);
#   ocenka.ads.finalize_failed             — 1, если таймер финализатора не
#   active или последний запуск ocenka-backfill-finalize.service = failed
#   (alarm: автофинализация не работает после 16/16);
#   ocenka.ads.completion_pending_seconds  — секунд с момента, когда план
#   завершён (active=0, done>=total), а finalize_status!=2 (алерт: план готов,
#   но пост-обработка/пересборка витрин/verify/incremental/core-бэкап зависли).
#
# The new market metrics are also collected by go.d/prometheus as charts
# prometheus_ocenka_market.market_ads_backfill_*; this script adds only the
# derived metrics (stall/inactive/failed).

set -euo pipefail

REPO_DIR="${OCENKA_REPO_DIR:-/opt/ocenka}"
STATE_FILE="${OCENKA_ADS_WATCH_STATE_FILE:-/mnt/ocenka-data/backups/ocenka/state/ads-backfill-watch.env}"
FINALIZE_STATE_FILE="${OCENKA_ADS_FINALIZE_STATE_FILE:-/mnt/ocenka-data/backups/ocenka/state/finalize/finalize.env}"
STATSD_HOST="${NETDATA_STATSD_HOST:-127.0.0.1}"
STATSD_PORT="${NETDATA_STATSD_PORT:-8125}"

read_env() {
  local key="$1" line val
  [ -f "$REPO_DIR/.env" ] || return 0
  line="$(grep -E "^${key}=" "$REPO_DIR/.env" | tail -n 1 || true)"
  [ -n "$line" ] || return 0
  val="${line#*=}"; val="${val%$'\r'}"
  if [[ "$val" == \"*\" && "$val" == *\" ]]; then val="${val:1:${#val}-2}"; fi
  if [[ "$val" == \'*\' && "$val" == *\' ]]; then val="${val:1:${#val}-2}"; fi
  printf '%s' "$val"
}

get_state() {
  local key="$1" default="${2:-0}" line
  if [ -f "$STATE_FILE" ]; then
    line="$(grep -E "^${key}=" "$STATE_FILE" | tail -n 1 || true)"
    if [ -n "$line" ]; then printf '%s' "${line#*=}"; return 0; fi
  fi
  printf '%s' "$default"
}

send_gauge() {
  printf '%s:%s|g\n' "$1" "$2" > "/dev/udp/${STATSD_HOST}/${STATSD_PORT}"
}

PORT="$(read_env MARKET_HTTP_PORT)"; PORT="${PORT:-8083}"
TMP="$(mktemp)"; trap 'rm -f "$TMP"' EXIT
if ! curl -sS --max-time 8 "http://127.0.0.1:${PORT}/metrics" -o "$TMP"; then
  echo "ERROR: cannot fetch market metrics on 127.0.0.1:${PORT}" >&2
  exit 1
fi

metric() {
  awk -v n="$1" '$1==n {print $2; exit}' "$TMP"
}
# Prometheus/Go может отдавать большие значения в экспоненциальной записи
# (например, rows_received 4.121139e+06) — принимаем и её; иначе watcher
# падал с «metric rows missing/invalid» при rows >= 1e6 и stall-алерты
# переставали публиковаться (обнаружено 17.12 04:5x UTC; state застыл 21:13).
is_num() { [[ "$1" =~ ^-?[0-9]+([.][0-9]+)?([eE][+-]?[0-9]+)?$ ]]; }
as_int() { awk -v x="$1" 'BEGIN { printf "%.0f", x }'; }

active="$(metric market_ads_backfill_active)"
pages="$(metric market_ads_backfill_pages)"
progress="$(metric market_ads_backfill_progress_percent)"
rows="$(metric market_ads_backfill_rows_received)"
done_cats="$(metric market_ads_backfill_categories_done)"
total_cats="$(metric market_ads_backfill_categories_total)"
failed_cats="$(metric market_ads_backfill_failed)"
for v in active pages progress rows done_cats; do
  is_num "${!v}" || { echo "ERROR: metric $v missing/invalid in /metrics" >&2; exit 1; }
done
# Новые метрики могут отсутствовать при откате market на старую версию.
is_num "$total_cats" || total_cats=0
is_num "$failed_cats" || failed_cats=0
# Приводим счётчики к целым для shell-арифметики/сравнений (экспонента допустима).
pages="$(as_int "$pages")"
done_cats="$(as_int "$done_cats")"
total_cats="$(as_int "$total_cats")"
failed_cats="$(as_int "$failed_cats")"

now="$(date +%s)"
last_pages="$(get_state LAST_PAGES 0)"
last_change="$(get_state LAST_CHANGE_EPOCH 0)"
last_active="$(get_state LAST_ACTIVE 0)"
last_plan_done="$(get_state PLAN_DONE_EPOCH 0)"
[[ "$last_pages" =~ ^[0-9]+$ ]] || last_pages=0
[[ "$last_change" =~ ^[0-9]+$ ]] || last_change=0
[[ "$last_active" =~ ^[0-9]+$ ]] || last_active=0
[[ "$last_plan_done" =~ ^[0-9]+$ ]] || last_plan_done=0

if [ "$active" = "1" ] && awk -v p="$progress" 'BEGIN { exit !(p < 100) }'; then
  if [ "$last_active" != "1" ] || [ "$last_pages" -eq 0 ] || [ "$pages" -ne "$last_pages" ] || [ "$last_change" -eq 0 ] || [ "$last_change" -gt "$now" ]; then
    last_change="$now"
    stall=0
  else
    stall=$((now - last_change))
    [ "$stall" -ge 0 ] || stall=0
  fi
else
  last_change="$now"
  stall=0
fi

# Автофинализация: статус из state/finalize/finalize.env + состояние systemd.
# Считаем до записи state, т.к. от него зависит completion_pending_seconds.
finalize_status=0
if [ -f "$FINALIZE_STATE_FILE" ]; then
  if grep -q '^FINALIZE_STATUS=success$' "$FINALIZE_STATE_FILE" 2>/dev/null; then
    finalize_status=2
  elif grep -q '^ENV_APPLIED=1$' "$FINALIZE_STATE_FILE" 2>/dev/null; then
    finalize_status=1
  fi
fi
finalize_timer="$(systemctl is-active ocenka-backfill-finalize.timer 2>/dev/null || true)"
finalize_result="$(systemctl show -p Result --value ocenka-backfill-finalize.service 2>/dev/null || true)"
finalize_failed=0
[ "$finalize_timer" = "active" ] || finalize_failed=1
[ "$finalize_result" = "failed" ] && finalize_failed=1

plan_done=0
if [ "$active" = "0" ] && [ "$total_cats" -gt 0 ] && [ "$done_cats" -ge "$total_cats" ]; then
  plan_done=1
fi
if [ "$plan_done" = "1" ]; then
  if [ "$last_plan_done" -eq 0 ] || [ "$last_plan_done" -gt "$now" ]; then last_plan_done="$now"; fi
  completion_pending=0
  if [ "$finalize_status" != "2" ]; then
    completion_pending=$((now - last_plan_done))
    [ "$completion_pending" -ge 0 ] || completion_pending=0
  fi
else
  last_plan_done=0
  completion_pending=0
fi

mkdir -p "$(dirname "$STATE_FILE")"
tmp="${STATE_FILE}.tmp.$$"
{
  printf 'LAST_PAGES=%s\n' "$pages"
  printf 'LAST_CHANGE_EPOCH=%s\n' "$last_change"
  printf 'LAST_ACTIVE=%s\n' "$active"
  printf 'LAST_OBSERVED_EPOCH=%s\n' "$now"
  printf 'STALL_SECONDS=%s\n' "$stall"
  printf 'PLAN_DONE_EPOCH=%s\n' "$last_plan_done"
  printf 'COMPLETION_PENDING_SECONDS=%s\n' "$completion_pending"
} > "$tmp"
chmod 0600 "$tmp"
mv -f "$tmp" "$STATE_FILE"

inactive_incomplete=0
if [ "$active" = "0" ] && [ "$total_cats" -gt 0 ] && [ "$done_cats" -lt "$total_cats" ]; then
  inactive_incomplete=1
fi

send_gauge "ocenka.ads.backfill_stall_seconds" "$stall"
send_gauge "ocenka.ads.backfill_active" "$active"
send_gauge "ocenka.ads.backfill_pages" "$pages"
send_gauge "ocenka.ads.backfill_progress_percent" "$progress"
send_gauge "ocenka.ads.backfill_failed" "$failed_cats"
send_gauge "ocenka.ads.backfill_inactive_incomplete" "$inactive_incomplete"

send_gauge "ocenka.ads.finalize_status" "$finalize_status"
send_gauge "ocenka.ads.finalize_failed" "$finalize_failed"
send_gauge "ocenka.ads.completion_pending_seconds" "$completion_pending"

echo "ads backfill: active=${active} pages=${pages} progress=${progress}% rows=${rows} done_categories=${done_cats}/${total_cats} failed=${failed_cats} inactive_incomplete=${inactive_incomplete} stall=${stall}s plan_done=${plan_done} completion_pending=${completion_pending}s finalize_status=${finalize_status} finalize_failed=${finalize_failed} (timer=${finalize_timer:-unknown}, last_result=${finalize_result:-unknown})"
