package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"ocenka/libs/go/httpx"

	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/metrics"
	"ocenka/services/market/internal/search"
)

// analyticsFor вычисляет аналитику по телу запроса. Возвращает ok=false, если
// ошибка уже записана в ответ (чтобы не дублировать обработку в двух
// эндпоинтах: JSON и CSV).
func (a *API) analyticsFor(w http.ResponseWriter, r *http.Request, body analyticsRequest) (domain.AnalyticsResult, time.Time, bool) {
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()

	searchReq := search.Request{
		Domain: body.Domain,
		Scope:  body.Scope,
		Sort:   []string{"observed_at_desc"},
		Limit:  1,
		Filters: search.Filters{
			PropertyType: body.Filters.PropertyType,
			DealType:     body.Filters.DealType,
			RegionCode:   body.Filters.RegionCode,
			City:         body.Filters.City,
			SourceCode:   body.Filters.SourceCode,
			Currency:     body.Filters.Currency,
			ObservedFrom: body.Filters.ObservedFrom,
			ObservedTo:   body.Filters.ObservedTo,
			AsOf:         body.Filters.AsOf,
			PriceMin:     body.Filters.PriceMin,
			PriceMax:     body.Filters.PriceMax,
			AreaMin:      body.Filters.AreaMin,
			AreaMax:      body.Filters.AreaMax,
			Lat:          body.Filters.Lat,
			Lon:          body.Filters.Lon,
			RadiusM:      body.Filters.RadiusM,
			OnlyActive:   body.Filters.OnlyActive,
		},
	}
	domainReq, scopeKeys, err := a.Search.BuildAnalyticsRequest(ctx, p.TenantID, searchReq)
	if err != nil {
		writeErr(w, r, err)
		return domain.AnalyticsResult{}, time.Time{}, false
	}
	domainReq.QuantileMethod = body.QuantileMethod
	start := time.Now()
	res, err := a.CH.Analytics(ctx, domainReq)
	if err != nil {
		metrics.Errors.WithLabelValues("analytics").Inc()
		writeErr(w, r, err)
		return domain.AnalyticsResult{}, time.Time{}, false
	}
	metrics.QueryDuration.WithLabelValues("analytics").Observe(time.Since(start).Seconds())
	watermark, err := a.PG.MaxWatermark(ctx, scopeKeys)
	if err != nil {
		writeErr(w, r, err)
		return domain.AnalyticsResult{}, time.Time{}, false
	}
	if watermark.IsZero() {
		watermark = res.SnapshotAt
	}
	return res, watermark, true
}

// handleAnalyticsExport отдаёт ту же аналитику CSV: `;`, BOM, десятичная точка
// — как в legacy-экспорте (MKT-12), чтобы файл открывался в Excel без настроек.
func (a *API) handleAnalyticsExport(w http.ResponseWriter, r *http.Request) {
	var body analyticsRequest
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	// Экспорт на миллионах строк считается по витрине (быстро), история —
	// только для «тонких» фильтров, которые витрина не поддерживает.
	if agg, aggErr := a.aggregatedFor(r, body); aggErr == nil {
		a.writeAggregatedCSV(w, agg)
		return
	}
	res, watermark, ok := a.analyticsFor(w, r, body)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="market-analytics.csv"`)
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF}) // BOM: Excel корректно читает UTF-8
	var b strings.Builder
	writeCSVRow := func(metric, value string) {
		b.WriteString(csvCell(metric))
		b.WriteByte(';')
		b.WriteString(csvCell(value))
		b.WriteString("\r\n")
	}
	b.WriteString("metric;value\r\n")
	writeCSVRow("count", fmt.Sprint(res.Count))
	writeCSVRow("unique_listings", fmt.Sprint(res.UniqueListings))
	writeCSVRow("median_price", decString(res.MedianPrice))
	writeCSVRow("median_price_per_m2", decString(res.MedianPPM))
	writeCSVRow("p25_price_per_m2", decString(res.P25))
	writeCSVRow("p75_price_per_m2", decString(res.P75))
	writeCSVRow("currency", res.Currency)
	writeCSVRow("quantile_method", res.QuantileMethod)
	writeCSVRow("method", res.Method)
	writeCSVRow("watermark_at", watermark.UTC().Format(time.RFC3339))
	writeCSVRow("snapshot_at", res.SnapshotAt.UTC().Format(time.RFC3339))
	if res.Period != nil {
		writeCSVRow("period_from", res.Period.From.UTC().Format(time.RFC3339))
		writeCSVRow("period_to", res.Period.To.UTC().Format(time.RFC3339))
	}
	if len(res.Currencies) > 0 {
		b.WriteString("\r\ncurrency_count;observations\r\n")
		for currency, count := range res.Currencies {
			b.WriteString(csvCell(currency))
			b.WriteByte(';')
			b.WriteString(fmt.Sprint(count))
			b.WriteString("\r\n")
		}
	}
	if _, err := w.Write([]byte(b.String())); err != nil {
		a.Log.Warn("analytics csv write failed", "error", err)
	}
}

func csvCell(v string) string {
	if strings.ContainsAny(v, ";\"\r\n") {
		return `"` + strings.ReplaceAll(v, `"`, `""`) + `"`
	}
	return v
}

func decString(v *decimal.Decimal) string {
	if v == nil {
		return ""
	}
	return v.String()
}

// handleDistrictRanges — таблица диапазонов цен по районам (legacy MKT-11).
func (a *API) handleDistrictRanges(w http.ResponseWriter, r *http.Request) {
	var body analyticsRequest
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	searchReq := search.Request{
		Domain: body.Domain,
		Scope:  body.Scope,
		Sort:   []string{"observed_at_desc"},
		Limit:  1,
		Filters: search.Filters{
			PropertyType: body.Filters.PropertyType,
			DealType:     body.Filters.DealType,
			RegionCode:   body.Filters.RegionCode,
			City:         body.Filters.City,
			SourceCode:   body.Filters.SourceCode,
			Currency:     body.Filters.Currency,
			ObservedFrom: body.Filters.ObservedFrom,
			ObservedTo:   body.Filters.ObservedTo,
			AsOf:         body.Filters.AsOf,
			PriceMin:     body.Filters.PriceMin,
			PriceMax:     body.Filters.PriceMax,
			AreaMin:      body.Filters.AreaMin,
			AreaMax:      body.Filters.AreaMax,
			Lat:          body.Filters.Lat,
			Lon:          body.Filters.Lon,
			RadiusM:      body.Filters.RadiusM,
			OnlyActive:   body.Filters.OnlyActive,
		},
	}
	domainReq, _, err := a.Search.BuildAnalyticsRequest(ctx, p.TenantID, searchReq)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	domainReq.QuantileMethod = body.QuantileMethod

	// Быстрый путь: районы из витрины срезов (крупные фильтры). Тонкие фильтры
	// (регион/город/цена/площадь/гео/as_of/источник) требуют истории.
	items, currency, err := []chstore.DistrictRange{}, "", error(nil)
	if chstore.ValidateAggregateFilters(domainReq) == nil {
		items, currency, err = a.CH.DistrictRangesFromDimensions(ctx, domainReq)
	} else {
		items, currency, err = a.CH.DistrictRanges(ctx, domainReq)
	}
	if err != nil {
		metrics.Errors.WithLabelValues("analytics").Inc()
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"items":             items,
		"currency":          nullIfEmpty(currency),
		"quantile_method":   quantileOrDefault(body.QuantileMethod),
		"algorithm_version": "district-ranges.v1",
	})
}

func quantileOrDefault(method string) string {
	if method == "exact" {
		return "exact"
	}
	return "approximate"
}

// handleAggregatedAnalytics — быстрый путь аналитики по месячной витрине.
// Принимает только «крупные» фильтры; тонкие (цена, площадь, гео, as_of)
// требуют истории и получают 422 с объяснением.
func (a *API) handleAggregatedAnalytics(w http.ResponseWriter, r *http.Request) {
	var body analyticsRequest
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	domainReq, _, err := a.Search.BuildAnalyticsRequest(ctx, p.TenantID, search.Request{
		Domain: body.Domain,
		Scope:  body.Scope,
		Sort:   []string{"observed_at_desc"},
		Limit:  1,
		Filters: search.Filters{
			PropertyType: body.Filters.PropertyType,
			DealType:     body.Filters.DealType,
			RegionCode:   body.Filters.RegionCode,
			City:         body.Filters.City,
			SourceCode:   body.Filters.SourceCode,
			Currency:     body.Filters.Currency,
			ObservedFrom: body.Filters.ObservedFrom,
			ObservedTo:   body.Filters.ObservedTo,
			AsOf:         body.Filters.AsOf,
			PriceMin:     body.Filters.PriceMin,
			PriceMax:     body.Filters.PriceMax,
			AreaMin:      body.Filters.AreaMin,
			AreaMax:      body.Filters.AreaMax,
			Lat:          body.Filters.Lat,
			Lon:          body.Filters.Lon,
			RadiusM:      body.Filters.RadiusM,
			OnlyActive:   body.Filters.OnlyActive,
		},
	})
	if err != nil {
		writeErr(w, r, err)
		return
	}
	res, err := a.CH.AggregatedAnalytics(ctx, domainReq)
	if err != nil {
		if errors.Is(err, chstore.ErrAggregatesUnsupported) {
			httpx.WriteError(w, r, httpx.Unprocessable("aggregates_unsupported",
				"Эта комбинация фильтров требует истории наблюдений", nil))
			return
		}
		metrics.Errors.WithLabelValues("analytics").Inc()
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"count":               res.Count,
		"unique_listings":     res.UniqueListings,
		"median_price":        decPtr(res.MedianPrice),
		"median_price_per_m2": decPtr(res.MedianPPM),
		"p25":                 decPtr(res.P25),
		"p75":                 decPtr(res.P75),
		"avg_price":           decPtr(res.AvgPrice),
		"avg_price_per_m2":    decPtr(res.AvgPPM),
		"currency":            nullIfEmpty(res.Currency),
		"months":              res.Months,
		"method":              res.Method,
		"period":              res.Period,
	})
}

// aggregatedFor пытается посчитать аналитику по витрине. Возвращает ошибку
// ErrAggregatesUnsupported, если фильтры требуют истории.
func (a *API) aggregatedFor(r *http.Request, body analyticsRequest) (chstore.AggregatedAnalyticsResult, error) {
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	domainReq, _, err := a.Search.BuildAnalyticsRequest(ctx, p.TenantID, search.Request{
		Domain: body.Domain,
		Scope:  body.Scope,
		Sort:   []string{"observed_at_desc"},
		Limit:  1,
		Filters: search.Filters{
			PropertyType: body.Filters.PropertyType,
			DealType:     body.Filters.DealType,
			RegionCode:   body.Filters.RegionCode,
			City:         body.Filters.City,
			SourceCode:   body.Filters.SourceCode,
			Currency:     body.Filters.Currency,
			ObservedFrom: body.Filters.ObservedFrom,
			ObservedTo:   body.Filters.ObservedTo,
			AsOf:         body.Filters.AsOf,
			PriceMin:     body.Filters.PriceMin,
			PriceMax:     body.Filters.PriceMax,
			AreaMin:      body.Filters.AreaMin,
			AreaMax:      body.Filters.AreaMax,
			Lat:          body.Filters.Lat,
			Lon:          body.Filters.Lon,
			RadiusM:      body.Filters.RadiusM,
			OnlyActive:   body.Filters.OnlyActive,
		},
	})
	if err != nil {
		return chstore.AggregatedAnalyticsResult{}, err
	}
	return a.CH.AggregatedAnalytics(ctx, domainReq)
}

// writeAggregatedCSV отдаёт CSV с метриками витрины (тот же формат, что история).
func (a *API) writeAggregatedCSV(w http.ResponseWriter, agg chstore.AggregatedAnalyticsResult) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="market-analytics.csv"`)
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
	var b strings.Builder
	row := func(metric, value string) {
		b.WriteString(csvCell(metric))
		b.WriteByte(';')
		b.WriteString(csvCell(value))
		b.WriteString("\r\n")
	}
	b.WriteString("metric;value\r\n")
	row("count", fmt.Sprint(agg.Count))
	row("unique_listings", fmt.Sprint(agg.UniqueListings))
	row("median_price", decString(agg.MedianPrice))
	row("median_price_per_m2", decString(agg.MedianPPM))
	row("avg_price", decString(agg.AvgPrice))
	row("avg_price_per_m2", decString(agg.AvgPPM))
	row("p25_price_per_m2", decString(agg.P25))
	row("p75_price_per_m2", decString(agg.P75))
	row("currency", agg.Currency)
	row("quantile_method", "tdigest")
	row("method", agg.Method)
	row("snapshot_at", time.Now().UTC().Format(time.RFC3339))
	if agg.Period != nil {
		row("watermark_at", agg.Period.To.UTC().Format(time.RFC3339))
	}
	if agg.Period != nil {
		row("period_from", agg.Period.From.UTC().Format(time.RFC3339))
		row("period_to", agg.Period.To.UTC().Format(time.RFC3339))
	}
	_, _ = w.Write([]byte(b.String()))
}
