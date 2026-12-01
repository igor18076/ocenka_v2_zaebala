package chstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/domain"
)

// Analytics считает агрегаты по опубликованной истории.
//
// Метод квантилей фиксируется и возвращается в ответе: exact —
// quantileExactIf (точная сортировка значений), approximate — quantileIf
// (резервуарная аппроксимация ClickHouse). При пустой выборке числовые поля
// остаются nil и empty=true: сервис не выдумывает значения.
//
// Валюты не смешиваются: квантили считаются по доминирующей валюте выборки
// (или по явно запрошенной), разбивка по валютам возвращается отдельно.
func (s *Store) Analytics(ctx context.Context, req domain.AnalyticsRequest) (domain.AnalyticsResult, error) {
	searchReq := domain.SearchRequest{
		Domain:             req.Domain,
		ScopeKeys:          req.ScopeKeys,
		Filters:            req.Filters,
		SnapshotIngestedAt: req.SnapshotIngestedAt,
	}
	fb, err := BuildFilter(searchReq)
	if err != nil {
		return domain.AnalyticsResult{}, err
	}
	where, args := fb.Where()

	result := domain.AnalyticsResult{
		Currencies: map[string]int64{},
		SnapshotAt: searchReq.SnapshotIngestedAt,
		Method:     "clickhouse-quantile",
	}
	if result.SnapshotAt.IsZero() {
		result.SnapshotAt = time.Now().UTC()
	}

	// 1. Разбивка по валютам и общий счётчик наблюдений/объявлений.
	currencyQuery := fmt.Sprintf(`
		SELECT currency, toInt64(count()) AS c, toInt64(uniqExact(listing_id)) AS u
		FROM market.listings_history FINAL WHERE %s
		GROUP BY currency ORDER BY c DESC`, where)
	rows, err := s.conn.Query(ctx, currencyQuery, args...)
	if err != nil {
		return domain.AnalyticsResult{}, fmt.Errorf("analytics currencies: %w", err)
	}
	var total, unique int64
	dominant := ""
	var dominantCount int64
	for rows.Next() {
		var cur string
		var c, u int64
		if err := rows.Scan(&cur, &c, &u); err != nil {
			rows.Close()
			return domain.AnalyticsResult{}, err
		}
		cur = strings.TrimRight(cur, "\x00")
		result.Currencies[cur] += c
		total += c
		unique += u
		if c > dominantCount {
			dominant, dominantCount = cur, c
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return domain.AnalyticsResult{}, err
	}
	result.Count = total
	result.UniqueListings = unique
	if total == 0 {
		result.Empty = true
		result.QuantileMethod = "exact"
		result.Currency = dominant
		return result, nil
	}
	if req.Filters.Currency != "" {
		dominant = currencyOrXXX(req.Filters.Currency)
	}
	if dominant == "" || dominant == "XXX" {
		// Нет ни одной строки с ценой — медианы не определены.
		result.Empty = false
		result.Currency = ""
		result.QuantileMethod = quantileMethod(req.QuantileMethod)
		result.Method = "count-only"
		return result, nil
	}

	exact := quantileMethod(req.QuantileMethod) == "exact"
	quantileFn := "quantileIf"
	if exact {
		quantileFn = "quantileExactIf"
	}
	metricsQuery := fmt.Sprintf(`
		SELECT
			toInt64(count()) AS c,
			toInt64(uniqExact(listing_id)) AS u,
			toInt64(countIf(price IS NOT NULL)) AS priced,
			toDecimal64(%s(0.5)(price, price IS NOT NULL), 2) AS median_price,
			toDecimal64(%s(0.5)(price_per_m2, price_per_m2 IS NOT NULL), 2) AS median_ppm,
			toDecimal64(%s(0.25)(price_per_m2, price_per_m2 IS NOT NULL), 2) AS p25,
			toDecimal64(%s(0.75)(price_per_m2, price_per_m2 IS NOT NULL), 2) AS p75,
			min(observed_at) AS min_observed_at,
			max(observed_at) AS max_observed_at
		FROM market.listings_history FINAL
		WHERE %s AND currency = ?`,
		quantileFn, quantileFn, quantileFn, quantileFn, where)
	metricArgs := append(append([]any{}, args...), dominant)

	var (
		c, u, priced int64
		medianPrice  decimal.Decimal
		medianPPM    decimal.Decimal
		p25, p75     decimal.Decimal
		minObserved  time.Time
		maxObserved  time.Time
	)
	if err := s.conn.QueryRow(ctx, metricsQuery, metricArgs...).Scan(
		&c, &u, &priced, &medianPrice, &medianPPM, &p25, &p75, &minObserved, &maxObserved,
	); err != nil {
		return domain.AnalyticsResult{}, fmt.Errorf("analytics metrics: %w", err)
	}
	result.Count = c
	result.UniqueListings = u
	result.Currency = dominant
	result.QuantileMethod = quantileMethod(req.QuantileMethod)
	result.Method = "clickhouse-" + result.QuantileMethod
	if priced > 0 {
		mp := medianPrice.Round(2)
		ppm := medianPPM.Round(2)
		v25 := p25.Round(2)
		v75 := p75.Round(2)
		result.MedianPrice = &mp
		result.MedianPPM = &ppm
		result.P25 = &v25
		result.P75 = &v75
	}
	if !minObserved.IsZero() && !maxObserved.IsZero() && maxObserved.Unix() > 0 {
		result.Period = &domain.Period{From: minObserved.UTC(), To: maxObserved.UTC()}
	}
	return result, nil
}

func quantileMethod(m string) string {
	if m == "exact" {
		return "exact"
	}
	return "approximate"
}

// AggregateRow — строка витрины market_aggregates.
type AggregateRow struct {
	ScopeKey     string
	Domain       string
	RegionID     uint32
	CityID       uint32
	PropertyType string
	DealType     string
	PriceKind    string
	Currency     string
	Month        time.Time
	Observations uint64
	Listings     uint64
	MedianPrice  *decimal.Decimal
	MedianPPM    *decimal.Decimal
	P25          *decimal.Decimal
	P75          *decimal.Decimal
}

// Aggregates читает витрины за диапазон месяцев. Между сборками
// ReplacingMergeTree хранит несколько строк группы — FINAL берёт последнюю
// сборку (rebuilt_at), поэтому цифры не двоятся.
func (s *Store) Aggregates(ctx context.Context, scopeKeys []string, domainName string, from, to time.Time) ([]AggregateRow, error) {
	if len(scopeKeys) == 0 {
		return nil, fmt.Errorf("scope is required")
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(scopeKeys)), ",")
	args := make([]any, 0, len(scopeKeys)+3)
	for _, k := range scopeKeys {
		args = append(args, k)
	}
	args = append(args, domainName, from, to)
	query := fmt.Sprintf(`
		SELECT scope_key, domain, region_id, city_id, property_type, deal_type, price_kind,
		       currency, month, observations, listings,
		       median_priceMerge(median_price), median_price_per_m2Merge(median_price_per_m2),
		       p25_price_per_m2Merge(p25_price_per_m2), p75_price_per_m2Merge(p75_price_per_m2)
		FROM market.market_aggregates FINAL
		WHERE scope_key IN (%s) AND domain = ? AND month >= toDate(?) AND month < toDate(?)
		ORDER BY month, region_id, city_id`, placeholders)
	rows, err := s.conn.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read aggregates: %w", err)
	}
	defer rows.Close()
	var out []AggregateRow
	for rows.Next() {
		var (
			r                 AggregateRow
			mp, ppm, p25, p75 decimal.Decimal
		)
		if err := rows.Scan(&r.ScopeKey, &r.Domain, &r.RegionID, &r.CityID, &r.PropertyType,
			&r.DealType, &r.PriceKind, &r.Currency, &r.Month, &r.Observations, &r.Listings,
			&mp, &ppm, &p25, &p75); err != nil {
			return nil, err
		}
		r.MedianPrice = &mp
		r.MedianPPM = &ppm
		r.P25 = &p25
		r.P75 = &p75
		out = append(out, r)
	}
	return out, rows.Err()
}
