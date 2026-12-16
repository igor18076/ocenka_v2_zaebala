#!/usr/bin/env bash
# Ocenka disk guard: pause ADS import when / or /mnt/ocenka-data is above the
# configured usage threshold (default 85%). Prevents the ~199M-row backfill
# from filling the disk; resume is intentionally manual (admin panel or API)
# after cleanup/investigation.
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
for mount in "${MOUNTS[@]}"; do
  if ! mountpoint -q "$mount" 2>/dev/null; then
    log "skip $mount: not a mountpoint"
    continue
  fi
  pct="$(df -P -k "$mount" | awk 'NR==2 { used=$3; avail=$4; if (used+avail == 0) { print "100.00"; exit } printf "%.2f", used*100/(used+avail) }')"
  state="ok"
  if awk -v u="$pct" -v t="$THRESHOLD" 'BEGIN { exit !(u > t) }'; then
    state="over"; violations+=("${mount}=${pct}%")
  fi
  log "usage $mount: ${pct}% (threshold ${THRESHOLD}%) [$state]"
  summary="${summary}${summary:+; }${mount}=${pct}%"
done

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
