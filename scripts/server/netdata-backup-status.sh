#!/usr/bin/env bash
# Publish backup freshness/status gauges to Netdata StatsD (127.0.0.1:8125).
# Read by ocenka-backup-status.timer every minute; feeds Netdata health alarms
# ocenka_backup_core_failed / ocenka_backup_stale / ocenka_backup_full_failed /
# ocenka_backup_full_stale.
#
# State is written by scripts/server/backup.sh to
# /mnt/ocenka-data/backups/ocenka/state/status.env (root 0600).

set -euo pipefail

STATE_FILE="${OCENKA_BACKUP_STATUS_FILE:-/mnt/ocenka-data/backups/ocenka/state/status.env}"
STATSD_HOST="${NETDATA_STATSD_HOST:-127.0.0.1}"
STATSD_PORT="${NETDATA_STATSD_PORT:-8125}"
NEVER_AGE=9999999

get_state() {
  local key="$1" default="${2:-}" line
  if [ -f "$STATE_FILE" ]; then
    line="$(grep -E "^${key}=" "$STATE_FILE" | tail -n 1 || true)"
    if [ -n "$line" ]; then printf '%s' "${line#*=}"; return 0; fi
  fi
  printf '%s' "$default"
}

send_gauge() {
  printf '%s:%s|g\n' "$1" "$2" > "/dev/udp/${STATSD_HOST}/${STATSD_PORT}"
}

now="$(date +%s)"
core_success="$(get_state CORE_LAST_SUCCESS_EPOCH 0)"
core_status_raw="$(get_state CORE_LAST_STATUS never)"
full_success="$(get_state FULL_LAST_SUCCESS_EPOCH 0)"
full_status_raw="$(get_state FULL_LAST_STATUS never)"

[[ "$core_success" =~ ^[0-9]+$ ]] || core_success=0
[[ "$full_success" =~ ^[0-9]+$ ]] || full_success=0

if [ "$core_success" -gt 0 ] && [ "$core_success" -le "$now" ]; then core_age=$((now - core_success)); else core_age=$NEVER_AGE; fi
if [ "$full_success" -gt 0 ] && [ "$full_success" -le "$now" ]; then full_age=$((now - full_success)); else full_age=$NEVER_AGE; fi
core_status=0; [ "$core_status_raw" = "success" ] && core_status=1
full_status=0; [ "$full_status_raw" = "success" ] && full_status=1

send_gauge "ocenka.backup.core_age_seconds" "$core_age"
send_gauge "ocenka.backup.core_last_status" "$core_status"
send_gauge "ocenka.backup.full_age_seconds" "$full_age"
send_gauge "ocenka.backup.full_last_status" "$full_status"

echo "sent backup gauges: core_age=${core_age}s core_status=${core_status} (${core_status_raw}) full_age=${full_age}s full_status=${full_status} (${full_status_raw})"
