#!/usr/bin/env bash
# Пересборка витрины market_aggregates из истории за все месяцы.
#
# Штатно витрина пересобирается при публикации партии (RebuildAggregates), но
# после миграций/смены типа состояний нужен разовый бэкфилл. Скрипт безопасен:
# пишет новую версию строк с текущим rebuilt_at, чтение берёт последнюю (FINAL).
#
# Использование: bash scripts/market-aggregates-backfill.sh [--dry-run]
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

set -a
# shellcheck disable=SC1091
source .env
set +a

ch() {
  docker compose exec -T clickhouse clickhouse-client \
    --user "$CLICKHOUSE_MIGRATOR_USER" --password "$CLICKHOUSE_MIGRATOR_PASSWORD" \
    --database market --query "$1" | tr -d '\r'
}

BEFORE="$(ch "SELECT count() FROM market.market_aggregates FINAL")"
echo "== строк в витрине до: $BEFORE =="
if [[ "${1:-}" == "--dry-run" ]]; then
  echo "--dry-run: бэкфилл не выполняется"
  exit 0
fi

QUERY="INSERT INTO market.market_aggregates
    (scope_key, domain, region_id, city_id, property_type, deal_type, price_kind, currency,
     month, observations, listings, median_price, median_price_per_m2, p25_price_per_m2,
     p75_price_per_m2, price_sum, ppm_sum, rebuilt_at)
SELECT scope_key, domain, region_id, city_id, property_type, deal_type, price_kind, currency,
       toDate(toStartOfMonth(observed_at)) AS month,
       toInt64(count()) AS observations,
       toInt64(uniqExact(listing_id)) AS listings,
       quantileTDigestState(0.5)(toFloat64(assumeNotNull(price))) AS median_price,
       quantileTDigestState(0.5)(toFloat64(assumeNotNull(price_per_m2))) AS median_price_per_m2,
       quantileTDigestState(0.25)(toFloat64(assumeNotNull(price_per_m2))) AS p25_price_per_m2,
       quantileTDigestState(0.75)(toFloat64(assumeNotNull(price_per_m2))) AS p75_price_per_m2,
       sum(toFloat64(assumeNotNull(price))) AS price_sum,
       sum(toFloat64(assumeNotNull(price_per_m2))) AS ppm_sum,
       now64(3) AS rebuilt_at
FROM market.listings_history FINAL
WHERE price IS NOT NULL AND price_per_m2 IS NOT NULL
GROUP BY scope_key, domain, region_id, city_id, property_type, deal_type, price_kind, currency, toStartOfMonth(observed_at)"

ch "$QUERY"
AFTER="$(ch "SELECT count() FROM market.market_aggregates FINAL")"
SIZE="$(ch "SELECT formatReadableSize(sum(bytes_on_disk)) FROM system.parts WHERE database='market' AND active AND table='market_aggregates'")"
echo "== строк в витрине после: $AFTER; размер: $SIZE =="

# Срезы качественных измерений и диапазонов — MKT-10.
# Пересобираем ПО МЕСЯЦАМ: один запрос на весь массив упирается в лимит памяти.
DIM_SELECT="
    SELECT scope_key, domain, 'walls' AS dimension,
           if(wall_material = '', 'не указано', wall_material) AS value, price_per_m2, property_type, deal_type
    FROM market.listings_history FINAL
    WHERE observed_at >= toDate('\$month') AND observed_at < addMonths(toDate('\$month'), 1) AND price_per_m2 IS NOT NULL
    UNION ALL
    SELECT scope_key, domain, 'condition' AS dimension,
           if(condition = '', 'не указано', condition) AS value, price_per_m2, property_type, deal_type
    FROM market.listings_history FINAL
    WHERE observed_at >= toDate('\$month') AND observed_at < addMonths(toDate('\$month'), 1) AND price_per_m2 IS NOT NULL
    UNION ALL
    SELECT scope_key, domain, 'era' AS dimension,
           multiIf(year_built IS NULL, 'не указано', year_built < 1940, 'до 1940',
                   year_built < 1970, '1940-1969', year_built < 1991, '1970-1990',
                   year_built < 2011, '1991-2010', 'после 2010') AS value,
           price_per_m2, property_type, deal_type
    FROM market.listings_history FINAL
    WHERE observed_at >= toDate('\$month') AND observed_at < addMonths(toDate('\$month'), 1) AND price_per_m2 IS NOT NULL
    UNION ALL
    SELECT scope_key, domain, 'rooms' AS dimension,
           if(rooms IS NULL, 'не указано', toString(rooms)) AS value, price_per_m2, property_type, deal_type
    FROM market.listings_history FINAL
    WHERE observed_at >= toDate('\$month') AND observed_at < addMonths(toDate('\$month'), 1) AND price_per_m2 IS NOT NULL
    UNION ALL
    SELECT scope_key, domain, 'price_band' AS dimension,
           multiIf(price IS NULL, 'не указано', price < 5000000, 'до 5 млн',
                   price < 10000000, '5-10 млн', price < 20000000, '10-20 млн',
                   price < 50000000, '20-50 млн', 'свыше 50 млн') AS value,
           price_per_m2, property_type, deal_type
    FROM market.listings_history FINAL
    WHERE observed_at >= toDate('\$month') AND observed_at < addMonths(toDate('\$month'), 1) AND price_per_m2 IS NOT NULL
    UNION ALL
    SELECT scope_key, domain, 'area_band' AS dimension,
           multiIf(area_m2 IS NULL, 'не указано', area_m2 < 50, 'до 50 м2',
                   area_m2 < 100, '50-100 м2', area_m2 < 200, '100-200 м2', 'свыше 200 м2') AS value,
           price_per_m2, property_type, deal_type
    FROM market.listings_history FINAL
    WHERE observed_at >= toDate('\$month') AND observed_at < addMonths(toDate('\$month'), 1) AND price_per_m2 IS NOT NULL
"
for month in $(ch "SELECT DISTINCT toString(month) FROM market.market_aggregates FINAL ORDER BY month"); do
  ch "INSERT INTO market.market_dimensions
      (scope_key, domain, dimension, value, month, observations, ppm_sum,
       median_price_per_m2, property_type, deal_type, rebuilt_at)
  SELECT scope_key, domain, dimension, value, toDate('$month') AS month,
         toInt64(count()) AS observations,
         sum(toFloat64(assumeNotNull(price_per_m2))) AS ppm_sum,
         quantileTDigestState(0.5)(toFloat64(assumeNotNull(price_per_m2))) AS median_price_per_m2,
         property_type, deal_type, now64(3) AS rebuilt_at
  FROM (${DIM_SELECT//\$month/$month})
  GROUP BY scope_key, domain, dimension, value, property_type, deal_type"
done
DIM_ROWS="$(ch "SELECT count() FROM market.market_dimensions FINAL")"
echo "== строк срезов: $DIM_ROWS =="
