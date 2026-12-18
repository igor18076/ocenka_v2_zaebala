package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ocenka/libs/go/httpx"
	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/search"
)

// Analytics v2 — тонкий HTTP-слой над chstore (см. docs/architecture/ANALYTICS_V2_API.md).
// Права: market.read; scope/domain разрешаются через существующий Search (ACL).

type v2FlexFloat struct {
	Set   bool
	Value float64
}

func (f *v2FlexFloat) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		return nil
	}
	s = strings.Trim(s, `"`)
	if s == "" {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("ожидается число: %s", s)
	}
	f.Set, f.Value = true, v
	return nil
}

type v2FilterDTO struct {
	PropertyType  string          `json:"property_type"`
	DealType      string          `json:"deal_type"`
	MarketSegment string          `json:"market_segment"`
	RegionCode    string          `json:"region_code"`
	City          string          `json:"city"`
	District      string          `json:"district"`
	SourceCode    string          `json:"source_code"`
	Currency      string          `json:"currency"`
	IsActive      string          `json:"is_active"`
	ObservedFrom  string          `json:"observed_from"`
	ObservedTo    string          `json:"observed_to"`
	PriceMin      v2FlexFloat     `json:"price_min"`
	PriceMax      v2FlexFloat     `json:"price_max"`
	AreaMin       v2FlexFloat     `json:"area_min"`
	AreaMax       v2FlexFloat     `json:"area_max"`
	Rooms         *int            `json:"rooms"`
	BBox          *chstore.V2BBox `json:"bbox"`
}

type v2Request struct {
	Scope       string                    `json:"scope"`
	Domain      string                    `json:"domain"`
	Filters     v2FilterDTO               `json:"filters"`
	AsOf        string                    `json:"as_of"`
	Granularity string                    `json:"granularity"`
	GroupBy     string                    `json:"group_by"`
	Limit       int                       `json:"limit"`
	Offset      int                       `json:"offset"`
	Zoom        int                       `json:"zoom"`
	Territories []chstore.V2TerritorySpec `json:"territories"`
	Kind        string                    `json:"kind"`
	BBox        *chstore.V2BBox           `json:"bbox"`
}

func parseV2Time(s string, endOfDay bool) (*time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	layouts := []string{"2006-01-02", time.RFC3339, "2006-01-02T15:04:05Z", "2006-01-02 15:04:05"}
	for i, l := range layouts {
		t, err := time.Parse(l, s)
		if err != nil {
			continue
		}
		if i == 0 && endOfDay {
			t = t.Add(24*time.Hour - time.Nanosecond)
		}
		u := t.UTC()
		return &u, nil
	}
	return nil, fmt.Errorf("некорректная дата %q (ожидается YYYY-MM-DD или RFC3339)", s)
}

var v2PropertyTypes = map[string]bool{
	"apartment": true, "room": true, "house": true, "land": true, "garage": true,
	"commercial": true, "other": true, "parking": true,
}

// prepareV2 нормализует запрос, проверяет ACL/scope и собирает фильтр витрин.
func (a *API) prepareV2(r *http.Request, body v2Request) (chstore.V2Filter, error) {
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	dom := strings.TrimSpace(body.Domain)
	if dom == "" {
		dom = "real_estate"
	}
	// Переиспользуем проверенный резолвер scope/ACL существующего search-сервиса.
	base, _, err := a.Search.BuildAnalyticsRequest(ctx, p.TenantID, search.Request{
		Domain: dom, Scope: strings.TrimSpace(body.Scope), Limit: 1, Sort: []string{"observed_at_desc"},
	})
	if err != nil {
		return chstore.V2Filter{}, err
	}
	f := chstore.V2Filter{ScopeKeys: base.ScopeKeys, Domain: base.Domain}
	f.PropertyType = strings.ToLower(strings.TrimSpace(body.Filters.PropertyType))
	if f.PropertyType != "" && !v2PropertyTypes[f.PropertyType] {
		return f, fmt.Errorf("неподдерживаемый property_type %q", body.Filters.PropertyType)
	}
	dt := strings.ToLower(strings.TrimSpace(body.Filters.DealType))
	switch dt {
	case "", "sale", "rent_long", "rent_daily", "rent":
		f.DealType = dt
	case "long", "rent_long_term":
		f.DealType = "rent_long"
	case "daily", "rent_day":
		f.DealType = "rent_daily"
	default:
		return f, fmt.Errorf("неподдерживаемый deal_type %q (sale|rent_long|rent_daily|rent)", body.Filters.DealType)
	}
	ms := strings.ToLower(strings.TrimSpace(body.Filters.MarketSegment))
	switch ms {
	case "", "new", "secondary", "unknown", "not_applicable":
		f.MarketSegment = ms
	default:
		return f, fmt.Errorf("неподдерживаемый market_segment %q", body.Filters.MarketSegment)
	}
	f.RegionCode = strings.ToUpper(strings.TrimSpace(body.Filters.RegionCode))
	f.City = strings.TrimSpace(body.Filters.City)
	f.District = strings.TrimSpace(body.Filters.District)
	f.SourceCode = strings.TrimSpace(body.Filters.SourceCode)
	cur := strings.ToUpper(strings.TrimSpace(body.Filters.Currency))
	if cur == "" {
		cur = "RUB"
	}
	if len(cur) != 3 {
		return f, fmt.Errorf("currency должна быть трёхбуквенным кодом")
	}
	f.Currency = cur
	ia := strings.ToLower(strings.TrimSpace(body.Filters.IsActive))
	switch ia {
	case "", "active", "inactive":
		f.IsActive = ia
	default:
		return f, fmt.Errorf("is_active: ожидается active|inactive|пусто")
	}
	from, err := parseV2Time(body.Filters.ObservedFrom, false)
	if err != nil {
		return f, err
	}
	to, err := parseV2Time(body.Filters.ObservedTo, true)
	if err != nil {
		return f, err
	}
	if asOf, err := parseV2Time(body.AsOf, true); err != nil {
		return f, err
	} else if asOf != nil {
		if to == nil || to.After(*asOf) {
			to = asOf
		}
	}
	if from != nil && to != nil && from.After(*to) {
		return f, fmt.Errorf("observed_from не может быть позже observed_to")
	}
	f.ObservedFrom, f.ObservedTo = from, to
	if body.Filters.PriceMin.Set {
		f.PriceMin = &body.Filters.PriceMin.Value
	}
	if body.Filters.PriceMax.Set {
		f.PriceMax = &body.Filters.PriceMax.Value
	}
	if f.PriceMin != nil && f.PriceMax != nil && *f.PriceMin > *f.PriceMax {
		return f, fmt.Errorf("price_min не может быть больше price_max")
	}
	if body.Filters.AreaMin.Set {
		f.AreaMin = &body.Filters.AreaMin.Value
	}
	if body.Filters.AreaMax.Set {
		f.AreaMax = &body.Filters.AreaMax.Value
	}
	if f.AreaMin != nil && f.AreaMax != nil && *f.AreaMin > *f.AreaMax {
		return f, fmt.Errorf("area_min не может быть больше area_max")
	}
	if body.Filters.Rooms != nil {
		if *body.Filters.Rooms < 0 || *body.Filters.Rooms > 20 {
			return f, fmt.Errorf("rooms должно быть 0..20")
		}
		f.Rooms = body.Filters.Rooms
	}
	bbox := body.Filters.BBox
	if bbox == nil {
		bbox = body.BBox
	}
	if bbox != nil {
		b := bbox
		if b.MinLat > b.MaxLat || b.MinLon > b.MaxLon || b.MinLat < -90 || b.MaxLat > 90 || b.MinLon < -180 || b.MaxLon > 180 {
			return f, fmt.Errorf("некорректный bbox")
		}
		if b.MinLat != 0 || b.MaxLat != 0 || b.MinLon != 0 || b.MaxLon != 0 {
			f.BBox = b
		}
	}
	return f, nil
}

// ------------------------------------------------------------ coverage/backfill

type v2Backfill struct {
	ProgressPercent  float64 `json:"progress_percent"`
	ExpectedRows     int64   `json:"expected_rows"`
	RowsReceived     int64   `json:"rows_received"`
	DoneTasks        int     `json:"done_tasks"`
	TotalTasks       int     `json:"total_tasks"`
	Running          int     `json:"running"`
	Pending          int     `json:"pending"`
	Failed           int     `json:"failed"`
	Paused           bool    `json:"paused"`
	WorkerHeartbeat  string  `json:"worker_heartbeat"`
	LatestObservedAt string  `json:"latest_observed_at"`
}

type v2Coverage struct {
	PeriodFrom         string   `json:"period_from,omitempty"`
	PeriodTo           string   `json:"period_to,omitempty"`
	Months             int64    `json:"months"`
	BackfillProgress   float64  `json:"backfill_progress_percent"`
	LatestObservedAt   string   `json:"latest_observed_at,omitempty"`
	LatestRebuiltAt    string   `json:"latest_rebuilt_at,omitempty"`
	MartRebuiltAt      string   `json:"mart_rebuilt_at,omitempty"`
	LifecycleRebuiltAt string   `json:"lifecycle_rebuilt_at,omitempty"`
	Complete           bool     `json:"complete"`
	Warnings           []string `json:"warnings"`
}

func (a *API) v2BackfillInfo(ctx context.Context) v2Backfill {
	out := v2Backfill{}
	if a.ADS == nil {
		return out
	}
	bctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if scans, err := a.ADS.BackfillScans(bctx); err == nil {
		for _, s := range scans {
			out.TotalTasks++
			out.RowsReceived += s.RowsReceived
			switch s.Status {
			case "done":
				out.DoneTasks++
			case "running":
				out.Running++
			case "pending":
				out.Pending++
			case "failed":
				out.Failed++
			}
		}
	}
	if raw, err := a.ADS.GetState(bctx, "backfill_expected_rows"); err == nil {
		out.ExpectedRows, _ = strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	}
	if out.ExpectedRows > 0 {
		out.ProgressPercent = float64(out.RowsReceived) / float64(out.ExpectedRows) * 100
	}
	out.WorkerHeartbeat, _ = a.ADS.GetState(bctx, "worker_heartbeat")
	if paused, _, err := a.ADS.Paused(bctx); err == nil {
		out.Paused = paused
	}
	return out
}

func (a *API) v2CoverageInfo(ctx context.Context, f chstore.V2Filter) (v2Coverage, v2Backfill) {
	cov := v2Coverage{Warnings: []string{}}
	bf := a.v2BackfillInfo(ctx)
	cov.BackfillProgress = bf.ProgressPercent
	latest, mart, life := a.CH.V2Freshness(ctx, f.ScopeKeys, f.Domain)
	cov.LatestRebuiltAt, cov.MartRebuiltAt, cov.LifecycleRebuiltAt = latest, mart, life
	cov.LatestObservedAt = a.CH.V2LastObserved(ctx, f.ScopeKeys, f.Domain)
	cov.Months = a.CH.V2MonthCount(ctx, f.ScopeKeys, f.Domain)
	if f.ObservedFrom != nil {
		cov.PeriodFrom = f.ObservedFrom.UTC().Format("2006-01-02")
	}
	if f.ObservedTo != nil {
		cov.PeriodTo = f.ObservedTo.UTC().Format("2006-01-02")
	}
	cov.Complete = bf.ProgressPercent >= 99.9 && bf.Failed == 0 && mart != "" && !strings.HasPrefix(mart, "1970-01-01")
	if bf.TotalTasks > 0 && bf.ProgressPercent > 0 && bf.ProgressPercent < 99.9 {
		cov.Warnings = append(cov.Warnings, fmt.Sprintf(
			"Полная выгрузка ADS не завершена: %.2f%% (%d из %d строк). Исторические периоды неполны; сравнение периодов и территорий может быть смещено.",
			bf.ProgressPercent, bf.RowsReceived, bf.ExpectedRows))
	} else if bf.TotalTasks == 0 {
		cov.Warnings = append(cov.Warnings, "Нет данных о плане полной выгрузки ADS: полнота исторических периодов не подтверждена.")
	}
	if mart == "" || strings.HasPrefix(mart, "1970-01-01") {
		cov.Warnings = append(cov.Warnings, "Месячная витрина аналитики ещё не пересобрана (market rebuild-analytics-v2): динамика недоступна.")
	} else if ts, err := parseCHTime(mart); err == nil && time.Since(ts) > 3*time.Hour {
		cov.Warnings = append(cov.Warnings, fmt.Sprintf("Месячная витрина пересобрана %s UTC — данные могут быть не свежими; пересоберите rebuild-analytics-v2.", mart))
	}
	if latest == "" || strings.HasPrefix(latest, "1970-01-01") {
		cov.Warnings = append(cov.Warnings, "Текущий срез аналитики не построен (market rebuild-analytics-v2).")
	} else if ts, err := parseCHTime(latest); err == nil && time.Since(ts) > 3*time.Hour {
		cov.Warnings = append(cov.Warnings, fmt.Sprintf("Текущий срез пересобран %s UTC; актуальность может быть ниже текущего импорта.", latest))
	}
	return cov, bf
}

func parseCHTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, l := range []string{"2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05", time.RFC3339} {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("time %q", s)
}

func v2Now() string { return time.Now().UTC().Format(time.RFC3339) }

func v2Bad(w http.ResponseWriter, r *http.Request, err error) {
	httpx.WriteError(w, r, httpx.Unprocessable("invalid_analytics_request", err.Error(), nil))
}

// ------------------------------------------------------------ handlers

type v2MetaResponse struct {
	chstore.V2MetaCore
	AlgorithmVersion string     `json:"algorithm_version"`
	GeneratedAt      string     `json:"generated_at"`
	Backfill         v2Backfill `json:"backfill"`
	Coverage         v2Coverage `json:"coverage"`
	Warnings         []string   `json:"warnings"`
}

func (a *API) handleAnalyticsV2Meta(w http.ResponseWriter, r *http.Request) {
	var body v2Request
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	f, err := a.prepareV2(r, body)
	if err != nil {
		v2Bad(w, r, err)
		return
	}
	ctx, cancel := a.queryContext(r)
	defer cancel()
	meta, err := a.CH.V2Meta(ctx, f)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	cov, bf := a.v2CoverageInfo(ctx, f)
	// В meta отдаём полный список месяцев (не только фильтрованный) — он уже
	// собран V2Meta; coverage.months — количество месяцев в витрине.
	resp := v2MetaResponse{V2MetaCore: meta, AlgorithmVersion: "analytics-v2.0", GeneratedAt: v2Now(), Backfill: bf, Coverage: cov, Warnings: cov.Warnings}
	httpx.JSON(w, http.StatusOK, resp)
}

type v2OverviewResponse struct {
	chstore.V2OverviewCore
	AlgorithmVersion string     `json:"algorithm_version"`
	GeneratedAt      string     `json:"generated_at"`
	Coverage         v2Coverage `json:"coverage"`
	Message          *string    `json:"message"`
}

func (a *API) handleAnalyticsV2Overview(w http.ResponseWriter, r *http.Request) {
	var body v2Request
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	f, err := a.prepareV2(r, body)
	if err != nil {
		v2Bad(w, r, err)
		return
	}
	ctx, cancel := a.queryContext(r)
	defer cancel()
	var core chstore.V2OverviewCore
	if chstore.V2CanUseSummary(f) {
		core, err = a.CH.V2OverviewSummary(ctx, f)
	} else {
		core, err = a.CH.V2Overview(ctx, f)
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	cov, _ := a.v2CoverageInfo(ctx, f)
	resp := v2OverviewResponse{V2OverviewCore: core, AlgorithmVersion: "analytics-v2.0", GeneratedAt: v2Now(), Coverage: cov}
	if !core.Comparable {
		msg := "Выбран смешанный набор сегментов (все типы/сделки): ценовые показатели не агрегируются, чтобы не смешивать несопоставимые единицы. Выберите тип объекта и тип сделки (sale / rent_long / rent_daily)."
		resp.Message = &msg
	}
	httpx.JSON(w, http.StatusOK, resp)
}

type v2TrendsResponse struct {
	chstore.V2TrendsCore
	AlgorithmVersion string     `json:"algorithm_version"`
	GeneratedAt      string     `json:"generated_at"`
	Coverage         v2Coverage `json:"coverage"`
	Warnings         []string   `json:"warnings"`
	Message          *string    `json:"message"`
}

func (a *API) handleAnalyticsV2Trends(w http.ResponseWriter, r *http.Request) {
	var body v2Request
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	f, err := a.prepareV2(r, body)
	if err != nil {
		v2Bad(w, r, err)
		return
	}
	ctx, cancel := a.queryContext(r)
	defer cancel()
	core, err := a.CH.V2Trends(ctx, f, strings.ToLower(strings.TrimSpace(body.Granularity)))
	if err != nil {
		writeErr(w, r, err)
		return
	}
	cov, _ := a.v2CoverageInfo(ctx, f)
	resp := v2TrendsResponse{V2TrendsCore: core, AlgorithmVersion: "analytics-v2.0", GeneratedAt: v2Now(), Coverage: cov, Warnings: append([]string{}, cov.Warnings...)}
	if !core.Comparable {
		msg := "Динамика цен не рассчитывается для смешанного набора сегментов; показаны только количества. Выберите тип объекта и тип сделки."
		resp.Message = &msg
	}
	if core.Comparable && len(core.Series) > 1 {
		resp.Warnings = append(resp.Warnings, "Изменение медианы может отражать изменение состава выборки (новые/исчезнувшие объявления), а не изменение стоимости того же объекта.")
	}
	httpx.JSON(w, http.StatusOK, resp)
}

type v2CompareResponse struct {
	chstore.V2CompareCore
	AlgorithmVersion string     `json:"algorithm_version"`
	GeneratedAt      string     `json:"generated_at"`
	Coverage         v2Coverage `json:"coverage"`
	Warnings         []string   `json:"warnings"`
	Message          *string    `json:"message"`
}

func (a *API) handleAnalyticsV2Compare(w http.ResponseWriter, r *http.Request) {
	var body v2Request
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	f, err := a.prepareV2(r, body)
	if err != nil {
		v2Bad(w, r, err)
		return
	}
	ctx, cancel := a.queryContext(r)
	defer cancel()
	core, err := a.CH.V2Compare(ctx, f, body.Territories, strings.ToLower(strings.TrimSpace(body.GroupBy)), body.Limit, body.Offset)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	cov, _ := a.v2CoverageInfo(ctx, f)
	resp := v2CompareResponse{V2CompareCore: core, AlgorithmVersion: "analytics-v2.0", GeneratedAt: v2Now(), Coverage: cov, Warnings: append([]string{}, cov.Warnings...)}
	if !core.Comparable {
		msg := "Сравнение цен недоступно для смешанных сегментов; показаны только количества. Выберите тип объекта и тип сделки."
		resp.Message = &msg
	}
	httpx.JSON(w, http.StatusOK, resp)
}

type v2GeoResponse struct {
	chstore.V2GeoCore
	AlgorithmVersion string     `json:"algorithm_version"`
	GeneratedAt      string     `json:"generated_at"`
	Zoom             int        `json:"zoom"`
	Coverage         v2Coverage `json:"coverage"`
	Warnings         []string   `json:"warnings"`
	Message          *string    `json:"message"`
}

func (a *API) handleAnalyticsV2Geo(w http.ResponseWriter, r *http.Request) {
	var body v2Request
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	f, err := a.prepareV2(r, body)
	if err != nil {
		v2Bad(w, r, err)
		return
	}
	ctx, cancel := a.queryContext(r)
	defer cancel()
	zoom := body.Zoom
	if zoom == 0 {
		zoom = 7
	}
	core, err := a.CH.V2Geo(ctx, f, zoom, body.Limit)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	cov, _ := a.v2CoverageInfo(ctx, f)
	resp := v2GeoResponse{V2GeoCore: core, AlgorithmVersion: "analytics-v2.0", GeneratedAt: v2Now(), Zoom: zoom, Coverage: cov, Warnings: append([]string{}, cov.Warnings...)}
	if !core.Comparable {
		msg := "Карта показывает количество объявлений: для тепловой карты цен выберите тип объекта и тип сделки (sale / rent_long / rent_daily)."
		resp.Message = &msg
	}
	httpx.JSON(w, http.StatusOK, resp)
}

type v2LiquidityResponse struct {
	chstore.V2LiquidityCore
	AlgorithmVersion string     `json:"algorithm_version"`
	GeneratedAt      string     `json:"generated_at"`
	Coverage         v2Coverage `json:"coverage"`
	Warnings         []string   `json:"warnings"`
	Disclaimer       string     `json:"disclaimer"`
}

func (a *API) handleAnalyticsV2Liquidity(w http.ResponseWriter, r *http.Request) {
	var body v2Request
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	f, err := a.prepareV2(r, body)
	if err != nil {
		v2Bad(w, r, err)
		return
	}
	ctx, cancel := a.queryContext(r)
	defer cancel()
	core, err := a.CH.V2Liquidity(ctx, f)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	cov, _ := a.v2CoverageInfo(ctx, f)
	warns := append([]string{}, cov.Warnings...)
	if core.SingleObservationListings > 0 {
		warns = append(warns, fmt.Sprintf("Из расчёта длительности исключены %d объявлений с единственным наблюдением (цензурирование): в выборке %d объявлений с повторными наблюдениями.", core.SingleObservationListings, core.Listings))
	}
	if core.Insufficient {
		warns = append(warns, fmt.Sprintf("Недостаточно данных для оценки ликвидности: %d объявлений с повторными наблюдениями (нужно ≥30).", core.Listings))
	}
	resp := v2LiquidityResponse{
		V2LiquidityCore: core, AlgorithmVersion: "analytics-v2.0", GeneratedAt: v2Now(), Coverage: cov, Warnings: warns,
		Disclaimer: "Наблюдение за объявлением: исчезновение объявления не является подтверждённой продажей объекта; длительность — косвенный показатель экспозиции.",
	}
	httpx.JSON(w, http.StatusOK, resp)
}

type v2QualityResponse struct {
	chstore.V2QualityCore
	AlgorithmVersion string     `json:"algorithm_version"`
	GeneratedAt      string     `json:"generated_at"`
	Coverage         v2Coverage `json:"coverage"`
	Warnings         []string   `json:"warnings"`
	Backfill         v2Backfill `json:"backfill"`
}

func (a *API) handleAnalyticsV2Quality(w http.ResponseWriter, r *http.Request) {
	var body v2Request
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	f, err := a.prepareV2(r, body)
	if err != nil {
		v2Bad(w, r, err)
		return
	}
	ctx, cancel := a.queryContext(r)
	defer cancel()
	core, err := a.CH.V2Quality(ctx, f)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	cov, bf := a.v2CoverageInfo(ctx, f)
	warns := append([]string{}, cov.Warnings...)
	if core.Listings > 0 {
		pct := func(n int64) float64 { return float64(n) / float64(core.Listings) * 100 }
		if core.MissingCoords > 0 {
			warns = append(warns, fmt.Sprintf("Без координат: %d (%.1f%%) — объекты не попадут на карту.", core.MissingCoords, pct(core.MissingCoords)))
		}
		if core.MissingArea > 0 {
			warns = append(warns, fmt.Sprintf("Без корректной площади: %d (%.1f%%) — исключены из удельных цен.", core.MissingArea, pct(core.MissingArea)))
		}
		if core.MissingPrice > 0 {
			warns = append(warns, fmt.Sprintf("Без цены: %d (%.1f%%) — исключены из ценовых метрик.", core.MissingPrice, pct(core.MissingPrice)))
		}
		if core.WallsKnown == 0 || core.ConditionKnown == 0 {
			warns = append(warns, "Стены/состояние не заполнены в источнике — соответствующие срезы недоступны; не подменяются предположениями.")
		}
		warns = append(warns, "Актуальность (is_active) в ClickHouse не подтверждает снятие объявления: историческая фактическая актуальность из PG ads_actual_checks в витрины v2 не протянута; фильтр актуальности носит справочный характер.")
		if core.PriceAnomaly+core.PricePPMAnomaly+core.AreaAnomaly+core.RoomsAnomaly+core.IQROutliers > 0 {
			warns = append(warns, fmt.Sprintf("Аномалии: правило-флаги %d, IQR-выбросы %d — исключены из ценовых агрегатов, исходные данные сохранены.", core.PriceAnomaly+core.PricePPMAnomaly+core.AreaAnomaly+core.RoomsAnomaly, core.IQROutliers))
		}
	}
	resp := v2QualityResponse{V2QualityCore: core, AlgorithmVersion: "analytics-v2.0", GeneratedAt: v2Now(), Coverage: cov, Warnings: warns, Backfill: bf}
	httpx.JSON(w, http.StatusOK, resp)
}

// ------------------------------------------------------------ CSV export

func v2F(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', 2, 64)
}

func v2I(v int64) string { return strconv.FormatInt(v, 10) }

func (a *API) writeCSV(w http.ResponseWriter, filename, header string, rows [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
	var b strings.Builder
	b.WriteString(header)
	b.WriteString("\r\n")
	for _, row := range rows {
		for i, cell := range row {
			if i > 0 {
				b.WriteByte(';')
			}
			b.WriteString(csvCell(cell))
		}
		b.WriteString("\r\n")
	}
	_, _ = w.Write([]byte(b.String()))
}

func (a *API) handleAnalyticsV2Export(w http.ResponseWriter, r *http.Request) {
	var body v2Request
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	f, err := a.prepareV2(r, body)
	if err != nil {
		v2Bad(w, r, err)
		return
	}
	ctx, cancel := a.queryContext(r)
	defer cancel()
	kind := strings.ToLower(strings.TrimSpace(body.Kind))
	if kind == "" {
		kind = "overview"
	}
	filename := "market-analytics-" + kind + ".csv"
	switch kind {
	case "overview":
		core, err := a.CH.V2Overview(ctx, f)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		rows := [][]string{
			{"algorithm_version", "analytics-v2.0"}, {"generated_at", v2Now()},
			{"unit", core.Unit}, {"unit_label", core.UnitLabel}, {"currency", core.Currency},
			{"comparable", strconv.FormatBool(core.Comparable)},
			{"listings", v2I(core.Totals.Listings)}, {"versions", v2I(core.Totals.Versions)},
			{"priced", v2I(core.Totals.Priced)}, {"price_sample", v2I(core.Totals.PriceSample)},
			{"unit_price_sample", v2I(core.Totals.UnitPriceSample)},
		}
		if k := core.KPIs; k != nil {
			rows = append(rows,
				[]string{"avg_price", v2F(k.AvgPrice)}, []string{"median_price", v2F(k.MedianPrice)},
				[]string{"p10_price", v2F(k.P10Price)}, []string{"p25_price", v2F(k.P25Price)},
				[]string{"p50_price", v2F(k.P50Price)}, []string{"p75_price", v2F(k.P75Price)},
				[]string{"p90_price", v2F(k.P90Price)}, []string{"avg_unit_price", v2F(k.AvgUnitPrice)},
				[]string{"median_unit_price", v2F(k.MedianUnitPrice)}, []string{"p10_unit_price", v2F(k.P10UnitPrice)},
				[]string{"p25_unit_price", v2F(k.P25UnitPrice)}, []string{"p50_unit_price", v2F(k.P50UnitPrice)},
				[]string{"p75_unit_price", v2F(k.P75UnitPrice)}, []string{"p90_unit_price", v2F(k.P90UnitPrice)},
				[]string{"iqr_unit_price", v2F(k.IQRUnitPrice)},
			)
		}
		a.writeCSV(w, filename, "metric;value", rows)
	case "trends":
		core, err := a.CH.V2Trends(ctx, f, strings.ToLower(strings.TrimSpace(body.Granularity)))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		rows := make([][]string, 0, len(core.Series))
		for _, p := range core.Series {
			rows = append(rows, []string{p.Start, p.Label, v2I(p.Versions), v2I(p.Listings), v2I(p.NewListings), v2I(p.PriceSample),
				v2F(p.MedianPrice), v2F(p.AvgPrice), v2F(p.P10Price), v2F(p.P25Price), v2F(p.P50Price), v2F(p.P75Price), v2F(p.P90Price),
				v2F(p.MedianUnitPrice), v2F(p.AvgUnitPrice), v2F(p.P10UnitPrice), v2F(p.P25UnitPrice), v2F(p.P50UnitPrice), v2F(p.P75UnitPrice), v2F(p.P90UnitPrice),
				core.Unit, core.Currency})
		}
		a.writeCSV(w, filename, "start;label;versions;listings;new_listings;price_sample;median_price;avg_price;p10_price;p25_price;p50_price;p75_price;p90_price;median_unit_price;avg_unit_price;p10_unit_price;p25_unit_price;p50_unit_price;p75_unit_price;p90_unit_price;unit;currency", rows)
	case "compare":
		core, err := a.CH.V2Compare(ctx, f, body.Territories, strings.ToLower(strings.TrimSpace(body.GroupBy)), body.Limit, body.Offset)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		rows := make([][]string, 0, len(core.Rows))
		for _, x := range core.Rows {
			rows = append(rows, []string{x.Key, x.Label, x.RegionCode, x.City, x.District, v2I(x.Listings), v2I(x.SampleSize),
				v2F(x.MedianPrice), v2F(x.MedianUnitPrice), v2F(x.AvgPrice), v2F(x.AvgUnitPrice), v2F(x.P25Price), v2F(x.P75Price),
				v2F(x.P25UnitPrice), v2F(x.P75UnitPrice), strconv.FormatBool(x.Sufficient), core.Unit, core.Currency})
		}
		a.writeCSV(w, filename, "key;label;region_code;city;district;listings;sample_size;median_price;median_unit_price;avg_price;avg_unit_price;p25_price;p75_price;p25_unit_price;p75_unit_price;sufficient;unit;currency", rows)
	case "geo":
		zoom := body.Zoom
		if zoom == 0 {
			zoom = 7
		}
		core, err := a.CH.V2Geo(ctx, f, zoom, body.Limit)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		rows := make([][]string, 0, len(core.Cells))
		for _, x := range core.Cells {
			rows = append(rows, []string{"cell", x.Key, strconv.FormatFloat(x.Lat, 'f', 6, 64), strconv.FormatFloat(x.Lon, 'f', 6, 64),
				"", "", "", v2I(x.Listings), v2I(x.SampleSize), v2F(x.MedianPrice), v2F(x.MedianUnitPrice), v2F(x.P25UnitPrice), v2F(x.P75UnitPrice),
				core.Unit, core.Currency})
		}
		for _, x := range core.Territories {
			rows = append(rows, []string{"territory", x.Key, "", "", x.RegionCode, x.City, x.District, v2I(x.Listings), v2I(x.SampleSize),
				v2F(x.MedianPrice), v2F(x.MedianUnitPrice), v2F(x.P25UnitPrice), v2F(x.P75UnitPrice), core.Unit, core.Currency})
		}
		a.writeCSV(w, filename, "type;key;lat;lon;region_code;city;district;listings;sample_size;median_price;median_unit_price;p25_unit_price;p75_unit_price;unit;currency", rows)
	case "liquidity":
		core, err := a.CH.V2Liquidity(ctx, f)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		rows := [][]string{
			{"listings", v2I(core.Listings)}, {"avg_duration_days", v2F(core.AvgDurationDays)},
			{"median_duration_days", v2F(core.MedianDurationDays)}, {"p25_duration_days", v2F(core.P25DurationDays)},
			{"p75_duration_days", v2F(core.P75DurationDays)}, {"price_changed_listings", v2I(core.PriceChangedListings)},
			{"price_changed_share", v2F(core.PriceChangedShare)}, {"price_cut_listings", v2I(core.PriceCutListings)},
			{"price_cut_share", v2F(core.PriceCutShare)}, {"avg_cut_pct", v2F(core.AvgCutPct)},
			{"median_cut_pct", v2F(core.MedianCutPct)}, {"insufficient", strconv.FormatBool(core.Insufficient)},
		}
		for _, b := range core.DurationBuckets {
			rows = append(rows, []string{"duration_bucket:" + b.Key, v2I(b.Count)})
		}
		for _, b := range core.CutBuckets {
			rows = append(rows, []string{"cut_bucket:" + b.Key, v2I(b.Count)})
		}
		a.writeCSV(w, filename, "metric;value", rows)
	case "quality":
		core, err := a.CH.V2Quality(ctx, f)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		rows := [][]string{
			{"listings", v2I(core.Listings)}, {"priced", v2I(core.Priced)}, {"area_valid", v2I(core.AreaValid)},
			{"coords_valid", v2I(core.CoordsValid)}, {"rooms_known", v2I(core.RoomsKnown)},
			{"year_built_known", v2I(core.YearBuiltKnown)}, {"walls_known", v2I(core.WallsKnown)},
			{"condition_known", v2I(core.ConditionKnown)}, {"missing_price", v2I(core.MissingPrice)},
			{"missing_area", v2I(core.MissingArea)}, {"missing_coords", v2I(core.MissingCoords)},
			{"missing_rooms", v2I(core.MissingRooms)}, {"missing_year_built", v2I(core.MissingYearBuilt)},
			{"missing_walls", v2I(core.MissingWalls)}, {"missing_condition", v2I(core.MissingCondition)},
			{"invalid_coords", v2I(core.InvalidCoords)}, {"nonpositive_price", v2I(core.NonPositivePrice)},
			{"nonpositive_area", v2I(core.NonPositiveArea)}, {"price_anomaly", v2I(core.PriceAnomaly)},
			{"price_per_m2_anomaly", v2I(core.PricePPMAnomaly)}, {"area_anomaly", v2I(core.AreaAnomaly)},
			{"rooms_anomaly", v2I(core.RoomsAnomaly)}, {"iqr_outliers", v2I(core.IQROutliers)},
			{"potential_duplicates", v2I(core.PotentialDuplicates)}, {"duplicate_groups", v2I(core.DuplicateGroups)},
			{"regions_covered", v2I(core.RegionsCovered)}, {"cities_covered", v2I(core.CitiesCovered)},
			{"months_with_data", v2I(core.MonthsWithData)}, {"months_total", v2I(core.MonthsTotal)},
		}
		a.writeCSV(w, filename, "metric;value", rows)
	default:
		v2Bad(w, r, fmt.Errorf("неизвестный kind %q (overview|trends|compare|geo|liquidity|quality)", kind))
	}
}
