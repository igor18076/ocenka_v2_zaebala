#!/usr/bin/env bash
# Ocenka — проверка полноты полной выгрузки ADS и готовности аналитики.
# Только чтение. Запуск на сервере из /opt/ocenka:
#   ./scripts/server/ocenka-backfill-verify.sh
# Exit 0 — все задачи плана done, ошибок нет, все месяцы пересобраны,
# переобработка земли v3/v4/v5 завершена; иначе 1 (выгрузка/пересборка/
# нормализация ещё идёт или есть failed).
set -uo pipefail
cd /opt/ocenka || exit 2
set -a; . ./.env; set +a

PSQL=(docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -tA -F '|')
CH=(docker compose exec -T clickhouse clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" -q)

pg() { "${PSQL[@]}" -c "$1" </dev/null 2>/dev/null; }
chq() { "${CH[@]}" "$1" </dev/null 2>/dev/null; }

fail=0
note_fail() { fail=1; echo "  FAIL: $1"; }
ok() { echo "  OK: $1"; }

echo "== Ocenka ADS backfill verification =="
echo "UTC: $(date -u '+%Y-%m-%dT%H:%M:%SZ')"
echo

echo "-- План выгрузки (ads_backfill_scans) --"
printf '%-6s %-24s %-6s %-8s %-8s %-8s %-12s %-12s\n' "cat" "region" "prio" "status" "pages" "rows" "next_id" "last_error"
pg "select category_id, coalesce(region,''), priority, status, pages, rows_received, next_start_id, coalesce(left(last_error,40),'') from ads_backfill_scans order by priority, category_id, region"
plan="$(pg "select count(*)||'|'||count(*) filter (where status='done')||'|'||count(*) filter (where status='running')||'|'||count(*) filter (where status='pending')||'|'||count(*) filter (where status='failed')||'|'||coalesce(sum(pages),0)||'|'||coalesce(sum(rows_received),0) from ads_backfill_scans;")"
IFS='|' read -r plan_total plan_done plan_running plan_pending plan_failed plan_pages plan_rows <<<"$plan"
echo
echo "Итого: total=$plan_total done=$plan_done running=$plan_running pending=$plan_pending failed=$plan_failed pages=$plan_pages rows_received=$plan_rows"
expected="$(pg "select coalesce(value,'0') from ads_state where key='backfill_expected_rows';")"
expected="${expected:-0}"
if [ "$expected" -gt 0 ] 2>/dev/null; then
  echo "Ожидается строк (оценка): $expected; прогресс по строкам: $(awk -v a="$plan_rows" -v b="$expected" 'BEGIN{printf "%.2f%%", (b>0?a*100.0/b:0)}')"
fi
echo
if [ "$plan_total" -gt 0 ] && [ "$plan_done" -eq "$plan_total" ] && [ "$plan_failed" -eq 0 ]; then
  ok "все задачи плана done ($plan_done/$plan_total), failed=0"
else
  note_fail "план не завершён: done=$plan_done/$plan_total pending=$plan_pending running=$plan_running failed=$plan_failed"
fi

echo
echo "-- PostgreSQL (ads_*) --"
pg "select 'versions', count(*) from ads_versions union all select 'listings', count(*) from ads_listings union all select 'version_extras', count(*) from ads_version_extras;"
echo "По категориям (ads_versions):"
pg "select c.category_id, c.name, count(v.id), coalesce(min(v.provider_id::bigint),0), coalesce(max(v.provider_id::bigint),0), coalesce(min(v.observed_at)::date::text,''), coalesce(max(v.observed_at)::date::text,'') from ads_categories c left join ads_versions v on v.category_id=c.category_id group by c.category_id,c.name order by c.category_id;"
echo "Регионы (топ-10 по объёму):"
pg "select coalesce(nullif(region,''),'(пусто)'), count(*) from ads_versions group by 1 order by 2 desc limit 10;"
echo "Иркутская область по категориям:"
pg "select category_id, count(*) from ads_versions where region='Иркутская область' group by category_id order by category_id;"
orphans="$(pg "select count(*) from ads_listings l where not exists (select 1 from ads_versions v where v.source_id=l.source_id and v.avitoid=l.avitoid);")"
orphans="${orphans:-0}"
extras_orphans="$(pg "select count(*) from ads_version_extras e where not exists (select 1 from ads_versions v where v.source_id=e.source_id and v.avitoid=e.avitoid);")"
extras_orphans="${extras_orphans:-0}"
echo "Осиротевшие listings (без версий): $orphans; extras без версий: $extras_orphans"
if [ "$orphans" -eq 0 ] 2>/dev/null && [ "$extras_orphans" -eq 0 ] 2>/dev/null; then
  ok "осиротевших listings и extras без версий нет"
else
  note_fail "осиротевшие записи: listings=$orphans extras=$extras_orphans (проверить UpsertChecks; см. scripts/server/ocenka-cleanup-orphans.sh)"
fi
echo

echo "-- ClickHouse (market) --"
chq "select 'history_rows', count() from market.listings_history final union all select 'history_obs', uniqExact(observation_id) from market.listings_history final union all select 'history_listings', uniqExact(listing_id) from market.listings_history final;"
echo "Дубли observation_id в истории (после CH 0014/0015 ожидается 0; аналитика дедуплицирует):"
chq "select count() as duplicate_groups, sum(c-1) as extra_rows from (select observation_id, count() c from market.listings_history final group by observation_id having c>1);"
ch_dups="$(chq "select count() from (select observation_id from market.listings_history final group by observation_id having count()>1);")"
ch_dups="${ch_dups:-0}"
if [ "$ch_dups" -eq 0 ] 2>/dev/null; then
  ok "дублей observation_id в ClickHouse истории нет (FINAL rows = obs)"
else
  note_fail "дубли observation_id в ClickHouse истории: $ch_dups групп (проверить ORDER BY listings_history / перепроекции)"
fi
echo "Агрегаты/срезы по месяцам:"
chq "select 'aggregates_months', uniqExact(month) from market.market_aggregates final where scope_key='system' union all select 'dimensions_months', uniqExact(month) from market.market_dimensions final where scope_key='system';"
echo

echo "-- Полнота витрин по месяцам --"
pg_months="$(pg "select string_agg(to_char(date_trunc('month', observed_at),'YYYY-MM'), ',' order by date_trunc('month', observed_at)) from (select distinct date_trunc('month', observed_at) observed_at from ads_versions) t;")"
ch_agg_months="$(chq "select arrayStringConcat(arrayMap(x -> formatDateTime(x,'%Y-%m'), arraySort(groupUniqArray(month))), ',') from market.market_aggregates final where scope_key='system';")"
ch_dim_months="$(chq "select arrayStringConcat(arrayMap(x -> formatDateTime(x,'%Y-%m'), arraySort(groupUniqArray(month))), ',') from market.market_dimensions final where scope_key='system';")"
missing_agg="$(python3 - "$pg_months" "$ch_agg_months" <<'PY'
import sys
pg = {x for x in (sys.argv[1] if len(sys.argv) > 1 else '').split(',') if x}
ch = {x for x in (sys.argv[2] if len(sys.argv) > 2 else '').split(',') if x}
print(','.join(sorted(pg - ch)))
PY
)"
missing_dim="$(python3 - "$pg_months" "$ch_dim_months" <<'PY'
import sys
pg = {x for x in (sys.argv[1] if len(sys.argv) > 1 else '').split(',') if x}
ch = {x for x in (sys.argv[2] if len(sys.argv) > 2 else '').split(',') if x}
print(','.join(sorted(pg - ch)))
PY
)"
echo "Месяцев с версиями в PG: $(printf '%s' "$pg_months" | tr ',' '\n' | grep -c . )"
echo "Месяцев в market_aggregates: $(printf '%s' "$ch_agg_months" | tr ',' '\n' | grep -c . )"
echo "Месяцев в market_dimensions: $(printf '%s' "$ch_dim_months" | tr ',' '\n' | grep -c . )"
if [ -n "$missing_agg" ] || [ -n "$missing_dim" ]; then
  [ -n "$missing_agg" ] && echo "Месяцы без агрегатов: $missing_agg"
  [ -n "$missing_dim" ] && echo "Месяцы без срезов: $missing_dim"
  if [ "$plan_done" -eq "$plan_total" ] && [ "$plan_total" -gt 0 ]; then
    note_fail "после завершения выгрузки витрины пересобраны не за все месяцы (нужна пересборка/ожидание maintenance)"
  fi
else
  ok "агрегаты и срезы пересобраны за все месяцы"
fi
echo

echo "-- Нормализация земли (v3/v4: сотки/га/м² → м²; v5: ratio «3 га» ↔ 300/30000) --"
# pending = земля v2 (ещё не обработана) + земля v3/v4 с unverified (repair до v5).
norm="$(pg "select count(*) filter (where category_id=5 and (normalization_version<3 or (normalization_version<5 and 'land_area_unit_unverified'=any(quality_flags))))||'|'||count(*) filter (where category_id=5 and normalization_version>=5)||'|'||count(*) filter (where category_id=5 and normalization_version in (3,4) and 'land_area_unit_converted'=any(quality_flags))||'|'||count(*) filter (where category_id=5 and 'land_area_unit_converted'=any(quality_flags))||'|'||count(*) filter (where category_id=5 and 'land_area_unit_unverified'=any(quality_flags)) from ads_versions;")"
IFS='|' read -r land_pending land_v5 land_old_converted land_converted land_unverified <<<"$norm"
echo "Земля: ожидает (v2 + v3/v4 unverified repair)=$land_pending; v5=$land_v5; v3/v4 converted=$land_old_converted; всего converted=$land_converted; unverified=$land_unverified (остаток без явной единицы)"
if [ "${land_pending:-0}" -eq 0 ] && { [ "${land_v5:-0}" -gt 0 ] || [ "${land_old_converted:-0}" -gt 0 ]; }; then
  ok "переобработка земли v3/v4/v5 завершена (v5=$land_v5, v3/v4 converted=$land_old_converted, converted=$land_converted, unverified=$land_unverified)"
else
  note_fail "переобработка земли v3/v4/v5 не завершена: pending=$land_pending (v5=$land_v5, v3/v4 converted=$land_old_converted)"
fi
echo

echo "-- Запросы ADS --"
echo "Всего/ok/rate_limit/прочие ошибки:"
pg "select count(*), count(*) filter (where outcome='ok'), count(*) filter (where outcome='rate_limit'), count(*) filter (where outcome<>'ok' and outcome<>'rate_limit') from ads_api_requests;"
echo "Сканирования:"
pg "select count(*), count(*) filter (where outcome='ok'), count(*) filter (where outcome='rate_limit'), count(*) filter (where outcome<>'ok' and outcome<>'rate_limit'), coalesce(max(requested_at)::text,'') from ads_api_requests where method='scan';"
echo "Темп сканирования за последние 60 минут (страниц/мин):"
rate="$(pg "select count(*) from ads_api_requests where method='scan' and outcome='ok' and requested_at > now() - interval '60 minutes';")"
rate="${rate:-0}"
awk -v n="$rate" 'BEGIN{printf "  %d стр./ч => %.2f стр./мин\n", n, n/60.0}'
echo

echo "-- Состояние импорта --"
pg "select key, value from ads_state where key in ('paused','pause_reason','worker_heartbeat','backfill_upper_id') order by key;"
echo

echo "-- Диски --"
df -h / /mnt/ocenka-data 2>/dev/null | tail -2
echo

echo "Результат: $([ "$fail" -eq 0 ] && echo 'COMPLETE' || echo 'IN_PROGRESS / ATTENTION')"
exit "$fail"
