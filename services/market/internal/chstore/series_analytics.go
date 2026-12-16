package chstore

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"ocenka/services/market/internal/domain"
)

// SeriesPoint — точка временного ряда витрины (legacy MKT-10).
type SeriesPoint struct {
	Month     string  `json:"month"`
	Count     int64   `json:"count"`
	MedianPPM float64 `json:"median_price_per_m2"`
}

// BreakdownPoint — срез по измерению (тип объекта и т.п.).
type BreakdownPoint struct {
	Key       string  `json:"key"`
	Count     int64   `json:"count"`
	MedianPPM float64 `json:"median_price_per_m2"`
}

// SeriesAnalytics — ряды и срезы для графиков аналитики.
type SeriesAnalytics struct {
	Months        []SeriesPoint    `json:"months"`
	PropertyTypes []BreakdownPoint `json:"property_types"`
	Method        string           `json:"method"`
}

// AnalyticsSeries считает ряды по месяцам и срез по типу объекта из витрины.
// Стоимость зависит от числа месяцев/комбинаций, а не от объёма истории.
func (s *Store) AnalyticsSeries(ctx context.Context, req domain.AnalyticsRequest) (SeriesAnalytics, error) {
	if err := ValidateAggregateFilters(req); err != nil {
		if errors.Is(err, ErrAggregatesUnsupported) {
			return s.analyticsSeriesHistory(ctx, req)
		}
		return SeriesAnalytics{}, err
	}
	conds := []string{"1 = 1"}
	args := []any{}
	if len(req.ScopeKeys) > 0 {
		conds = append(conds, "scope_key IN (?)")
		args = append(args, req.ScopeKeys)
	}
	if req.Domain != "" {
		conds = append(conds, "domain = ?")
		args = append(args, req.Domain)
	}
	if req.Filters.PropertyType != "" {
		conds = append(conds, "property_type = ?")
		args = append(args, req.Filters.PropertyType)
	}
	if req.Filters.DealType != "" {
		conds = append(conds, "deal_type = ?")
		args = append(args, req.Filters.DealType)
	}
	if req.Filters.ObservedFrom != nil {
		conds = append(conds, "month >= toDate(?)")
		args = append(args, req.Filters.ObservedFrom.UTC().Format("2006-01-02"))
	}
	if req.Filters.ObservedTo != nil {
		conds = append(conds, "month <= toDate(?)")
		args = append(args, req.Filters.ObservedTo.UTC().Format("2006-01-02"))
	}
	if req.Filters.Currency != "" {
		conds = append(conds, "currency = ?")
		args = append(args, currencyOrXXX(req.Filters.Currency))
	}
	where := strings.Join(conds, " AND ")

	result := SeriesAnalytics{Method: "aggregates-v1", Months: []SeriesPoint{}, PropertyTypes: []BreakdownPoint{}}

	monthQuery := fmt.Sprintf(`
		SELECT toString(month) AS m,
		       toInt64(sum(observations)) AS c,
		       toFloat64(quantileTDigestMerge(0.5)(median_price_per_m2)) AS med
		FROM market.market_aggregates FINAL
		WHERE %s
		GROUP BY month ORDER BY month`, where)
	rows, err := s.conn.Query(ctx, monthQuery, args...)
	if err != nil {
		return SeriesAnalytics{}, fmt.Errorf("series months: %w", err)
	}
	for rows.Next() {
		var point SeriesPoint
		if err := rows.Scan(&point.Month, &point.Count, &point.MedianPPM); err != nil {
			rows.Close()
			return SeriesAnalytics{}, err
		}
		result.Months = append(result.Months, point)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return SeriesAnalytics{}, err
	}

	typeQuery := fmt.Sprintf(`
		SELECT property_type AS k,
		       toInt64(sum(observations)) AS c,
		       toFloat64(quantileTDigestMerge(0.5)(median_price_per_m2)) AS med
		FROM market.market_aggregates FINAL
		WHERE %s AND property_type <> ''
		GROUP BY property_type ORDER BY c DESC LIMIT 12`, where)
	trows, err := s.conn.Query(ctx, typeQuery, args...)
	if err != nil {
		return SeriesAnalytics{}, fmt.Errorf("series property types: %w", err)
	}
	for trows.Next() {
		var point BreakdownPoint
		if err := trows.Scan(&point.Key, &point.Count, &point.MedianPPM); err != nil {
			trows.Close()
			return SeriesAnalytics{}, err
		}
		result.PropertyTypes = append(result.PropertyTypes, point)
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return SeriesAnalytics{}, err
	}
	return result, nil
}

// analyticsSeriesHistory — fallback для «тонких» фильтров (city/region/price/
// area/geo/source/only_active), которые не поддерживает месячная витрина.
// Считает те же ряды по listings_history с полным BuildFilter и дедупликацией
// по observation_id (обновления внутри месяца не задваивают наблюдения).
func (s *Store) analyticsSeriesHistory(ctx context.Context, req domain.AnalyticsRequest) (SeriesAnalytics, error) {
	fb, err := BuildFilter(domain.SearchRequest{
		Domain:             req.Domain,
		ScopeKeys:          req.ScopeKeys,
		Filters:            req.Filters,
		SnapshotIngestedAt: req.SnapshotIngestedAt,
		AllowFuture:        true,
	})
	if err != nil {
		return SeriesAnalytics{}, fmt.Errorf("series history filter: %w", err)
	}
	where, args := fb.Where()
	dedup := fmt.Sprintf(`
		SELECT observation_id, observed_at, ingested_at, price_per_m2, property_type
		FROM market.listings_history FINAL
		WHERE %s AND price_per_m2 IS NOT NULL
		ORDER BY observation_id, observed_at DESC, ingested_at DESC
		LIMIT 1 BY observation_id`, where)

	result := SeriesAnalytics{Method: "history-v1", Months: []SeriesPoint{}, PropertyTypes: []BreakdownPoint{}}

	monthQuery := fmt.Sprintf(`
		SELECT toString(toStartOfMonth(observed_at)) AS m,
		       toInt64(count()) AS c,
		       toFloat64(quantileTDigest(0.5)(toFloat64(price_per_m2))) AS med
		FROM (%s)
		GROUP BY m ORDER BY m`, dedup)
	rows, err := s.conn.Query(ctx, monthQuery, args...)
	if err != nil {
		return SeriesAnalytics{}, fmt.Errorf("series history months: %w", err)
	}
	for rows.Next() {
		var point SeriesPoint
		if err := rows.Scan(&point.Month, &point.Count, &point.MedianPPM); err != nil {
			rows.Close()
			return SeriesAnalytics{}, err
		}
		result.Months = append(result.Months, point)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return SeriesAnalytics{}, err
	}

	typeQuery := fmt.Sprintf(`
		SELECT property_type AS k,
		       toInt64(count()) AS c,
		       toFloat64(quantileTDigest(0.5)(toFloat64(price_per_m2))) AS med
		FROM (%s)
		WHERE property_type <> ''
		GROUP BY property_type ORDER BY c DESC LIMIT 12`, dedup)
	trows, err := s.conn.Query(ctx, typeQuery, args...)
	if err != nil {
		return SeriesAnalytics{}, fmt.Errorf("series history property types: %w", err)
	}
	for trows.Next() {
		var point BreakdownPoint
		if err := trows.Scan(&point.Key, &point.Count, &point.MedianPPM); err != nil {
			trows.Close()
			return SeriesAnalytics{}, err
		}
		result.PropertyTypes = append(result.PropertyTypes, point)
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return SeriesAnalytics{}, err
	}
	return result, nil
}
