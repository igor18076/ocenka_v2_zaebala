package chstore

import (
	"context"
	"fmt"
	"time"
)

// Analytics v2 — производные витрины (migrations/clickhouse/0017_analytics_v2.sql
// + 0018_analytics_v2_latest_columns.sql).
//
// Источник — только market.listings_history FINAL; исходные строки не
// изменяются и не удаляются. Аномальные значения помечаются (quality_flags
// нормализации + IQR-флаг витрины) и исключаются из ценовых агрегатов.
// Запись — INSERT-only в ReplacingMergeTree(rebuilt_at); чтение с FINAL.

// v2AttrsSQL извлекает только три нужных ключа Map(attributes), чтобы не
// тащить в сортировку/окно весь attributes (в нём бывает длинный description).
const v2AttrsSQL = `
	attributes['Срок аренды'] AS rent_attr,
	attributes['Срок сдачи'] AS delivery_attr,
	attributes['Название ЖК'] AS zhk_attr,
	attributes['Вид объекта'] AS object_kind_attr`

const v2DerivedSQL = `
	multiIf(deal_type = 'sale', 'sale',
		deal_type = 'rent',
			multiIf(rent_attr = 'Посуточно', 'rent_daily',
				rent_attr = 'На длительный срок', 'rent_long', 'rent_unknown'),
		deal_type = '', 'unknown', deal_type) AS deal_bucket,
	if(deal_type = 'rent',
		multiIf(rent_attr = 'Посуточно', 'daily',
			rent_attr = 'На длительный срок', 'long', 'unknown'),
		'') AS rent_period,
	if(property_type IN ('apartment', 'house', 'room'),
		if(object_kind_attr = 'Новостройка', 'new',
			if(object_kind_attr = 'Вторичка', 'secondary',
				if(delivery_attr != '' OR zhk_attr != '', 'new', 'unknown'))),
		'not_applicable') AS market_segment,
	multiIf(deal_type = 'sale' AND property_type = 'land', 'RUB_PER_SOTKA',
		deal_type = 'sale', 'RUB_PER_M2',
		deal_type = 'rent' AND rent_attr = 'На длительный срок', 'RUB_PER_MONTH',
		deal_type = 'rent' AND rent_attr = 'Посуточно', 'RUB_PER_DAY',
		'') AS price_unit`

// v2UnitPriceSQL — удельная цена по единице сегмента; NULL при неизвестной
// единице/невалидной площади. Для земли — ₽/сотка (area_m2/100), для аренды —
// цена объекта в месяц/сутки.
const v2UnitPriceSQL = `
	if(deal_type = 'sale' AND property_type = 'land',
		if(price_f IS NULL OR area_f IS NULL OR area_f <= 0, NULL, price_f / (area_f / 100)),
		if(deal_type = 'sale',
			if(price_f IS NULL OR area_f IS NULL OR area_f <= 0, NULL, price_f / area_f),
			if(deal_type = 'rent' AND rent_attr IN ('Посуточно', 'На длительный срок'),
				if(price_f IS NULL, NULL, price_f), NULL))) AS unit_price`

const v2PriceValidSQL = `if(price_f IS NOT NULL AND price_f > 0
	AND NOT has(quality_flags, 'price_anomaly') AND NOT has(quality_flags, 'price_out_of_range'), 1, 0) AS price_valid`

const v2UnitPriceValidSQL = `if(price_valid = 1 AND unit_price IS NOT NULL AND price_unit != ''
	AND (
		(price_unit = 'RUB_PER_SOTKA' AND NOT has(quality_flags, 'land_area_unit_unverified') AND NOT has(quality_flags, 'area_anomaly'))
		OR (price_unit = 'RUB_PER_M2' AND NOT has(quality_flags, 'area_anomaly') AND NOT has(quality_flags, 'price_per_m2_anomaly'))
		OR price_unit IN ('RUB_PER_MONTH', 'RUB_PER_DAY')
	), 1, 0) AS unit_price_valid`

// v2WindowSQL — IQR внутри сопоставимого сегмента. Группы <8 или IQR=0 не
// фильтруются; n — число валидных unit-price в окне.
const v2WindowSQL = `
	quantile(0.25)(if(unit_price_valid = 1, unit_price, NULL)) OVER (PARTITION BY region_id, property_type, deal_bucket, market_segment, price_unit, currency_norm) AS q1,
	quantile(0.75)(if(unit_price_valid = 1, unit_price, NULL)) OVER (PARTITION BY region_id, property_type, deal_bucket, market_segment, price_unit, currency_norm) AS q3,
	sum(toUInt64(unit_price_valid)) OVER (PARTITION BY region_id, property_type, deal_bucket, market_segment, price_unit, currency_norm) AS n`

const v2IqrSQL = `if(unit_price_valid = 1 AND n >= 8 AND q3 > q1
	AND (unit_price < q1 - 1.5 * (q3 - q1) OR unit_price > q3 + 1.5 * (q3 - q1)), 1, 0) AS iqr_outlier`

// latestV2SQL: текущий срез — последняя версия каждого объявления. Все
// промежуточные слои явные: ClickHouse не даёт ссылаться на алиасы того же
// SELECT, а нам нужны price_valid → unit_price_valid → окно IQR → clean.
const latestV2SQL = `
INSERT INTO market.listings_latest
(scope_key, domain, listing_id, observation_id, observed_at, ingested_at, source_code,
 region_id, region_code, city_id, city, district, address_hash, lat, lon,
 property_type, deal_type, rent_period, deal_bucket, market_segment,
 price, currency, area_m2, rooms, year_built, wall_material, condition, quality_flags, is_active,
 price_unit, unit_price, price_valid, unit_price_valid, iqr_outlier, unit_price_clean, rebuilt_at)
SELECT scope_key, domain, listing_id, observation_id, observed_at, ingested_at, source_code,
 region_id, region_code, city_id, city, district, address_hash, lat, lon,
 property_type, deal_type, rent_period, deal_bucket, market_segment,
 price_f, currency_norm, area_f, rooms, year_built, wall_material, condition, quality_flags, is_active,
 price_unit, unit_price, price_valid, unit_price_valid, iqr_outlier,
 if(unit_price_valid = 1 AND iqr_outlier = 0, 1, 0) AS unit_price_clean, now64(3) AS rebuilt_at
FROM (
	SELECT *, ` + v2IqrSQL + `
	FROM (
		SELECT *, ` + v2WindowSQL + `
		FROM (
			SELECT *, ` + v2UnitPriceValidSQL + `
			FROM (
				SELECT *, ` + v2PriceValidSQL + `, ` + v2UnitPriceSQL + `
				FROM (
					SELECT
						scope_key, domain, listing_id, observation_id, observed_at, ingested_at,
						source_code, region_id, region_code, city_id, city, district,
						cityHash64(address) AS address_hash, lat, lon,
						property_type, deal_type, price_f, area_f, currency_norm,
						rooms, year_built, wall_material, condition, quality_flags, is_active,
						` + v2AttrsSQL + `,
						` + v2DerivedSQL + `
					FROM (
						SELECT
							h.scope_key, h.domain, h.listing_id, h.observation_id, h.observed_at, h.ingested_at,
							h.source_code, h.region_id, h.region_code, h.city_id, h.city, h.district, h.address, h.lat, h.lon,
							h.property_type, h.deal_type, h.rooms, h.year_built, h.wall_material, h.condition,
							h.quality_flags, h.is_active, h.attributes,
							toNullable(if(isNull(h.price), NULL, toFloat64(h.price))) AS price_f,
							toNullable(if(isNull(h.area_m2), NULL, toFloat64(h.area_m2))) AS area_f,
							replaceRegexpAll(toString(h.currency), '\\x00', '') AS currency_norm
						FROM market.listings_history AS h
						WHERE h.scope_key = ?
						  AND h.observation_id IN (
							SELECT observation_id FROM market.listings_current FINAL WHERE scope_key = ?
						  )
						ORDER BY h.listing_id, h.observed_at DESC, h.ingested_at DESC
						LIMIT 1 BY h.listing_id
					)
				)
			)
		)
	)
)
SETTINGS max_memory_usage = 26843545600, max_execution_time = 300
`

// monthlyV2SQL: месячный кросс-срез — одна последняя версия объявления в
// месяце. В витрину попадают только строки unit_price_clean=1 (валидная
// цена/единица и не IQR-выброс). Количества всех объявлений/версий API
// считает отдельно, поэтому исключённые строки не теряются.
const monthlyV2SQL = `
INSERT INTO market.analytics_monthly_v2
(scope_key, domain, month, region_id, region_code, city_id, city, district,
 property_type, deal_bucket, rent_period, market_segment, source_code, is_active,
 price_unit, currency, listings, priced, price_sum, price_n, unit_price_sum, unit_price_n,
 area_sum, area_n, median_price, p10_price, p25_price, p75_price, p90_price,
 median_unit_price, p10_unit_price, p25_unit_price, p75_unit_price, p90_unit_price, rebuilt_at)
SELECT scope_key, domain, toDate(?) AS month, region_id, region_code, city_id, city, district,
 property_type, deal_bucket, rent_period, market_segment, source_code, is_active,
 price_unit, currency_norm, toInt64(count()) AS listings, toInt64(count()) AS priced,
 sum(assumeNotNull(price_f)) AS price_sum, toInt64(count()) AS price_n,
 sum(assumeNotNull(unit_price)) AS unit_price_sum, toInt64(count()) AS unit_price_n,
 sum(ifNull(area_f, 0)) AS area_sum, toInt64(countIf(area_f IS NOT NULL)) AS area_n,
 quantileTDigestState(0.5)(assumeNotNull(price_f)) AS median_price,
 quantileTDigestState(0.1)(assumeNotNull(price_f)) AS p10_price,
 quantileTDigestState(0.25)(assumeNotNull(price_f)) AS p25_price,
 quantileTDigestState(0.75)(assumeNotNull(price_f)) AS p75_price,
 quantileTDigestState(0.9)(assumeNotNull(price_f)) AS p90_price,
 quantileTDigestState(0.5)(assumeNotNull(unit_price)) AS median_unit_price,
 quantileTDigestState(0.1)(assumeNotNull(unit_price)) AS p10_unit_price,
 quantileTDigestState(0.25)(assumeNotNull(unit_price)) AS p25_unit_price,
 quantileTDigestState(0.75)(assumeNotNull(unit_price)) AS p75_unit_price,
 quantileTDigestState(0.9)(assumeNotNull(unit_price)) AS p90_unit_price,
 now64(3) AS rebuilt_at
FROM (
	SELECT * FROM (
		SELECT *, ` + v2IqrSQL + `
		FROM (
			SELECT *, ` + v2WindowSQL + `
			FROM (
				SELECT *, ` + v2UnitPriceValidSQL + `
				FROM (
					SELECT *, ` + v2PriceValidSQL + `, ` + v2UnitPriceSQL + `
					FROM (
						SELECT
							scope_key, domain, region_id, region_code, city_id, city, district,
							property_type, deal_type, source_code, is_active, quality_flags,
							price_f, area_f, currency_norm,
							` + v2AttrsSQL + `,
							` + v2DerivedSQL + `
						FROM (
							SELECT
								scope_key, domain, region_id, region_code, city_id, city, district,
								property_type, deal_type, source_code, is_active, quality_flags, attributes,
								toNullable(if(isNull(price), NULL, toFloat64(price))) AS price_f,
								toNullable(if(isNull(area_m2), NULL, toFloat64(area_m2))) AS area_f,
								replaceRegexpAll(toString(currency), '\\x00', '') AS currency_norm
							FROM market.listings_history FINAL
							WHERE scope_key = ? AND observed_at >= ? AND observed_at < ?
							ORDER BY listing_id, observed_at DESC, ingested_at DESC
							LIMIT 1 BY listing_id
						)
					)
				)
			)
		)
	)
	WHERE unit_price_valid = 1 AND iqr_outlier = 0
)
GROUP BY scope_key, domain, region_id, region_code, city_id, city, district,
 property_type, deal_bucket, rent_period, market_segment, source_code, is_active,
 price_unit, currency_norm
`

// lifecycleV2SQL: одна строка на объявление по всей истории. Внутренний слой
// дедуплицирует observation_id и несёт только нужные поля; средний — считает
// массивы цен по listing_id; внешний — first/last/изменения/снижения.
const lifecycleV2SQL = `
INSERT INTO market.listing_lifecycle
(scope_key, domain, listing_id, property_type, deal_type, rent_period, deal_bucket,
 market_segment, region_id, region_code, city_id, city, district, source_code, currency,
 first_observed_at, last_observed_at, observations, first_price, last_price, min_price, max_price,
 price_changes, price_cuts, max_cut_pct, rooms, last_area_m2, last_is_active, last_observation_id, rebuilt_at)
SELECT scope_key, domain, listing_id,
	property_type, deal_type, rent_period, deal_bucket, market_segment,
	region_id, region_code, city_id, city, district, source_code, currency_norm,
	first_observed_at, last_observed_at, observations,
	if(length(prices) > 0, prices[1], NULL) AS first_price,
	if(length(prices) > 0, prices[length(prices)], NULL) AS last_price,
	min_price, max_price,
	arrayCount(x -> x != 0, deltas) AS price_changes,
	arrayCount(x -> x < 0, deltas) AS price_cuts,
	if(length(prices) > 1, arrayMax(arrayMap(i -> if(prices[i] < prices[i-1], (prices[i-1] - prices[i]) / prices[i-1] * 100, 0), range(2, length(prices) + 1))), 0) AS max_cut_pct,
	rooms, last_area_m2, last_is_active, last_observation_id, now64(3)
FROM (
	SELECT listing_id, scope_key, domain,
		argMax(property_type, observed_at) AS property_type,
		argMax(deal_type, observed_at) AS deal_type,
		argMax(rent_period, observed_at) AS rent_period,
		argMax(deal_bucket, observed_at) AS deal_bucket,
		argMax(market_segment, observed_at) AS market_segment,
		argMax(region_id, observed_at) AS region_id,
		argMax(region_code, observed_at) AS region_code,
		argMax(city_id, observed_at) AS city_id,
		argMax(city, observed_at) AS city,
		argMax(district, observed_at) AS district,
		argMax(source_code, observed_at) AS source_code,
		argMax(currency_norm, observed_at) AS currency_norm,
		min(observed_at) AS first_observed_at,
		max(observed_at) AS last_observed_at,
		toInt64(count()) AS observations,
		if(count(price_f) > 0, min(price_f), NULL) AS min_price,
		if(count(price_f) > 0, max(price_f), NULL) AS max_price,
		argMax(rooms, observed_at) AS rooms,
		argMax(area_f, observed_at) AS last_area_m2,
		argMax(is_active, observed_at) AS last_is_active,
		argMax(observation_id, observed_at) AS last_observation_id,
		arraySort(x -> x.1, groupArrayIf((observed_at, assumeNotNull(price_f)), price_f IS NOT NULL)) AS seq,
		arrayMap(x -> x.2, seq) AS prices,
		arrayDifference(prices) AS deltas
	FROM (
		SELECT
			listing_id, scope_key, domain, observed_at, observation_id, is_active,
			price_f, area_f, rooms, property_type, deal_type,
			region_id, region_code, city_id, city, district, source_code, currency_norm,
			rent_attr, delivery_attr, zhk_attr, object_kind_attr,
			` + v2DerivedSQL + `
		FROM (
			SELECT
				listing_id, scope_key, domain, observed_at, observation_id, is_active,
				toNullable(if(isNull(price), NULL, toFloat64(price))) AS price_f,
				toNullable(if(isNull(area_m2), NULL, toFloat64(area_m2))) AS area_f,
				rooms, property_type, deal_type, region_id, region_code, city_id, city,
				district, source_code,
				replaceRegexpAll(toString(currency), '\\x00', '') AS currency_norm,
				` + v2AttrsSQL + `
			FROM market.listings_history
			WHERE scope_key = ? AND observed_at <= now64(3)
			ORDER BY observation_id, observed_at DESC, ingested_at DESC
			LIMIT 1 BY observation_id
		)
	)
	GROUP BY listing_id, scope_key, domain
)
SETTINGS max_memory_usage = 26843545600, max_execution_time = 900
`

// RebuildLatestV2 пересобирает market.listings_latest.
func (s *Store) RebuildLatestV2(ctx context.Context, scopeKey string) (int64, error) {
	if scopeKey == "" {
		scopeKey = "system"
	}
	if err := s.conn.Exec(ctx, latestV2SQL, scopeKey, scopeKey); err != nil {
		return 0, fmt.Errorf("rebuild listings_latest v2: %w", err)
	}
	var n int64
	if err := s.conn.QueryRow(ctx, `SELECT toInt64(count()) FROM market.listings_latest FINAL WHERE scope_key = ?`, scopeKey).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// RebuildMonthlyV2 пересобирает market.analytics_monthly_v2 за месяц.
func (s *Store) RebuildMonthlyV2(ctx context.Context, scopeKey string, month time.Time) (int64, error) {
	if scopeKey == "" {
		scopeKey = "system"
	}
	monthStart := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	monthEnd := monthStart.AddDate(0, 1, 0)
	if err := s.conn.Exec(ctx, monthlyV2SQL, monthStart.Format("2006-01-02"), scopeKey, monthStart, monthEnd); err != nil {
		return 0, fmt.Errorf("rebuild analytics_monthly_v2 %s: %w", monthStart.Format("2006-01"), err)
	}
	var n int64
	if err := s.conn.QueryRow(ctx, `SELECT toInt64(count()) FROM market.analytics_monthly_v2 FINAL WHERE scope_key = ? AND month = toDate(?)`,
		scopeKey, monthStart.Format("2006-01-02")).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// RebuildLifecycleV2 пересобирает market.listing_lifecycle.
func (s *Store) RebuildLifecycleV2(ctx context.Context, scopeKey string) (int64, error) {
	if scopeKey == "" {
		scopeKey = "system"
	}
	if err := s.conn.Exec(ctx, lifecycleV2SQL, scopeKey); err != nil {
		return 0, fmt.Errorf("rebuild listing_lifecycle v2: %w", err)
	}
	var n int64
	if err := s.conn.QueryRow(ctx, `SELECT toInt64(count()) FROM market.listing_lifecycle FINAL WHERE scope_key = ?`, scopeKey).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// currentV2SQL — агрегированная текущая витрина из listings_latest.
const currentV2SQL = `
INSERT INTO market.analytics_current_v2
(scope_key, domain, observed_month, region_id, region_code, city_id, city, district, property_type,
 deal_bucket, rent_period, market_segment, source_code, is_active, price_unit, currency,
 listings, priced, area_valid, rooms_known, year_built_known, walls_known, condition_known,
 price_sample, unit_price_sample, price_sum, price_n, unit_price_sum, unit_price_n, area_sum, area_n,
 median_price, p10_price, p25_price, p75_price, p90_price,
 median_unit_price, p10_unit_price, p25_unit_price, p75_unit_price, p90_unit_price,
 first_observed_at, last_observed_at, rebuilt_at)
SELECT scope_key, domain, toStartOfMonth(observed_at) AS observed_month, region_id, region_code, city_id, city, district, property_type,
 deal_bucket, rent_period, market_segment, source_code, is_active, price_unit, currency,
 toInt64(count()) AS listings,
 toInt64(countIf(price_valid = 1)) AS priced,
 toInt64(countIf(area_m2 IS NOT NULL AND area_m2 > 0)) AS area_valid,
 toInt64(countIf(rooms IS NOT NULL)) AS rooms_known,
 toInt64(countIf(year_built IS NOT NULL)) AS year_built_known,
 toInt64(countIf(wall_material != '')) AS walls_known,
 toInt64(countIf(condition != '')) AS condition_known,
 toInt64(countIf(price_valid = 1)) AS price_sample,
 toInt64(countIf(unit_price_clean = 1)) AS unit_price_sample,
 sumIf(ifNull(price, 0), price_valid = 1) AS price_sum,
 toInt64(countIf(price_valid = 1)) AS price_n,
 sumIf(ifNull(unit_price, 0), unit_price_clean = 1) AS unit_price_sum,
 toInt64(countIf(unit_price_clean = 1)) AS unit_price_n,
 sum(ifNull(area_m2, 0)) AS area_sum,
 toInt64(countIf(area_m2 IS NOT NULL)) AS area_n,
 quantileTDigestStateIf(0.5)(ifNull(price, 0), price_valid = 1) AS median_price,
 quantileTDigestStateIf(0.1)(ifNull(price, 0), price_valid = 1) AS p10_price,
 quantileTDigestStateIf(0.25)(ifNull(price, 0), price_valid = 1) AS p25_price,
 quantileTDigestStateIf(0.75)(ifNull(price, 0), price_valid = 1) AS p75_price,
 quantileTDigestStateIf(0.9)(ifNull(price, 0), price_valid = 1) AS p90_price,
 quantileTDigestStateIf(0.5)(ifNull(unit_price, 0), unit_price_clean = 1) AS median_unit_price,
 quantileTDigestStateIf(0.1)(ifNull(unit_price, 0), unit_price_clean = 1) AS p10_unit_price,
 quantileTDigestStateIf(0.25)(ifNull(unit_price, 0), unit_price_clean = 1) AS p25_unit_price,
 quantileTDigestStateIf(0.75)(ifNull(unit_price, 0), unit_price_clean = 1) AS p75_unit_price,
 quantileTDigestStateIf(0.9)(ifNull(unit_price, 0), unit_price_clean = 1) AS p90_unit_price,
 min(observed_at) AS first_observed_at,
 max(observed_at) AS last_observed_at,
 now64(3) AS rebuilt_at
FROM market.listings_latest FINAL
WHERE scope_key = ?
GROUP BY scope_key, domain, observed_month, region_id, region_code, city_id, city, district, property_type,
 deal_bucket, rent_period, market_segment, source_code, is_active, price_unit, currency
SETTINGS max_memory_usage = 26843545600, max_execution_time = 300
`

// RebuildCurrentV2 пересобирает агрегированную текущую витрину v2.
func (s *Store) RebuildCurrentV2(ctx context.Context, scopeKey string) (int64, error) {
	if scopeKey == "" {
		scopeKey = "system"
	}
	if err := s.conn.Exec(ctx, currentV2SQL, scopeKey); err != nil {
		return 0, fmt.Errorf("rebuild analytics_current_v2: %w", err)
	}
	var n int64
	if err := s.conn.QueryRow(ctx, `SELECT toInt64(count()) FROM market.analytics_current_v2 FINAL WHERE scope_key = ?`, scopeKey).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

const countsV2SQL = `
INSERT INTO market.analytics_monthly_counts_v2
(scope_key, domain, month, region_id, region_code, city_id, city, district, property_type,
 deal_bucket, rent_period, market_segment, source_code, is_active, currency, versions, listings, rebuilt_at)
SELECT scope_key, domain, toDate(?) AS month, region_id, region_code, city_id, city, district, property_type,
 deal_bucket, rent_period, market_segment, source_code, is_active, currency_norm,
 toInt64(count()) AS versions, toInt64(uniqExact(listing_id)) AS listings, now64(3) AS rebuilt_at
FROM (
	SELECT listing_id, observed_at, scope_key, domain, region_id, region_code, city_id, city, district,
		property_type, source_code, is_active, currency_norm, quality_flags,
		` + v2AttrsSQL + `,
		` + v2DerivedSQL + `
	FROM (
		SELECT listing_id, observed_at, scope_key, domain, region_id, region_code, city_id, city, district,
			property_type, deal_type, source_code, is_active, quality_flags, attributes,
			replaceRegexpAll(toString(currency), '\\x00', '') AS currency_norm
		FROM market.listings_history FINAL
		WHERE scope_key = ? AND observed_at >= ? AND observed_at < ?
		ORDER BY observation_id, observed_at DESC, ingested_at DESC
		LIMIT 1 BY observation_id
	)
)
GROUP BY scope_key, domain, region_id, region_code, city_id, city, district, property_type,
 deal_bucket, rent_period, market_segment, source_code, is_active, currency_norm
SETTINGS max_memory_usage = 26843545600, max_execution_time = 300
`

// RebuildMonthlyCountsV2 пересобирает счётчики всех версий/объявлений за месяц
// (включая строки без цены/площади, которые не попадают в clean-витрину).
func (s *Store) RebuildMonthlyCountsV2(ctx context.Context, scopeKey string, month time.Time) (int64, error) {
	if scopeKey == "" {
		scopeKey = "system"
	}
	monthStart := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	monthEnd := monthStart.AddDate(0, 1, 0)
	if err := s.conn.Exec(ctx, countsV2SQL, monthStart.Format("2006-01-02"), scopeKey, monthStart, monthEnd); err != nil {
		return 0, fmt.Errorf("rebuild analytics_monthly_counts_v2 %s: %w", monthStart.Format("2006-01"), err)
	}
	var n int64
	if err := s.conn.QueryRow(ctx, `SELECT toInt64(count()) FROM market.analytics_monthly_counts_v2 FINAL WHERE scope_key = ? AND month = toDate(?)`,
		scopeKey, monthStart.Format("2006-01-02")).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// RebuildAnalyticsV2 пересобирает все три витрины v2.
func (s *Store) RebuildAnalyticsV2(ctx context.Context, scopeKey string, months []time.Time, logf func(string, ...any)) error {
	if scopeKey == "" {
		scopeKey = "system"
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	started := time.Now()
	for _, m := range months {
		st := time.Now()
		n, err := s.RebuildMonthlyV2(ctx, scopeKey, m)
		if err != nil {
			return err
		}
		cnt, err := s.RebuildMonthlyCountsV2(ctx, scopeKey, m)
		if err != nil {
			return err
		}
		logf("analytics v2 month rebuilt", "month", m.Format("2006-01"), "rows", n, "count_rows", cnt, "took", time.Since(st).String())
	}
	st := time.Now()
	nLatest, err := s.RebuildLatestV2(ctx, scopeKey)
	if err != nil {
		return err
	}
	logf("analytics v2 latest rebuilt", "rows", nLatest, "took", time.Since(st).String())
	st = time.Now()
	nLife, err := s.RebuildLifecycleV2(ctx, scopeKey)
	if err != nil {
		return err
	}
	logf("analytics v2 lifecycle rebuilt", "rows", nLife, "took", time.Since(st).String())
	st = time.Now()
	nCur, err := s.RebuildCurrentV2(ctx, scopeKey)
	if err != nil {
		return err
	}
	logf("analytics v2 current summary rebuilt", "rows", nCur, "took", time.Since(st).String())
	logf("analytics v2 rebuild finished", "months", len(months), "took", time.Since(started).String())
	return nil
}
