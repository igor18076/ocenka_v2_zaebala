package chstore

import (
	"context"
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
