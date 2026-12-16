package chstore

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"ocenka/services/market/internal/domain"
)

// DimensionPoint — значение среза (стены/состояние/эпоха/комнаты).
type DimensionPoint struct {
	Key       string  `json:"key"`
	Count     int64   `json:"count"`
	MedianPPM float64 `json:"median_price_per_m2"`
	AvgPPM    float64 `json:"avg_price_per_m2"`
}

// DimensionAnalyticsResult — срез качества предложения из витрины.
type DimensionAnalyticsResult struct {
	Dimension string           `json:"dimension"`
	Items     []DimensionPoint `json:"items"`
	Method    string           `json:"method"`
}

// AllowedDimensions — измерения, которые собираются в market_dimensions.
var AllowedDimensions = map[string]bool{"walls": true, "condition": true, "era": true, "rooms": true, "price_band": true, "area_band": true, "district": true}

// DimensionAnalytics считает распределение по качественному измерению.
func (s *Store) DimensionAnalytics(ctx context.Context, req domain.AnalyticsRequest, dimension string) (DimensionAnalyticsResult, error) {
	if !AllowedDimensions[dimension] {
		return DimensionAnalyticsResult{}, fmt.Errorf("%w: dimension %q", ErrAggregatesUnsupported, dimension)
	}
	if err := ValidateAggregateFilters(req); err != nil {
		if errors.Is(err, ErrAggregatesUnsupported) {
			return s.dimensionAnalyticsHistory(ctx, req, dimension)
		}
		return DimensionAnalyticsResult{}, err
	}
	conds := []string{"dimension = ?"}
	args := []any{dimension}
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

	query := fmt.Sprintf(`
		SELECT value AS k,
		       toInt64(sum(observations)) AS c,
		       toFloat64(quantileTDigestMerge(0.5)(median_price_per_m2)) AS med,
		       if(sum(observations) > 0, sum(ppm_sum) / sum(observations), 0) AS avg_ppm
		FROM market.market_dimensions FINAL
		WHERE %s
		GROUP BY value ORDER BY c DESC LIMIT 20`, strings.Join(conds, " AND "))

	rows, err := s.conn.Query(ctx, query, args...)
	if err != nil {
		return DimensionAnalyticsResult{}, fmt.Errorf("dimension analytics: %w", err)
	}
	defer rows.Close()
	result := DimensionAnalyticsResult{Dimension: dimension, Items: []DimensionPoint{}, Method: "aggregates-v1"}
	for rows.Next() {
		var point DimensionPoint
		if err := rows.Scan(&point.Key, &point.Count, &point.MedianPPM, &point.AvgPPM); err != nil {
			return DimensionAnalyticsResult{}, err
		}
		result.Items = append(result.Items, point)
	}
	return result, rows.Err()
}

// dimensionValueSQL возвращает ClickHouse-выражение значения измерения.
func dimensionValueSQL(dimension string) (string, bool) {
	switch dimension {
	case "walls":
		return "if(wall_material = '', 'не указано', wall_material)", true
	case "condition":
		return "if(condition = '', 'не указано', condition)", true
	case "era":
		return `multiIf(year_built IS NULL, 'не указано',
		                year_built < 1940, 'до 1940',
		                year_built < 1970, '1940-1969',
		                year_built < 1991, '1970-1990',
		                year_built < 2011, '1991-2010',
		                'после 2010')`, true
	case "rooms":
		return "if(rooms IS NULL, 'не указано', toString(rooms))", true
	case "price_band":
		return `multiIf(price IS NULL, 'не указано',
		                price < 5000000, 'до 5 млн',
		                price < 10000000, '5–10 млн',
		                price < 20000000, '10–20 млн',
		                price < 50000000, '20–50 млн',
		                'свыше 50 млн')`, true
	case "area_band":
		return `multiIf(area_m2 IS NULL, 'не указано',
		                area_m2 < 50, 'до 50 м²',
		                area_m2 < 100, '50–100 м²',
		                area_m2 < 200, '100–200 м²',
		                'свыше 200 м²')`, true
	case "district":
		return "if(district = '', 'не указано', district)", true
	default:
		return "", false
	}
}

// dimensionAnalyticsHistory — fallback для фильтров, которые не поддерживает
// витрина (city/region/price/area/geo/source/only_active): считает срез по
// listings_history с полным BuildFilter и дедупликацией observation_id.
func (s *Store) dimensionAnalyticsHistory(ctx context.Context, req domain.AnalyticsRequest, dimension string) (DimensionAnalyticsResult, error) {
	valExpr, ok := dimensionValueSQL(dimension)
	if !ok {
		return DimensionAnalyticsResult{}, fmt.Errorf("%w: dimension %q", ErrAggregatesUnsupported, dimension)
	}
	fb, err := BuildFilter(domain.SearchRequest{
		Domain:             req.Domain,
		ScopeKeys:          req.ScopeKeys,
		Filters:            req.Filters,
		SnapshotIngestedAt: req.SnapshotIngestedAt,
		AllowFuture:        true,
	})
	if err != nil {
		return DimensionAnalyticsResult{}, fmt.Errorf("dimension history filter: %w", err)
	}
	where, args := fb.Where()
	query := fmt.Sprintf(`
		SELECT value AS k,
		       toInt64(count()) AS c,
		       toFloat64(quantileTDigest(0.5)(toFloat64(price_per_m2))) AS med,
		       if(count() > 0, toFloat64(sum(price_per_m2)) / count(), 0) AS avg_ppm
		FROM (
			SELECT observation_id, observed_at, ingested_at, price_per_m2,
			       wall_material, condition, year_built, rooms, price, area_m2, district,
			       %s AS value
			FROM market.listings_history FINAL
			WHERE %s AND price_per_m2 IS NOT NULL
			ORDER BY observation_id, observed_at DESC, ingested_at DESC
			LIMIT 1 BY observation_id
		)
		GROUP BY value ORDER BY c DESC LIMIT 20`, valExpr, where)
	rows, err := s.conn.Query(ctx, query, args...)
	if err != nil {
		return DimensionAnalyticsResult{}, fmt.Errorf("dimension history analytics: %w", err)
	}
	defer rows.Close()
	result := DimensionAnalyticsResult{Dimension: dimension, Items: []DimensionPoint{}, Method: "history-v1"}
	for rows.Next() {
		var point DimensionPoint
		if err := rows.Scan(&point.Key, &point.Count, &point.MedianPPM, &point.AvgPPM); err != nil {
			return DimensionAnalyticsResult{}, err
		}
		result.Items = append(result.Items, point)
	}
	return result, rows.Err()
}
