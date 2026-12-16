#!/usr/bin/env bash
# Ocenka: publish Docker container restart counters into Netdata via StatsD.
#
# Why this exists: the stock Netdata go.d/docker collector exposes container
# state/health, images and per-container cgroup resources, but not Docker's
# RestartCount. Netdata listens on 127.0.0.1:8125 (statsd, loopback only) and
# creates a private gauge chart for every metric sent here.
#
# Metrics (gauges):
#   ocenka.docker.restarts.<container>  - restart count per Ocenka container
#   ocenka.docker.restarts_total        - sum over all Ocenka containers
#
# Run by ocenka-docker-restarts.timer once per minute. No secrets are read.

set -euo pipefail

STATSD_HOST="${NETDATA_STATSD_HOST:-127.0.0.1}"
STATSD_PORT="${NETDATA_STATSD_PORT:-8125}"
PROJECT_LABEL="${OCENKA_COMPOSE_PROJECT:-ocenka}"

for bin in docker awk sed; do
  command -v "$bin" >/dev/null 2>&1 || { echo "required command not found: $bin" >&2; exit 1; }
done

mapfile -t containers < <(docker ps -aq --filter "label=com.docker.compose.project=${PROJECT_LABEL}")
if [ "${#containers[@]}" -eq 0 ]; then
  echo "no containers found for compose project '${PROJECT_LABEL}'" >&2
  exit 1
fi

send_gauge() {
  local metric="$1" value="$2"
  printf '%s:%s|g\n' "$metric" "$value" > "/dev/udp/${STATSD_HOST}/${STATSD_PORT}"
}

total=0
for id in "${containers[@]}"; do
  name="$(docker inspect --format '{{.Name}}' "$id" | sed 's#^/##')"
  restarts="$(docker inspect --format '{{.RestartCount}}' "$id")"
  [[ "$restarts" =~ ^[0-9]+$ ]] || { echo "unexpected RestartCount for ${name}: ${restarts}" >&2; exit 1; }
  safe_name="$(printf '%s' "$name" | sed 's/[^A-Za-z0-9_]/_/g')"
  send_gauge "ocenka.docker.restarts.${safe_name}" "$restarts"
  total=$((total + restarts))
done
send_gauge "ocenka.docker.restarts_total" "$total"

echo "sent restart gauges for ${#containers[@]} containers (total=${total}) to ${STATSD_HOST}:${STATSD_PORT}"
