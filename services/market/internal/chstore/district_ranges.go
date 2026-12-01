package chstore

import (
	"context"
	"fmt"
	"strings"

	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/domain"
)

// DistrictRange — диапазон цен за м² по району (legacy MKT-11: «таблица
// диапазонов по районам»: количество, минимум, медиана, максимум).
type DistrictRange struct {
	District   string           `json:"district"`
	Count      int64            `json:"count"`
	MinPPM     *decimal.Decimal `json:"min_price_per_m2"`
	MedianPPM  *decimal.Decimal `json:"median_price_per_m2"`
	MaxPPM     *decimal.Decimal `json:"max_price_per_m2"`
	MedianPPMc *decimal.Decimal `json:"-"`
}

// DistrictRanges агрегирует цену за м² по районам внутри выборки аналитики.
// Валюты не смешиваются: берётся доминирующая валюта (как в Analytics),
// поэтому строки сопоставимы между собой.
func (s *Store) DistrictRanges(ctx context.Context, req domain.AnalyticsRequest) ([]DistrictRange, string, error) {
	searchReq := domain.SearchRequest{
		Domain:             req.Domain,
		ScopeKeys:          req.ScopeKeys,
		Filters:            req.Filters,
		SnapshotIngestedAt: req.SnapshotIngestedAt,
	}
	fb, err := BuildFilter(searchReq)
	if err != nil {
		return nil, "", err
	}
	where, args := fb.Where()

	// Доминирующая валюта: без этого рубли и доллары попали бы в один ряд.
	// Районы считаем по listings_current (дедуп по объявлению на уровне данных):
	// на 43.5M строк history FINAL упирается в лимит памяти (500 при ~8 с).
	// Диапазоны — витрина «сейчас», история тут не нужна.
	currencyQuery := fmt.Sprintf(`
		SELECT currency, toInt64(count()) AS c
		FROM market.listings_history WHERE %s
		GROUP BY currency ORDER BY c DESC LIMIT 1`, where)
	var currency string
	var count int64
	if err := s.conn.QueryRow(ctx, currencyQuery, args...).Scan(&currency, &count); err != nil {
		return nil, "", fmt.Errorf("district ranges currency: %w", err)
	}
	currency = strings.TrimRight(currency, "\x00")
	if currency == "" || currency == "XXX" || count == 0 {
		return []DistrictRange{}, currency, nil
	}

	exact := quantileMethod(req.QuantileMethod) == "exact"
	quantileFn := "quantileIf"
	if exact {
		quantileFn = "quantileExactIf"
	}
	query := fmt.Sprintf(`
		SELECT district,
		       toInt64(count()) AS c,
		       toDecimal64(min(price_per_m2), 2) AS min_ppm,
		       toDecimal64(%s(0.5)(price_per_m2, price_per_m2 IS NOT NULL), 2) AS median_ppm,
		       toDecimal64(max(price_per_m2), 2) AS max_ppm
		FROM market.listings_history
		WHERE %s AND currency = ? AND district != ''
		GROUP BY district
		HAVING c > 0
		ORDER BY c DESC
		LIMIT 100`, quantileFn, where)
	rows, err := s.conn.Query(ctx, query, append(append([]any{}, args...), currency)...)
	if err != nil {
		return nil, "", fmt.Errorf("district ranges: %w", err)
	}
	defer rows.Close()

	out := make([]DistrictRange, 0, 32)
	for rows.Next() {
		var item DistrictRange
		if err := rows.Scan(&item.District, &item.Count, &item.MinPPM, &item.MedianPPM, &item.MaxPPM); err != nil {
			return nil, "", err
		}
		// min/max по пустым ценам ClickHouse вернёт 0 — отличаем по count.
		if item.MinPPM != nil && item.MinPPM.IsZero() {
			item.MinPPM = nil
		}
		if item.MaxPPM != nil && item.MaxPPM.IsZero() {
			item.MaxPPM = nil
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	return out, currency, nil
}

// DistrictRangesFromDimensions считает диапазоны по районам из витрины срезов
// (измерение district). Стоимость зависит от числа районов × месяцев, а не от
// объёма истории: на 43.5M это единицы миллисекунд вместо 0.8 с по истории.
//
// Поддерживаются только «крупные» фильтры (domain, тип объекта/сделки, валюта,
// период) — витрина не хранит регион/город/цену. При прочих фильтрах
// используется историческая реализация DistrictRanges.
func (s *Store) DistrictRangesFromDimensions(ctx context.Context, req domain.AnalyticsRequest) ([]DistrictRange, string, error) {
	conds := []string{"dimension = 'district'"}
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
	if req.Filters.Currency != "" {
		conds = append(conds, "currency = ?")
		args = append(args, req.Filters.Currency)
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
		SELECT value AS district,
		       toInt64(sum(observations)) AS c,
		       toDecimal64(minMerge(min_price_per_m2), 2) AS min_ppm,
		       toDecimal64(quantileTDigestMerge(0.5)(median_price_per_m2), 2) AS median_ppm,
		       toDecimal64(maxMerge(max_price_per_m2), 2) AS max_ppm
		FROM market.market_dimensions FINAL
		WHERE %s
		GROUP BY value
		HAVING c > 0
		ORDER BY c DESC
		LIMIT 100`, strings.Join(conds, " AND "))

	rows, err := s.conn.Query(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("district ranges (dimensions): %w", err)
	}
	defer rows.Close()
	out := []DistrictRange{}
	currency := ""
	for rows.Next() {
		var item DistrictRange
		if err := rows.Scan(&item.District, &item.Count, &item.MinPPM, &item.MedianPPM, &item.MaxPPM); err != nil {
			return nil, "", err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	if req.Filters.Currency != "" {
		currency = req.Filters.Currency
	}
	return out, currency, nil
}
