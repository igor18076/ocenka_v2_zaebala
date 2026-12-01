package chstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/domain"
)

// AggregatedAnalyticsResult — аналитика по витрине market_aggregates.
type AggregatedAnalyticsResult struct {
	Count          int64            `json:"count"`
	UniqueListings int64            `json:"unique_listings"`
	MedianPrice    *decimal.Decimal `json:"median_price"`
	MedianPPM      *decimal.Decimal `json:"median_price_per_m2"`
	P25            *decimal.Decimal `json:"p25"`
	P75            *decimal.Decimal `json:"p75"`
	AvgPrice       *decimal.Decimal `json:"avg_price"`
	AvgPPM         *decimal.Decimal `json:"avg_price_per_m2"`
	Currency       string           `json:"currency"`
	Months         int64            `json:"months"`
	Period         *domain.Period   `json:"period"`
	Method         string           `json:"method"`
}

// ErrAggregatesUnsupported — фильтр нельзя посчитать по витрине (нужна история).
var ErrAggregatesUnsupported = fmt.Errorf("filter combination is not supported by aggregates")

// ValidateAggregateFilters сообщает, можно ли посчитать выборку по витрине.
// Витрина хранит агрегаты по (scope, domain, регион, город, тип, сделка, вид
// цены, валюта, месяц), поэтому «тонкие» фильтры (цена, площадь, гео-радиус,
// конкретная дата оценки) требуют истории.
func ValidateAggregateFilters(req domain.AnalyticsRequest) error {
	f := req.Filters
	switch {
	case f.Lat != nil || f.Lon != nil || f.RadiusM > 0:
		return fmt.Errorf("%w: geo filters", ErrAggregatesUnsupported)
	case f.PriceMin != nil || f.PriceMax != nil:
		return fmt.Errorf("%w: price range", ErrAggregatesUnsupported)
	case f.AreaMin != nil || f.AreaMax != nil:
		return fmt.Errorf("%w: area range", ErrAggregatesUnsupported)
	case f.AsOf != nil:
		return fmt.Errorf("%w: as_of", ErrAggregatesUnsupported)
	case f.RegionCode != "":
		return fmt.Errorf("%w: region_code needs geo reference", ErrAggregatesUnsupported)
	case f.City != "":
		return fmt.Errorf("%w: city needs geo reference", ErrAggregatesUnsupported)
	case f.SourceCode != "":
		return fmt.Errorf("%w: source_code is not aggregated", ErrAggregatesUnsupported)
	case f.OnlyActive != nil && *f.OnlyActive:
		return fmt.Errorf("%w: only_active is not aggregated", ErrAggregatesUnsupported)
	}
	return nil
}

// AggregatedAnalytics считает медианы по месячной витрине.
//
// Стоимость запроса зависит от числа месяцев и комбинаций регионов/типов, а не
// от числа наблюдений: на 1M это ~30–70 мс против ~400 мс по истории. Именно
// этот путь нужен для SLO на 160M (см. docs/performance/MARKET_BENCHMARK.md §11).
func (s *Store) AggregatedAnalytics(ctx context.Context, req domain.AnalyticsRequest) (AggregatedAnalyticsResult, error) {
	if err := ValidateAggregateFilters(req); err != nil {
		return AggregatedAnalyticsResult{}, err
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
	if req.Filters.PriceKind != "" {
		conds = append(conds, "price_kind = ?")
		args = append(args, req.Filters.PriceKind)
	}
	if req.Filters.ObservedFrom != nil {
		conds = append(conds, "month >= toDate(?)")
		args = append(args, req.Filters.ObservedFrom.UTC().Format("2006-01-02"))
	}
	if req.Filters.ObservedTo != nil {
		conds = append(conds, "month <= toDate(?)")
		args = append(args, req.Filters.ObservedTo.UTC().Format("2006-01-02"))
	}
	where := strings.Join(conds, " AND ")

	// Доминирующая валюта: медианы разных валют не смешиваются.
	currencyQuery := fmt.Sprintf(`
		SELECT currency, toInt64(sum(observations)) AS obs
		FROM market.market_aggregates FINAL
		WHERE %s
		GROUP BY currency ORDER BY obs DESC LIMIT 1`, where)
	var currency string
	var total int64
	if err := s.conn.QueryRow(ctx, currencyQuery, args...).Scan(&currency, &total); err != nil {
		// Пустая витрина (например, после очистки данных) — это не ошибка:
		// агрегатов нет, отдаём пустой результат, чтобы UI показал пустое состояние.
		if errors.Is(err, sql.ErrNoRows) {
			return AggregatedAnalyticsResult{Method: "aggregates-v1"}, nil
		}
		return AggregatedAnalyticsResult{}, fmt.Errorf("aggregated currency: %w", err)
	}
	currency = strings.TrimRight(currency, "\x00")
	if currency == "" || total == 0 {
		return AggregatedAnalyticsResult{Currency: currency, Method: "aggregates-v1"}, nil
	}

	metricsQuery := fmt.Sprintf(`
		SELECT
			toInt64(sum(observations)) AS obs,
			toInt64(sum(listings)) AS lst,
			toDecimal64(quantileTDigestMerge(0.5)(median_price), 2) AS median_price,
			toDecimal64(quantileTDigestMerge(0.5)(median_price_per_m2), 2) AS median_ppm,
			toDecimal64(quantileTDigestMerge(0.25)(p25_price_per_m2), 2) AS p25,
			toDecimal64(quantileTDigestMerge(0.75)(p75_price_per_m2), 2) AS p75,
			if(sum(observations) > 0, sum(price_sum) / sum(observations), 0) AS avg_price,
			if(sum(observations) > 0, sum(ppm_sum) / sum(observations), 0) AS avg_ppm,
			toInt64(uniqExact(month)) AS months,
			min(month) AS min_month, max(month) AS max_month
		FROM market.market_aggregates FINAL
		WHERE %s AND currency = ?`, where)

	var (
		obs, listings, months            int64
		medianPrice, medianPPM, p25, p75 decimal.Decimal
		avgPrice, avgPPM                 float64
		minMonth, maxMonth               time.Time
	)
	metricArgs := append(append([]any{}, args...), currency)
	if err := s.conn.QueryRow(ctx, metricsQuery, metricArgs...).Scan(
		&obs, &listings, &medianPrice, &medianPPM, &p25, &p75, &avgPrice, &avgPPM, &months, &minMonth, &maxMonth,
	); err != nil {
		return AggregatedAnalyticsResult{}, fmt.Errorf("aggregated metrics: %w", err)
	}

	result := AggregatedAnalyticsResult{
		Count: obs, UniqueListings: listings, Currency: currency, Months: months,
		Method: "aggregates-v1",
	}
	round := func(d decimal.Decimal) *decimal.Decimal { v := d.Round(2); return &v }
	result.MedianPrice = round(medianPrice)
	result.MedianPPM = round(medianPPM)
	result.P25 = round(p25)
	result.P75 = round(p75)
	avgPriceDec := decimal.NewFromFloat(avgPrice).Round(2)
	avgPPMDec := decimal.NewFromFloat(avgPPM).Round(2)
	result.AvgPrice = &avgPriceDec
	result.AvgPPM = &avgPPMDec
	result.Period = &domain.Period{From: minMonth, To: maxMonth}
	return result, nil
}
