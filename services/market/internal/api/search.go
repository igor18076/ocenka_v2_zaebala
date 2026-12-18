package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"ocenka/libs/go/httpx"
	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/geo"
	"ocenka/services/market/internal/metrics"
	"ocenka/services/market/internal/search"
)

// observationDTO — наблюдение в ответе поиска/выдачи.
type observationDTO struct {
	ObservationID string              `json:"observation_id"`
	ListingID     string              `json:"listing_id"`
	Source        string              `json:"source"`
	SourceURL     *string             `json:"source_url"`
	ObservedAt    string              `json:"observed_at"`
	IngestedAt    string              `json:"ingested_at"`
	Price         *string             `json:"price"`
	Currency      *string             `json:"currency"`
	PriceKind     *string             `json:"price_kind"`
	DealType      string              `json:"deal_type"`
	AreaM2        *string             `json:"area_m2"`
	PricePerM2    *string             `json:"price_per_m2"`
	PropertyType  string              `json:"property_type"`
	Address       *string             `json:"address"`
	RegionCode    *string             `json:"region_code"`
	City          *string             `json:"city"`
	District      *string             `json:"district"`
	Lat           *float64            `json:"lat"`
	Lon           *float64            `json:"lon"`
	H3Cell        string              `json:"h3_cell,omitempty"`
	Rooms         *int                `json:"rooms"`
	Floor         *int                `json:"floor"`
	FloorsTotal   *int                `json:"floors_total"`
	YearBuilt     *int                `json:"year_built"`
	WallMaterial  string              `json:"wall_material,omitempty"`
	Condition     string              `json:"condition,omitempty"`
	QualityScore  int                 `json:"quality_score"`
	QualityFlags  []string            `json:"quality_flags"`
	IsActive      bool                `json:"is_active"`
	ScopeKey      string              `json:"scope_key"`
	BatchID       string              `json:"batch_id"`
	PayloadSHA256 string              `json:"payload_sha256,omitempty"`
	DistanceM     *float64            `json:"distance_m"`
	Score         *float64            `json:"score"`
	Explanation   *domain.Explanation `json:"explanation"`
}

func obsDTO(o *domain.Observation, hit *domain.SearchHit) observationDTO {
	d := observationDTO{
		ObservationID: o.ObservationID,
		ListingID:     o.ListingID,
		Source:        o.SourceCode,
		SourceURL:     optionalStr(o.SourceURL),
		ObservedAt:    jsonTime(o.ObservedAt),
		IngestedAt:    jsonTime(o.IngestedAt),
		Price:         decPtr(o.Price),
		Currency:      optionalStr(o.Currency),
		DealType:      o.DealType,
		AreaM2:        decPtr(o.AreaM2),
		PricePerM2:    decPtr(o.PricePerM2),
		PropertyType:  o.PropertyType,
		Address:       optionalStr(o.Address),
		RegionCode:    optionalStr(o.RegionCode),
		City:          optionalStr(o.City),
		District:      optionalStr(o.District),
		Lat:           o.Lat,
		Lon:           o.Lon,
		Rooms:         o.Rooms,
		Floor:         o.Floor,
		FloorsTotal:   o.FloorsTotal,
		YearBuilt:     o.YearBuilt,
		WallMaterial:  o.WallMaterial,
		Condition:     o.Condition,
		QualityScore:  o.QualityScore,
		QualityFlags:  o.QualityFlags,
		IsActive:      o.IsActive,
		ScopeKey:      o.ScopeKey,
		BatchID:       o.BatchID.String(),
		PayloadSHA256: o.PayloadSHA256,
	}
	if o.PriceKind != "" {
		pk := o.PriceKind
		d.PriceKind = &pk
	}
	if o.H3Cell != 0 {
		d.H3Cell = h3String(o.H3Cell)
	}
	if hit != nil {
		score := hit.Score
		d.Score = &score
		d.DistanceM = hit.DistanceM
		expl := hit.Explanation
		d.Explanation = &expl
	}
	return d
}

func optionalStr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	v := s
	return &v
}

func decPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	v := d.StringFixed(2)
	return &v
}

func h3String(cell uint64) string {
	return geo.CellString(cell)
}

// searchRequest — тело запроса поиска (allowlist; неизвестные поля отклоняются).
type searchRequest struct {
	Domain      string             `json:"domain"`
	Scope       string             `json:"scope,omitempty"`
	Filters     searchFilters      `json:"filters,omitempty"`
	Subject     *searchSubject     `json:"subject,omitempty"`
	Sort        []string           `json:"sort,omitempty"`
	Limit       int                `json:"limit,omitempty"`
	Cursor      string             `json:"cursor,omitempty"`
	AllowFuture bool               `json:"allow_future_observations,omitempty"`
	Count       bool               `json:"count,omitempty"`
	Weights     map[string]float64 `json:"weights,omitempty"`
}

type searchSubject struct {
	Lat          *float64         `json:"lat,omitempty"`
	Lon          *float64         `json:"lon,omitempty"`
	AreaM2       *decimal.Decimal `json:"area_m2,omitempty"`
	PropertyType *string          `json:"property_type,omitempty"`
	RadiusM      *int             `json:"radius_m,omitempty"`
	Rooms        *int             `json:"rooms,omitempty"`
	Price        *decimal.Decimal `json:"price,omitempty"`
	Floor        *int             `json:"floor,omitempty"`
	FloorsTotal  *int             `json:"floors_total,omitempty"`
	YearBuilt    *int             `json:"year_built,omitempty"`
	WallMaterial *string          `json:"wall_material,omitempty"`
	Condition    *string          `json:"condition,omitempty"`
}

// searchFilters — тело фильтров. ВАЖНО: набор и порядок полей должны
// совпадать с search.Filters (analytics_filters.go делает прямое
// преобразование search.Filters(body.Filters)); см. compile-тест
// TestSearchFiltersMirrorSearchFilters.
type searchFilters struct {
	PropertyType *string    `json:"property_type,omitempty"`
	DealType     *string    `json:"deal_type,omitempty"`
	RegionCode   *string    `json:"region_code,omitempty"`
	City         *string    `json:"city,omitempty"`
	District     *string    `json:"district,omitempty"`
	Address      *string    `json:"address,omitempty"`
	Street       *string    `json:"street,omitempty"`
	Metro        *string    `json:"metro,omitempty"`
	SourceCode   *string    `json:"source_code,omitempty"`
	Currency     *string    `json:"currency,omitempty"`
	ObservedFrom *time.Time `json:"observed_from,omitempty"`
	ObservedTo   *time.Time `json:"observed_to,omitempty"`
	AsOf         *time.Time `json:"as_of,omitempty"`

	PublishedFrom     *time.Time `json:"published_from,omitempty"`
	PublishedTo       *time.Time `json:"published_to,omitempty"`
	FirstObservedFrom *time.Time `json:"first_observed_from,omitempty"`
	FirstObservedTo   *time.Time `json:"first_observed_to,omitempty"`
	LastObservedFrom  *time.Time `json:"last_observed_from,omitempty"`
	LastObservedTo    *time.Time `json:"last_observed_to,omitempty"`

	PriceMin          *decimal.Decimal `json:"price_min,omitempty"`
	PriceMax          *decimal.Decimal `json:"price_max,omitempty"`
	PricePerM2Min     *decimal.Decimal `json:"price_per_m2_min,omitempty"`
	PricePerM2Max     *decimal.Decimal `json:"price_per_m2_max,omitempty"`
	PriceDeviationPct *float64         `json:"price_deviation_pct,omitempty"`
	AreaMin           *decimal.Decimal `json:"area_min,omitempty"`
	AreaMax           *decimal.Decimal `json:"area_max,omitempty"`
	AreaLivingMin     *decimal.Decimal `json:"area_living_min,omitempty"`
	AreaLivingMax     *decimal.Decimal `json:"area_living_max,omitempty"`
	AreaKitchenMin    *decimal.Decimal `json:"area_kitchen_min,omitempty"`
	AreaKitchenMax    *decimal.Decimal `json:"area_kitchen_max,omitempty"`
	RoomsMin          *int             `json:"rooms_min,omitempty"`
	RoomsMax          *int             `json:"rooms_max,omitempty"`
	FloorMin          *int             `json:"floor_min,omitempty"`
	FloorMax          *int             `json:"floor_max,omitempty"`
	FloorsTotalMin    *int             `json:"floors_total_min,omitempty"`
	FloorsTotalMax    *int             `json:"floors_total_max,omitempty"`
	WallMaterial      *string          `json:"wall_material,omitempty"`
	HouseType         *string          `json:"house_type,omitempty"`
	MarketSegment     *string          `json:"market_segment,omitempty"`
	HasPriceChange    *bool            `json:"has_price_change,omitempty"`
	HasPriceCut       *bool            `json:"has_price_cut,omitempty"`
	Lat               *float64         `json:"lat,omitempty"`
	Lon               *float64         `json:"lon,omitempty"`
	RadiusM           *int             `json:"radius_m,omitempty"`
	LatMin            *float64         `json:"lat_min,omitempty"`
	LatMax            *float64         `json:"lat_max,omitempty"`
	LonMin            *float64         `json:"lon_min,omitempty"`
	LonMax            *float64         `json:"lon_max,omitempty"`
	OnlyActive        *bool            `json:"only_active,omitempty"`
	HasCoords         *bool            `json:"has_coords,omitempty"`
	AreaValid         *bool            `json:"area_valid,omitempty"`
	QualityMin        *int             `json:"quality_min,omitempty"`
	HasAnomalies      *bool            `json:"has_anomalies,omitempty"`
	MinScore          *float64         `json:"min_score,omitempty"`
}

func (a *API) handleSearch(w http.ResponseWriter, r *http.Request) {
	var body searchRequest
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()

	req := search.Request{
		Domain:      body.Domain,
		Scope:       body.Scope,
		Sort:        body.Sort,
		Limit:       body.Limit,
		Cursor:      body.Cursor,
		AllowFuture: body.AllowFuture,
		Count:       body.Count || countRequested(r),
		Weights:     body.Weights,
		Filters:     search.Filters(body.Filters),
	}
	if body.Subject != nil {
		req.Subject = toSearchSubject(body.Subject)
	}
	res, err := a.Search.Search(ctx, p.TenantID, nil, req)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	items := make([]observationDTO, 0, len(res.Items))
	for i := range res.Items {
		items = append(items, obsDTO(&res.Items[i].Observation, &res.Items[i]))
	}
	watermark := res.WatermarkAt
	if watermark.IsZero() {
		watermark = res.SnapshotAt
	}
	limit := body.Limit
	if limit <= 0 {
		limit = 50
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"items":                items,
		"next_cursor":          nullIfEmpty(res.NextCursor),
		"watermark_at":         jsonTime(watermark),
		"snapshot_at":          jsonTime(res.SnapshotAt),
		"algorithm_version":    res.AlgorithmVer,
		"truncated":            res.Truncated,
		"candidates":           res.Candidates,
		"limit":                limit,
		"total":                res.Total,
		"total_is_lower_bound": res.TotalIsLowerBound,
		"path":                 res.Path,
		"slow":                 res.Slow,
	})
}

// countRequested — count=true в теле либо ?count=1|true в query.
func countRequested(r *http.Request) bool {
	switch strings.ToLower(queryParam(r, "count")) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// toSearchSubject переносит subject без потерь.
func toSearchSubject(in *searchSubject) *search.SubjectInput {
	if in == nil {
		return nil
	}
	return &search.SubjectInput{
		Lat: in.Lat, Lon: in.Lon, AreaM2: in.AreaM2, PropertyType: in.PropertyType,
		RadiusM: in.RadiusM, Rooms: in.Rooms, Price: in.Price, Floor: in.Floor,
		FloorsTotal: in.FloorsTotal, YearBuilt: in.YearBuilt,
		WallMaterial: in.WallMaterial, Condition: in.Condition,
	}
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// analyticsRequest — тело запроса аналитики.
type analyticsRequest struct {
	Domain         string        `json:"domain"`
	Scope          string        `json:"scope,omitempty"`
	Filters        searchFilters `json:"filters,omitempty"`
	Metrics        []string      `json:"metrics,omitempty"`
	QuantileMethod string        `json:"quantile_method,omitempty"`
}

func (a *API) handleAnalytics(w http.ResponseWriter, r *http.Request) {
	var body analyticsRequest
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()

	// Нормализация фильтров и проверка allowlist переиспользуются поиском.
	searchReq := search.Request{
		Domain:  body.Domain,
		Scope:   body.Scope,
		Sort:    []string{"observed_at_desc"},
		Limit:   1,
		Filters: search.Filters(body.Filters),
	}
	domainReq, scopeKeys, err := a.Search.BuildAnalyticsRequest(ctx, p.TenantID, searchReq)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	domainReq.QuantileMethod = body.QuantileMethod
	start := time.Now()
	res, err := a.CH.Analytics(ctx, domainReq)
	if err != nil {
		metrics.Errors.WithLabelValues("analytics").Inc()
		writeErr(w, r, err)
		return
	}
	metrics.QueryDuration.WithLabelValues("analytics").Observe(time.Since(start).Seconds())
	watermark, err := a.PG.MaxWatermark(ctx, scopeKeys)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	if watermark.IsZero() {
		watermark = res.SnapshotAt
	}
	out := map[string]any{
		"count":               res.Count,
		"unique_listings":     res.UniqueListings,
		"median_price":        decPtr(res.MedianPrice),
		"median_price_per_m2": decPtr(res.MedianPPM),
		"p25":                 decPtr(res.P25),
		"p75":                 decPtr(res.P75),
		"currency":            nullIfEmpty(res.Currency),
		"currencies":          res.Currencies,
		"quantile_method":     res.QuantileMethod,
		"method":              res.Method,
		"watermark_at":        jsonTime(watermark),
		"snapshot_at":         jsonTime(res.SnapshotAt),
		"empty":               res.Empty,
		"period":              res.Period,
	}
	httpx.JSON(w, http.StatusOK, out)
}

func (a *API) handleGetObservation(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || len(id) > 128 {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_id", "observation id is required"))
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	scopes, err := a.Search.VisibleScopes(ctx, p.TenantID)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	o, err := a.CH.GetObservation(ctx, scopes, id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, obsDTO(&o, nil))
}

func (a *API) handleListingHistory(w http.ResponseWriter, r *http.Request) {
	listingID := strings.TrimSpace(r.PathValue("id"))
	if listingID == "" || len(listingID) > 128 {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_id", "listing id is required"))
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	scopes, err := a.Search.VisibleScopes(ctx, p.TenantID)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	limit := parseLimit(r, 100, 500)
	items, err := a.CH.HistoryForListing(ctx, scopes, listingID, limit)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := make([]observationDTO, 0, len(items))
	for i := range items {
		out = append(out, obsDTO(&items[i], nil))
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": out, "limit": limit})
}
