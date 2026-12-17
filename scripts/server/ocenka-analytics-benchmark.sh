#!/usr/bin/env bash
# Ocenka — бенчмарк критических аналитических запросов market на реальном объёме ADS.
#
# Только чтение: SELECT/EXPLAIN в ClickHouse и PostgreSQL, read-эндпоинты market
# (POST /internal/v1/search, /analytics, /analytics/{aggregated,series,dimensions,districts},
# GET /internal/v1/ads/overview). Сервисы не перезапускаются, данные/схема/индексы
# не меняются. Скрипт не печатает секреты (.env читается в память; токен/пароли
# используются только в заголовках запросов).
#
# Запуск на сервере из /opt/ocenka (или из каталога скрипта):
#   bash scripts/server/ocenka-analytics-benchmark.sh
#   bash scripts/server/ocenka-analytics-benchmark.sh --runs 5 --warmup 1
#   bash scripts/server/ocenka-analytics-benchmark.sh --runs 3 --no-explain --out .cache/analytics-bench/run.json
#
# Параметры:
#   --runs N        число измеряемых прогонов каждого запроса (по умолчанию 3; допустимо 3–5)
#   --warmup N      прогревочных прогонов (по умолчанию 1; для ads/overview — 0: он падает по 30-с таймауту)
#   --timeout SEC   таймаут HTTP/CH-запроса, сек (по умолчанию 130)
#   --out FILE      JSON с результатами (по умолчанию .cache/analytics-bench/result-<UTC>.json)
#   --no-explain    не снимать EXPLAIN/EXPLAIN ANALYZE (быстрее; по умолчанию снимаются)
#   --skip-ads      не измерять /internal/v1/ads/overview (тяжёлый PG-запрос с таймаутом 30 с)
#   --help
#
# Окружение: OCENKA_DIR=/opt/ocenka; BENCH_TENANT_ID — UUID арендатора для заголовка
# X-Tenant-Id. Для scope=system данные берутся из scope_key='system'; tenant нужен
# только для прохождения RequireTenant (права platform.admin, market.read, market.ads).
# Проверено на tenant 11111111-1111-4111-8111-111111111111.
#
# Что измеряется:
#   * HTTP: клиентская задержка end-to-end до market (без Caddy/Core-прокси), мс;
#     для каждого запроса фиксируется размер выборки (items/candidates/count/...).
#   * Прямой ClickHouse: эквивалентный SQL с настройками соединения market
#     (do_not_merge_across_partitions_select_final=1, max_memory_usage=13 GiB,
#     max_execution_time=120, max_query_size=64 MiB); время/read_rows/read_bytes —
#     из ответа ClickHouse (statistics), плюс wall-clock.
#   * Контрольные варианты (diagnostics): те же запросы без FINAL и срез витрины по
#     региону — показывают цену FINAL и доступность быстрого пути.
#   * EXPLAIN indexes=1 (CH) и EXPLAIN (ANALYZE, BUFFERS) для тяжёлых подзапросов
#     админ-обзора (PG); сырые планы сохраняются в JSON.
#   * Объём данных на старте/финише: версии PG, строки/парты/месяцы/регионы CH,
#     размеры таблиц, прогресс backfill, loadavg, диск, версия market/контейнера.
#   * system.query_log за окно замера (если доступен CLICKHOUSE_MIGRATOR_USER) —
#     позволяет увидеть разбивку HTTP-эндпоинтов на отдельные CH-запросы.
#
# ВАЖНО: замер идёт параллельно с фоновой выгрузкой ADS (HDD I/O + merge/ETL),
# поэтому латентности включают конкуренцию за диск; это не изолированный стенд.
#
# Выход: 0 — бенчмарк выполнен (ошибки отдельных запросов фиксируются в JSON, не
# маскируются); 2 — не удалось подготовить окружение. Требуется python3 (stdlib).
set -uo pipefail

REPO="${OCENKA_DIR:-/opt/ocenka}"
cd "$REPO" || { echo "не найден каталог $REPO" >&2; exit 2; }
set -a
# shellcheck disable=SC1091
. ./.env
set +a

RUNS=3
WARMUP=1
TIMEOUT=130
OUT=""
EXPLAIN=1
SKIP_ADS=0
BENCH_TENANT_ID="${BENCH_TENANT_ID:-11111111-1111-4111-8111-111111111111}"

usage() {
  sed -n '2,52p' "$0" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --runs) RUNS="${2:-}"; shift 2 ;;
    --warmup) WARMUP="${2:-}"; shift 2 ;;
    --timeout) TIMEOUT="${2:-}"; shift 2 ;;
    --out) OUT="${2:-}"; shift 2 ;;
    --no-explain) EXPLAIN=0; shift ;;
    --skip-ads) SKIP_ADS=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "неизвестный аргумент: $1 (см. --help)" >&2; exit 2 ;;
  esac
done

case "$RUNS" in ''|*[!0-9]*) echo "--runs должен быть числом" >&2; exit 2 ;; esac
case "$WARMUP" in ''|*[!0-9]*) echo "--warmup должен быть числом" >&2; exit 2 ;; esac
if [ "$RUNS" -lt 1 ]; then echo "--runs должен быть >= 1" >&2; exit 2; fi

for var in INTERNAL_SERVICE_TOKEN POSTGRES_SUPERUSER CLICKHOUSE_USER CLICKHOUSE_PASSWORD; do
  if [ -z "${!var:-}" ]; then echo "в .env не задано $var" >&2; exit 2; fi
done
command -v python3 >/dev/null 2>&1 || { echo "нужен python3" >&2; exit 2; }
command -v docker >/dev/null 2>&1 || { echo "нужен docker" >&2; exit 2; }

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
if [ -z "$OUT" ]; then
  OUT="$REPO/.cache/analytics-bench/result-$STAMP.json"
fi
case "$OUT" in /*) ;; *) OUT="$REPO/$OUT" ;; esac
mkdir -p "$(dirname "$OUT")" || exit 2

export OCENKA_DIR="$REPO"
export BENCH_RUNS="$RUNS" BENCH_WARMUP="$WARMUP" BENCH_TIMEOUT="$TIMEOUT"
export BENCH_EXPLAIN="$EXPLAIN" BENCH_SKIP_ADS="$SKIP_ADS" BENCH_TENANT_ID
export BENCH_OUT="$OUT"

python3 - "$OUT" <<'PY'
# -*- coding: utf-8 -*-
"""Ocenka analytics benchmark engine (read-only).

Запускается из ocenka-analytics-benchmark.sh. Вся логика измерения и сводных
статистик — здесь; bash-обёртка только готовит окружение и аргументы.
"""
import base64
import datetime as dt
import json
import math
import os
import re
import statistics
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import zlib

OUT = sys.argv[1]
REPO = os.environ.get("OCENKA_DIR", "/opt/ocenka")
RUNS = int(os.environ.get("BENCH_RUNS", "3"))
WARMUP = int(os.environ.get("BENCH_WARMUP", "1"))
TIMEOUT = float(os.environ.get("BENCH_TIMEOUT", "130"))
DO_EXPLAIN = os.environ.get("BENCH_EXPLAIN", "1") == "1"
SKIP_ADS = os.environ.get("BENCH_SKIP_ADS", "0") == "1"
TENANT = os.environ.get("BENCH_TENANT_ID", "11111111-1111-4111-8111-111111111111")
MARKET = "http://127.0.0.1:%s" % os.environ.get("MARKET_HTTP_PORT", "8083")
CH_URL = "http://127.0.0.1:8123/"
CH_AUTH = base64.b64encode(("%s:%s" % (os.environ["CLICKHOUSE_USER"], os.environ["CLICKHOUSE_PASSWORD"])).encode()).decode()
MIG_USER = os.environ.get("CLICKHOUSE_MIGRATOR_USER", "")
MIG_AUTH = ""
if MIG_USER and os.environ.get("CLICKHOUSE_MIGRATOR_PASSWORD"):
    MIG_AUTH = base64.b64encode(("%s:%s" % (MIG_USER, os.environ["CLICKHOUSE_MIGRATOR_PASSWORD"])).encode()).decode()

# Настройки соединения market (services/market/internal/chstore/store.go):
# do_not_merge_across_partitions_select_final=1, max_memory_usage=13 GiB,
# max_execution_time=max(QueryTimeout,120), max_query_size=64 MiB.
SVC_SETTINGS = {
    "do_not_merge_across_partitions_select_final": "1",
    "max_memory_usage": str(13 << 30),
    "max_execution_time": "120",
    "max_query_size": str(64 << 20),
}

NOW = dt.datetime.now(dt.timezone.utc)
CUTOFF = (NOW - dt.timedelta(days=365)).strftime("%Y-%m-%dT%H:%M:%SZ")
CUTOFF_SQL = CUTOFF.replace("T", " ").replace("Z", "")
CUTOFF_DATE = CUTOFF[:10]
START_ISO = NOW.strftime("%Y-%m-%dT%H:%M:%SZ")
START_SQL = START_ISO.replace("T", " ").replace("Z", "")
START_EPOCH = time.time()

# ----------------------------------------------------------------------------
# HTTP / ClickHouse / PostgreSQL helpers
# ----------------------------------------------------------------------------

HTTP_HEADERS = {
    "Authorization": "Bearer " + os.environ["INTERNAL_SERVICE_TOKEN"],
    "X-Tenant-Id": TENANT,
    "X-Actor-Id": TENANT,
    "X-Permissions": "market.read,platform.admin,market.ads",
    "X-Roles": "admin",
    "X-Caller-Service": "analytics-bench",
    "Content-Type": "application/json",
    "Accept": "application/json",
}


def http_json(method, path, body=None, timeout=None):
    """HTTP-вызов market с замером wall-clock; не бросает исключений наружу."""
    data = None
    if body is not None:
        data = json.dumps(body, ensure_ascii=False).encode("utf-8")
    req = urllib.request.Request(MARKET + path, data=data, headers=HTTP_HEADERS, method=method)
    t0 = time.perf_counter()
    status, raw, err = None, "", None
    try:
        with urllib.request.urlopen(req, timeout=timeout or TIMEOUT) as r:
            status = r.status
            raw = r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        status = e.code
        try:
            raw = e.read().decode("utf-8", "replace")
        except Exception:
            raw = ""
        err = "HTTP %s" % e.code
    except Exception as e:  # timeout, connection reset...
        err = "%s: %s" % (type(e).__name__, str(e)[:200])
    dt_ms = (time.perf_counter() - t0) * 1000.0
    parsed = None
    if raw:
        try:
            parsed = json.loads(raw)
        except Exception:
            parsed = None
    return {"status": status, "wall_ms": round(dt_ms, 1), "json": parsed,
            "raw_head": raw[:400], "error": err}


def ch_request(sql, fmt="JSON", settings=None, timeout=None, auth=None):
    """Запрос к ClickHouse по HTTP. Возвращает статистику и (для JSON) data."""
    params = {"default_format": fmt}
    if settings:
        params.update(settings)
    url = CH_URL + "?" + urllib.parse.urlencode(params)
    headers = {"Authorization": "Basic " + (auth or CH_AUTH)}
    req = urllib.request.Request(url, data=sql.encode("utf-8"), headers=headers, method="POST")
    t0 = time.perf_counter()
    with urllib.request.urlopen(req, timeout=timeout or TIMEOUT) as r:
        body = r.read().decode("utf-8", "replace")
    wall_ms = (time.perf_counter() - t0) * 1000.0
    if fmt == "JSON":
        js = json.loads(body)
        st = js.get("statistics") or {}
        return {"wall_ms": round(wall_ms, 1), "elapsed_ms": round(float(st.get("elapsed", 0)) * 1000.0, 1),
                "read_rows": int(st.get("rows_read", 0)), "read_bytes": int(st.get("bytes_read", 0)),
                "out_rows": int(js.get("rows", 0)), "data": js.get("data", [])}
    return {"wall_ms": round(wall_ms, 1), "text": body}


def ch_timed(sql, settings=None, timeout=None):
    """CH-запрос для таблицы latency; ошибки фиксируются, не валят бенчмарк."""
    try:
        r = ch_request(sql, "JSON", settings or SVC_SETTINGS, timeout)
        return {"ok": True, **{k: r[k] for k in ("wall_ms", "elapsed_ms", "read_rows", "read_bytes", "out_rows")}}
    except urllib.error.HTTPError as e:
        raw = ""
        try:
            raw = e.read().decode("utf-8", "replace")
        except Exception:
            pass
        return {"ok": False, "error": "HTTP %s: %s" % (e.code, raw[:300])}
    except Exception as e:
        return {"ok": False, "error": "%s: %s" % (type(e).__name__, str(e)[:200])}


def ch_explain(sql, settings=None):
    """EXPLAIN indexes=1 (TSVRaw)."""
    try:
        r = ch_request("EXPLAIN indexes=1\n" + sql, "TSVRaw", settings or SVC_SETTINGS)
        return {"ok": True, "text": r["text"]}
    except urllib.error.HTTPError as e:
        try:
            raw = e.read().decode("utf-8", "replace")
        except Exception:
            raw = ""
        return {"ok": False, "error": "HTTP %s: %s" % (e.code, raw[:400])}
    except Exception as e:
        return {"ok": False, "error": "%s: %s" % (type(e).__name__, str(e)[:200])}


def psql(sql, timeout=180):
    """psql через docker compose exec (postgres в контейнере; пароль не нужен)."""
    cmd = ["docker", "compose", "exec", "-T", "postgres", "psql", "-U", os.environ["POSTGRES_SUPERUSER"],
           "-d", "ocenka_market", "-X", "-q", "-tA", "-F", "|", "-c", sql]
    t0 = time.perf_counter()
    p = subprocess.run(cmd, cwd=REPO, capture_output=True, text=True, timeout=timeout)
    return {"wall_ms": round((time.perf_counter() - t0) * 1000.0, 1),
            "stdout": p.stdout.strip(), "stderr": p.stderr.strip(), "rc": p.returncode}


def shell(cmd, timeout=30):
    try:
        p = subprocess.run(cmd, cwd=REPO, capture_output=True, text=True, timeout=timeout)
        return p.stdout.strip()
    except Exception as e:
        return "ERR: %s" % e


def summarize(vals):
    vals = [float(v) for v in vals]
    if not vals:
        return {"n": 0}
    s = sorted(vals)
    n = len(s)
    return {"n": n, "median_ms": round(statistics.median(s), 1),
            "p95_ms": round(s[max(0, math.ceil(0.95 * n) - 1)], 1),
            "min_ms": round(s[0], 1), "max_ms": round(s[-1], 1)}


# ----------------------------------------------------------------------------
# Объём данных и окружение
# ----------------------------------------------------------------------------

def volume_snapshot(tag):
    v = {"tag": tag, "ts_utc": dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")}
    # PostgreSQL
    try:
        r = psql("select (select count(*) from ads_versions), (select count(*) from ads_listings), "
                 "(select count(*) from ads_version_extras), "
                 "(select count(*) from ads_listings where current_version_id is not null)")
        parts = r["stdout"].split("|")
        if len(parts) == 4:
            v["pg"] = {"ads_versions": int(parts[0]), "ads_listings": int(parts[1]),
                       "ads_version_extras": int(parts[2]), "ads_listings_with_current": int(parts[3])}
    except Exception as e:
        v["pg_error"] = str(e)[:300]
    try:
        r = psql("select status, count(*), coalesce(sum(pages),0), coalesce(sum(rows_received),0) "
                 "from ads_backfill_scans group by status order by status")
        scans = {}
        for line in r["stdout"].splitlines():
            f = line.split("|")
            if len(f) == 4:
                scans[f[0]] = {"tasks": int(f[1]), "pages": int(f[2]), "rows_received": int(f[3])}
        v["backfill_status"] = scans
        r = psql("select category_id, coalesce(region,''), pages, rows_received, next_start_id "
                 "from ads_backfill_scans where status='running' order by priority limit 3")
        v["backfill_running"] = r["stdout"]
        r = psql("select coalesce(value,'') from ads_state where key='backfill_expected_rows'")
        v["backfill_expected_rows"] = r["stdout"]
    except Exception as e:
        v["backfill_error"] = str(e)[:300]
    try:
        r = psql("select relname, pg_size_pretty(pg_total_relation_size(relid)) from pg_stat_user_tables "
                 "where relname in ('ads_versions','ads_listings','ads_version_extras','ads_api_requests') order by relname")
        v["pg_table_sizes"] = r["stdout"].splitlines()
        r = psql("select pg_size_pretty(pg_database_size('ocenka_market'))")
        v["pg_db_size"] = r["stdout"]
    except Exception as e:
        v["pg_sizes_error"] = str(e)[:300]
    # ClickHouse (market_app: system.tables/settings доступны; parts/query_log — migrator)
    try:
        r = ch_request("select name, total_rows, total_bytes from system.tables where database='market' order by name",
                       "JSON", settings={"max_execution_time": "30"})
        v["ch_tables"] = [{"table": row["name"], "rows": int(row["total_rows"]), "bytes": int(row["total_bytes"])}
                          for row in r["data"]]
        r = ch_request("select version()", "JSON", settings={"max_execution_time": "15"})
        v["ch_version"] = r["data"][0].get("version()", "") if r["data"] else ""
        r = ch_request("select name, value from system.settings where name in "
                       "('max_execution_time','max_memory_usage','do_not_merge_across_partitions_select_final',"
                       "'max_threads','max_partitions_per_insert_block','max_query_size','optimize_read_in_order') "
                       "order by name", "JSON", settings={"max_execution_time": "15"})
        v["ch_settings_market_app"] = {row["name"]: row["value"] for row in r["data"]}
    except Exception as e:
        v["ch_error"] = str(e)[:300]
    try:
        r = ch_request("select count() as rows, uniqExact(toYYYYMM(observed_at)) as months, "
                       "uniqExact(region_code) as regions, uniqExact(city) as cities, "
                       "min(observed_at) as min_observed, max(observed_at) as max_observed, "
                       "min(ingested_at) as min_ingested, max(ingested_at) as max_ingested "
                       "from market.listings_history", "JSON", settings={"max_execution_time": "60"})
        if r["data"]:
            row = r["data"][0]
            v["ch_history"] = {"rows": int(row["rows"]), "months": int(row["months"]),
                               "regions": int(row["regions"]), "cities": int(row["cities"]),
                               "min_observed": row["min_observed"], "max_observed": row["max_observed"],
                               "min_ingested": row["min_ingested"], "max_ingested": row["max_ingested"]}
        r2 = ch_request("select (select count() from market.market_aggregates FINAL) as agg_final_rows, "
                        "(select count() from market.market_dimensions FINAL) as dim_final_rows", "JSON",
                        settings={"max_execution_time": "60"})
        if r2["data"]:
            v["ch_warehouse"] = {"aggregates_final_rows": int(r2["data"][0]["agg_final_rows"]),
                                 "dimensions_final_rows": int(r2["data"][0]["dim_final_rows"])}
    except Exception as e:
        v["ch_history_error"] = str(e)[:300]
    if MIG_AUTH:
        try:
            sql = ("select table, count() as parts, sum(rows) as r, formatReadableSize(sum(bytes_on_disk)) as disk, "
                   "round(sum(bytes_on_disk)/nullIf(sum(rows),0),1) as bpr, uniqExact(partition) as partitions "
                   "from system.parts where database='market' and active group by table "
                   "order by sum(bytes_on_disk) desc")
            r = ch_request(sql, "JSON", settings={"max_execution_time": "30"}, auth=MIG_AUTH)
            v["ch_parts"] = [{"table": row["table"], "parts": int(row["parts"]), "rows": int(row["r"]),
                              "disk": row["disk"], "bytes_per_row": float(row["bpr"] or 0),
                              "partitions": int(row["partitions"])} for row in r["data"]]
            r = ch_request("select user, elapsed, read_rows, formatReadableSize(memory_usage) as mem, "
                           "substring(query,1,120) as q from system.processes order by elapsed desc limit 10",
                           "JSON", settings={"max_execution_time": "15"}, auth=MIG_AUTH)
            v["ch_running_queries"] = r["data"]
            r = ch_request("select count() as merges from system.merges where database='market'", "JSON",
                           settings={"max_execution_time": "15"}, auth=MIG_AUTH)
            v["ch_merges"] = int(r["data"][0]["merges"]) if r["data"] else None
        except Exception as e:
            v["ch_parts_error"] = str(e)[:300]
    # ОС и сервис
    try:
        v["loadavg"] = open("/proc/loadavg").read().strip()
        v["df"] = shell(["df", "-h", "/", "/mnt/ocenka-data"]).splitlines()[-2:]
        mq = shell(["docker", "compose", "ps", "-q", "market"])
        if mq:
            v["market_started"] = shell(["docker", "inspect", "--format", "{{.State.StartedAt}}", mq])
            v["market_image_created"] = shell(["docker", "inspect", "--format", "{{.Created}}", mq])
        v["server_git"] = shell(["git", "rev-parse", "--short", "HEAD"])
        ver = http_json("GET", "/internal/v1/version")
        v["market_version"] = ver.get("json")
    except Exception as e:
        v["system_error"] = str(e)[:300]
    return v


# ----------------------------------------------------------------------------
# Описание запросов
# ----------------------------------------------------------------------------
# Каждый кейс: id, title, group, http (method/path/body) и/или ch (sql).
# HTTP-тела повторяют реальные вызовы UI/API: domain=real_estate, scope=system.

SEARCH_MSK = {"domain": "real_estate", "scope": "system",
              "filters": {"city": "Москва", "property_type": "apartment", "deal_type": "sale"},
              "sort": ["observed_at_desc"], "limit": 50}
SEARCH_MSK_FILTERED = {"domain": "real_estate", "scope": "system",
                       "filters": {"city": "Москва", "property_type": "apartment", "deal_type": "sale",
                                   "price_min": 8000000, "price_max": 25000000,
                                   "area_min": 40, "area_max": 90, "observed_from": CUTOFF},
                       "subject": {"area_m2": 60, "property_type": "apartment"},
                       "sort": ["observed_at_desc"], "limit": 50}
SEARCH_MO_LAND = {"domain": "real_estate", "scope": "system",
                  "filters": {"region_code": "МОСКОВСКАЯ ОБЛАСТЬ", "property_type": "land", "deal_type": "sale",
                              "price_min": 500000, "price_max": 5000000,
                              "area_min": 500, "area_max": 5000, "observed_from": CUTOFF},
                  "sort": ["observed_at_desc"], "limit": 50}
ANALYTICS_MSK = {"domain": "real_estate", "scope": "system",
                 "filters": {"city": "Москва", "property_type": "apartment", "deal_type": "sale"}}
ANALYTICS_RU = {"domain": "real_estate", "scope": "system",
                "filters": {"property_type": "apartment", "deal_type": "sale"}}
AGG_ALL = {"domain": "real_estate", "scope": "system"}
AGG_APT_12M = {"domain": "real_estate", "scope": "system",
               "filters": {"property_type": "apartment", "deal_type": "sale", "observed_from": CUTOFF}}
SERIES_APT_12M = {"domain": "real_estate", "scope": "system",
                  "filters": {"property_type": "apartment", "deal_type": "sale", "observed_from": CUTOFF}}
SERIES_MSK = {"domain": "real_estate", "scope": "system",
              "filters": {"city": "Москва", "property_type": "apartment", "deal_type": "sale"}}
DIM_WALLS_ALL = {"domain": "real_estate", "scope": "system", "dimension": "walls"}
DIM_WALLS_MSK = {"domain": "real_estate", "scope": "system", "dimension": "walls",
                 "filters": {"city": "Москва", "property_type": "apartment", "deal_type": "sale"}}
DISTRICTS_ALL = {"domain": "real_estate", "scope": "system"}
DISTRICTS_MSK = {"domain": "real_estate", "scope": "system",
                 "filters": {"city": "Москва", "property_type": "apartment", "deal_type": "sale"}}

# ---- SQL (эквиваленты запросов market; фильтры совпадают с BuildFilter) ----
BASE = "scope_key IN ('system') AND domain = 'real_estate'"
TIME = "ingested_at <= now64(3) AND observed_at <= now64(3)"
MSK_FILTER = "city = 'Москва' AND property_type = 'apartment' AND deal_type = 'sale'"
MSK_FILTERED = (MSK_FILTER + " AND price >= 8000000 AND price <= 25000000 "
                "AND area_m2 >= 40 AND area_m2 <= 90 "
                "AND observed_at >= toDateTime64('%s', 3, 'UTC')" % CUTOFF_SQL)
MO_LAND = ("upper(region_code) = 'МОСКОВСКАЯ ОБЛАСТЬ' AND property_type = 'land' AND deal_type = 'sale' "
           "AND price >= 500000 AND price <= 5000000 AND area_m2 >= 500 AND area_m2 <= 5000 "
           "AND observed_at >= toDateTime64('%s', 3, 'UTC')" % CUTOFF_SQL)
CH_FROM_CUTOFF = "month >= toDate('%s')" % CUTOFF_DATE

SQL_KEY_MSK = """SELECT observation_id, listing_id
FROM market.listings_history FINAL
WHERE {base} AND {time} AND {flt}
ORDER BY observed_at DESC, observation_id DESC
LIMIT 20000""".format(base=BASE, time=TIME, flt=MSK_FILTER)

SQL_KEY_MSK_ROOMS = """SELECT observation_id, listing_id
FROM market.listings_history FINAL
WHERE {base} AND {time} AND {flt} AND rooms = 2
ORDER BY observed_at DESC, observation_id DESC
LIMIT 20000""".format(base=BASE, time=TIME, flt=MSK_FILTERED)

SQL_KEY_MO_LAND = """SELECT observation_id, listing_id
FROM market.listings_history FINAL
WHERE {base} AND {time} AND {flt}
ORDER BY observed_at DESC, observation_id DESC
LIMIT 20000""".format(base=BASE, time=TIME, flt=MO_LAND)

SQL_METRICS_TMPL = """SELECT
  toInt64(count()) AS c,
  toInt64(uniqExact(listing_id)) AS u,
  toInt64(countIf(price IS NOT NULL)) AS priced,
  toDecimal64(quantileIf(0.5)(price, price IS NOT NULL), 2) AS median_price,
  toDecimal64(quantileIf(0.5)(price_per_m2, price_per_m2 IS NOT NULL), 2) AS median_ppm,
  toDecimal64(quantileIf(0.25)(price_per_m2, price_per_m2 IS NOT NULL), 2) AS p25,
  toDecimal64(quantileIf(0.75)(price_per_m2, price_per_m2 IS NOT NULL), 2) AS p75,
  min(observed_at) AS min_observed_at,
  max(observed_at) AS max_observed_at
FROM market.listings_history FINAL
WHERE {base} AND {time} AND {flt} AND currency = 'RUB'"""

SQL_METRICS_MSK = SQL_METRICS_TMPL.format(base=BASE, time=TIME, flt=MSK_FILTER)
SQL_METRICS_RU = SQL_METRICS_TMPL.format(base=BASE, time=TIME,
                                           flt="property_type = 'apartment' AND deal_type = 'sale'")

SQL_AGG_TMPL = """SELECT
  toInt64(sum(observations)) AS obs,
  toInt64(sum(listings)) AS lst,
  toDecimal64(quantileTDigestMerge(0.5)(median_price), 2) AS median_price,
  toDecimal64(quantileTDigestMerge(0.5)(median_price_per_m2), 2) AS median_ppm,
  toDecimal64(quantileTDigestMerge(0.25)(p25_price_per_m2), 2) AS p25,
  toDecimal64(quantileTDigestMerge(0.75)(p75_price_per_m2), 2) AS p75,
  if(sum(observations) > 0, sum(price_sum) / sum(observations), 0) AS avg_price,
  if(sum(observations) > 0, sum(ppm_sum) / sum(observations), 0) AS avg_ppm,
  toInt64(uniqExact(month)) AS months,
  min(month) AS min_month,
  max(month) AS max_month
FROM market.market_aggregates FINAL
WHERE {base} AND {extra} AND currency = 'RUB'"""

SQL_AGG_ALL = SQL_AGG_TMPL.format(base=BASE, extra="1 = 1")
SQL_AGG_APT_12M = SQL_AGG_TMPL.format(base=BASE,
                                      extra="property_type = 'apartment' AND deal_type = 'sale' AND " + CH_FROM_CUTOFF)

SQL_SERIES_AGG = """SELECT
  toString(month) AS m,
  toInt64(sum(observations)) AS c,
  toFloat64(quantileTDigestMerge(0.5)(median_price_per_m2)) AS med
FROM market.market_aggregates FINAL
WHERE {base} AND property_type = 'apartment' AND deal_type = 'sale' AND {from}
GROUP BY month ORDER BY month""".format(base=BASE, **{"from": CH_FROM_CUTOFF})

SQL_SERIES_HIST_MSK = """SELECT
  toString(toStartOfMonth(observed_at)) AS m,
  toInt64(count()) AS c,
  toFloat64(quantileTDigest(0.5)(toFloat64(price_per_m2))) AS med
FROM (
  SELECT observation_id, observed_at, ingested_at, price_per_m2, property_type
  FROM market.listings_history FINAL
  WHERE {base} AND {time} AND {flt} AND price_per_m2 IS NOT NULL
  ORDER BY observation_id, observed_at DESC, ingested_at DESC
  LIMIT 1 BY observation_id
)
GROUP BY m ORDER BY m""".format(base=BASE, time=TIME, flt=MSK_FILTER)

SQL_DIM_WALLS_AGG = """SELECT value AS k, toInt64(sum(observations)) AS c,
  toFloat64(quantileTDigestMerge(0.5)(median_price_per_m2)) AS med,
  if(sum(observations) > 0, sum(ppm_sum) / sum(observations), 0) AS avg_ppm
FROM market.market_dimensions FINAL
WHERE dimension = 'walls' AND {base}
GROUP BY value ORDER BY c DESC LIMIT 20""".format(base=BASE)

SQL_DIM_WALLS_HIST_MSK = """SELECT value AS k, toInt64(count()) AS c,
  toFloat64(quantileTDigest(0.5)(toFloat64(price_per_m2))) AS med,
  if(count() > 0, toFloat64(sum(price_per_m2)) / count(), 0) AS avg_ppm
FROM (
  SELECT observation_id, observed_at, ingested_at, price_per_m2,
         wall_material, condition, year_built, rooms, price, area_m2, district,
         if(wall_material = '', 'не указано', wall_material) AS value
  FROM market.listings_history FINAL
  WHERE {base} AND {time} AND {flt} AND price_per_m2 IS NOT NULL
  ORDER BY observation_id, observed_at DESC, ingested_at DESC
  LIMIT 1 BY observation_id
)
GROUP BY value ORDER BY c DESC LIMIT 20""".format(base=BASE, time=TIME, flt=MSK_FILTER)

SQL_DISTRICTS_AGG = """SELECT value AS district, toInt64(sum(observations)) AS c,
  toDecimal64(minMerge(min_price_per_m2), 2) AS min_ppm,
  toDecimal64(quantileTDigestMerge(0.5)(median_price_per_m2), 2) AS median_ppm,
  toDecimal64(maxMerge(max_price_per_m2), 2) AS max_ppm
FROM market.market_dimensions FINAL
WHERE dimension = 'district' AND {base}
GROUP BY value HAVING c > 0 ORDER BY c DESC LIMIT 100""".format(base=BASE)

SQL_DISTRICTS_HIST_MSK = """SELECT district, toInt64(count()) AS c,
  toDecimal64(min(price_per_m2), 2) AS min_ppm,
  toDecimal64(quantileIf(0.5)(price_per_m2, price_per_m2 IS NOT NULL), 2) AS median_ppm,
  toDecimal64(max(price_per_m2), 2) AS max_ppm
FROM market.listings_history
WHERE {base} AND {time} AND {flt} AND currency = 'RUB' AND district != ''
GROUP BY district HAVING c > 0 ORDER BY c DESC LIMIT 100""".format(base=BASE, time=TIME, flt=MSK_FILTER)

# Контрольные (diagnostics): те же чтения без FINAL и срез витрины по региону.
SQL_DIAG_KEY_MSK_NOFINAL = SQL_KEY_MSK.replace(" FINAL", "")
SQL_DIAG_ANALYTICS_MSK_NOFINAL = SQL_METRICS_MSK.replace(" FINAL", "")
SQL_DIAG_KEY_MO_UPPER_NOFINAL = SQL_KEY_MO_LAND.replace(" FINAL", "")
SQL_DIAG_KEY_MO_REGION_NOFINAL = (SQL_KEY_MO_LAND.replace(" FINAL", "")
                                  .replace("upper(region_code) = 'МОСКОВСКАЯ ОБЛАСТЬ'", "region_code = 'МОСКОВСКАЯ ОБЛАСТЬ'"))
REGION_ID_MSK = zlib.crc32("МОСКВА".encode("utf-8")) & 0xFFFFFFFF
SQL_DIAG_AGG_MSK_REGION = SQL_AGG_TMPL.format(
    base="region_id = %d AND property_type = 'apartment' AND deal_type = 'sale'" % REGION_ID_MSK,
    extra="1 = 1")

CASES = [
    {"id": "search_msk_apartment_sale", "group": "search",
     "title": "Поиск: Москва, квартиры, sale",
     "http": ("POST", "/internal/v1/search", SEARCH_MSK),
     "ch": [("key-запрос кандидатов (FINAL, LIMIT 20000)", SQL_KEY_MSK)]},
    {"id": "search_msk_apartment_sale_filters", "group": "search",
     "title": "Поиск: Москва, квартиры sale, цена 8–25 млн, площадь 40–90 м², 12 мес (rooms=2 — только CH)",
     "http": ("POST", "/internal/v1/search", SEARCH_MSK_FILTERED),
     "ch": [("key-запрос с ценой/площадью/rooms=2 (FINAL)", SQL_KEY_MSK_ROOMS)]},
    {"id": "search_mo_land_sale_filters", "group": "search",
     "title": "Поиск: Московская область, земля sale, цена 0,5–5 млн, площадь 500–5000 м², 12 мес",
     "http": ("POST", "/internal/v1/search", SEARCH_MO_LAND),
     "ch": [("key-запрос (FINAL, upper(region_code))", SQL_KEY_MO_LAND)]},
    {"id": "search_msk_apartment_sale_page2", "group": "search",
     "title": "Поиск: Москва, квартиры sale — страница 2 (cursor)",
     "http": ("POST", "/internal/v1/search", None),  # body подставляется cursor'ом из preflight
     "ch": []},
    {"id": "analytics_msk_apartment_sale", "group": "analytics",
     "title": "Аналитика по истории: Москва, квартиры sale",
     "http": ("POST", "/internal/v1/analytics", ANALYTICS_MSK),
     "ch": [("metrics-запрос (FINAL, quantileIf)", SQL_METRICS_MSK)]},
    {"id": "analytics_ru_apartment_sale", "group": "analytics",
     "title": "Аналитика по истории: все регионы, квартиры sale",
     "http": ("POST", "/internal/v1/analytics", ANALYTICS_RU),
     "ch": [("metrics-запрос (FINAL, quantileIf)", SQL_METRICS_RU)]},
    {"id": "aggregated_all", "group": "aggregated",
     "title": "Сводка рынка (витрина): весь real_estate",
     "http": ("POST", "/internal/v1/analytics/aggregated", AGG_ALL),
     "ch": [("metrics по market_aggregates FINAL", SQL_AGG_ALL)]},
    {"id": "aggregated_apartment_sale_12m", "group": "aggregated",
     "title": "Сводка рынка (витрина): квартиры sale, 12 мес",
     "http": ("POST", "/internal/v1/analytics/aggregated", AGG_APT_12M),
     "ch": [("metrics по market_aggregates FINAL (12 мес)", SQL_AGG_APT_12M)]},
    {"id": "series_apartment_sale_12m", "group": "series",
     "title": "Series (витрина): квартиры sale, 12 мес",
     "http": ("POST", "/internal/v1/analytics/series", SERIES_APT_12M),
     "ch": [("месячный ряд по market_aggregates FINAL", SQL_SERIES_AGG)]},
    {"id": "series_msk_apartment_sale", "group": "series",
     "title": "Series с фильтром city: Москва, квартиры sale → history-v1",
     "http": ("POST", "/internal/v1/analytics/series", SERIES_MSK),
     "ch": [("месячный ряд по истории (FINAL, LIMIT 1 BY)", SQL_SERIES_HIST_MSK)]},
    {"id": "dimensions_walls_all", "group": "dimensions",
     "title": "Dimensions walls (витрина): весь real_estate",
     "http": ("POST", "/internal/v1/analytics/dimensions", DIM_WALLS_ALL),
     "ch": [("срез walls по market_dimensions FINAL", SQL_DIM_WALLS_AGG)]},
    {"id": "dimensions_walls_msk", "group": "dimensions",
     "title": "Dimensions walls с city: Москва, квартиры sale → history-v1",
     "http": ("POST", "/internal/v1/analytics/dimensions", DIM_WALLS_MSK),
     "ch": [("срез walls по истории (FINAL, LIMIT 1 BY)", SQL_DIM_WALLS_HIST_MSK)]},
    {"id": "districts_all", "group": "price_stats",
     "title": "Диапазоны цен по районам (витрина): весь real_estate",
     "http": ("POST", "/internal/v1/analytics/districts", DISTRICTS_ALL),
     "ch": [("district-срез по market_dimensions FINAL", SQL_DISTRICTS_AGG)]},
    {"id": "districts_msk_apartment_sale", "group": "price_stats",
     "title": "Диапазоны цен по районам с city: Москва, квартиры sale → history",
     "http": ("POST", "/internal/v1/analytics/districts", DISTRICTS_MSK),
     "ch": [("district-срез по истории (без FINAL)", SQL_DISTRICTS_HIST_MSK)]},
]

if not SKIP_ADS:
    CASES.append({"id": "ads_overview_admin", "group": "admin",
                  "title": "Админ-обзор ADS: GET /internal/v1/ads/overview (PG, много запросов)",
                  "http": ("GET", "/internal/v1/ads/overview", None), "ch": [], "no_warmup": True})

DIAGNOSTICS = [
    ("diag_key_msk_apartment_sale_nofinal", "Контроль: key-запрос Москва без FINAL", SQL_DIAG_KEY_MSK_NOFINAL),
    ("diag_analytics_msk_apartment_sale_nofinal", "Контроль: аналитика Москва без FINAL", SQL_DIAG_ANALYTICS_MSK_NOFINAL),
    ("diag_key_mo_land_upper_nofinal", "Контроль: земля МО без FINAL, upper(region_code)", SQL_DIAG_KEY_MO_UPPER_NOFINAL),
    ("diag_key_mo_land_region_nofinal", "Контроль: земля МО без FINAL, region_code (индекс)", SQL_DIAG_KEY_MO_REGION_NOFINAL),
    ("diag_aggregated_msk_region", "Контроль: срез витрины по Москве (region_id=%d), квартиры sale" % REGION_ID_MSK,
     SQL_DIAG_AGG_MSK_REGION),
]


def extract_sample(case_id, response_json, raw_head):
    """Короткая выборка полей ответа для отчёта (размер выборки/метод/ошибка)."""
    if not isinstance(response_json, dict):
        return {"raw": (raw_head or "")[:200]}
    d = response_json
    out = {}
    if "candidates" in d and "items" in d:
        out.update({"items": len(d.get("items") or []), "candidates": d.get("candidates"),
                    "truncated": d.get("truncated"), "limit": d.get("limit"),
                    "has_next_cursor": bool(d.get("next_cursor"))})
    if "unique_listings" in d and "median_price" in d:
        out.update({"count": d.get("count"), "unique_listings": d.get("unique_listings"),
                    "median_price": d.get("median_price"), "median_price_per_m2": d.get("median_price_per_m2"),
                    "currency": d.get("currency"), "method": d.get("method"),
                    "months": d.get("months")})
    if "months" in d and isinstance(d.get("months"), list) and "property_types" in d:
        months = d.get("months") or []
        out.update({"method": d.get("method"), "months": len(months),
                    "sum_month_counts": sum(int(x.get("count", 0)) for x in months),
                    "property_types": len(d.get("property_types") or [])})
    if "dimension" in d and "items" in d:
        out.update({"method": d.get("method"), "dimension": d.get("dimension"),
                    "items": len(d.get("items") or [])})
    if "items" in d and "currency" in d and "candidates" not in d:
        out.update({"items": len(d.get("items") or []), "currency": d.get("currency"),
                    "algorithm_version": d.get("algorithm_version")})
    if "backfill" in d:
        b = d.get("backfill") or {}
        out.update({"backfill_status": b.get("status"), "rows_received": b.get("rows_received"),
                    "progress_percent": b.get("progress_percent"),
                    "listings_total": (d.get("listings") or {}).get("total")})
    if d.get("status") and d.get("detail"):
        out.update({"error_code": d.get("code"), "error_detail": str(d.get("detail"))[:200]})
    if not out:
        out = {"keys": sorted(d.keys())[:12]}
    return out


def run_http_case(case, body_override=None):
    method, path, body = case["http"]
    if body_override is not None:
        body = body_override
    warm = 0 if case.get("no_warmup") else WARMUP
    for _ in range(warm):
        http_json(method, path, body)
    runs = []
    for i in range(RUNS):
        r = http_json(method, path, body)
        runs.append({"i": i + 1, "wall_ms": r["wall_ms"], "status": r["status"],
                     "sample": extract_sample(case["id"], r["json"], r["raw_head"]),
                     "error": r["error"]})
    ok_times = [x["wall_ms"] for x in runs]
    return {"summary": summarize(ok_times), "runs": runs,
            "statuses": [x["status"] for x in runs],
            "sample": runs[-1]["sample"] if runs else {}}


def run_ch_case(title, sql, warm=None, runs=None):
    warm = WARMUP if warm is None else warm
    runs = RUNS if runs is None else runs
    for _ in range(warm):
        ch_timed(sql)
    rr = []
    for i in range(runs):
        r = ch_timed(sql)
        rr.append({"i": i + 1, **r})
    ok = [x for x in rr if x.get("ok")]
    s = {"summary": summarize([x["elapsed_ms"] for x in ok]) if ok else {"n": 0},
         "read_rows": int(statistics.median([x["read_rows"] for x in ok])) if ok else None,
         "read_bytes": int(statistics.median([x["read_bytes"] for x in ok])) if ok else None,
         "out_rows": int(statistics.median([x["out_rows"] for x in ok])) if ok else None,
         "errors": [x.get("error") for x in rr if not x.get("ok")],
         "runs": rr}
    return s


# ----------------------------------------------------------------------------
# Preflight: курсор для страницы 2, id для EXPLAIN детального запроса
# ----------------------------------------------------------------------------

preflight = {}
page2_body = None
try:
    r = http_json("POST", "/internal/v1/search", SEARCH_MSK)
    js = r.get("json") or {}
    cur = js.get("next_cursor")
    preflight["search_page1"] = {"status": r["status"], "wall_ms": r["wall_ms"],
                                 "candidates": js.get("candidates"), "has_next_cursor": bool(cur)}
    if cur:
        page2_body = dict(SEARCH_MSK)
        page2_body["cursor"] = cur
except Exception as e:
    preflight["error"] = str(e)[:300]

# ----------------------------------------------------------------------------
# Основной прогон
# ----------------------------------------------------------------------------

print("== Ocenka analytics benchmark ==", flush=True)
print("UTC %s | runs=%d warmup=%d timeout=%ss | market=%s | cutoff12m=%s" % (START_ISO, RUNS, WARMUP, TIMEOUT, MARKET, CUTOFF), flush=True)
volume_start = volume_snapshot("start")
print("volume start: PG versions=%s listings=%s; CH rows=%s months=%s regions=%s" % (
    (volume_start.get("pg") or {}).get("ads_versions"), (volume_start.get("pg") or {}).get("ads_listings"),
    (volume_start.get("ch_history") or {}).get("rows"), (volume_start.get("ch_history") or {}).get("months"),
    (volume_start.get("ch_history") or {}).get("regions")), flush=True)

results = []
for case in CASES:
    res = {"id": case["id"], "group": case["group"], "title": case["title"], "notes": case.get("notes", "")}
    body_override = page2_body if case["id"] == "search_msk_apartment_sale_page2" else None
    if case["id"] == "search_msk_apartment_sale_page2" and body_override is None:
        res["http"] = {"summary": {"n": 0}, "runs": [], "error": "нет next_cursor от page1"}
    else:
        res["http"] = run_http_case(case, body_override)
    res["ch"] = []
    for title, sql in case.get("ch", []):
        res["ch"].append({"title": title, "stats": run_ch_case(title, sql)})
    results.append(res)
    hs = res["http"]["summary"]
    hms = "n/a" if not hs.get("n") else "med=%.0f p95=%.0f ms status=%s" % (hs["median_ms"], hs["p95_ms"], res["http"].get("statuses"))
    print("  %-38s HTTP %-36s | CH: %d" % (case["id"], hms, len(res["ch"])), flush=True)

# Диагностические (контрольные) варианты — по 3 прогона, без прогрева (быстрые).
diagnostics = []
for did, dtitle, sql in DIAGNOSTICS:
    st = run_ch_case(dtitle, sql, warm=0, runs=min(3, max(1, RUNS)))
    diagnostics.append({"id": did, "title": dtitle, "stats": st})
    s = st["summary"]
    print("  %-46s CH med=%.0f p95=%.0f ms read_rows=%s" % (
        did, s.get("median_ms", 0), s.get("p95_ms", 0), st.get("read_rows")), flush=True)

# ----------------------------------------------------------------------------
# EXPLAIN / EXPLAIN ANALYZE
# ----------------------------------------------------------------------------

plans = {"ch": {}, "pg": {}}
if DO_EXPLAIN:
    print("== EXPLAIN ==", flush=True)
    # 50 id из выборки Москва для плана detail-запроса (в реальном поиске их 2000).
    ids50 = []
    try:
        r = ch_request("select observation_id from market.listings_history where %s and %s limit 50" % (BASE, MSK_FILTER),
                       "JSON", settings={"max_execution_time": "60"})
        ids50 = [row["observation_id"] for row in r["data"]]
    except Exception:
        pass
    in50 = ",".join("'" + i.replace("'", "''") + "'" for i in ids50)
    DETAIL_COLS = ("observation_id, listing_id, scope_key, scope_kind, tenant_id, domain, source_code, "
                   "external_id, source_url, observed_at, published_at, ingested_at, batch_id, "
                   "toInt32(schema_version) AS schema_version, toInt32(normalization_version) AS normalization_version, "
                   "payload_sha256, region_id, region_code, city_id, city, district, address, lat, lon, h3_cell, "
                   "property_type, deal_type, price_kind, price, currency, price_per_m2, price_per_m2_derived, "
                   "area_m2, area_unit, rooms, floor, floors_total, year_built, wall_material, condition, "
                   "quality_score, quality_flags, is_active")
    ch_explains = [
        ("key_msk_apartment_sale_final", SQL_KEY_MSK),
        ("key_msk_apartment_sale_nofinal", SQL_DIAG_KEY_MSK_NOFINAL),
        ("key_msk_apartment_sale_12m_final", SQL_KEY_MSK_ROOMS),
        ("key_msk_apartment_sale_12m_nofinal", SQL_KEY_MSK_ROOMS.replace(" FINAL", "")),
        ("key_mo_land_upper_12m_nofinal", SQL_DIAG_KEY_MO_UPPER_NOFINAL),
        ("key_mo_land_region_12m_nofinal", SQL_DIAG_KEY_MO_REGION_NOFINAL),
        ("detail_msk_apartment_sale_final_50ids", "SELECT %s FROM market.listings_history FINAL "
         "WHERE observation_id IN (%s) AND scope_key IN ('system') "
         "ORDER BY observation_id, observed_at DESC, ingested_at DESC LIMIT 1 BY observation_id" % (DETAIL_COLS, in50)),
        ("analytics_msk_apartment_sale_final", SQL_METRICS_MSK),
        ("analytics_msk_apartment_sale_nofinal", SQL_DIAG_ANALYTICS_MSK_NOFINAL),
        ("aggregated_all_final", SQL_AGG_ALL),
        ("aggregated_apartment_sale_12m_final", SQL_AGG_APT_12M),
        ("dimensions_walls_all_final", SQL_DIM_WALLS_AGG),
    ]
    for name, sql in ch_explains:
        r = ch_explain(sql)
        plans["ch"][name] = r
        if r.get("ok"):
            lines = r["text"].splitlines()
            used = [l.strip() for l in lines if re.search(r"(Parts:|Granules:|Name: idx_|ReadFromMergeTree)", l)]
            print("  CH %-42s %s" % (name, "; ".join(used[:6])[:220]), flush=True)
        else:
            print("  CH %-42s ERR %s" % (name, r.get("error")), flush=True)

    pg_queries = [
        ("ads_overview_by_source",
         "SELECT s.source_id, s.code, s.name, "
         "count(l.id) FILTER (WHERE l.current_version_id IS NOT NULL), "
         "count(l.id) FILTER (WHERE l.current_version_id IS NOT NULL AND l.first_seen_at > now() - interval '24 hours'), "
         "count(v.id) FROM ads_sources s LEFT JOIN ads_listings l ON l.source_id = s.source_id "
         "LEFT JOIN ads_versions v ON v.listing_id = l.id GROUP BY s.source_id, s.code, s.name ORDER BY s.source_id"),
        ("ads_overview_quality",
         "SELECT count(*), count(*) FILTER (WHERE 'missing_price' = ANY(quality_flags)), "
         "count(*) FILTER (WHERE 'missing_area' = ANY(quality_flags)), "
         "count(*) FILTER (WHERE 'missing_coords' = ANY(quality_flags)), "
         "count(*) FILTER (WHERE quality_flags && ARRAY['price_anomaly','price_per_m2_anomaly','area_anomaly','rooms_anomaly']), "
         "count(*) FILTER (WHERE 'unknown_deal' = ANY(quality_flags)), "
         "count(*) FILTER (WHERE quality_score < 60) FROM ads_versions"),
        ("ads_overview_by_category",
         "SELECT c.category_id, c.name, COALESCE(x.cnt, 0) FROM ads_categories c LEFT JOIN "
         "(SELECT v.category_id, count(*) AS cnt FROM ads_listings l JOIN ads_versions v ON v.id = l.current_version_id "
         "WHERE v.category_id IS NOT NULL GROUP BY v.category_id) x ON x.category_id = c.category_id ORDER BY c.category_id"),
        ("ads_overview_listings_counts",
         "SELECT (SELECT count(*) FROM ads_listings WHERE current_version_id IS NOT NULL), "
         "(SELECT count(*) FROM ads_listings WHERE current_version_id IS NOT NULL AND first_seen_at > now() - interval '24 hours'), "
         "(SELECT count(*) FROM ads_versions)"),
    ]
    for name, sql in pg_queries:
        try:
            r = psql("set statement_timeout='90s'; explain (analyze, buffers) " + sql, timeout=180)
            text = r["stdout"] + ("\n" + r["stderr"] if r["stderr"] else "")
            m = re.search(r"Execution Time: ([0-9.]+) ms", text)
            ex = float(m.group(1)) if m else None
            plans["pg"][name] = {"ok": r["rc"] == 0, "execution_time_ms": ex, "text": text[:14000],
                                 "wall_ms": r["wall_ms"]}
            print("  PG %-42s execution_time=%s ms (wall %.0f)" % (name, ex, r["wall_ms"]), flush=True)
        except Exception as e:
            plans["pg"][name] = {"ok": False, "error": str(e)[:300]}
            print("  PG %-42s ERR %s" % (name, str(e)[:200]), flush=True)

# ----------------------------------------------------------------------------
# system.query_log за окно замера (migrator, только чтение)
# ----------------------------------------------------------------------------

query_log = []
if MIG_AUTH:
    time.sleep(3)
    try:
        ql = ("select event_time, type, query_duration_ms, read_rows, read_bytes, memory_usage, "
              "result_rows, exception_code, query_id, substring(query,1,500) as query "
              "from system.query_log where event_time >= toDateTime('%s') and event_time <= now() "
              "and query not like '%%system.query_log%%' "
              "and (query_duration_ms >= 50 or exception_code != 0) "
              "order by event_time" % START_SQL)
        r = ch_request(ql, "JSON", settings={"max_execution_time": "60"}, auth=MIG_AUTH)
        query_log = r["data"]
        print("query_log: %d записей за окно" % len(query_log), flush=True)
    except Exception as e:
        print("query_log: ошибка %s" % str(e)[:200], flush=True)

volume_end = volume_snapshot("end")
finished = dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

meta = {
    "script": "scripts/server/ocenka-analytics-benchmark.sh",
    "started_utc": START_ISO, "finished_utc": finished,
    "runs": RUNS, "warmup": WARMUP, "timeout_s": TIMEOUT,
    "cutoff_12m_utc": CUTOFF, "tenant": TENANT, "market_url": MARKET,
    "service_settings": SVC_SETTINGS, "region_id_msk": REGION_ID_MSK,
    "read_only": True,
    "note": "Замер параллельно с backfill ADS и фоновыми merge/проверками на HDD; латентности включают конкуренцию за I/O.",
}
out = {"meta": meta, "preflight": preflight, "volume_start": volume_start, "volume_end": volume_end,
       "results": results, "diagnostics": diagnostics, "plans": plans, "query_log": query_log}

with open(OUT, "w", encoding="utf-8") as f:
    json.dump(out, f, ensure_ascii=False, indent=1)

# Краткая сводка в stdout (Markdown-таблица).
print("\n== LATENCY (ms; n=%d, p95 nearest-rank; HTTP wall / CH server elapsed) ==" % RUNS)
print("| case | HTTP med | HTTP p95 | CH med | CH p95 | sample |")
print("|---|---:|---:|---:|---:|---|")
for res in results:
    hs = (res.get("http") or {}).get("summary") or {}
    ch0 = (res.get("ch") or [{}])[0].get("stats", {}).get("summary", {}) if res.get("ch") else {}
    sample = json.dumps((res.get("http") or {}).get("sample", {}), ensure_ascii=False)[:110]
    def fmt(x):
        return "" if x is None or not isinstance(x, (int, float)) else "%.0f" % x
    print("| %s | %s | %s | %s | %s | %s |" % (res["id"], fmt(hs.get("median_ms")), fmt(hs.get("p95_ms")),
                                               fmt(ch0.get("median_ms")), fmt(ch0.get("p95_ms")), sample))
print("\nJSON: %s" % OUT)
PY
rc=$?
echo "== benchmark finished (rc=$rc) =="
exit $rc
