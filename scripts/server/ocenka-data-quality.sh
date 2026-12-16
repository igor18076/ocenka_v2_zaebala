#!/usr/bin/env bash
# Ocenka — снимок качества и целостности данных ADS (PostgreSQL + ClickHouse).
# Только чтение. Запуск на сервере из /opt/ocenka:
#   ./scripts/server/ocenka-data-quality.sh
# Предназначен для промежуточных и финального снимков; на больших объёмах
# запросы к ads_versions могут занимать минуты (полный скан таблицы).
set -uo pipefail
cd /opt/ocenka || exit 2
set -a; . ./.env; set +a

PSQL=(docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -tA -F '|')
CH=(docker compose exec -T clickhouse clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" -q)
pg() { "${PSQL[@]}" -c "$1" </dev/null 2>/dev/null; }
chq() { "${CH[@]}" "$1" </dev/null 2>/dev/null; }

echo "== Ocenka ADS data quality snapshot =="
echo "UTC: $(date -u '+%Y-%m-%dT%H:%M:%SZ')"
echo

echo "-- План выгрузки --"
pg "select coalesce(nullif(region,''),'(все регионы)') region, status, count(*) tasks, sum(pages) pages, sum(rows_received) rows from ads_backfill_scans group by 1,2 order by 1,2;"
pg "select 'tasks', count(*) from ads_backfill_scans union all select 'done', count(*) filter (where status='done') from ads_backfill_scans union all select 'failed', count(*) filter (where status='failed') from ads_backfill_scans;"
echo

echo "-- Объёмы и целостность PostgreSQL --"
pg "select 'versions', count(*) from ads_versions union all select 'listings_total', count(*) from ads_listings union all select 'listing_keys_in_versions', count(*) from (select distinct source_id, avitoid from ads_versions) x union all select 'extras', count(*) from ads_version_extras union all select 'orphan_listings(no versions)', count(*) from ads_listings l where not exists (select 1 from ads_versions v where v.source_id=l.source_id and v.avitoid=l.avitoid) union all select 'versions_without_listing', count(*) from ads_versions v where not exists (select 1 from ads_listings l where l.source_id=v.source_id and l.avitoid=v.avitoid) union all select 'extras_without_version', count(*) from ads_version_extras e where not exists (select 1 from ads_versions v where v.source_id=e.source_id and v.avitoid=e.avitoid);"
echo "Дубли (source_id, avitoid, version_month) в ads_versions (должно быть 0):"
pg "select count(*) from (select source_id, avitoid, version_month from ads_versions group by 1,2,3 having count(*)>1) x;"
echo "Осиротевшие listings по источникам/времени (если есть):"
pg "select source_id, min(first_seen_at)::date, max(first_seen_at)::date, count(*) from ads_listings l where not exists (select 1 from ads_versions v where v.source_id=l.source_id and v.avitoid=l.avitoid) group by 1 order by 4 desc;"
echo

echo "-- ClickHouse: история и проекция --"
chq "select 'history_rows', count() from market.listings_history final union all select 'history_obs', uniqExact(observation_id) from market.listings_history final union all select 'history_listings', uniqExact(listing_id) from market.listings_history final;"
echo "Дубли observation_id в истории (все версии сохраняются; аналитика/поиск дедуплицируют):"
chq "select count() groups, sum(c-1) extra from (select observation_id, count() c from market.listings_history final group by observation_id having c>1);"
echo "По доменам:"
chq "select domain, count() rows, uniqExact(observation_id) obs, uniqExact(listing_id) listings from market.listings_history final group by domain order by rows desc;"
echo

echo "-- Категории (PG, ads_versions) --"
pg "select v.category_id, c.name, count(*), min(v.observed_at)::date, max(v.observed_at)::date from ads_versions v left join ads_categories c on c.category_id=v.category_id group by 1,2 order by 1;"
echo

echo "-- Регионы (топ-15 по числу версий) --"
pg "select coalesce(nullif(region,''),'(пусто)') region, count(*) from ads_versions group by 1 order by 2 desc limit 15;"
echo

echo "-- Иркутская область по категориям --"
pg "select category_id, count(*), min(observed_at)::date, max(observed_at)::date from ads_versions where region='Иркутская область' group by 1 order by 1;"
echo

echo "-- Нормализация (земля v3/v4/v5; остальные правила — v2/v3) --"
pg "select normalization_version, count(*) from ads_versions where category_id=5 group by 1 order by 1;"
pg "select count(*) filter (where 'land_area_unit_converted'=any(quality_flags)) land_converted, count(*) filter (where 'land_area_unit_unverified'=any(quality_flags)) land_unverified, count(*) filter (where 'area_out_of_range'=any(quality_flags)) area_out_of_range, count(*) filter (where 'price_out_of_range'=any(quality_flags)) price_out_of_range from ads_versions where category_id=5;"
echo

echo "-- Флаги качества (топ-25) --"
pg "select f, count(*) from ads_versions v, unnest(v.quality_flags) f group by f order by 2 desc limit 25;"
echo

echo "-- Пропуски по типам объектов (недвижимость 2–8, sale/rent) --"
pg "select property_type, count(*) total, count(*) filter (where price is null) price_null, count(*) filter (where area_m2 is null) area_null, count(*) filter (where rooms is null) rooms_null, count(*) filter (where floor is null) floor_null, count(*) filter (where floors_total is null) floors_null, count(*) filter (where year_built is null) year_null, count(*) filter (where lat is null or lon is null) coords_null, count(*) filter (where url is null or url='') url_null from ads_versions where category_id between 2 and 8 group by property_type order by total desc;"
echo

echo "-- Медианы по типам (недвижимость 2–8, sale) --"
pg "select property_type, count(*) n, round(percentile_cont(0.5) within group (order by price)::numeric,0) median_price, round(percentile_cont(0.5) within group (order by price_per_m2)::numeric,0) median_ppm, round(percentile_cont(0.5) within group (order by area_m2)::numeric,1) median_area from ads_versions where category_id between 2 and 8 and deal_type='sale' group by property_type order by n desc;"
echo

echo "-- Аномалии/выходы за guard-границы --"
pg "select count(*) filter (where 'area_out_of_range'=any(quality_flags)) area_out_of_range, count(*) filter (where 'price_out_of_range'=any(quality_flags)) price_out_of_range, count(*) filter (where 'price_per_m2_out_of_range'=any(quality_flags)) ppm_out_of_range, count(*) filter (where 'invalid_area'=any(quality_flags)) invalid_area, count(*) filter (where 'price_anomaly'=any(quality_flags)) price_anomaly, count(*) filter (where 'area_anomaly'=any(quality_flags)) area_anomaly, count(*) filter (where 'invalid_coords'=any(quality_flags)) invalid_coords from ads_versions;"
echo

echo "-- Последние месяцы (PG) --"
pg "select date_trunc('month', observed_at)::date, count(*) from ads_versions group by 1 order by 1 desc limit 8;"
echo

echo "-- Запросы ADS --"
pg "select count(*) total, count(*) filter (where outcome='ok') ok, count(*) filter (where outcome='rate_limit') rate_limit, count(*) filter (where outcome<>'ok' and outcome<>'rate_limit') other_errors from ads_api_requests;"
pg "select count(*) filter (where method='scan') scan_requests, count(*) filter (where method='scan' and outcome='ok') scan_ok, count(*) filter (where method='scan' and outcome='rate_limit') scan_rate_limited from ads_api_requests;"
pg "select key, value from ads_state where key in ('paused','worker_heartbeat','backfill_expected_rows') order by key;"
