package chstore

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Analytics v2 query/response types. Реализация читает производные витрины
// listings_latest / analytics_monthly_v2 / listing_lifecycle (см. 0017, 0018).
// Единицы и сегментация зафиксированы в docs/architecture/ANALYTICS_V2_API.md.

type V2BBox struct {
	MinLat float64 `json:"min_lat"`
	MinLon float64 `json:"min_lon"`
	MaxLat float64 `json:"max_lat"`
	MaxLon float64 `json:"max_lon"`
}

type V2Filter struct {
	ScopeKeys     []string
	Domain        string
	PropertyType  string
	DealType      string // sale | rent_long | rent_daily | rent | ""
	MarketSegment string // new | secondary | unknown | ""
	RegionCode    string
	City          string
	District      string
	SourceCode    string
	Currency      string
	IsActive      string // active | inactive | ""
	ObservedFrom  *time.Time
	ObservedTo    *time.Time
	PriceMin      *float64
	PriceMax      *float64
	AreaMin       *float64
	AreaMax       *float64
	Rooms         *int
	BBox          *V2BBox
}

// IsComparable — можно ли считать единый ценовой показатель. Только один
// тип объекта и один сопоставимый deal-бакет (sale / rent_long / rent_daily).
func (q V2Filter) IsComparable() bool {
	if q.PropertyType == "" {
		return false
	}
	switch q.DealType {
	case "sale", "rent_long", "rent_daily":
		return true
	}
	return false
}

// Unit — единица удельной цены для сопоставимого сегмента.
func (q V2Filter) Unit() string {
	if !q.IsComparable() {
		return ""
	}
	switch q.DealType {
	case "sale":
		if q.PropertyType == "land" {
			return "RUB_PER_SOTKA"
		}
		return "RUB_PER_M2"
	case "rent_long":
		return "RUB_PER_MONTH"
	case "rent_daily":
		return "RUB_PER_DAY"
	}
	return ""
}

// UnitLabel — человекочитаемая единица.
func UnitLabel(unit string) string {
	switch unit {
	case "RUB_PER_M2":
		return "₽/м²"
	case "RUB_PER_SOTKA":
		return "₽/сотка"
	case "RUB_PER_MONTH":
		return "₽/мес"
	case "RUB_PER_DAY":
		return "₽/сутки"
	}
	return ""
}

func (q V2Filter) quotedScope() (string, []any) {
	if len(q.ScopeKeys) == 0 {
		return "scope_key = ''", nil
	}
	phs := strings.TrimSuffix(strings.Repeat("?,", len(q.ScopeKeys)), ",")
	args := make([]any, 0, len(q.ScopeKeys))
	for _, s := range q.ScopeKeys {
		args = append(args, s)
	}
	return "scope_key IN (" + phs + ")", args
}

// where строит WHERE для витрин latest / lifecycle / monthly.
// mode: "latest" | "lifecycle" | "monthly".
func (q V2Filter) where(mode string) (string, []any) {
	var conds []string
	var args []any
	sc, sa := q.quotedScope()
	conds = append(conds, sc)
	args = append(args, sa...)
	conds = append(conds, "domain = ?")
	args = append(args, q.Domain)
	if q.PropertyType != "" {
		conds = append(conds, "property_type = ?")
		args = append(args, q.PropertyType)
	}
	if q.DealType != "" {
		switch q.DealType {
		case "sale", "rent_long", "rent_daily":
			conds = append(conds, "deal_bucket = ?")
			args = append(args, q.DealType)
		case "rent":
			conds = append(conds, "deal_bucket IN ('rent_long','rent_daily','rent_unknown')")
		}
	}
	if q.MarketSegment != "" {
		conds = append(conds, "market_segment = ?")
		args = append(args, q.MarketSegment)
	}
	if q.RegionCode != "" {
		conds = append(conds, "region_code = ?")
		args = append(args, strings.ToUpper(q.RegionCode))
	}
	if q.City != "" {
		conds = append(conds, "city = ?")
		args = append(args, q.City)
	}
	if q.District != "" {
		conds = append(conds, "district = ?")
		args = append(args, q.District)
	}
	if q.SourceCode != "" {
		conds = append(conds, "source_code = ?")
		args = append(args, q.SourceCode)
	}
	if q.Currency != "" {
		conds = append(conds, "currency = ?")
		args = append(args, q.Currency)
	}
	if q.IsActive != "" && mode != "lifecycle" {
		switch q.IsActive {
		case "active":
			conds = append(conds, "is_active = 1")
		case "inactive":
			conds = append(conds, "is_active = 0")
		}
	}
	if q.IsActive != "" && mode == "lifecycle" {
		switch q.IsActive {
		case "active":
			conds = append(conds, "last_is_active = 1")
		case "inactive":
			conds = append(conds, "last_is_active = 0")
		}
	}
	dateCol, priceCol, areaCol := "observed_at", "price", "area_m2"
	if mode == "lifecycle" {
		// Когорта ликвидности — объявления, у которых последнее наблюдение
		// попало в период: длительность считается от первого наблюдения по
		// всей истории. Иначе у однократно наблюдавшихся новых листингов
		// duration=0 и показатель теряет смысл. Для новых объявлений в
		// trends используется first_observed_at (см. V2Trends).
		dateCol, priceCol, areaCol = "last_observed_at", "last_price", "last_area_m2"
	}
	if mode == "current" {
		dateCol = "last_observed_at"
	}
	if mode == "current" {
		// Период в current-витрине — по месяцу последнего наблюдения объявления
		// (границы округляются до месяца; это та же семантика, что у counts/mart).
		if q.ObservedFrom != nil {
			t := q.ObservedFrom.UTC()
			conds = append(conds, "observed_month >= toDate(?)")
			args = append(args, time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02"))
		}
		if q.ObservedTo != nil {
			t := q.ObservedTo.UTC()
			conds = append(conds, "observed_month <= toDate(?)")
			args = append(args, time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02"))
		}
	} else if mode == "monthly" {
		// Месячные витрины/счётчики хранят Date первого числа месяца, поэтому
		// границы периода округляются до месяца (как в current-витрине); иначе
		// month=2024-12-01 < observed_from=2024-12-18 и пограничный месяц
		// выпадал бы из трендов/счётчиков, оставаясь в new_listings.
		if q.ObservedFrom != nil {
			t := q.ObservedFrom.UTC()
			conds = append(conds, "month >= toDate(?)")
			args = append(args, time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02"))
		}
		if q.ObservedTo != nil {
			t := q.ObservedTo.UTC()
			conds = append(conds, "month <= toDate(?)")
			args = append(args, time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02"))
		}
	} else {
		if q.ObservedFrom != nil {
			conds = append(conds, dateCol+" >= ?")
			args = append(args, q.ObservedFrom.UTC())
		}
		if q.ObservedTo != nil {
			conds = append(conds, dateCol+" <= ?")
			args = append(args, q.ObservedTo.UTC())
		}
	}
	if q.PriceMin != nil && mode != "monthly" && mode != "current" {
		conds = append(conds, priceCol+" >= ?")
		args = append(args, *q.PriceMin)
	}
	if q.PriceMax != nil && mode != "monthly" && mode != "current" {
		conds = append(conds, priceCol+" <= ?")
		args = append(args, *q.PriceMax)
	}
	if q.AreaMin != nil && mode != "monthly" && mode != "current" {
		conds = append(conds, areaCol+" >= ?")
		args = append(args, *q.AreaMin)
	}
	if q.AreaMax != nil && mode != "monthly" && mode != "current" {
		conds = append(conds, areaCol+" <= ?")
		args = append(args, *q.AreaMax)
	}
	if q.Rooms != nil && mode != "monthly" && mode != "current" {
		conds = append(conds, "rooms = ?")
		args = append(args, *q.Rooms)
	}
	if q.BBox != nil && mode == "latest" {
		conds = append(conds, "lat >= ? AND lat <= ? AND lon >= ? AND lon <= ?")
		args = append(args, q.BBox.MinLat, q.BBox.MaxLat, q.BBox.MinLon, q.BBox.MaxLon)
	}
	return strings.Join(conds, " AND "), args
}

// ---------------------------------------------------------------- overview

type V2SegmentStat struct {
	PropertyType    string   `json:"property_type"`
	DealType        string   `json:"deal_type"`
	PriceUnit       string   `json:"price_unit"`
	Currency        string   `json:"currency"`
	Listings        int64    `json:"listings"`
	SampleSize      int64    `json:"sample_size"`
	MedianPrice     *float64 `json:"median_price"`
	MedianUnitPrice *float64 `json:"median_unit_price"`
}

type V2TerritoryStat struct {
	Key             string   `json:"key"`
	Label           string   `json:"label"`
	RegionCode      string   `json:"region_code,omitempty"`
	City            string   `json:"city,omitempty"`
	District        string   `json:"district,omitempty"`
	Listings        int64    `json:"listings"`
	SampleSize      int64    `json:"sample_size"`
	MedianPrice     *float64 `json:"median_price"`
	MedianUnitPrice *float64 `json:"median_unit_price"`
	AvgPrice        *float64 `json:"avg_price,omitempty"`
	AvgUnitPrice    *float64 `json:"avg_unit_price,omitempty"`
	P25Price        *float64 `json:"p25_price,omitempty"`
	P75Price        *float64 `json:"p75_price,omitempty"`
	P25UnitPrice    *float64 `json:"p25_unit_price,omitempty"`
	P75UnitPrice    *float64 `json:"p75_unit_price,omitempty"`
	Sufficient      bool     `json:"sufficient"`
	Versions        *int64   `json:"versions,omitempty"`
}

type V2KPI struct {
	AvgPrice        *float64 `json:"avg_price"`
	MedianPrice     *float64 `json:"median_price"`
	P10Price        *float64 `json:"p10_price"`
	P25Price        *float64 `json:"p25_price"`
	P50Price        *float64 `json:"p50_price"`
	P75Price        *float64 `json:"p75_price"`
	P90Price        *float64 `json:"p90_price"`
	AvgUnitPrice    *float64 `json:"avg_unit_price"`
	MedianUnitPrice *float64 `json:"median_unit_price"`
	P10UnitPrice    *float64 `json:"p10_unit_price"`
	P25UnitPrice    *float64 `json:"p25_unit_price"`
	P50UnitPrice    *float64 `json:"p50_unit_price"`
	P75UnitPrice    *float64 `json:"p75_unit_price"`
	P90UnitPrice    *float64 `json:"p90_unit_price"`
	IQRUnitPrice    *float64 `json:"iqr_unit_price"`
}

type V2DistributionPoint struct {
	Key   string   `json:"key"`
	Value *float64 `json:"value"`
}

type V2Totals struct {
	Listings        int64 `json:"listings"`
	Versions        int64 `json:"versions"`
	Priced          int64 `json:"priced"`
	AreaValid       int64 `json:"area_valid"`
	PriceSample     int64 `json:"price_sample"`
	UnitPriceSample int64 `json:"unit_price_sample"`
}

type V2OverviewCore struct {
	Comparable        bool                  `json:"comparable"`
	Unit              string                `json:"unit"`
	UnitLabel         string                `json:"unit_label"`
	Currency          string                `json:"currency"`
	Totals            V2Totals              `json:"totals"`
	KPIs              *V2KPI                `json:"kpis"`
	Segments          []V2SegmentStat       `json:"segments"`
	TopTerritories    []V2TerritoryStat     `json:"top_territories"`
	PriceDistribution []V2DistributionPoint `json:"price_distribution"`
}

func fptr(v float64, ok bool) *float64 {
	if !ok {
		return nil
	}
	x := v
	return &x
}

func (s *Store) V2Overview(ctx context.Context, q V2Filter) (V2OverviewCore, error) {
	out := V2OverviewCore{
		Comparable: q.IsComparable(), Unit: q.Unit(), UnitLabel: UnitLabel(q.Unit()), Currency: q.Currency,
		Segments: []V2SegmentStat{}, TopTerritories: []V2TerritoryStat{}, PriceDistribution: []V2DistributionPoint{},
	}
	where, args := q.where("latest")
	// 1. Итоги и KPI по текущему срезу (последняя версия на listing_id).
	var listings, priced, areaValid, priceSample, unitSample int64
	var avgPrice, medPrice, p10Price, p25Price, p50Price, p75Price, p90Price float64
	var avgUnit, medUnit, p10Unit, p25Unit, p50Unit, p75Unit, p90Unit float64
	err := s.conn.QueryRow(ctx, `
		SELECT toInt64(count()), toInt64(countIf(price_valid = 1)),
		       toInt64(countIf(area_m2 IS NOT NULL AND area_m2 > 0)),
		       toInt64(countIf(price_valid = 1)), toInt64(countIf(unit_price_clean = 1)),
		       ifNull(avgIf(ifNull(price, 0), price_valid = 1), 0),
		       ifNull(quantileExactIf(0.5)(ifNull(price, 0), price_valid = 1), 0),
		       ifNull(quantileExactIf(0.1)(ifNull(price, 0), price_valid = 1), 0),
		       ifNull(quantileExactIf(0.25)(ifNull(price, 0), price_valid = 1), 0),
		       ifNull(quantileExactIf(0.5)(ifNull(price, 0), price_valid = 1), 0),
		       ifNull(quantileExactIf(0.75)(ifNull(price, 0), price_valid = 1), 0),
		       ifNull(quantileExactIf(0.9)(ifNull(price, 0), price_valid = 1), 0),
		       ifNull(avgIf(ifNull(unit_price, 0), unit_price_clean = 1), 0),
		       ifNull(quantileExactIf(0.5)(ifNull(unit_price, 0), unit_price_clean = 1), 0),
		       ifNull(quantileExactIf(0.1)(ifNull(unit_price, 0), unit_price_clean = 1), 0),
		       ifNull(quantileExactIf(0.25)(ifNull(unit_price, 0), unit_price_clean = 1), 0),
		       ifNull(quantileExactIf(0.5)(ifNull(unit_price, 0), unit_price_clean = 1), 0),
		       ifNull(quantileExactIf(0.75)(ifNull(unit_price, 0), unit_price_clean = 1), 0),
		       ifNull(quantileExactIf(0.9)(ifNull(unit_price, 0), unit_price_clean = 1), 0)
		FROM market.listings_latest FINAL WHERE `+where, args...).Scan(
		&listings, &priced, &areaValid, &priceSample, &unitSample,
		&avgPrice, &medPrice, &p10Price, &p25Price, &p50Price, &p75Price, &p90Price,
		&avgUnit, &medUnit, &p10Unit, &p25Unit, &p50Unit, &p75Unit, &p90Unit)
	if err != nil {
		return out, fmt.Errorf("v2 overview totals: %w", err)
	}
	out.Totals = V2Totals{Listings: listings, Versions: 0, Priced: priced, AreaValid: areaValid, PriceSample: priceSample, UnitPriceSample: unitSample}
	// Версии: число наблюдений (все версии, не только последняя) за период/фильтры.
	if v, err := s.V2VersionCount(ctx, q); err == nil {
		out.Totals.Versions = v
	}
	if out.Comparable && unitSample > 0 {
		k := &V2KPI{
			AvgPrice: fptr(avgPrice, priceSample > 0), MedianPrice: fptr(medPrice, priceSample > 0),
			P10Price: fptr(p10Price, priceSample > 0), P25Price: fptr(p25Price, priceSample > 0),
			P50Price: fptr(p50Price, priceSample > 0), P75Price: fptr(p75Price, priceSample > 0),
			P90Price:     fptr(p90Price, priceSample > 0),
			AvgUnitPrice: fptr(avgUnit, true), MedianUnitPrice: fptr(medUnit, true),
			P10UnitPrice: fptr(p10Unit, true), P25UnitPrice: fptr(p25Unit, true),
			P50UnitPrice: fptr(p50Unit, true), P75UnitPrice: fptr(p75Unit, true),
			P90UnitPrice: fptr(p90Unit, true), IQRUnitPrice: fptr(p75Unit-p25Unit, true),
		}
		out.KPIs = k
		out.PriceDistribution = []V2DistributionPoint{
			{"P10", k.P10UnitPrice}, {"P25", k.P25UnitPrice}, {"P50", k.P50UnitPrice},
			{"P75", k.P75UnitPrice}, {"P90", k.P90UnitPrice},
		}
	}

	// 2. Разбивка по сегментам (каждый со своей единицей; цены не смешиваются).
	segRows, err := s.conn.Query(ctx, `
		SELECT property_type, deal_bucket, price_unit, currency, toInt64(count()) AS listings,
		       toInt64(countIf(unit_price_clean = 1)) AS unit_sample,
		       ifNull(quantileExactIf(0.5)(ifNull(price, 0), price_valid = 1), 0) AS med_price,
		       ifNull(quantileExactIf(0.5)(ifNull(unit_price, 0), unit_price_clean = 1), 0) AS med_unit
		FROM market.listings_latest FINAL WHERE `+where+`
		GROUP BY property_type, deal_bucket, price_unit, currency
		ORDER BY listings DESC LIMIT 60`, args...)
	if err != nil {
		return out, fmt.Errorf("v2 overview segments: %w", err)
	}
	for segRows.Next() {
		var x V2SegmentStat
		var medP, medU float64
		if err := segRows.Scan(&x.PropertyType, &x.DealType, &x.PriceUnit, &x.Currency, &x.Listings, &x.SampleSize, &medP, &medU); err != nil {
			segRows.Close()
			return out, err
		}
		if x.SampleSize == 0 {
			x.MedianPrice, x.MedianUnitPrice = nil, nil
		} else {
			x.MedianPrice, x.MedianUnitPrice = &medP, &medU
		}
		out.Segments = append(out.Segments, x)
	}
	segRows.Close()
	if err := segRows.Err(); err != nil {
		return out, err
	}

	// 3. Топ территорий (регионы). Цены — только для сопоставимого сегмента.
	topLimit := 8
	topQ := `region_code, toInt64(count()) AS listings, toInt64(countIf(unit_price_clean = 1)) AS sample,
		ifNull(quantileExactIf(0.5)(ifNull(price, 0), price_valid = 1), 0) AS med_price,
		ifNull(quantileExactIf(0.5)(ifNull(unit_price, 0), unit_price_clean = 1), 0) AS med_unit
		FROM market.listings_latest FINAL WHERE ` + where + `
		GROUP BY region_code ORDER BY listings DESC LIMIT ?`
	topArgs := append(append([]any{}, args...), topLimit)
	trows, err := s.conn.Query(ctx, "SELECT "+topQ, topArgs...)
	if err != nil {
		return out, fmt.Errorf("v2 overview top: %w", err)
	}
	for trows.Next() {
		var x V2TerritoryStat
		var medP, medU float64
		if err := trows.Scan(&x.RegionCode, &x.Listings, &x.SampleSize, &medP, &medU); err != nil {
			trows.Close()
			return out, err
		}
		x.Key = x.RegionCode
		x.Label = x.RegionCode
		if !out.Comparable || x.SampleSize == 0 {
			x.MedianPrice, x.MedianUnitPrice = nil, nil
		} else {
			x.MedianPrice, x.MedianUnitPrice = &medP, &medU
		}
		x.Sufficient = x.SampleSize >= 30
		out.TopTerritories = append(out.TopTerritories, x)
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return out, err
	}
	return out, nil
}

// V2VersionCount — число версий (наблюдений) за фильтры/период. Если заданы
// только базовые фильтры (тип/сделка/гео/даты) — быстрый count по истории;
// для производных сегментов (rent_long/daily, new/secondary) — с фильтром по
// выражению в подзапросе.

// V2CanUseSummary — можно ли обслужить запрос агрегированной текущей витриной
// (не поддерживает ценовые/площадные/комнатные/bbox-фильтры — для них fallback
// на listings_latest).
func V2CanUseSummary(q V2Filter) bool {
	return q.PriceMin == nil && q.PriceMax == nil && q.AreaMin == nil && q.AreaMax == nil && q.Rooms == nil && q.BBox == nil
}

// V2CanUseCounts — можно ли взять версии/объявления из месячных счётчиков v2
// (счётчики не поддерживают ценовые/площадные/комнатные/bbox-фильтры).
func V2CanUseCounts(q V2Filter) bool { return V2CanUseSummary(q) }

// V2OverviewSummary — быстрый overview по analytics_current_v2 (t-digest).
func (s *Store) V2OverviewSummary(ctx context.Context, q V2Filter) (V2OverviewCore, error) {
	out := V2OverviewCore{
		Comparable: q.IsComparable(), Unit: q.Unit(), UnitLabel: UnitLabel(q.Unit()), Currency: q.Currency,
		Segments: []V2SegmentStat{}, TopTerritories: []V2TerritoryStat{}, PriceDistribution: []V2DistributionPoint{},
	}
	where, args := q.where("current")
	var listings, priced, areaValid, priceSample, unitSample int64
	var avgPrice, medPrice, p10Price, p25Price, p50Price, p75Price, p90Price float64
	var avgUnit, medUnit, p10Unit, p25Unit, p50Unit, p75Unit, p90Unit float64
	err := s.conn.QueryRow(ctx, `
		SELECT toInt64(sum(listings)), toInt64(sum(priced)), toInt64(sum(area_valid)),
		       toInt64(sum(price_sample)), toInt64(sum(unit_price_sample)),
		       ifNull(sum(price_sum) / nullIf(sum(price_n), 0), 0),
		       toFloat64(quantileTDigestMerge(0.5)(median_price)),
		       toFloat64(quantileTDigestMerge(0.1)(p10_price)),
		       toFloat64(quantileTDigestMerge(0.25)(p25_price)),
		       toFloat64(quantileTDigestMerge(0.5)(median_price)),
		       toFloat64(quantileTDigestMerge(0.75)(p75_price)),
		       toFloat64(quantileTDigestMerge(0.9)(p90_price)),
		       ifNull(sum(unit_price_sum) / nullIf(sum(unit_price_n), 0), 0),
		       toFloat64(quantileTDigestMerge(0.5)(median_unit_price)),
		       toFloat64(quantileTDigestMerge(0.1)(p10_unit_price)),
		       toFloat64(quantileTDigestMerge(0.25)(p25_unit_price)),
		       toFloat64(quantileTDigestMerge(0.5)(median_unit_price)),
		       toFloat64(quantileTDigestMerge(0.75)(p75_unit_price)),
		       toFloat64(quantileTDigestMerge(0.9)(p90_unit_price))
		FROM market.analytics_current_v2 FINAL WHERE `+where, args...).Scan(
		&listings, &priced, &areaValid, &priceSample, &unitSample,
		&avgPrice, &medPrice, &p10Price, &p25Price, &p50Price, &p75Price, &p90Price,
		&avgUnit, &medUnit, &p10Unit, &p25Unit, &p50Unit, &p75Unit, &p90Unit)
	if err != nil {
		return out, fmt.Errorf("v2 overview summary totals: %w", err)
	}
	out.Totals = V2Totals{Listings: listings, Priced: priced, AreaValid: areaValid, PriceSample: priceSample, UnitPriceSample: unitSample}
	if v, err := s.V2VersionCount(ctx, q); err == nil {
		out.Totals.Versions = v
	}
	if out.Comparable && unitSample > 0 {
		k := &V2KPI{
			AvgPrice: fptr(avgPrice, priceSample > 0), MedianPrice: fptr(medPrice, priceSample > 0),
			P10Price: fptr(p10Price, priceSample > 0), P25Price: fptr(p25Price, priceSample > 0),
			P50Price: fptr(p50Price, priceSample > 0), P75Price: fptr(p75Price, priceSample > 0),
			P90Price:     fptr(p90Price, priceSample > 0),
			AvgUnitPrice: fptr(avgUnit, true), MedianUnitPrice: fptr(medUnit, true),
			P10UnitPrice: fptr(p10Unit, true), P25UnitPrice: fptr(p25Unit, true),
			P50UnitPrice: fptr(p50Unit, true), P75UnitPrice: fptr(p75Unit, true),
			P90UnitPrice: fptr(p90Unit, true), IQRUnitPrice: fptr(p75Unit-p25Unit, true),
		}
		out.KPIs = k
		out.PriceDistribution = []V2DistributionPoint{
			{"P10", k.P10UnitPrice}, {"P25", k.P25UnitPrice}, {"P50", k.P50UnitPrice},
			{"P75", k.P75UnitPrice}, {"P90", k.P90UnitPrice},
		}
	}
	segRows, err := s.conn.Query(ctx, `
		SELECT property_type, deal_bucket, price_unit, currency, toInt64(sum(listings)) AS listings,
		       toInt64(sum(unit_price_sample)) AS unit_sample,
		       toFloat64(quantileTDigestMerge(0.5)(median_price)) AS med_price,
		       toFloat64(quantileTDigestMerge(0.5)(median_unit_price)) AS med_unit
		FROM market.analytics_current_v2 FINAL WHERE `+where+`
		GROUP BY property_type, deal_bucket, price_unit, currency
		ORDER BY listings DESC LIMIT 60`, args...)
	if err != nil {
		return out, fmt.Errorf("v2 overview summary segments: %w", err)
	}
	for segRows.Next() {
		var x V2SegmentStat
		var medP, medU float64
		if err := segRows.Scan(&x.PropertyType, &x.DealType, &x.PriceUnit, &x.Currency, &x.Listings, &x.SampleSize, &medP, &medU); err != nil {
			segRows.Close()
			return out, err
		}
		if x.SampleSize > 0 {
			x.MedianPrice, x.MedianUnitPrice = &medP, &medU
		}
		out.Segments = append(out.Segments, x)
	}
	segRows.Close()
	if err := segRows.Err(); err != nil {
		return out, err
	}
	trows, err := s.conn.Query(ctx, `
		SELECT region_code, toInt64(sum(listings)) AS listings, toInt64(sum(unit_price_sample)) AS sample,
		       toFloat64(quantileTDigestMerge(0.5)(median_price)) AS med_price,
		       toFloat64(quantileTDigestMerge(0.5)(median_unit_price)) AS med_unit
		FROM market.analytics_current_v2 FINAL WHERE `+where+`
		GROUP BY region_code ORDER BY listings DESC LIMIT 8`, args...)
	if err != nil {
		return out, fmt.Errorf("v2 overview summary top: %w", err)
	}
	for trows.Next() {
		var x V2TerritoryStat
		var medP, medU float64
		if err := trows.Scan(&x.RegionCode, &x.Listings, &x.SampleSize, &medP, &medU); err != nil {
			trows.Close()
			return out, err
		}
		x.Key, x.Label = x.RegionCode, x.RegionCode
		if out.Comparable && x.SampleSize > 0 {
			x.MedianPrice, x.MedianUnitPrice = &medP, &medU
		}
		x.Sufficient = x.SampleSize >= 30
		out.TopTerritories = append(out.TopTerritories, x)
	}
	trows.Close()
	return out, trows.Err()
}

// V2VersionCount — число версий (наблюдений) за фильтры/период.
func (s *Store) V2VersionCount(ctx context.Context, q V2Filter) (int64, error) {
	if V2CanUseCounts(q) {
		w, a := q.where("monthly")
		var v int64
		if err := s.conn.QueryRow(ctx, `SELECT toInt64(ifNull(sum(versions), 0)) FROM market.analytics_monthly_counts_v2 FINAL WHERE `+w, a...).Scan(&v); err == nil {
			return v, nil
		}
	}
	// Для сопоставимых sale и пустого deal_type базовый фильтр по deal_type
	// достаточен; для rent_long/rent_daily/rent нужен attributes['Срок аренды'],
	// для market_segment — attributes + правила.
	needDerived := q.DealType == "rent_long" || q.DealType == "rent_daily" || q.DealType == "rent" ||
		q.MarketSegment != ""
	sc, sa := q.quotedScope()
	base := []string{sc, "domain = ?"}
	args := append([]any{}, sa...)
	args = append(args, q.Domain)
	add := func(c string, a ...any) { base = append(base, c); args = append(args, a...) }
	if q.PropertyType != "" {
		add("property_type = ?", q.PropertyType)
	}
	if q.RegionCode != "" {
		add("region_code = ?", strings.ToUpper(q.RegionCode))
	}
	if q.City != "" {
		add("city = ?", q.City)
	}
	if q.District != "" {
		add("district = ?", q.District)
	}
	if q.SourceCode != "" {
		add("source_code = ?", q.SourceCode)
	}
	if q.Currency != "" {
		add("replaceRegexpAll(toString(currency), '\\x00', '') = ?", q.Currency)
	}
	if q.IsActive != "" {
		if q.IsActive == "active" {
			add("is_active = 1")
		} else if q.IsActive == "inactive" {
			add("is_active = 0")
		}
	}
	if q.ObservedFrom != nil {
		add("observed_at >= ?", q.ObservedFrom.UTC())
	}
	if q.ObservedTo != nil {
		add("observed_at <= ?", q.ObservedTo.UTC())
	}
	if q.PriceMin != nil {
		add("price >= ?", *q.PriceMin)
	}
	if q.PriceMax != nil {
		add("price <= ?", *q.PriceMax)
	}
	if q.AreaMin != nil {
		add("area_m2 >= ?", *q.AreaMin)
	}
	if q.AreaMax != nil {
		add("area_m2 <= ?", *q.AreaMax)
	}
	if q.Rooms != nil {
		add("rooms = ?", *q.Rooms)
	}
	baseWhere := strings.Join(base, " AND ")
	if !needDerived {
		if q.DealType == "sale" {
			base = append(base, "deal_type = 'sale'")
			baseWhere = strings.Join(base, " AND ")
		}
		var v int64
		err := s.conn.QueryRow(ctx, `SELECT toInt64(count()) FROM market.listings_history FINAL WHERE `+baseWhere, args...).Scan(&v)
		return v, err
	}
	innerWhere := baseWhere
	derived := []string{"1"}
	if q.DealType != "" {
		switch q.DealType {
		case "sale":
			derived = append(derived, "deal_bucket = 'sale'")
		case "rent_long":
			derived = append(derived, "deal_bucket = 'rent_long'")
		case "rent_daily":
			derived = append(derived, "deal_bucket = 'rent_daily'")
		case "rent":
			derived = append(derived, "deal_bucket IN ('rent_long','rent_daily','rent_unknown')")
		}
	}
	if q.MarketSegment != "" {
		derived = append(derived, "market_segment = ?")
		args = append(args, q.MarketSegment)
	}
	qsql := `SELECT toInt64(count()) FROM (
		SELECT
			multiIf(deal_type='sale','sale',deal_type='rent',multiIf(attributes['Срок аренды']='Посуточно','rent_daily',attributes['Срок аренды']='На длительный срок','rent_long','rent_unknown'),deal_type='','unknown',deal_type) AS deal_bucket,
			if(property_type IN ('apartment','house','room'),
				if(attributes['Вид объекта']='Новостройка','new',
					if(attributes['Вид объекта']='Вторичка','secondary',
						if(attributes['Срок сдачи']!='' OR attributes['Название ЖК']!='','new','unknown'))),'not_applicable') AS market_segment
		FROM market.listings_history FINAL WHERE ` + innerWhere + `
	) WHERE ` + strings.Join(derived, " AND ")
	var v int64
	err := s.conn.QueryRow(ctx, qsql, args...).Scan(&v)
	return v, err
}

// ---------------------------------------------------------------- trends

type V2TrendPoint struct {
	Start           string   `json:"start"`
	Label           string   `json:"label"`
	Versions        int64    `json:"versions"`
	Listings        int64    `json:"listings"`
	NewListings     int64    `json:"new_listings"`
	PriceSample     int64    `json:"price_sample"`
	MedianPrice     *float64 `json:"median_price"`
	AvgPrice        *float64 `json:"avg_price"`
	P10Price        *float64 `json:"p10_price"`
	P25Price        *float64 `json:"p25_price"`
	P50Price        *float64 `json:"p50_price"`
	P75Price        *float64 `json:"p75_price"`
	P90Price        *float64 `json:"p90_price"`
	MedianUnitPrice *float64 `json:"median_unit_price"`
	AvgUnitPrice    *float64 `json:"avg_unit_price"`
	P10UnitPrice    *float64 `json:"p10_unit_price"`
	P25UnitPrice    *float64 `json:"p25_unit_price"`
	P50UnitPrice    *float64 `json:"p50_unit_price"`
	P75UnitPrice    *float64 `json:"p75_unit_price"`
	P90UnitPrice    *float64 `json:"p90_unit_price"`
}

type V2TrendsCore struct {
	Comparable  bool           `json:"comparable"`
	Unit        string         `json:"unit"`
	Currency    string         `json:"currency"`
	Granularity string         `json:"granularity"`
	Series      []V2TrendPoint `json:"series"`
}

func granExpr(gran string, col string) string {
	switch gran {
	case "quarter":
		return "toStartOfQuarter(" + col + ")"
	case "year":
		return "toStartOfYear(" + col + ")"
	default:
		return "toStartOfMonth(" + col + ")"
	}
}

func labelFor(t time.Time, gran string) string {
	switch gran {
	case "quarter":
		return fmt.Sprintf("%d-Q%d", t.Year(), (int(t.Month())-1)/3+1)
	case "year":
		return fmt.Sprintf("%d", t.Year())
	default:
		return t.Format("2006-01")
	}
}

func (s *Store) V2Trends(ctx context.Context, q V2Filter, granularity string) (V2TrendsCore, error) {
	if granularity != "quarter" && granularity != "year" {
		granularity = "month"
	}
	out := V2TrendsCore{Comparable: q.IsComparable(), Unit: q.Unit(), Currency: q.Currency, Granularity: granularity, Series: []V2TrendPoint{}}
	pts := map[string]*V2TrendPoint{}
	get := func(t time.Time) *V2TrendPoint {
		key := t.UTC().Format("2006-01-02")
		p := pts[key]
		if p == nil {
			p = &V2TrendPoint{Start: key, Label: labelFor(t.UTC(), granularity)}
			pts[key] = p
		}
		return p
	}
	// 1. Ценовые ряды из месячной витрины (сопоставимый сегмент).
	if q.IsComparable() {
		where, args := q.where("monthly")
		ge := granExpr(granularity, "month")
		rows, err := s.conn.Query(ctx, `
			SELECT `+ge+` AS start, toInt64(sum(price_n)) AS sample,
			       toFloat64(quantileTDigestMerge(0.5)(median_price)) AS med_price,
			       toFloat64(quantileTDigestMerge(0.1)(p10_price)) AS p10_price,
			       toFloat64(quantileTDigestMerge(0.25)(p25_price)) AS p25_price,
			       toFloat64(quantileTDigestMerge(0.75)(p75_price)) AS p75_price,
			       toFloat64(quantileTDigestMerge(0.9)(p90_price)) AS p90_price,
			       toFloat64(quantileTDigestMerge(0.5)(median_unit_price)) AS med_unit,
			       toFloat64(quantileTDigestMerge(0.1)(p10_unit_price)) AS p10_unit,
			       toFloat64(quantileTDigestMerge(0.25)(p25_unit_price)) AS p25_unit,
			       toFloat64(quantileTDigestMerge(0.75)(p75_unit_price)) AS p75_unit,
			       toFloat64(quantileTDigestMerge(0.9)(p90_unit_price)) AS p90_unit,
			       ifNull(sum(price_sum) / nullIf(sum(price_n), 0), 0) AS avg_price,
			       ifNull(sum(unit_price_sum) / nullIf(sum(unit_price_n), 0), 0) AS avg_unit
			FROM market.analytics_monthly_v2 FINAL WHERE `+where+`
			GROUP BY start ORDER BY start`, args...)
		if err != nil {
			return out, fmt.Errorf("v2 trends price: %w", err)
		}
		for rows.Next() {
			var start time.Time
			var sample int64
			var medPrice, p10Price, p25Price, p75Price, p90Price float64
			var medUnit, p10Unit, p25Unit, p75Unit, p90Unit float64
			var avgPrice, avgUnit float64
			if err := rows.Scan(&start, &sample, &medPrice, &p10Price, &p25Price, &p75Price, &p90Price,
				&medUnit, &p10Unit, &p25Unit, &p75Unit, &p90Unit, &avgPrice, &avgUnit); err != nil {
				rows.Close()
				return out, err
			}
			p := get(start)
			p.PriceSample = sample
			if sample > 0 {
				p.MedianPrice, p.P10Price, p.P25Price, p.P50Price, p.P75Price, p.P90Price = &medPrice, &p10Price, &p25Price, &medPrice, &p75Price, &p90Price
				p.MedianUnitPrice, p.P10UnitPrice, p.P25UnitPrice, p.P50UnitPrice, p.P75UnitPrice, p.P90UnitPrice = &medUnit, &p10Unit, &p25Unit, &medUnit, &p75Unit, &p90Unit
				p.AvgPrice, p.AvgUnitPrice = &avgPrice, &avgUnit
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return out, err
		}
	}
	// 2. Количества: версии/уникальные объявления. Быстрый путь — месячные
	// счётчики v2; fallback на историю — только для ценовых/площадных/комнатных
	// фильтров, которых нет в счётчиках.
	countsDone := false
	if V2CanUseCounts(q) {
		w, a := q.where("monthly")
		ge := granExpr(granularity, "month")
		cq := `SELECT ` + ge + ` AS start, toInt64(sum(versions)), toInt64(sum(listings)) FROM market.analytics_monthly_counts_v2 FINAL WHERE ` + w + ` GROUP BY start ORDER BY start`
		if cr, err := s.conn.Query(ctx, cq, a...); err == nil {
			for cr.Next() {
				var start time.Time
				var versions, listings int64
				if err := cr.Scan(&start, &versions, &listings); err == nil {
					p := get(start)
					p.Versions, p.Listings = versions, listings
				}
			}
			cr.Close()
			countsDone = true
		}
	}
	geObs := granExpr(granularity, "observed_at")
	baseWhere, baseArgs := q.where("latest") // only used to derive base filters below; not for direct SQL
	_ = baseWhere
	_ = baseArgs
	// Build base history filter (raw fields only) + derived conditions.
	histWhere, histArgs := q.historyBaseWhere()
	derived := []string{"1"}
	if q.DealType != "" {
		switch q.DealType {
		case "sale":
			derived = append(derived, "deal_bucket = 'sale'")
		case "rent_long":
			derived = append(derived, "deal_bucket = 'rent_long'")
		case "rent_daily":
			derived = append(derived, "deal_bucket = 'rent_daily'")
		case "rent":
			derived = append(derived, "deal_bucket IN ('rent_long','rent_daily','rent_unknown')")
		}
	}
	if q.MarketSegment != "" {
		derived = append(derived, "market_segment = ?")
		histArgs = append(histArgs, q.MarketSegment)
	}
	if !countsDone {
		cq := `SELECT ` + geObs + ` AS start, toInt64(count()) AS versions, toInt64(uniqExact(listing_id)) AS listings
		FROM (
			SELECT listing_id, observed_at,
				multiIf(deal_type='sale','sale',deal_type='rent',multiIf(attributes['Срок аренды']='Посуточно','rent_daily',attributes['Срок аренды']='На длительный срок','rent_long','rent_unknown'),deal_type='','unknown',deal_type) AS deal_bucket,
				if(property_type IN ('apartment','house','room'),
					if(attributes['Вид объекта']='Новостройка','new',
						if(attributes['Вид объекта']='Вторичка','secondary',
							if(attributes['Срок сдачи']!='' OR attributes['Название ЖК']!='','new','unknown'))),'not_applicable') AS market_segment
			FROM market.listings_history FINAL WHERE ` + histWhere + `
		) WHERE ` + strings.Join(derived, " AND ") + ` GROUP BY start ORDER BY start`
		crows, err := s.conn.Query(ctx, cq, histArgs...)
		if err != nil {
			return out, fmt.Errorf("v2 trends counts: %w", err)
		}
		for crows.Next() {
			var start time.Time
			var versions, listings int64
			if err := crows.Scan(&start, &versions, &listings); err != nil {
				crows.Close()
				return out, err
			}
			p := get(start)
			p.Versions, p.Listings = versions, listings
		}
		crows.Close()
		if err := crows.Err(); err != nil {
			return out, err
		}
	}
	// 3. Новые объявления: первая наблюдённая версия в периоде (lifecycle).
	lWhere, lArgs := q.where("lifecycle")
	lWhere = strings.ReplaceAll(lWhere, "last_observed_at", "first_observed_at")
	geFirst := granExpr(granularity, "first_observed_at")
	nq := `SELECT ` + geFirst + ` AS start, toInt64(count()) FROM market.listing_lifecycle FINAL WHERE ` + lWhere + ` GROUP BY start ORDER BY start`
	nrows, err := s.conn.Query(ctx, nq, lArgs...)
	if err == nil {
		for nrows.Next() {
			var start time.Time
			var n int64
			if err := nrows.Scan(&start, &n); err == nil {
				get(start).NewListings = n
			}
		}
		nrows.Close()
	}
	// Sort by start.
	starts := make([]string, 0, len(pts))
	for k := range pts {
		starts = append(starts, k)
	}
	for i := 0; i < len(starts); i++ {
		for j := i + 1; j < len(starts); j++ {
			if starts[j] < starts[i] {
				starts[i], starts[j] = starts[j], starts[i]
			}
		}
	}
	for _, k := range starts {
		out.Series = append(out.Series, *pts[k])
	}
	return out, nil
}

// historyBaseWhere — WHERE по сырым колонкам истории (без derived-условий);
// используется в trends/versions. Дублирует базовые фильтры where("latest"),
// но для истории (dates на observed_at, currency с обрезкой NUL).
func (q V2Filter) historyBaseWhere() (string, []any) {
	var c []string
	var a []any
	sc, sa := q.quotedScope()
	c = append(c, sc)
	a = append(a, sa...)
	c = append(c, "domain = ?")
	a = append(a, q.Domain)
	add := func(s string, x ...any) { c = append(c, s); a = append(a, x...) }
	if q.PropertyType != "" {
		add("property_type = ?", q.PropertyType)
	}
	if q.RegionCode != "" {
		add("region_code = ?", strings.ToUpper(q.RegionCode))
	}
	if q.City != "" {
		add("city = ?", q.City)
	}
	if q.District != "" {
		add("district = ?", q.District)
	}
	if q.SourceCode != "" {
		add("source_code = ?", q.SourceCode)
	}
	if q.Currency != "" {
		add("replaceRegexpAll(toString(currency), '\\x00', '') = ?", q.Currency)
	}
	if q.IsActive == "active" {
		add("is_active = 1")
	} else if q.IsActive == "inactive" {
		add("is_active = 0")
	}
	if q.ObservedFrom != nil {
		add("observed_at >= ?", q.ObservedFrom.UTC())
	}
	if q.ObservedTo != nil {
		add("observed_at <= ?", q.ObservedTo.UTC())
	}
	if q.PriceMin != nil {
		add("price >= ?", *q.PriceMin)
	}
	if q.PriceMax != nil {
		add("price <= ?", *q.PriceMax)
	}
	if q.AreaMin != nil {
		add("area_m2 >= ?", *q.AreaMin)
	}
	if q.AreaMax != nil {
		add("area_m2 <= ?", *q.AreaMax)
	}
	if q.Rooms != nil {
		add("rooms = ?", *q.Rooms)
	}
	return strings.Join(c, " AND "), a
}

// ---------------------------------------------------------------- compare

type V2TerritorySpec struct {
	Label      string `json:"label"`
	RegionCode string `json:"region_code"`
	City       string `json:"city"`
	District   string `json:"district"`
}

type V2CompareCore struct {
	Comparable bool              `json:"comparable"`
	Unit       string            `json:"unit"`
	Currency   string            `json:"currency"`
	Rows       []V2TerritoryStat `json:"rows"`
	Total      int               `json:"total"`
	Offset     int               `json:"offset"`
	Limit      int               `json:"limit"`
}

func latestTerritoryStats(ctx context.Context, s *Store, where string, args []any, group string) ([]V2TerritoryStat, error) {
	// group: region | city | district
	var keys string
	switch group {
	case "city":
		keys = "region_code, city"
	case "district":
		keys = "region_code, city, district"
	default:
		keys = "region_code"
	}
	q := `SELECT ` + keys + `, toInt64(count()) AS listings, toInt64(countIf(unit_price_clean = 1)) AS sample,
		ifNull(quantileExactIf(0.5)(ifNull(price, 0), price_valid = 1), 0) AS med_price,
		ifNull(quantileExactIf(0.5)(ifNull(unit_price, 0), unit_price_clean = 1), 0) AS med_unit,
		ifNull(avgIf(ifNull(price, 0), price_valid = 1), 0) AS avg_price,
		ifNull(avgIf(ifNull(unit_price, 0), unit_price_clean = 1), 0) AS avg_unit,
		ifNull(quantileExactIf(0.25)(ifNull(price, 0), price_valid = 1), 0) AS p25_price,
		ifNull(quantileExactIf(0.75)(ifNull(price, 0), price_valid = 1), 0) AS p75_price,
		ifNull(quantileExactIf(0.25)(ifNull(unit_price, 0), unit_price_clean = 1), 0) AS p25_unit,
		ifNull(quantileExactIf(0.75)(ifNull(unit_price, 0), unit_price_clean = 1), 0) AS p75_unit
		FROM market.listings_latest FINAL WHERE ` + where + `
		GROUP BY ` + keys + ` ORDER BY listings DESC LIMIT 5000`
	rows, err := s.conn.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []V2TerritoryStat
	for rows.Next() {
		var x V2TerritoryStat
		var rc, city, dist string
		var sample int64
		var medP, medU, avgP, avgU, p25P, p75P, p25U, p75U float64
		var err error
		switch group {
		case "city":
			err = rows.Scan(&rc, &city, &x.Listings, &sample, &medP, &medU, &avgP, &avgU, &p25P, &p75P, &p25U, &p75U)
			x.RegionCode, x.City = rc, city
			x.Label = city
		case "district":
			err = rows.Scan(&rc, &city, &dist, &x.Listings, &sample, &medP, &medU, &avgP, &avgU, &p25P, &p75P, &p25U, &p75U)
			x.RegionCode, x.City, x.District = rc, city, dist
			x.Label = dist
			if dist == "" {
				x.Label = "не указан"
			}
		default:
			err = rows.Scan(&rc, &x.Listings, &sample, &medP, &medU, &avgP, &avgU, &p25P, &p75P, &p25U, &p75U)
			x.RegionCode = rc
			x.Label = rc
		}
		if err != nil {
			return nil, err
		}
		x.Key = x.RegionCode + "|" + x.City + "|" + x.District
		x.SampleSize = sample
		x.Sufficient = sample >= 30
		if sample > 0 {
			x.MedianPrice, x.MedianUnitPrice = &medP, &medU
			x.AvgPrice, x.AvgUnitPrice = &avgP, &avgU
			x.P25Price, x.P75Price = &p25P, &p75P
			x.P25UnitPrice, x.P75UnitPrice = &p25U, &p75U
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) V2Compare(ctx context.Context, q V2Filter, terr []V2TerritorySpec, groupBy string, limit, offset int) (V2CompareCore, error) {
	out := V2CompareCore{Comparable: q.IsComparable(), Unit: q.Unit(), Currency: q.Currency, Rows: []V2TerritoryStat{}, Limit: limit, Offset: offset}
	if limit <= 0 {
		limit = 10
	}
	if limit > 5000 {
		limit = 5000
	}
	if offset < 0 {
		offset = 0
	}
	if len(terr) > 0 {
		if len(terr) > 6 {
			terr = terr[:6]
		}
		for _, t := range terr {
			f := q
			if t.RegionCode != "" {
				f.RegionCode = t.RegionCode
			}
			if t.City != "" {
				f.City = t.City
			}
			if t.District != "" {
				f.District = t.District
			}
			where, args := f.where("latest")
			grp := "region"
			if t.City != "" {
				grp = "city"
			}
			if t.District != "" {
				grp = "district"
			}
			rows, err := latestTerritoryStats(ctx, s, where, args, grp)
			if err != nil {
				return out, err
			}
			var chosen *V2TerritoryStat
			for i := range rows {
				r := &rows[i]
				if t.City != "" && r.City != t.City {
					continue
				}
				if t.District != "" && r.District != t.District {
					continue
				}
				if t.RegionCode != "" && r.RegionCode != strings.ToUpper(t.RegionCode) {
					continue
				}
				chosen = r
				break
			}
			if chosen == nil {
				x := V2TerritoryStat{Key: t.Label, Label: t.Label, RegionCode: t.RegionCode, City: t.City, District: t.District}
				out.Rows = append(out.Rows, x)
				continue
			}
			x := *chosen
			x.Label = t.Label
			x.RegionCode, x.City, x.District = t.RegionCode, t.City, t.District
			x.Key = t.RegionCode + "|" + t.City + "|" + t.District
			if !out.Comparable {
				x.MedianPrice, x.MedianUnitPrice, x.AvgPrice, x.AvgUnitPrice = nil, nil, nil, nil
				x.P25Price, x.P75Price, x.P25UnitPrice, x.P75UnitPrice = nil, nil, nil, nil
			}
			out.Rows = append(out.Rows, x)
		}
		out.Total = len(out.Rows)
		return out, nil
	}
	if groupBy != "city" && groupBy != "district" {
		groupBy = "region"
	}
	where, args := q.where("latest")
	rows, err := latestTerritoryStats(ctx, s, where, args, groupBy)
	if err != nil {
		return out, err
	}
	if !out.Comparable {
		for i := range rows {
			rows[i].MedianPrice, rows[i].MedianUnitPrice, rows[i].AvgPrice, rows[i].AvgUnitPrice = nil, nil, nil, nil
			rows[i].P25Price, rows[i].P75Price, rows[i].P25UnitPrice, rows[i].P75UnitPrice = nil, nil, nil, nil
		}
	}
	out.Total = len(rows)
	if offset >= len(rows) {
		return out, nil
	}
	end := offset + limit
	if end > len(rows) {
		end = len(rows)
	}
	out.Rows = rows[offset:end]
	return out, nil
}

// ---------------------------------------------------------------- geo

type V2GeoCell struct {
	Key             string   `json:"key"`
	Lat             float64  `json:"lat"`
	Lon             float64  `json:"lon"`
	Listings        int64    `json:"listings"`
	SampleSize      int64    `json:"sample_size"`
	MedianPrice     *float64 `json:"median_price"`
	MedianUnitPrice *float64 `json:"median_unit_price"`
	P25UnitPrice    *float64 `json:"p25_unit_price"`
	P75UnitPrice    *float64 `json:"p75_unit_price"`
	Sufficient      bool     `json:"sufficient"`
}

type V2GeoCore struct {
	Comparable  bool              `json:"comparable"`
	Unit        string            `json:"unit"`
	Currency    string            `json:"currency"`
	Resolution  int               `json:"resolution"`
	Cells       []V2GeoCell       `json:"cells"`
	Territories []V2TerritoryStat `json:"territories"`
	TotalCells  int               `json:"total_cells"`
	Truncated   bool              `json:"truncated"`
	Limit       int               `json:"limit"`
}

func geoResolution(zoom int) int {
	switch {
	case zoom <= 5:
		return 4
	case zoom <= 7:
		return 5
	case zoom == 8:
		return 6
	case zoom == 9:
		return 7
	case zoom <= 11:
		return 8
	default:
		return 9
	}
}

func (s *Store) V2Geo(ctx context.Context, q V2Filter, zoom, limit int) (V2GeoCore, error) {
	if zoom < 4 {
		zoom = 4
	}
	if zoom > 13 {
		zoom = 13
	}
	if limit <= 0 {
		limit = 3000
	}
	if limit > 20000 {
		limit = 20000
	}
	res := geoResolution(zoom)
	out := V2GeoCore{Comparable: q.IsComparable(), Unit: q.Unit(), Currency: q.Currency, Resolution: res, Cells: []V2GeoCell{}, Territories: []V2TerritoryStat{}, Limit: limit}
	where, args := q.where("latest")
	where += " AND lat IS NOT NULL AND lon IS NOT NULL AND NOT (lat = 0 AND lon = 0) AND abs(lat) <= 90 AND abs(lon) <= 180"
	// H3-ячейки считаются на сервере (geoToH3), на клиент уходят только агрегаты.
	cellQ := fmt.Sprintf(`
		SELECT geoToH3(assumeNotNull(lon), assumeNotNull(lat), %d) AS cell,
		       tupleElement(h3ToGeo(cell), 1) AS lon_c, tupleElement(h3ToGeo(cell), 2) AS lat_c,
		       toInt64(count()) AS listings, toInt64(countIf(unit_price_clean = 1)) AS sample,
		       ifNull(quantileExactIf(0.5)(ifNull(price, 0), price_valid = 1), 0) AS med_price,
		       ifNull(quantileExactIf(0.5)(ifNull(unit_price, 0), unit_price_clean = 1), 0) AS med_unit,
		       ifNull(quantileExactIf(0.25)(ifNull(unit_price, 0), unit_price_clean = 1), 0) AS p25_unit,
		       ifNull(quantileExactIf(0.75)(ifNull(unit_price, 0), unit_price_clean = 1), 0) AS p75_unit
		FROM market.listings_latest FINAL WHERE `+where+`
		GROUP BY cell ORDER BY listings DESC LIMIT `+fmt.Sprintf("%d", limit+1), res)
	cargs := append([]any{}, args...)
	rows, err := s.conn.Query(ctx, cellQ, cargs...)
	if err != nil {
		return out, fmt.Errorf("v2 geo cells: %w", err)
	}
	for rows.Next() {
		var x V2GeoCell
		var cell uint64
		var lonC, latC, medP, medU, p25U, p75U float64
		if err := rows.Scan(&cell, &lonC, &latC, &x.Listings, &x.SampleSize, &medP, &medU, &p25U, &p75U); err != nil {
			rows.Close()
			return out, err
		}
		x.Key = fmt.Sprintf("%d", cell)
		x.Lat, x.Lon = latC, lonC
		if out.Comparable && x.SampleSize > 0 {
			x.MedianPrice, x.MedianUnitPrice, x.P25UnitPrice, x.P75UnitPrice = &medP, &medU, &p25U, &p75U
		}
		x.Sufficient = x.SampleSize >= 30
		out.Cells = append(out.Cells, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.TotalCells = len(out.Cells)
	if len(out.Cells) > limit {
		out.Cells = out.Cells[:limit]
		out.Truncated = true
	}
	// Территории для таблицы (регион/город/район).
	var trows []V2TerritoryStat
	if V2CanUseSummary(q) {
		trows, err = summaryDistrictStats(ctx, s, q)
	} else {
		trows, err = latestTerritoryStats(ctx, s, where, args, "district")
	}
	if err != nil {
		return out, err
	}
	if trows == nil {
		trows = []V2TerritoryStat{}
	}
	if !out.Comparable {
		for i := range trows {
			trows[i].MedianPrice, trows[i].MedianUnitPrice, trows[i].AvgPrice, trows[i].AvgUnitPrice = nil, nil, nil, nil
			trows[i].P25Price, trows[i].P75Price, trows[i].P25UnitPrice, trows[i].P75UnitPrice = nil, nil, nil, nil
		}
	}
	if len(trows) > 50 {
		trows = trows[:50]
	}
	out.Territories = trows
	return out, nil
}

// summaryDistrictStats — таблица территорий из агрегированной текущей витрины
// (без повторного скана 4.8M listings_latest ради geo-страницы).
func summaryDistrictStats(ctx context.Context, s *Store, q V2Filter) ([]V2TerritoryStat, error) {
	where, args := q.where("current")
	rows, err := s.conn.Query(ctx, `
		SELECT region_code, city, district, toInt64(sum(listings)) AS listings,
		       toInt64(sum(unit_price_sample)) AS sample,
		       toFloat64(quantileTDigestMerge(0.5)(median_price)) AS med_price,
		       toFloat64(quantileTDigestMerge(0.5)(median_unit_price)) AS med_unit,
		       ifNull(sum(price_sum) / nullIf(sum(price_n), 0), 0) AS avg_price,
		       ifNull(sum(unit_price_sum) / nullIf(sum(unit_price_n), 0), 0) AS avg_unit,
		       toFloat64(quantileTDigestMerge(0.25)(p25_price)) AS p25_price,
		       toFloat64(quantileTDigestMerge(0.75)(p75_price)) AS p75_price,
		       toFloat64(quantileTDigestMerge(0.25)(p25_unit_price)) AS p25_unit,
		       toFloat64(quantileTDigestMerge(0.75)(p75_unit_price)) AS p75_unit
		FROM market.analytics_current_v2 FINAL WHERE `+where+`
		GROUP BY region_code, city, district
		ORDER BY listings DESC LIMIT 50`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []V2TerritoryStat{}
	for rows.Next() {
		var x V2TerritoryStat
		var sample int64
		var medP, medU, avgP, avgU, p25P, p75P, p25U, p75U float64
		if err := rows.Scan(&x.RegionCode, &x.City, &x.District, &x.Listings, &sample, &medP, &medU, &avgP, &avgU, &p25P, &p75P, &p25U, &p75U); err != nil {
			return nil, err
		}
		x.Key = x.RegionCode + "|" + x.City + "|" + x.District
		x.Label = x.District
		if x.Label == "" {
			x.Label = "не указан"
		}
		x.SampleSize, x.Sufficient = sample, sample >= 30
		if sample > 0 {
			x.MedianPrice, x.MedianUnitPrice = &medP, &medU
			x.AvgPrice, x.AvgUnitPrice = &avgP, &avgU
			x.P25Price, x.P75Price = &p25P, &p75P
			x.P25UnitPrice, x.P75UnitPrice = &p25U, &p75U
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- liquidity

type V2Bucket struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

type V2LiquidityCore struct {
	Listings                  int64      `json:"listings"`
	AvgDurationDays           *float64   `json:"avg_duration_days"`
	MedianDurationDays        *float64   `json:"median_duration_days"`
	P25DurationDays           *float64   `json:"p25_duration_days"`
	P75DurationDays           *float64   `json:"p75_duration_days"`
	PriceChangedListings      int64      `json:"price_changed_listings"`
	PriceChangedShare         *float64   `json:"price_changed_share"`
	PriceCutListings          int64      `json:"price_cut_listings"`
	PriceCutShare             *float64   `json:"price_cut_share"`
	AvgCutPct                 *float64   `json:"avg_cut_pct"`
	MedianCutPct              *float64   `json:"median_cut_pct"`
	DurationBuckets           []V2Bucket `json:"duration_buckets"`
	CutBuckets                []V2Bucket `json:"cut_buckets"`
	Insufficient              bool       `json:"insufficient"`
	MultiObservationListings  int64      `json:"multi_observation_listings"`
	CohortListings            int64      `json:"cohort_listings"`
	SingleObservationListings int64      `json:"single_observation_listings"`
}

func (s *Store) V2Liquidity(ctx context.Context, q V2Filter) (V2LiquidityCore, error) {
	out := V2LiquidityCore{DurationBuckets: []V2Bucket{}, CutBuckets: []V2Bucket{}}
	where, args := q.where("lifecycle")
	var cohort, n, changed, cuts int64
	var avgDur, medDur, p25Dur, p75Dur, avgCut, medCut float64
	var b0, b1, b2, b3, b4, c0, c1, c2, c3 int64
	err := s.conn.QueryRow(ctx, `
		SELECT toInt64(count()) AS cohort, toInt64(countIf(observations > 1)) AS n,
		       ifNull(avgIf(duration_days, observations > 1), 0),
		       ifNull(quantileIf(0.5)(duration_days, observations > 1), 0),
		       ifNull(quantileIf(0.25)(duration_days, observations > 1), 0),
		       ifNull(quantileIf(0.75)(duration_days, observations > 1), 0),
		       toInt64(countIf(observations > 1 AND price_changes > 0)),
		       toInt64(countIf(observations > 1 AND price_cuts > 0)),
		       ifNull(avgIf(max_cut_pct, observations > 1 AND price_cuts > 0), 0),
		       ifNull(quantileIf(0.5)(max_cut_pct, observations > 1 AND price_cuts > 0), 0),
		       toInt64(countIf(observations > 1 AND duration_days <= 7)),
		       toInt64(countIf(observations > 1 AND duration_days > 7 AND duration_days <= 30)),
		       toInt64(countIf(observations > 1 AND duration_days > 30 AND duration_days <= 90)),
		       toInt64(countIf(observations > 1 AND duration_days > 90 AND duration_days <= 180)),
		       toInt64(countIf(observations > 1 AND duration_days > 180)),
		       toInt64(countIf(observations > 1 AND price_cuts = 0)),
		       toInt64(countIf(observations > 1 AND max_cut_pct > 0 AND max_cut_pct <= 5)),
		       toInt64(countIf(observations > 1 AND max_cut_pct > 5 AND max_cut_pct <= 10)),
		       toInt64(countIf(observations > 1 AND max_cut_pct > 10))
		FROM (
			SELECT *, dateDiff('second', first_observed_at, last_observed_at) / 86400.0 AS duration_days
			FROM market.listing_lifecycle FINAL WHERE `+where+`
		)`, args...).Scan(&cohort, &n, &avgDur, &medDur, &p25Dur, &p75Dur, &changed, &cuts, &avgCut, &medCut,
		&b0, &b1, &b2, &b3, &b4, &c0, &c1, &c2, &c3)
	if err != nil {
		return out, fmt.Errorf("v2 liquidity: %w", err)
	}
	out.CohortListings = cohort
	out.Listings = n
	out.MultiObservationListings = n
	out.SingleObservationListings = cohort - n
	if n > 0 {
		out.AvgDurationDays, out.MedianDurationDays, out.P25DurationDays, out.P75DurationDays = &avgDur, &medDur, &p25Dur, &p75Dur
		pc := float64(changed) / float64(n) * 100
		ps := float64(cuts) / float64(n) * 100
		out.PriceChangedShare, out.PriceCutShare = &pc, &ps
	}
	out.PriceChangedListings, out.PriceCutListings = changed, cuts
	if cuts > 0 {
		out.AvgCutPct, out.MedianCutPct = &avgCut, &medCut
	}
	out.DurationBuckets = []V2Bucket{{"0–7 дней", b0}, {"8–30 дней", b1}, {"31–90 дней", b2}, {"91–180 дней", b3}, {"более 180 дней", b4}}
	out.CutBuckets = []V2Bucket{{"без снижения", c0}, {"до 5%", c1}, {"5–10%", c2}, {"более 10%", c3}}
	// Ликвидность осмысленна только при повторных наблюдениях: если почти все
	// объявления наблюдались один раз, duration=0 — цензирование, а не
	// «мгновенная продажа».
	out.Insufficient = n < 30
	return out, nil
}

// ---------------------------------------------------------------- quality

type V2SourceCount struct {
	SourceCode string `json:"source_code"`
	Count      int64  `json:"count"`
}

type V2QualityCore struct {
	Listings            int64           `json:"listings"`
	Priced              int64           `json:"priced"`
	AreaValid           int64           `json:"area_valid"`
	CoordsValid         int64           `json:"coords_valid"`
	RoomsKnown          int64           `json:"rooms_known"`
	YearBuiltKnown      int64           `json:"year_built_known"`
	WallsKnown          int64           `json:"walls_known"`
	ConditionKnown      int64           `json:"condition_known"`
	MissingPrice        int64           `json:"missing_price"`
	MissingArea         int64           `json:"missing_area"`
	MissingCoords       int64           `json:"missing_coords"`
	MissingRooms        int64           `json:"missing_rooms"`
	MissingYearBuilt    int64           `json:"missing_year_built"`
	MissingWalls        int64           `json:"missing_walls"`
	MissingCondition    int64           `json:"missing_condition"`
	InvalidCoords       int64           `json:"invalid_coords"`
	NonPositivePrice    int64           `json:"nonpositive_price"`
	NonPositiveArea     int64           `json:"nonpositive_area"`
	PriceAnomaly        int64           `json:"price_anomaly"`
	PricePPMAnomaly     int64           `json:"price_per_m2_anomaly"`
	AreaAnomaly         int64           `json:"area_anomaly"`
	RoomsAnomaly        int64           `json:"rooms_anomaly"`
	IQROutliers         int64           `json:"iqr_outliers"`
	PotentialDuplicates int64           `json:"potential_duplicates"`
	DuplicateGroups     int64           `json:"duplicate_groups"`
	Sources             []V2SourceCount `json:"sources"`
	RegionsCovered      int64           `json:"regions_covered"`
	CitiesCovered       int64           `json:"cities_covered"`
	MonthsWithData      int64           `json:"months_with_data"`
	MonthsTotal         int64           `json:"months_total"`
	FirstObservedAt     string          `json:"first_observed_at,omitempty"`
	LastObservedAt      string          `json:"last_observed_at,omitempty"`
	LatestIngestedAt    string          `json:"latest_ingested_at,omitempty"`
	LatestRebuiltAt     string          `json:"latest_rebuilt_at,omitempty"`
	MartRebuiltAt       string          `json:"mart_rebuilt_at,omitempty"`
	LifecycleRebuiltAt  string          `json:"lifecycle_rebuilt_at,omitempty"`
}

func (s *Store) V2Quality(ctx context.Context, q V2Filter) (V2QualityCore, error) {
	out := V2QualityCore{Sources: []V2SourceCount{}}
	where, args := q.where("latest")
	err := s.conn.QueryRow(ctx, `
		SELECT toInt64(count()), toInt64(countIf(price IS NOT NULL AND price > 0)),
		       toInt64(countIf(area_m2 IS NOT NULL AND area_m2 > 0)),
		       toInt64(countIf(lat IS NOT NULL AND lon IS NOT NULL AND abs(lat) <= 90 AND abs(lon) <= 180 AND NOT (lat = 0 AND lon = 0))),
		       toInt64(countIf(rooms IS NOT NULL)), toInt64(countIf(year_built IS NOT NULL)),
		       toInt64(countIf(wall_material != '')), toInt64(countIf(condition != '')),
		       toInt64(countIf(price IS NULL OR price <= 0)), toInt64(countIf(area_m2 IS NULL OR area_m2 <= 0)),
		       toInt64(countIf(lat IS NULL OR lon IS NULL)),
		       toInt64(countIf(rooms IS NULL)), toInt64(countIf(year_built IS NULL)),
		       toInt64(countIf(wall_material = '')), toInt64(countIf(condition = '')),
		       toInt64(countIf(lat IS NOT NULL AND lon IS NOT NULL AND (abs(lat) > 90 OR abs(lon) > 180 OR (lat = 0 AND lon = 0)))),
		       toInt64(countIf(price IS NOT NULL AND price <= 0)), toInt64(countIf(area_m2 IS NOT NULL AND area_m2 <= 0)),
		       toInt64(countIf(has(quality_flags, 'price_anomaly'))), toInt64(countIf(has(quality_flags, 'price_per_m2_anomaly'))),
		       toInt64(countIf(has(quality_flags, 'area_anomaly'))), toInt64(countIf(has(quality_flags, 'rooms_anomaly'))),
		       toInt64(countIf(iqr_outlier = 1)), toInt64(uniqExact(region_code)), toInt64(uniqExact(city))
		FROM market.listings_latest FINAL WHERE `+where, args...).Scan(
		&out.Listings, &out.Priced, &out.AreaValid, &out.CoordsValid, &out.RoomsKnown, &out.YearBuiltKnown,
		&out.WallsKnown, &out.ConditionKnown, &out.MissingPrice, &out.MissingArea, &out.MissingCoords,
		&out.MissingRooms, &out.MissingYearBuilt, &out.MissingWalls, &out.MissingCondition,
		&out.InvalidCoords, &out.NonPositivePrice, &out.NonPositiveArea,
		&out.PriceAnomaly, &out.PricePPMAnomaly, &out.AreaAnomaly, &out.RoomsAnomaly,
		&out.IQROutliers, &out.RegionsCovered, &out.CitiesCovered)
	if err != nil {
		return out, fmt.Errorf("v2 quality: %w", err)
	}
	// Источники.
	srows, err := s.conn.Query(ctx, `SELECT source_code, toInt64(count()) FROM market.listings_latest FINAL WHERE `+where+` GROUP BY source_code ORDER BY count() DESC`, args...)
	if err == nil {
		for srows.Next() {
			var x V2SourceCount
			if err := srows.Scan(&x.SourceCode, &x.Count); err == nil {
				out.Sources = append(out.Sources, x)
			}
		}
		srows.Close()
	}
	// Потенциальные межплощадочные дубли: одинаковые адрес(хэш)+площадь+цена+комнатность
	// в одном городе/регионе (эвристика; не удаляет данные).
	dupQ := `SELECT toInt64(count()) AS listings, toInt64(count()) AS groups FROM (
		SELECT 1 FROM market.listings_latest FINAL WHERE ` + where + `
		  AND address_hash != cityHash64('') AND price IS NOT NULL AND area_m2 IS NOT NULL AND rooms IS NOT NULL
		GROUP BY region_code, city, address_hash, ifNull(area_m2, 0), ifNull(price, 0), ifNull(rooms, 255)
		HAVING count() > 1
	)`
	var dupListings, dupGroups int64
	if err := s.conn.QueryRow(ctx, `SELECT ifNull(sum(c),0), toInt64(count()) FROM (SELECT count() AS c FROM market.listings_latest FINAL WHERE `+where+` AND address_hash != cityHash64('') AND price IS NOT NULL AND area_m2 IS NOT NULL AND rooms IS NOT NULL GROUP BY region_code, city, address_hash, ifNull(area_m2, 0), ifNull(price, 0), ifNull(rooms, 255) HAVING count() > 1)`, args...).Scan(&dupListings, &dupGroups); err == nil {
		out.PotentialDuplicates, out.DuplicateGroups = dupListings, dupGroups
	}
	_ = dupQ
	// Даты/пересборки (без фильтров, по scope).
	sc, sa := q.quotedScope()
	// Покрытие месяцев — по всей витрине scope/domain (без ценовых фильтров:
	// витрина содержит только clean-строки и не имеет колонок price/area).
	var monthsWith int64
	if err := s.conn.QueryRow(ctx, `SELECT toInt64(uniqExact(month)) FROM market.analytics_monthly_v2 FINAL WHERE `+sc+` AND domain = ?`, append(sa, q.Domain)...).Scan(&monthsWith); err == nil {
		out.MonthsWithData, out.MonthsTotal = monthsWith, monthsWith
	}
	_ = s.conn.QueryRow(ctx, `SELECT toString(min(observed_at)), toString(max(observed_at)), toString(max(ingested_at)) FROM market.listings_latest FINAL WHERE `+sc+` AND domain = ?`, append(sa, q.Domain)...).Scan(&out.FirstObservedAt, &out.LastObservedAt, &out.LatestIngestedAt)
	_ = s.conn.QueryRow(ctx, `SELECT toString(max(rebuilt_at)) FROM market.listings_latest FINAL WHERE `+sc+` AND domain = ?`, append(sa, q.Domain)...).Scan(&out.LatestRebuiltAt)
	_ = s.conn.QueryRow(ctx, `SELECT toString(max(rebuilt_at)) FROM market.analytics_monthly_v2 FINAL WHERE `+sc+` AND domain = ?`, append(sa, q.Domain)...).Scan(&out.MartRebuiltAt)
	_ = s.conn.QueryRow(ctx, `SELECT toString(max(rebuilt_at)) FROM market.listing_lifecycle FINAL WHERE `+sc+` AND domain = ?`, append(sa, q.Domain)...).Scan(&out.LifecycleRebuiltAt)
	if out.FirstObservedAt == "1970-01-01 00:00:00.000" {
		out.FirstObservedAt = ""
	}
	if out.LastObservedAt == "1970-01-01 00:00:00.000" {
		out.LastObservedAt = ""
	}
	return out, nil
}

// ---------------------------------------------------------------- meta

type V2Option struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
	Count int64  `json:"count"`
}

type V2MetaCore struct {
	PropertyTypes  []V2Option `json:"property_types"`
	DealTypes      []V2Option `json:"deal_types"`
	Segments       []V2Option `json:"market_segments"`
	Sources        []V2Option `json:"sources"`
	Regions        []V2Option `json:"regions"`
	Cities         []V2Option `json:"cities"`
	Districts      []V2Option `json:"districts"`
	Units          []V2Option `json:"units"`
	Months         []string   `json:"months"`
	DateMin        string     `json:"date_min"`
	DateMax        string     `json:"date_max"`
	LatestObserved string     `json:"latest_observed_at"`
	MartRebuilt    string     `json:"mart_rebuilt_at"`
	LatestRebuilt  string     `json:"latest_rebuilt_at"`
}

func (s *Store) V2Meta(ctx context.Context, q V2Filter) (V2MetaCore, error) {
	out := V2MetaCore{PropertyTypes: []V2Option{}, DealTypes: []V2Option{}, Segments: []V2Option{}, Sources: []V2Option{}, Regions: []V2Option{}, Cities: []V2Option{}, Districts: []V2Option{}, Units: []V2Option{}, Months: []string{}}
	// Справочники — глобальные по scope/domain из агрегированной текущей
	// витрины (быстро: десятки тысяч групп вместо 4.8M строк). Фильтрация
	// options по региону/городу выполняется в UI; серверные фильтры запроса
	// к данным от этого не меняются.
	sc, sa := q.quotedScope()
	base := sc + " AND domain = ?"
	baseArgs := append(sa, q.Domain)
	addOpts := func(dest *[]V2Option, sql string, a []any) {
		rows, err := s.conn.Query(ctx, sql, a...)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var o V2Option
			if err := rows.Scan(&o.Value, &o.Count); err == nil {
				dest = dest
				*dest = append(*dest, o)
			}
		}
	}
	addOpts(&out.PropertyTypes, `SELECT property_type, toInt64(sum(listings)) FROM market.analytics_current_v2 FINAL WHERE `+base+` GROUP BY property_type ORDER BY 2 DESC LIMIT 30`, baseArgs)
	addOpts(&out.DealTypes, `SELECT deal_bucket, toInt64(sum(listings)) FROM market.analytics_current_v2 FINAL WHERE `+base+` GROUP BY deal_bucket ORDER BY 2 DESC LIMIT 20`, baseArgs)
	addOpts(&out.Segments, `SELECT market_segment, toInt64(sum(listings)) FROM market.analytics_current_v2 FINAL WHERE `+base+` GROUP BY market_segment ORDER BY 2 DESC LIMIT 20`, baseArgs)
	addOpts(&out.Sources, `SELECT source_code, toInt64(sum(listings)) FROM market.analytics_current_v2 FINAL WHERE `+base+` GROUP BY source_code ORDER BY 2 DESC LIMIT 30`, baseArgs)
	addOpts(&out.Regions, `SELECT region_code, toInt64(sum(listings)) FROM market.analytics_current_v2 FINAL WHERE `+base+` GROUP BY region_code ORDER BY 2 DESC LIMIT 200`, baseArgs)
	// Иерархия: города сужаются регионом, районы — регионом и городом
	// (UI запрашивает meta с region_code/city; остальные фильтры к справочнику
	// не применяются, чтобы не прятать варианты).
	cityBase, cityArgs := base, append([]any{}, baseArgs...)
	if q.RegionCode != "" {
		cityBase += " AND region_code = ?"
		cityArgs = append(cityArgs, strings.ToUpper(q.RegionCode))
	}
	addOpts(&out.Cities, `SELECT city, toInt64(sum(listings)) FROM market.analytics_current_v2 FINAL WHERE `+cityBase+` AND city != '' GROUP BY city ORDER BY 2 DESC LIMIT 500`, cityArgs)
	distBase, distArgs := cityBase, append([]any{}, cityArgs...)
	if q.City != "" {
		distBase += " AND city = ?"
		distArgs = append(distArgs, q.City)
	}
	addOpts(&out.Districts, `SELECT district, toInt64(sum(listings)) FROM market.analytics_current_v2 FINAL WHERE `+distBase+` AND district != '' GROUP BY district ORDER BY 2 DESC LIMIT 500`, distArgs)
	out.Units = []V2Option{{"RUB_PER_M2", UnitLabel("RUB_PER_M2"), 0}, {"RUB_PER_SOTKA", UnitLabel("RUB_PER_SOTKA"), 0}, {"RUB_PER_MONTH", UnitLabel("RUB_PER_MONTH"), 0}, {"RUB_PER_DAY", UnitLabel("RUB_PER_DAY"), 0}}
	// Месяцы из витрины (без фильтров сегмента; для ограничения — по scope/domain).
	mrows, err := s.conn.Query(ctx, `SELECT DISTINCT toString(month) FROM market.analytics_monthly_v2 FINAL WHERE `+sc+` AND domain = ? ORDER BY month`, append(sa, q.Domain)...)
	if err == nil {
		for mrows.Next() {
			var m string
			if err := mrows.Scan(&m); err == nil {
				out.Months = append(out.Months, m)
			}
		}
		mrows.Close()
	}
	_ = s.conn.QueryRow(ctx, `SELECT toString(min(first_observed_at)), toString(max(last_observed_at)), toString(max(rebuilt_at)) FROM market.analytics_current_v2 FINAL WHERE `+sc+` AND domain = ?`, append(sa, q.Domain)...).Scan(&out.DateMin, &out.DateMax, &out.LatestRebuilt)
	_ = s.conn.QueryRow(ctx, `SELECT toString(max(last_observed_at)) FROM market.analytics_current_v2 FINAL WHERE `+sc+` AND domain = ?`, append(sa, q.Domain)...).Scan(&out.LatestObserved)
	_ = s.conn.QueryRow(ctx, `SELECT toString(max(rebuilt_at)) FROM market.analytics_monthly_v2 FINAL WHERE `+sc+` AND domain = ?`, append(sa, q.Domain)...).Scan(&out.MartRebuilt)
	if out.DateMin == "1970-01-01 00:00:00.000" {
		out.DateMin = ""
	}
	if out.DateMax == "1970-01-01 00:00:00.000" {
		out.DateMax = ""
	}
	return out, nil
}

// V2Freshness — времена пересборки витрин (для coverage/warnings).
func (s *Store) V2Freshness(ctx context.Context, scopeKeys []string, domain string) (latest, mart, lifecycle string) {
	q := V2Filter{ScopeKeys: scopeKeys, Domain: domain}
	sc, sa := q.quotedScope()
	// Текущий срез: агрегированная current-витрина пересобирается сразу после
	// listings_latest; читаем её max(rebuilt_at) (62k групп вместо 4.8M строк).
	_ = s.conn.QueryRow(ctx, `SELECT toString(max(rebuilt_at)) FROM market.analytics_current_v2 FINAL WHERE `+sc+` AND domain = ?`, append(sa, domain)...).Scan(&latest)
	_ = s.conn.QueryRow(ctx, `SELECT toString(max(rebuilt_at)) FROM market.analytics_monthly_v2 FINAL WHERE `+sc+` AND domain = ?`, append(sa, domain)...).Scan(&mart)
	_ = s.conn.QueryRow(ctx, `SELECT toString(max(rebuilt_at)) FROM market.listing_lifecycle FINAL WHERE `+sc+` AND domain = ?`, append(sa, domain)...).Scan(&lifecycle)
	return
}

// V2LastObserved — самая свежая observed_at в текущем срезе scope/domain.
func (s *Store) V2LastObserved(ctx context.Context, scopeKeys []string, domain string) string {
	q := V2Filter{ScopeKeys: scopeKeys, Domain: domain}
	sc, sa := q.quotedScope()
	var v string
	_ = s.conn.QueryRow(ctx, `SELECT toString(max(last_observed_at)) FROM market.analytics_current_v2 FINAL WHERE `+sc+` AND domain = ?`, append(sa, domain)...).Scan(&v)
	if v == "1970-01-01 00:00:00.000" {
		v = ""
	}
	return v
}

// V2MonthCount — число месяцев, представленных в месячной витрине v2.
func (s *Store) V2MonthCount(ctx context.Context, scopeKeys []string, domain string) int64 {
	q := V2Filter{ScopeKeys: scopeKeys, Domain: domain}
	sc, sa := q.quotedScope()
	var n int64
	_ = s.conn.QueryRow(ctx, `SELECT toInt64(uniqExact(month)) FROM market.analytics_monthly_v2 FINAL WHERE `+sc+` AND domain = ?`, append(sa, domain)...).Scan(&n)
	return n
}
