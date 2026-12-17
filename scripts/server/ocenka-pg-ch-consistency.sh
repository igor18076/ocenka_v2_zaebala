#!/usr/bin/env bash
# Ocenka — сверка согласованности PostgreSQL (ads_*) и ClickHouse market.listings_history.
#
# ТОЛЬКО ЧТЕНИЕ (SELECT / FINAL / system.tables, чтение CSV орфанов). Ничего не
# меняет в PG/CH/файлах. Exit 0 — PASS, exit 1 — FAIL.
#
# Запуск на сервере от root (root нужен для чтения state/orphans/*.csv):
#   sudo /opt/ocenka/scripts/server/ocenka-pg-ch-consistency.sh
#
# Что проверяется:
#   1. Общие счётчики: PG count(ads_versions) vs CH count(listings_history FINAL);
#      PG count(ads_listings) vs CH uniqExact(listing_id); дубли observation_id
#      в CH FINAL (должно быть 0); уникальность (source_id, avitoid, version_month)
#      в PG.
#   2. Сироты PG: ads_listings без версий (по listing_id и по source_id+avitoid),
#      ads_version_extras без версии/без listing, версии без listing.
#   3. Разрезы: домены (real_estate/vehicle), типы (property_type), категории PG.
#   4. Удалённые ранее orphan listings (CSV из state/orphans): их listing_id
#      не должны присутствовать в CH (ни физически, ни после FINAL).
#   5. Выборки: 200 observation_id/listing_id из PG (старше 2 минут) → наличие
#      и совпадение listing_id в CH; 200 observation_id/listing_id из CH
#      (ingested_at старше 2 минут) → наличие версии/листинга в PG и совпадение
#      детерминированного observation_id.
#
# Активная страница скана ADS даёт транзиентное расхождение: воркер пишет
# PostgreSQL-батч, затем проецирует его в ClickHouse; между count(*) с двух
# сторон и во время запроса могут появляться новые строки (до 1000 строк на
# страницу скана + оценка скорости записи × окно между замерами). Поэтому для
# счётчиков используется допуск:
#   TOLERANCE = IN_FLIGHT_PAGES×1000 + RATE_PER_SEC×|середина(PG)-середина(CH)|
# где RATE_PER_SEC = count(ads_versions WHERE created_at > now()-120s)/120.
# Структурные проверки (дубли, сироты, выборки, удалённые орфаны) — без допуска.
# Точное совпадение счётчиков при этом ожидается, но не требуется: PASS по
# счётчикам означает |diff| <= TOLERANCE И отсутствие структурных расхождений.
# Переопределения: OCENKA_IN_FLIGHT_PAGES (2), OCENKA_SCAN_PAGE_ROWS (1000),
# OCENKA_SAMPLE_N (200), OCENKA_ORPHAN_CSV_DIR.

set -uo pipefail

REPO_DIR="${OCENKA_REPO_DIR:-/opt/ocenka}"
if [ ! -f "$REPO_DIR/compose.yaml" ]; then
  REPO_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." 2>/dev/null && pwd || true)"
fi
[ -f "$REPO_DIR/compose.yaml" ] || { echo "ERROR: compose.yaml not found (REPO_DIR=$REPO_DIR)" >&2; exit 2; }
cd "$REPO_DIR" || exit 2
set -a; . ./.env; set +a

IN_FLIGHT_PAGES="${OCENKA_IN_FLIGHT_PAGES:-2}"
PAGE_ROWS="${OCENKA_SCAN_PAGE_ROWS:-1000}"
SAMPLE_N="${OCENKA_SAMPLE_N:-200}"
ORPHAN_CSV_DIR="${OCENKA_ORPHAN_CSV_DIR:-/mnt/ocenka-data/backups/ocenka/state/orphans}"
TMPDIR="$(mktemp -d /tmp/ocenka-consistency.XXXXXX)" || exit 2
trap 'rm -rf "$TMPDIR"' EXIT

PSQL=(docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -X -tA -F '|')
CH=(docker compose exec -T clickhouse clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" -q)

pg() {
  local out
  if ! out="$("${PSQL[@]}" -c "$1" </dev/null 2>"$TMPDIR/pg.err")"; then
    echo "PG ERROR: $(head -c 400 "$TMPDIR/pg.err" | tr '\n' ' ')" >&2
    return 1
  fi
  printf '%s\n' "$out"
}
chq() {
  local out
  if ! out="$("${CH[@]}" "$1" </dev/null 2>"$TMPDIR/ch.err")"; then
    echo "CH ERROR: $(head -c 400 "$TMPDIR/ch.err" | tr '\n' ' ')" >&2
    return 1
  fi
  printf '%s\n' "$out"
}
epoch() { date +%s.%N; }

FAIL=0
fail() { FAIL=1; echo "  FAIL: $*"; }
ok() { echo "  OK: $*"; }

echo "== Ocenka PostgreSQL ↔ ClickHouse consistency =="
echo "UTC: $(date -u '+%Y-%m-%dT%H:%M:%SZ')   host: $(hostname)   user: $(id -un)"
echo

# ---------------------------------------------------------------------------
# 1. Общие счётчики (с замером времени и допуском на активную страницу скана)
# ---------------------------------------------------------------------------
t0="$(epoch)"
PG_VERSIONS="$(pg "SELECT count(*) FROM ads_versions;")"
t1="$(epoch)"
read -r CH_ROWS CH_UNIQ_OBS CH_UNIQ_LISTINGS <<<"$(chq "SELECT count(), uniqExact(observation_id), uniqExact(listing_id) FROM market.listings_history FINAL;")"
t2="$(epoch)"
PG_LISTINGS="$(pg "SELECT count(*) FROM ads_listings;")"
PG_EXTRAS="$(pg "SELECT count(*) FROM ads_version_extras;")"
PG_PRICE_ROWS="$(pg "SELECT count(*) FROM ads_price_history;")"
PG_ACTUAL_CHECKS="$(pg "SELECT count(*) FROM ads_actual_checks;")"
RATE_COUNT="$(pg "SELECT count(*) FROM ads_versions WHERE created_at > now() - interval '120 seconds';")"
RATE_COUNT="${RATE_COUNT:-0}"

read -r PG_MID CH_MID WINDOW RATE_PER_SEC TOLERANCE <<<"$(awk -v a="$t0" -v b="$t1" -v c="$t2" -v r="$RATE_COUNT" -v pages="$IN_FLIGHT_PAGES" -v page="$PAGE_ROWS" 'BEGIN{
  pm=(a+b)/2; cm=(b+c)/2; w=pm-cm; if(w<0)w=-w;
  rate=r/120.0; tol=pages*page + rate*w; if(tol<page) tol=page;
  printf "%.2f %.2f %.2f %.2f %d", pm, cm, w, rate, int(tol+0.999);
}')"
VERSION_DIFF=$(( ${CH_ROWS:-0} - ${PG_VERSIONS:-0} ))
LISTING_DIFF=$(( ${CH_UNIQ_LISTINGS:-0} - ${PG_LISTINGS:-0} ))

echo "-- Общие счётчики --"
printf '%-28s %14s %14s %12s\n' "metric" "PostgreSQL" "ClickHouse" "diff(CH-PG)"
printf '%-28s %14s %14s %12s\n' "versions / history FINAL rows" "${PG_VERSIONS:-?}" "${CH_ROWS:-?}" "$VERSION_DIFF"
printf '%-28s %14s %14s %12s\n' "listings / uniq listing_id" "${PG_LISTINGS:-?}" "${CH_UNIQ_LISTINGS:-?}" "$LISTING_DIFF"
printf '%-28s %14s %14s %12s\n' "uniq observation_id" "-" "${CH_UNIQ_OBS:-?}" "-"
echo "PG extras=$PG_EXTRAS price_history=$PG_PRICE_ROWS actual_checks=$PG_ACTUAL_CHECKS"
echo "count window: PG_mid=$(printf '%.2f' "$PG_MID")s CH_mid=$(printf '%.2f' "$CH_MID")s |delta|=${WINDOW}s; write rate=${RATE_PER_SEC} versions/s"
echo "tolerance=${TOLERANCE} rows = ${IN_FLIGHT_PAGES} pages×${PAGE_ROWS} + ceil(rate×window) (in-flight page + drift)"
# Для отчёта сохраняем.
printf 'PG_VERSIONS=%s\nCH_ROWS=%s\nVERSION_DIFF=%s\nTOLERANCE=%s\nRATE_PER_SEC=%s\nCOUNT_WINDOW_SEC=%s\nPG_LISTINGS=%s\nCH_UNIQ_LISTINGS=%s\nLISTING_DIFF=%s\n' \
  "$PG_VERSIONS" "$CH_ROWS" "$VERSION_DIFF" "$TOLERANCE" "$RATE_PER_SEC" "$WINDOW" "$PG_LISTINGS" "$CH_UNIQ_LISTINGS" "$LISTING_DIFF" > "$TMPDIR/counts.env"

if [ "${CH_ROWS:-0}" = "${CH_UNIQ_OBS:-0}" ] 2>/dev/null; then
  ok "CH FINAL: rows == uniq observation_id ($CH_ROWS)"
else
  fail "CH FINAL: rows=$CH_ROWS != uniq observation_id=${CH_UNIQ_OBS:-?} (дубли observation_id или ошибка запроса)"
fi
if [ "$VERSION_DIFF" -le "$TOLERANCE" ] 2>/dev/null && [ "$VERSION_DIFF" -ge $(( -TOLERANCE )) ] 2>/dev/null; then
  ok "versions: |diff|=$([ "$VERSION_DIFF" -lt 0 ] && echo $(( -VERSION_DIFF )) || echo "$VERSION_DIFF") <= tolerance $TOLERANCE"
else
  fail "versions: diff=$VERSION_DIFF вне допуска $TOLERANCE (PG=$PG_VERSIONS CH=$CH_ROWS)"
fi
if [ "$LISTING_DIFF" -le "$TOLERANCE" ] 2>/dev/null && [ "$LISTING_DIFF" -ge $(( -TOLERANCE )) ] 2>/dev/null; then
  ok "listings: |diff|=$([ "$LISTING_DIFF" -lt 0 ] && echo $(( -LISTING_DIFF )) || echo "$LISTING_DIFF") <= tolerance $TOLERANCE"
else
  fail "listings: diff=$LISTING_DIFF вне допуска $TOLERANCE (PG=$PG_LISTINGS CH=$CH_UNIQ_LISTINGS)"
fi
echo

# ---------------------------------------------------------------------------
# 2. Дубли и сироты (структурные проверки, без допуска)
# ---------------------------------------------------------------------------
PG_DUP="$TMPDIR/pg_dup"
PG_ORPH_FK="$TMPDIR/pg_orph_fk"
PG_ORPH_KEY="$TMPDIR/pg_orph_key"
PG_EXTRAS_NOV="$TMPDIR/pg_extras_nov"
PG_EXTRAS_NOV_MONTH="$TMPDIR/pg_extras_nov_month"
PG_EXTRAS_NOL="$TMPDIR/pg_extras_nol"
PG_V_NOL="$TMPDIR/pg_v_nol"
CH_DUP="$TMPDIR/ch_dup"

pg "SELECT count(*) FROM (SELECT source_id, avitoid, version_month FROM ads_versions GROUP BY 1,2,3 HAVING count(*)>1) x;" > "$PG_DUP"
pg "SELECT count(*) FROM ads_listings l WHERE NOT EXISTS (SELECT 1 FROM ads_versions v WHERE v.listing_id=l.id);" > "$PG_ORPH_FK"
pg "SELECT count(*) FROM ads_listings l WHERE NOT EXISTS (SELECT 1 FROM ads_versions v WHERE v.source_id=l.source_id AND v.avitoid=l.avitoid);" > "$PG_ORPH_KEY"
pg "SELECT count(*) FROM ads_version_extras e WHERE NOT EXISTS (SELECT 1 FROM ads_versions v WHERE v.source_id=e.source_id AND v.avitoid=e.avitoid);" > "$PG_EXTRAS_NOV"
pg "SELECT count(*) FROM ads_version_extras e WHERE NOT EXISTS (SELECT 1 FROM ads_versions v WHERE v.source_id=e.source_id AND v.avitoid=e.avitoid AND v.version_month=e.version_month);" > "$PG_EXTRAS_NOV_MONTH"
pg "SELECT count(*) FROM ads_version_extras e WHERE NOT EXISTS (SELECT 1 FROM ads_listings l WHERE l.source_id=e.source_id AND l.avitoid=e.avitoid);" > "$PG_EXTRAS_NOL"
pg "SELECT count(*) FROM ads_versions v WHERE NOT EXISTS (SELECT 1 FROM ads_listings l WHERE l.id=v.listing_id);" > "$PG_V_NOL"
chq "SELECT count() FROM (SELECT observation_id FROM market.listings_history FINAL GROUP BY observation_id HAVING count()>1);" > "$CH_DUP"
CH_PHYS="$(chq "SELECT count() FROM market.listings_history;")"
CH_PHYS_UNIQ="$(chq "SELECT uniqExact(observation_id) FROM market.listings_history;")"

echo "-- Дубли и сироты --"
printf '%-58s %s\n' "PG duplicate (source_id, avitoid, version_month)" "$(cat "$PG_DUP")"
printf '%-58s %s\n' "CH duplicate observation_id (FINAL)" "$(cat "$CH_DUP")"
printf '%-58s %s\n' "PG orphan listings (no versions by listing_id)" "$(cat "$PG_ORPH_FK")"
printf '%-58s %s\n' "PG orphan listings (no versions by source+avitoid)" "$(cat "$PG_ORPH_KEY")"
printf '%-58s %s\n' "PG extras without any version (source+avitoid)" "$(cat "$PG_EXTRAS_NOV")"
printf '%-58s %s\n' "PG extras without same-month version" "$(cat "$PG_EXTRAS_NOV_MONTH")"
printf '%-58s %s\n' "PG extras without listing" "$(cat "$PG_EXTRAS_NOL")"
printf '%-58s %s\n' "PG versions without listing" "$(cat "$PG_V_NOL")"
echo "CH physical rows=$CH_PHYS uniq_obs=$CH_PHYS_UNIQ extra_physical=$(( ${CH_PHYS:-0} - ${CH_PHYS_UNIQ:-0} )) (ReplacingMergeTree; FINAL схлопывает — это нормально)"

[ "$(cat "$PG_DUP")" = "0" ] && ok "PG: дублей (source,avitoid,month) нет" || fail "PG: дубли (source,avitoid,month) = $(cat "$PG_DUP")"
[ "$(cat "$CH_DUP")" = "0" ] && ok "CH: дублей observation_id после FINAL нет" || fail "CH: дублей observation_id после FINAL = $(cat "$CH_DUP")"
[ "$(cat "$PG_ORPH_FK")" = "0" ] && ok "PG: orphan listings по listing_id нет" || fail "PG: orphan listings (listing_id) = $(cat "$PG_ORPH_FK")"
[ "$(cat "$PG_ORPH_KEY")" = "0" ] && ok "PG: orphan listings по source+avitoid нет" || fail "PG: orphan listings (source+avitoid) = $(cat "$PG_ORPH_KEY")"
[ "$(cat "$PG_EXTRAS_NOV")" = "0" ] && ok "PG: extras без версий нет" || fail "PG: extras без версий = $(cat "$PG_EXTRAS_NOV")"
[ "$(cat "$PG_EXTRAS_NOL")" = "0" ] && ok "PG: extras без listing нет" || fail "PG: extras без listing = $(cat "$PG_EXTRAS_NOL")"
[ "$(cat "$PG_V_NOL")" = "0" ] && ok "PG: версий без listing нет" || fail "PG: версий без listing = $(cat "$PG_V_NOL")"
[ "$(cat "$PG_EXTRAS_NOV_MONTH")" = "0" ] && ok "PG: у extras есть каноническая версия того же месяца" || echo "  INFO: extras без version того же месяца = $(cat "$PG_EXTRAS_NOV_MONTH") (проверить вручную)"
echo

# ---------------------------------------------------------------------------
# 3. Разрезы: домены, типы, категории
# ---------------------------------------------------------------------------
pg "SELECT coalesce(c.domain,'unknown'), count(*) FROM ads_versions v LEFT JOIN ads_categories c ON c.category_id=v.category_id GROUP BY 1 ORDER BY 1;" > "$TMPDIR/pg_domains.tsv"
chq "SELECT domain, count() FROM market.listings_history FINAL GROUP BY domain ORDER BY domain FORMAT TSV;" > "$TMPDIR/ch_domains.tsv"
pg "SELECT coalesce(c.domain,'unknown'), coalesce(c.property_type,'unknown'), count(*) FROM ads_versions v LEFT JOIN ads_categories c ON c.category_id=v.category_id GROUP BY 1,2 ORDER BY 1,2;" > "$TMPDIR/pg_types.tsv"
chq "SELECT domain, property_type, count() FROM market.listings_history FINAL GROUP BY domain, property_type ORDER BY domain, property_type FORMAT TSV;" > "$TMPDIR/ch_types.tsv"
pg "SELECT v.category_id, coalesce(c.name,'(unknown)'), coalesce(c.domain,'unknown'), coalesce(c.property_type,'unknown'), count(*) FROM ads_versions v LEFT JOIN ads_categories c ON c.category_id=v.category_id GROUP BY 1,2,3,4 ORDER BY 1;" > "$TMPDIR/pg_categories.tsv"
chq "SELECT domain, uniqExact(listing_id) FROM market.listings_history FINAL GROUP BY domain ORDER BY domain FORMAT TSV;" > "$TMPDIR/ch_listings_domain.tsv"
pg "SELECT coalesce(c.domain,'unknown'), count(*) FROM ads_versions v LEFT JOIN ads_categories c ON c.category_id=v.category_id WHERE c.category_id IS NULL GROUP BY 1;" > "$TMPDIR/pg_unknown_category.tsv" || true

echo "-- Домены (PG ads_categories.domain → CH domain) --"
# Сравнение и печать делает Python-блок ниже (общий для разрезов/выборок/CSV).
export OCENKA_TMPDIR="$TMPDIR"
export OCENKA_COUNT_TOLERANCE="$TOLERANCE"
export OCENKA_COUNT_WINDOW="$WINDOW"
export OCENKA_RATE_PER_SEC="$RATE_PER_SEC"
export OCENKA_SAMPLE_N="$SAMPLE_N"
export OCENKA_ORPHAN_CSV_DIR="$ORPHAN_CSV_DIR"
export OCENKA_REPO_DIR="$REPO_DIR"

python3 - <<'PY'
import csv, glob, hashlib, os, re, subprocess, sys

TMP = os.environ["OCENKA_TMPDIR"]
TOL = int(os.environ["OCENKA_COUNT_TOLERANCE"])
WINDOW = float(os.environ["OCENKA_COUNT_WINDOW"])
RATE = float(os.environ["OCENKA_RATE_PER_SEC"])
SAMPLE_N = int(os.environ["OCENKA_SAMPLE_N"])
ORPHAN_DIR = os.environ["OCENKA_ORPHAN_CSV_DIR"]
REPO = os.environ["OCENKA_REPO_DIR"]
failed = []

def fail(msg):
    failed.append(msg)
    print("  FAIL: " + msg)

def ok(msg):
    print("  OK: " + msg)

def info(msg):
    print("  INFO: " + msg)

def pg(sql):
    p = subprocess.run(
        ["docker", "compose", "exec", "-T", "postgres", "psql", "-U", os.environ["POSTGRES_SUPERUSER"],
         "-d", "ocenka_market", "-X", "-tA", "-F", "|", "-c", sql],
        cwd=REPO, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=600)
    if p.returncode != 0:
        raise RuntimeError("psql: " + (p.stderr or p.stdout)[:500])
    return p.stdout.strip()

def ch(sql):
    p = subprocess.run(
        ["docker", "compose", "exec", "-T", "clickhouse", "clickhouse-client", "--user", os.environ["CLICKHOUSE_USER"],
         "--password", os.environ["CLICKHOUSE_PASSWORD"], "-q", sql],
        cwd=REPO, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=600)
    if p.returncode != 0:
        raise RuntimeError("clickhouse: " + (p.stderr or p.stdout)[:500])
    return p.stdout.strip()

def read_lines(path):
    with open(path, encoding="utf-8") as f:
        return [ln.rstrip("\n") for ln in f if ln.strip()]

def ch_q(v):
    """ClickHouse string literal (значения проверены регуляркой вызывающим)."""
    return "'" + v.replace("\\", "\\\\").replace("'", "\\'") + "'"

def chunks(seq, n):
    for i in range(0, len(seq), n):
        yield seq[i:i + n]

# --- 3a. Домены ---
pgd = {}
for ln in read_lines(os.path.join(TMP, "pg_domains.tsv")):
    k, v = ln.rsplit("|", 1)
    pgd[k] = int(v)
chd = {}
for ln in read_lines(os.path.join(TMP, "ch_domains.tsv")):
    parts = ln.split("\t")
    chd[parts[0]] = int(parts[1])
print("%-24s %12s %12s %10s %10s %s" % ("domain", "PG_versions", "CH_versions", "diff", "tolerance", "status"))
for k in sorted(set(pgd) | set(chd)):
    p, c = pgd.get(k, 0), chd.get(k, 0)
    d = c - p
    st = "OK" if abs(d) <= TOL else "FAIL"
    print("%-24s %12d %12d %10d %10d %s" % (k, p, c, d, TOL, st))
    if st == "FAIL":
        fail("домен %s: PG=%d CH=%d diff=%+d вне допуска %d" % (k, p, c, d, TOL))
if not failed:
    ok("домены: все расхождения в пределах допуска (активная страница/дрейф)")

# --- 3b. Типы (domain + property_type) ---
def load_type(path, sep, key_parts):
    out = {}
    for ln in read_lines(path):
        parts = ln.split(sep)
        key = "|".join(parts[:key_parts])
        out[key] = int(parts[-1])
    return out
pgt = load_type(os.path.join(TMP, "pg_types.tsv"), "|", 2)
cht = load_type(os.path.join(TMP, "ch_types.tsv"), "\t", 2)
print()
print("%-34s %12s %12s %10s %10s %s" % ("domain|property_type", "PG_versions", "CH_versions", "diff", "tolerance", "status"))
for k in sorted(set(pgt) | set(cht)):
    p, c = pgt.get(k, 0), cht.get(k, 0)
    d = c - p
    st = "OK" if abs(d) <= TOL else "FAIL"
    print("%-34s %12d %12d %10d %10d %s" % (k, p, c, d, TOL, st))
    if st == "FAIL":
        fail("тип %s: PG=%d CH=%d diff=%+d вне допуска %d" % (k, p, c, d, TOL))
if all(abs(cht.get(k, 0) - pgt.get(k, 0)) <= TOL for k in set(pgt) | set(cht)):
    ok("типы (domain+property_type): расхождения в пределах допуска")

# --- 3c. Категории PG (справочно; в CH category_id не хранится) ---
print()
print("PG-категории (category_id → property_type; CH не хранит category_id):")
print("%-6s %-30s %-12s %-12s %12s" % ("cat", "name", "domain", "property_type", "versions"))
for ln in read_lines(os.path.join(TMP, "pg_categories.tsv")):
    parts = ln.split("|")
    if len(parts) >= 5:
        print("%-6s %-30s %-12s %-12s %12s" % (parts[0], parts[1][:30], parts[2], parts[3], parts[4]))
chdom = {}
for ln in read_lines(os.path.join(TMP, "ch_listings_domain.tsv")):
    parts = ln.split("\t")
    chdom[parts[0]] = int(parts[1])
print("CH uniq listing_id по доменам: " + ", ".join("%s=%d" % (k, chdom[k]) for k in sorted(chdom)))

# --- 4. Удалённые ранее orphan listings (CSV) → отсутствие в CH ---
print()
print("-- Удалённые orphan listings (CSV) vs ClickHouse --")
csv_files = sorted(glob.glob(os.path.join(ORPHAN_DIR, "*.csv")))
if not csv_files:
    info("CSV орфанов не найдены в %s — проверка пропущена" % ORPHAN_DIR)
else:
    all_rows = 0
    keys = set()
    unreadable = []
    for f in csv_files:
        try:
            with open(f, newline="", encoding="utf-8") as fh:
                rd = csv.DictReader(fh)
                n = 0
                for row in rd:
                    sid = int(row["source_id"])
                    av = (row.get("avitoid") or "").strip()
                    if sid > 0 and av:
                        keys.add((sid, av))
                        n += 1
                all_rows += n
            print("  %s: rows=%d" % (os.path.basename(f), n))
        except Exception as e:
            unreadable.append((f, str(e)))
    if unreadable:
        for f, e in unreadable:
            info("не удалось прочитать %s: %s (нужен root?) — файл пропущен" % (f, e))
    if keys:
        lids = ["ads:%d:%s" % (s, a) for s, a in sorted(keys)]
        # Все ключи должны быть безопасны для CH-литерала.
        bad = [x for x in lids if not re.fullmatch(r"ads:\d+:[A-Za-z0-9_.-]+", x)]
        if bad:
            fail("неожиданный формат listing_id в CSV: %r" % bad[:3])
        lids = [x for x in lids if x not in bad]
        ch_phys = 0
        ch_fin = 0
        matched_lids = set()
        for part in chunks(lids, 800):
            inlist = ",".join(ch_q(x) for x in part)
            r = ch("SELECT count(), uniqExact(listing_id) FROM market.listings_history WHERE listing_id IN (%s) FORMAT TSV" % inlist)
            a, b = (r.split("\t") + ["0", "0"])[:2]
            ch_phys += int(a or 0)
            out = ch("SELECT DISTINCT listing_id FROM market.listings_history WHERE listing_id IN (%s) FORMAT TSV" % inlist)
            for ln in out.splitlines():
                if ln.strip():
                    matched_lids.add(ln.strip())
        # FINAL отдельно (на случай физических дублей/схлопывания).
        for part in chunks(lids, 800):
            inlist = ",".join(ch_q(x) for x in part)
            r = ch("SELECT count(), uniqExact(listing_id) FROM market.listings_history FINAL WHERE listing_id IN (%s) FORMAT TSV" % inlist)
            a, b = (r.split("\t") + ["0", "0"])[:2]
            ch_fin += int(a or 0)
        # Для совпавших в CH listing_id проверяем, есть ли сейчас версия в PG:
        # часть удалённых орфанов могла быть законно пересоздана последующим
        # сканом/бэкфиллом (тогда это уже не удалённый listing, а действующий).
        mkeys = []
        for lid in matched_lids:
            p = lid.split(":")
            if len(p) == 3 and p[0] == "ads" and p[1].isdigit():
                mkeys.append((int(p[1]), p[2]))
        pg_with, pg_without = 0, 0
        for part in chunks(mkeys, 400):
            vals = ",".join("(%d,'%s')" % (s, a.replace("'", "''")) for s, a in part)
            out = pg("SELECT s.source_id, s.avitoid, count(v.id) FROM (VALUES %s) s(source_id, avitoid) "
                     "LEFT JOIN ads_versions v ON v.source_id=s.source_id AND v.avitoid=s.avitoid GROUP BY 1,2;" % vals)
            got = {}
            for ln in out.splitlines():
                q = ln.split("|")
                if len(q) >= 3:
                    got[(int(q[0]), q[1])] = int(q[2] or 0)
            for k in part:
                if got.get(k, 0) > 0:
                    pg_with += 1
                else:
                    pg_without += 1
        print("  deleted orphan listings: csv_rows=%d unique_listing_ids=%d; CH physical rows=%d (uniq listing_ids=%d); CH FINAL rows=%d; matched PG versions now=%d, no PG version=%d" %
              (all_rows, len(keys), ch_phys, len(matched_lids), ch_fin, pg_with, pg_without))
        if ch_phys == 0 and ch_fin == 0:
            ok("удалённые orphan listings отсутствуют в CH (в т.ч. физически, до merge)")
        elif pg_without == 0:
            ok("остатков удалённых orphan listings в CH нет: все совпадения (%d listing_id) законно пересозданы и имеют версии в PG" % len(matched_lids))
        else:
            fail("удалённые orphan listings найдены в CH без версий в PG: physical=%d FINAL=%d, listing_id без версии PG=%d" % (ch_phys, ch_fin, pg_without))

# --- 5. Выборки observation_id / listing_id ---
print()
print("-- Выборка PG → CH (наблюдения старше 2 минут) --")
pg_sql = ("SELECT source_id, avitoid, to_char(version_month,'YYYY-MM') FROM ads_versions "
          "WHERE created_at < now() - interval '2 minutes' ORDER BY created_at DESC LIMIT %d;" % SAMPLE_N)
rows = [ln.split("|") for ln in pg(pg_sql).splitlines() if ln.strip()]
expected = {}
invalid = 0
for sid, av, ym in rows:
    if not re.fullmatch(r"[A-Za-z0-9_.-]+", av):
        invalid += 1
        continue
    obs = "ads_" + hashlib.sha256(("ads:%s:%s:%s" % (sid, av, ym)).encode()).hexdigest()[:32]
    expected[obs] = "ads:%s:%s" % (sid, av)
got = {}
if expected:
    for part in chunks(list(expected.keys()), 200):
        inlist = ",".join(ch_q(x) for x in part)
        out = ch("SELECT observation_id, listing_id FROM market.listings_history FINAL WHERE observation_id IN (%s) FORMAT TSV" % inlist)
        for ln in out.splitlines():
            if not ln:
                continue
            p = ln.split("\t")
            got[p[0]] = p[1] if len(p) > 1 else ""
missing = sorted(k for k in expected if k not in got)
mismatch = sorted(k for k in expected if k in got and got[k] != expected[k])
print("  sampled PG observations=%d (invalid avitoid skipped=%d); found_in_CH=%d; missing=%d; listing_id_mismatch=%d" %
      (len(expected), invalid, len(expected) - len(missing), len(missing), len(mismatch)))
if missing:
    print("  missing examples: " + ", ".join(missing[:3]))
if mismatch:
    print("  mismatch examples: " + ", ".join("%s: CH=%s expected=%s" % (k, got[k], expected[k]) for k in mismatch[:3]))
if expected and not missing and not mismatch:
    ok("PG→CH выборка: все %d observation_id и listing_id найдены и совпали" % len(expected))
else:
    if not expected:
        fail("PG→CH выборка пуста (не удалось получить строки PG)")
    else:
        fail("PG→CH выборка: missing=%d listing_mismatch=%d" % (len(missing), len(mismatch)))

# Недавние (in-flight) строки: информационно, не FAIL.
pg_recent = ("SELECT source_id, avitoid, to_char(version_month,'YYYY-MM') FROM ads_versions "
             "WHERE created_at > now() - interval '60 seconds' ORDER BY created_at DESC LIMIT 50;")
recent = [ln.split("|") for ln in pg(pg_recent).splitlines() if ln.strip()]
recent_exp = {}
for sid, av, ym in recent:
    if re.fullmatch(r"[A-Za-z0-9_.-]+", av):
        recent_exp["ads_" + hashlib.sha256(("ads:%s:%s:%s" % (sid, av, ym)).encode()).hexdigest()[:32]] = 1
recent_found = 0
if recent_exp:
    for part in chunks(list(recent_exp.keys()), 200):
        inlist = ",".join(ch_q(x) for x in part)
        r = ch("SELECT uniqExact(observation_id) FROM market.listings_history FINAL WHERE observation_id IN (%s) FORMAT TSV" % inlist)
        recent_found += int((r.split("\t")[0] if r else "0") or 0)
print("  in-flight sample (created <60s): %d взято, %d уже в CH, %d ещё нет (допустимо: активная страница скана)" %
      (len(recent_exp), recent_found, len(recent_exp) - recent_found))

print()
print("-- Выборка CH → PG (наблюдения с ingested_at старше 2 минут) --")
ch_sql = ("SELECT observation_id, listing_id, toString(toStartOfMonth(toTimeZone(observed_at, 'Europe/Moscow'))) "
          "FROM market.listings_history FINAL WHERE ingested_at < now() - interval '2 minutes' "
          "ORDER BY cityHash64(observation_id) LIMIT %d FORMAT TSV;" % SAMPLE_N)
ch_rows = []
for ln in ch(ch_sql).splitlines():
    if not ln:
        continue
    p = ln.split("\t")
    if len(p) >= 3:
        ch_rows.append((p[0], p[1], p[2]))
samples = []
bad_rows = 0
for obs, lid, vm in ch_rows:
    m = re.fullmatch(r"ads:(\d+):([A-Za-z0-9_.-]+)", lid)
    if not m or not re.fullmatch(r"\d{4}-\d{2}-\d{2}", vm):
        bad_rows += 1
        continue
    samples.append((obs, lid, int(m.group(1)), m.group(2), vm))
info_map = {}
if samples:
    vals = ",".join("(%d,'%s','%s')" % (sid, av.replace("'", "''"), vm) for _, _, sid, av, vm in samples)
    q = ("WITH s(source_id, avitoid, version_month) AS (VALUES %s) "
         "SELECT s.source_id, s.avitoid, s.version_month, (v.id IS NOT NULL)::int, (l.id IS NOT NULL)::int "
         "FROM s LEFT JOIN ads_versions v ON v.source_id=s.source_id AND v.avitoid=s.avitoid AND v.version_month=s.version_month::date "
         "LEFT JOIN ads_listings l ON l.source_id=s.source_id AND l.avitoid=s.avitoid;" % vals)
    for ln in pg(q).splitlines():
        p = ln.split("|")
        if len(p) >= 5:
            info_map[(int(p[0]), p[1], p[2])] = (int(p[3]), int(p[4]))
missing_pg = 0
hash_mismatch = 0
listing_missing = 0
for obs, lid, sid, av, vm in samples:
    has_v, has_l = info_map.get((sid, av, vm), (0, 0))
    if not has_v:
        missing_pg += 1
    if not has_l:
        listing_missing += 1
    exp_obs = "ads_" + hashlib.sha256(("ads:%s:%s:%s" % (sid, av, vm[:7])).encode()).hexdigest()[:32]
    if exp_obs != obs:
        hash_mismatch += 1
print("  sampled CH rows=%d; PG version found=%d; missing_in_PG=%d; obs_hash_mismatch=%d; PG listing missing=%d; malformed_rows=%d" %
      (len(samples), len(samples) - missing_pg, missing_pg, hash_mismatch, listing_missing, bad_rows))
if missing_pg:
    print("  missing examples: " + ", ".join("%s (%s)" % (s[0], s[1]) for s in samples[:3]))
if samples and missing_pg == 0 and hash_mismatch == 0 and listing_missing == 0 and bad_rows == 0:
    ok("CH→PG выборка: все %d observation_id/listing_id найдены в PG, хеш и listing совпали" % len(samples))
else:
    fail("CH→PG выборка: missing_in_PG=%d hash_mismatch=%d listing_missing=%d malformed=%d" %
         (missing_pg, hash_mismatch, listing_missing, bad_rows))

if failed:
    print()
    print("PYTHON CHECKS: FAIL (%d)" % len(failed))
    sys.exit(1)
print()
print("PYTHON CHECKS: PASS")
sys.exit(0)
PY
PY_RC=$?
[ "$PY_RC" -eq 0 ] || FAIL=1

echo
echo "== Итог =="
echo "versions=$PG_VERSIONS CH=$CH_ROWS diff=$VERSION_DIFF tolerance=$TOLERANCE"
if [ "$FAIL" -eq 0 ]; then
  echo "RESULT: PASS"
  exit 0
else
  echo "RESULT: FAIL"
  exit 1
fi
