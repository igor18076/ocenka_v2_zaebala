#!/usr/bin/env bash
# Ocenka disk guard: pause ADS import when / or /mnt/ocenka-data is above the
# configured usage threshold (default 85%). Prevents the ~199M-row backfill
# from filling the disk; resume is intentionally manual (admin panel or API)
# after cleanup/investigation.
#
# Ранние предупреждения (17.12.2026):
#   * usage > OCENKA_DISK_EARLY_WARN (по умолчанию "70 80", %) — WARNING в
#     alerts.log/syslog с cooldown OCENKA_DISK_EARLY_COOLDOWN (6 ч), не пауза;
#   * forecast-файл state/capacity-forecast.env (пишет
#     ocenka-capacity-forecast.sh): SAFE=0, либо прогноз HDD/peak >85%, либо
#     прогноз `/` >75% на 210M — WARNING (ранний сигнал по узкому месту `/`);
#   * каждый запуск публикует в Netdata StatsD gauges ocenka.disk.root_used_pct,
#     ocenka.disk.hdd_used_pct, ocenka.capacity.* (alarms — ocenka-capacity.health.conf).
#
# Runs from ocenka-disk-guard.timer every 5 minutes. Calls the market internal
# API (loopback) with the service token; does not restart market and never
# resumes automatically. If ADS is already paused, it is a no-op (no duplicate
# alert). When it pauses, the reason is appended to the existing alert journal
# /var/backups/ocenka-alerts/alerts.log and logged to journald/syslog.
#
# --dry-run: evaluate thresholds and read pause state via GET, but do not POST.
# Environment overrides (for tests): OCENKA_DISK_GUARD_THRESHOLD,
# OCENKA_DISK_GUARD_DRY_RUN=1, OCENKA_ALERT_LOG, OCENKA_REPO_DIR.

set -euo pipefail
umask 077

DRY_RUN="${OCENKA_DISK_GUARD_DRY_RUN:-0}"
THRESHOLD="${OCENKA_DISK_GUARD_THRESHOLD:-85}"
ALERT_LOG="${OCENKA_ALERT_LOG:-/var/backups/ocenka-alerts/alerts.log}"
REPO_DIR="${OCENKA_REPO_DIR:-/opt/ocenka}"
MOUNTS=("/" "/mnt/ocenka-data")
EARLY_WARN="${OCENKA_DISK_EARLY_WARN:-70 80}"
EARLY_COOLDOWN="${OCENKA_DISK_EARLY_COOLDOWN:-21600}"
EARLY_STATE_DIR="${OCENKA_DISK_EARLY_STATE_DIR:-/mnt/ocenka-data/backups/ocenka/state/disk-guard}"
FORECAST_FILE="${OCENKA_CAPACITY_FORECAST_FILE:-/mnt/ocenka-data/backups/ocenka/state/capacity-forecast.env}"
STATSD_HOST="${OCENKA_STATSD_HOST:-127.0.0.1}"
STATSD_PORT="${OCENKA_STATSD_PORT:-8125}"

for arg in "$@"; do
  case "$arg" in
    --dry-run) DRY_RUN=1 ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
    *) echo "unknown argument: $arg" >&2; exit 2 ;;
  esac
done
[[ "$DRY_RUN" = "0" || "$DRY_RUN" = "1" ]] || { echo "invalid DRY_RUN=$DRY_RUN" >&2; exit 2; }
[[ "$THRESHOLD" =~ ^[0-9]+([.][0-9]+)?$ ]] || { echo "invalid threshold: $THRESHOLD" >&2; exit 2; }
command -v curl >/dev/null 2>&1 || { echo "curl not found" >&2; exit 1; }
command -v jq >/dev/null 2>&1 || { echo "jq not found" >&2; exit 1; }
command -v flock >/dev/null 2>&1 || true

log() { printf '[%s] %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"; }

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

append_alert() {
  local line="$1" dir; dir="$(dirname "$ALERT_LOG")"
  install -d -m 0770 -o root -g netdata "$dir" 2>/dev/null || true
  if command -v flock >/dev/null 2>&1; then
    ( flock -x 9; printf '%s\n' "$line" >> "$ALERT_LOG" ) 9>>"$ALERT_LOG"
  else
    printf '%s\n' "$line" >> "$ALERT_LOG"
  fi
  chown root:netdata "$ALERT_LOG" 2>/dev/null || true
  chmod 0660 "$ALERT_LOG" 2>/dev/null || true
  if command -v logger >/dev/null 2>&1; then
    logger -p local6.warning -t ocenka-disk-guard -- "$line" 2>/dev/null || true
  fi
}

## ---------------------------------------------------------------------------
## 1. Disk usage
## ---------------------------------------------------------------------------

violations=()
summary=""
declare -A MOUNT_PCT
for mount in "${MOUNTS[@]}"; do
  if ! mountpoint -q "$mount" 2>/dev/null; then
    log "skip $mount: not a mountpoint"
    continue
  fi
  pct="$(df -P -k "$mount" | awk 'NR==2 { used=$3; avail=$4; if (used+avail == 0) { print "100.00"; exit } printf "%.2f", used*100/(used+avail) }')"
  MOUNT_PCT["$mount"]="$pct"
  state="ok"
  if awk -v u="$pct" -v t="$THRESHOLD" 'BEGIN { exit !(u > t) }'; then
    state="over"; violations+=("${mount}=${pct}%")
  fi
  log "usage $mount: ${pct}% (threshold ${THRESHOLD}%) [$state]"
  summary="${summary}${summary:+; }${mount}=${pct}%"
done

## ---------------------------------------------------------------------------
## 1b. Early warnings, capacity forecast gauges and cooldown (even below pause)
## ---------------------------------------------------------------------------

read_kv() {
  local file="$1" key="$2" line
  [ -f "$file" ] || return 0
  line="$(grep -E "^${key}=" "$file" | tail -n 1 || true)"
  [ -n "$line" ] || return 0
  printf '%s' "${line#*=}"
}
is_num() { [[ "$1" =~ ^-?[0-9]+([.][0-9]+)?$ ]]; }
send_gauge() {
  [ -n "$2" ] || return 0
  printf '%s:%s|g\n' "$1" "$2" > "/dev/udp/${STATSD_HOST}/${STATSD_PORT}" 2>/dev/null || true
}

now="$(date +%s)"
root_pct="${MOUNT_PCT[/]:-}"
hdd_pct="${MOUNT_PCT[/mnt/ocenka-data]:-}"
[ -n "$root_pct" ] && send_gauge "ocenka.disk.root_used_pct" "$root_pct"
[ -n "$hdd_pct" ] && send_gauge "ocenka.disk.hdd_used_pct" "$hdd_pct"

fc_hdd="$(read_kv "$FORECAST_FILE" HDD_FORECAST_USED_PCT_210M)"
fc_hdd_peak="$(read_kv "$FORECAST_FILE" HDD_FORECAST_PEAK_USED_PCT_210M)"
fc_root="$(read_kv "$FORECAST_FILE" ROOT_FORECAST_USED_PCT_210M)"
fc_free="$(read_kv "$FORECAST_FILE" HDD_FREE_GB_210M)"
fc_full="$(read_kv "$FORECAST_FILE" PROJECTED_FULL_BACKUP_GB_210M)"
fc_safe="$(read_kv "$FORECAST_FILE" SAFE)"
fc_limit="$(read_kv "$FORECAST_FILE" SAFE_LIMIT)"
for pair in "ocenka.capacity.hdd_forecast_pct_210m:$fc_hdd" "ocenka.capacity.hdd_forecast_peak_pct_210m:$fc_hdd_peak" \
            "ocenka.capacity.root_forecast_pct_210m:$fc_root" "ocenka.capacity.hdd_free_gb_210m:$fc_free" \
            "ocenka.capacity.full_backup_gb_210m:$fc_full"; do
  is_num "${pair#*:}" && send_gauge "${pair%%:*}" "${pair#*:}"
done
case "$fc_safe" in 0|1) send_gauge "ocenka.capacity.safe" "$fc_safe" ;; esac

mkdir -p "$EARLY_STATE_DIR" 2>/dev/null || true
chmod 0700 "$EARLY_STATE_DIR" 2>/dev/null || true
early_alert() {
  local key="$1" line="$2" file last=0
  file="$EARLY_STATE_DIR/${key}.last"
  [ -f "$file" ] && last="$(cat "$file" 2>/dev/null || echo 0)"
  [[ "$last" =~ ^[0-9]+$ ]] || last=0
  if [ $((now - last)) -ge "$EARLY_COOLDOWN" ]; then
    append_alert "$line"
    printf '%s\n' "$now" > "$file" 2>/dev/null || true
    chmod 0600 "$file" 2>/dev/null || true
    log "early warning issued: $key"
  fi
}

ts_now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
for mount in "${MOUNTS[@]}"; do
  pct="${MOUNT_PCT[$mount]:-}"
  [ -n "$pct" ] || continue
  label="root"; [ "$mount" = "/mnt/ocenka-data" ] && label="hdd"
  for thr in $EARLY_WARN; do
    is_num "$thr" || continue
    if awk -v u="$pct" -v t="$thr" 'BEGIN { exit !(u > t) }'; then
      early_alert "disk-${label}-${thr}" \
        "${ts_now} host=$(hostname) status=WARNING name=ocenka_disk_early_warning chart=disk.space value=\"${mount}=${pct}%\" old_value=\"\" info=\"Раннее предупреждение о месте: ${mount} занят ${pct}% (порог ${thr}%, пауза guard ${THRESHOLD}%); прогноз 210M: HDD steady=${fc_hdd:-?}% peak=${fc_hdd_peak:-?}%, /=${fc_root:-?}%, SAFE=${fc_safe:-?}\""
    fi
  done
done

fc_bad=0
[ "$fc_safe" = "0" ] && fc_bad=1
# Ранние пороги: HDD/peak >85% (guard 85%), `/` >75% — узкое место (см. CAPACITY_FORECAST_20261217.md).
if is_num "$fc_hdd" && awk -v v="$fc_hdd" 'BEGIN { exit !(v > 85) }'; then fc_bad=1; fi
if is_num "$fc_hdd_peak" && awk -v v="$fc_hdd_peak" 'BEGIN { exit !(v > 85) }'; then fc_bad=1; fi
if is_num "$fc_root" && awk -v v="$fc_root" 'BEGIN { exit !(v > 75) }'; then fc_bad=1; fi
if [ "$fc_bad" = "1" ]; then
  early_alert "forecast-210m" \
    "${ts_now} host=$(hostname) status=WARNING name=ocenka_capacity_forecast_warning chart=disk.capacity value=\"HDD=${fc_hdd:-?}% peak=${fc_hdd_peak:-?}% root=${fc_root:-?}%\" old_value=\"\" info=\"Раннее предупреждение по прогнозу 210M: SAFE=${fc_safe:-?} limit=${fc_limit:-?}, HDD=${fc_hdd:-?}% peak=${fc_hdd_peak:-?}%, /=${fc_root:-?}%, free=${fc_free:-?} GiB, full~${fc_full:-?} GiB; узкое место — / (CH на SSD): очистить Docker reclaimable/расширить до ~220–240M; см. capacity-forecast.env\""
fi
log "early check: root=${root_pct:-?}% hdd=${hdd_pct:-?}% forecast210M hdd=${fc_hdd:-?}%(peak ${fc_hdd_peak:-?}%) root=${fc_root:-?}% safe=${fc_safe:-?}"

if [ "${#violations[@]}" -eq 0 ]; then
  exit 0
fi

## ---------------------------------------------------------------------------
## 2. Check current pause state (read-only), then optionally pause
## ---------------------------------------------------------------------------

TOKEN="$(read_env INTERNAL_SERVICE_TOKEN)"
SUPERUSER="$(read_env POSTGRES_SUPERUSER)"
TENANT="$(read_env CORE_DEFAULT_TENANT_ID)"
MARKET_PORT="$(read_env MARKET_HTTP_PORT)"; MARKET_PORT="${MARKET_PORT:-8083}"
[ -n "$TOKEN" ] || { log "ERROR: INTERNAL_SERVICE_TOKEN not found in $REPO_DIR/.env"; exit 1; }

if [ -z "$TENANT" ] || [ "$TENANT" = "00000000-0000-0000-0000-000000000000" ]; then
  TENANT="$(cd "$REPO_DIR" && docker compose exec -T postgres psql -U "${SUPERUSER:-ocenka_admin}" -d ocenka_control -Atc \
    "SELECT id FROM tenants WHERE id <> '00000000-0000-0000-0000-000000000000' ORDER BY created_at NULLS LAST, id LIMIT 1" < /dev/null 2>/dev/null | tr -d '[:space:]' || true)"
fi
[[ "$TENANT" =~ ^[0-9a-fA-F-]{36}$ ]] || { log "ERROR: cannot resolve non-nil tenant UUID for internal API"; exit 1; }

CURL_CFG="$(mktemp)"; chmod 0600 "$CURL_CFG"
RESP="$(mktemp)"; chmod 0600 "$RESP"
cleanup() { rm -f "$CURL_CFG" "$RESP"; }
trap cleanup EXIT
printf 'header = "Authorization: Bearer %s"\n' "$TOKEN" > "$CURL_CFG"
API="http://127.0.0.1:${MARKET_PORT}/internal/v1/ads"
COMMON=(--config "$CURL_CFG" -sS --max-time 10 -H "X-Tenant-Id: $TENANT" -H "X-Permissions: market.ads" -H "X-Roles: platform_admin" -H "X-Caller-Service: ocenka-disk-guard")

http="$(curl "${COMMON[@]}" -o "$RESP" -w '%{http_code}' "$API/overview" || true)"
if [ "$http" != "200" ]; then
  err="overview HTTP ${http:-000}: $(head -c 200 "$RESP" 2>/dev/null | tr '\n' ' ')"
  log "ERROR: $err"
  append_alert "$(date -u +%Y-%m-%dT%H:%M:%SZ) host=$(hostname) status=ERROR name=ocenka_disk_guard chart=disk.space value=\"${violations[*]}\" info=\"disk guard failed to read ADS state: ${err//\"/\\\"}\""
  exit 1
fi

paused="$(jq -r '.import.paused // empty' "$RESP" 2>/dev/null || true)"
reason="$(jq -r '.import.pause_reason // ""' "$RESP" 2>/dev/null || true)"
if [ "$paused" = "true" ]; then
  log "ADS already paused (reason=${reason:-unknown}); no-op"
  exit 0
fi

if [ "$DRY_RUN" = "1" ]; then
  log "DRY-RUN: would pause ADS because disk usage is above ${THRESHOLD}% (${summary}); no API mutation performed"
  exit 0
fi

http="$(curl "${COMMON[@]}" -H 'Content-Type: application/json' -X POST -d '{"action":"pause"}' -o "$RESP" -w '%{http_code}' "$API/control" || true)"
ok="$(jq -r '.paused == true' "$RESP" 2>/dev/null || echo false)"
if [ "$http" = "200" ] && [ "$ok" = "true" ]; then
  ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  line="${ts} host=$(hostname) status=WARNING name=ocenka_disk_guard chart=disk.space value=\"${violations[*]}\" old_value=\"\" info=\"ADS import paused automatically: disk usage above ${THRESHOLD}% (${summary}); resume manually after cleanup/investigation\""
  append_alert "$line"
  log "ADS import paused automatically: ${violations[*]} (reason=${summary})"
  exit 0
fi

err="pause HTTP ${http:-000}: $(head -c 200 "$RESP" 2>/dev/null | tr '\n' ' ')"
log "ERROR: failed to pause ADS: $err"
append_alert "$(date -u +%Y-%m-%dT%H:%M:%SZ) host=$(hostname) status=ERROR name=ocenka_disk_guard chart=disk.space value=\"${violations[*]}\" info=\"disk guard failed to pause ADS: ${err//\"/\\\"}\""
exit 1
