package chstore

import (
	"context"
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
