#!/usr/bin/env bash
# Пересборка срезов market_dimensions из истории (MKT-10 + районы).
#
# Штатно срезы пересобираются при публикации партии (RebuildDimensions), но на
# массовых загрузках их выключают (MARKET_DIMENSIONS_ENABLED=false) и строят
# разово этим скриптом. Пересборка идёт ПО МЕСЯЦАМ: один запрос на весь массив
# упирается в лимит памяти.
#
# Использование: bash scripts/market-dimensions-backfill.sh [--dry-run]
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

if [[ "${1:-}" == "--dry-run" ]]; then
  echo "--dry-run: бэкфилл не выполняется"
  exit 0
fi

BEFORE="$(ch "SELECT count() FROM market.market_dimensions FINAL")"
echo "== строк срезов до: $BEFORE =="

MONTHS="$(ch "SELECT DISTINCT toString(month) FROM market.market_aggregates FINAL ORDER BY month")"
if [[ -z "$MONTHS" ]]; then
  MONTHS="$(ch "SELECT DISTINCT toString(toStartOfMonth(observed_at)) FROM market.listings_history ORDER BY 1")"
fi

for month in $MONTHS; do
  ch "INSERT INTO market.market_dimensions
      (scope_key, domain, dimension, value, month, observations, ppm_sum,
       median_price_per_m2, min_price_per_m2, max_price_per_m2, currency,
       property_type, deal_type, rebuilt_at)
  SELECT scope_key, domain, dimension, value, toDate('$month') AS month,
         toInt64(count()) AS observations,
         sum(toFloat64(assumeNotNull(price_per_m2))) AS ppm_sum,
         quantileTDigestState(0.5)(toFloat64(assumeNotNull(price_per_m2))) AS median_price_per_m2,
         minState(toFloat64(assumeNotNull(price_per_m2))) AS min_price_per_m2,
         maxState(toFloat64(assumeNotNull(price_per_m2))) AS max_price_per_m2,
         currency, property_type, deal_type, now64(3) AS rebuilt_at
  FROM (
      SELECT scope_key, domain, 'walls' AS dimension,
             if(wall_material = '', 'не указано', wall_material) AS value,
             price_per_m2, property_type, deal_type, currency
      FROM market.listings_history FINAL
      WHERE observed_at >= toDate('$month') AND observed_at < addMonths(toDate('$month'), 1)
        AND price_per_m2 IS NOT NULL
      UNION ALL
      SELECT scope_key, domain, 'condition' AS dimension,
             if(condition = '', 'не указано', condition) AS value,
             price_per_m2, property_type, deal_type, currency
      FROM market.listings_history FINAL
      WHERE observed_at >= toDate('$month') AND observed_at < addMonths(toDate('$month'), 1)
        AND price_per_m2 IS NOT NULL
      UNION ALL
      SELECT scope_key, domain, 'era' AS dimension,
             multiIf(year_built IS NULL, 'не указано', year_built < 1940, 'до 1940',
                     year_built < 1970, '1940-1969', year_built < 1991, '1970-1990',
                     year_built < 2011, '1991-2010', 'после 2010') AS value,
             price_per_m2, property_type, deal_type, currency
      FROM market.listings_history FINAL
      WHERE observed_at >= toDate('$month') AND observed_at < addMonths(toDate('$month'), 1)
        AND price_per_m2 IS NOT NULL
      UNION ALL
      SELECT scope_key, domain, 'rooms' AS dimension,
             if(rooms IS NULL, 'не указано', toString(rooms)) AS value,
             price_per_m2, property_type, deal_type, currency
      FROM market.listings_history FINAL
      WHERE observed_at >= toDate('$month') AND observed_at < addMonths(toDate('$month'), 1)
        AND price_per_m2 IS NOT NULL
      UNION ALL
      SELECT scope_key, domain, 'price_band' AS dimension,
             multiIf(price IS NULL, 'не указано', price < 5000000, 'до 5 млн',
                     price < 10000000, '5-10 млн', price < 20000000, '10-20 млн',
                     price < 50000000, '20-50 млн', 'свыше 50 млн') AS value,
             price_per_m2, property_type, deal_type, currency
      FROM market.listings_history FINAL
      WHERE observed_at >= toDate('$month') AND observed_at < addMonths(toDate('$month'), 1)
        AND price_per_m2 IS NOT NULL
      UNION ALL
      SELECT scope_key, domain, 'area_band' AS dimension,
             multiIf(area_m2 IS NULL, 'не указано', area_m2 < 50, 'до 50 м2',
                     area_m2 < 100, '50-100 м2', area_m2 < 200, '100-200 м2', 'свыше 200 м2') AS value,
             price_per_m2, property_type, deal_type, currency
      FROM market.listings_history FINAL
      WHERE observed_at >= toDate('$month') AND observed_at < addMonths(toDate('$month'), 1)
        AND price_per_m2 IS NOT NULL
      UNION ALL
      SELECT scope_key, domain, 'district' AS dimension,
             if(district = '', 'не указано', district) AS value,
             price_per_m2, property_type, deal_type, currency
      FROM market.listings_history FINAL
      WHERE observed_at >= toDate('$month') AND observed_at < addMonths(toDate('$month'), 1)
        AND price_per_m2 IS NOT NULL
  )
  GROUP BY scope_key, domain, dimension, value, property_type, deal_type, currency"
done

AFTER="$(ch "SELECT count() FROM market.market_dimensions FINAL")"
SIZE="$(ch "SELECT formatReadableSize(sum(bytes_on_disk)) FROM system.parts WHERE database='market' AND active AND table='market_dimensions'")"
echo "== строк срезов после: $AFTER; размер: $SIZE =="
