#!/usr/bin/env bash
# Нагрузочные профили локальной приёмки (Stage 2, §15.4–15.5).
#
# Базовый сценарий: 1 виртуальный пользователь, НЕ МЕНЕЕ 1000 измерений на
# каждый основной поисковый профиль, аналитика — отдельным прогоном (она
# медленнее и в 1000 повторов не входит).
# Дополнительно: 5, 10 и 25 одновременных пользователей с документированным
# объёмом выборки (по 300 запросов на профиль), чтобы уложиться в разумное время.
#
# Использование:
#   bash scripts/local-load-profiles.sh --tenant <uuid> [--iterations 1000]
#
# Результаты: docs/performance/local-load-<profile>.json
set -euo pipefail
export MSYS_NO_PATHCONV=1

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
set -a
# shellcheck disable=SC1091
source .env
set +a

TENANT="${TENANT_1M:-}"
ITERS=1000
CONC_ITERS=300
while [[ $# -gt 0 ]]; do
  case "$1" in
    --tenant) TENANT="$2"; shift 2 ;;
    --iterations) ITERS="$2"; shift 2 ;;
    --concurrency-iterations) CONC_ITERS="$2"; shift 2 ;;
    *) echo "неизвестный аргумент: $1" >&2; exit 2 ;;
  esac
done
[[ -n "$TENANT" ]] || { echo "задайте TENANT_1M или --tenant" >&2; exit 2; }

OUT_DIR="docs/performance"
mkdir -p "$OUT_DIR"
# Профили с SLO p95<=2s: именно для них нужны >=1000 измерений.
SEARCH_PROFILES="search_narrow_region,search_wide_region,search_geo_1km,search_historical_asof"
# Отрицательный профиль (город, которого нет) SLO не имеет: проверяется
# корректность пустой выдачи, поэтому 100 измерений, а не 1000.
EMPTY_PROFILES="search_empty"

run_bench() {
  local name="$1" iters="$2" conc="$3" only="$4" cache="$5"
  echo "== $name: iterations=$iters concurrency=$conc (cache=$cache) =="
  docker compose run --rm --entrypoint /app/market-bench \
    -v "$PWD/$OUT_DIR:/data" market \
    -base-url http://market:8083 -tenant "$TENANT" -token "$INTERNAL_SERVICE_TOKEN" \
    -scale 1000000 -iterations "$iters" -warmup 20 -concurrency "$conc" \
    -cache-mode "$cache" -only "$only" -out "/data/local-load-$name.json" \
    | tail -12
}

# 1) Базовый сценарий: один пользователь, 1000 измерений на поисковый профиль.
run_bench "c1-search" "$ITERS" 1 "$SEARCH_PROFILES" hot
# 1b) Отрицательный профиль отдельно (без SLO, 100 измерений).
run_bench "c1-empty" 100 1 "$EMPTY_PROFILES" hot
# 2) Аналитика отдельно: 50 измерений (каждый запрос — секунды).
run_bench "c1-analytics" 50 1 "analytics_median" hot
# 3) Конкурентные профили.
for conc in 5 10 25; do
  run_bench "c${conc}-search" "$CONC_ITERS" "$conc" "$SEARCH_PROFILES" hot
done

echo
echo "== сводка =="
for f in "$OUT_DIR"/local-load-*.json; do
  [[ -f "$f" ]] || continue
  python3 - "$f" <<'PY' 2>/dev/null || true
import json, sys
doc = json.load(open(sys.argv[1]))
print(sys.argv[1].split('/')[-1])
for p in doc.get("profiles", []):
    print(f"  {p['name']:<24} p50={p['p50_ms']:>8.1f} p95={p['p95_ms']:>8.1f} p99={p['p99_ms']:>8.1f} "
          f"err={p['errors']:>3} rate={p.get('error_rate',0):.4f} slo={p.get('slo_achieved')}")
PY
done
