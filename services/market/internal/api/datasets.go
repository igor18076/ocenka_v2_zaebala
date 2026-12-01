package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"ocenka/libs/go/httpx"
	"ocenka/services/market/internal/dataset"
	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/geo"
	"ocenka/services/market/internal/search"
)

// datasetRequest — создание ML-датасета.
type datasetRequest struct {
	Domain               string        `json:"domain"`
	Scope                string        `json:"scope,omitempty"`
	Filters              searchFilters `json:"filters,omitempty"`
	Cutoff               *time.Time    `json:"cutoff,omitempty"`
	FeatureSchemaVersion int           `json:"feature_schema_version,omitempty"`
	AllowFuture          bool          `json:"allow_future_observations,omitempty"`
}

func (a *API) handleCreateDataset(w http.ResponseWriter, r *http.Request) {
	var body datasetRequest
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
		return
	}
	cutoff := body.Cutoff
	if cutoff != nil && cutoff.After(time.Now().Add(24*time.Hour)) {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_cutoff", "cutoff must not be in the future"))
		return
	}
	exp, err := a.Dataset.Create(ctx, dataset.Request{
		TenantID:             p.TenantID,
		ActorID:              p.ActorID,
		Domain:               domainReq.Domain,
		ScopeKeys:            scopeKeys,
		Filters:              domainReq.Filters,
		Cutoff:               cutoff,
		FeatureSchemaVersion: body.FeatureSchemaVersion,
		AllowFuture:          body.AllowFuture,
		SnapshotAt:           time.Now().UTC(),
	})
	if err != nil {
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusAccepted, datasetDTO(exp, true))
}

func datasetDTO(d domain.DatasetExport, includeSchema bool) map[string]any {
	out := map[string]any{
		"id":                     d.ID.String(),
		"domain":                 d.Domain,
		"scope_keys":             d.ScopeKeys,
		"status":                 d.Status,
		"feature_schema_version": d.FeatureSchemaVersion,
		"rows":                   d.Rows,
		"bytes":                  d.Bytes,
		"key":                    d.Key,
		"sha256":                 d.SHA256,
		"manifest_key":           d.ManifestKey,
		"manifest_sha256":        d.ManifestSHA256,
		"cutoff":                 d.Cutoff,
		"created_at":             jsonTime(d.CreatedAt),
		"finished_at":            jsonTimePtr(d.FinishedAt),
		"filters":                d.Filters,
		"error_code":             nullIfEmpty(d.ErrorCode),
		"error_detail":           nullIfEmpty(d.ErrorDetail),
		"note":                   "no model training is performed by market service; dataset is versioned Parquet + manifest",
	}
	if includeSchema {
		out["schema"] = d.SchemaJSON
	}
	return out
}

func (a *API) handleGetDataset(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	d, err := a.Dataset.Get(ctx, p.TenantID, id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, datasetDTO(d, true))
}

func (a *API) handleListDatasets(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	limit := parseLimit(r, 20, 100)
	items, err := a.Dataset.List(ctx, p.TenantID, limit)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, d := range items {
		out = append(out, datasetDTO(d, false))
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": out, "limit": limit})
}

// handleGeoReference — пространственный запрос по справочнику PostGIS
// (ST_DWithin + ST_Contains). Демонстрирует использование PostGIS реальной
// операцией, а не хранением наблюдений.
func (a *API) handleGeoReference(w http.ResponseWriter, r *http.Request) {
	latRaw := queryParam(r, "lat")
	lonRaw := queryParam(r, "lon")
	if latRaw == "" || lonRaw == "" {
		httpx.WriteError(w, r, httpx.BadRequest("coordinates_required", "lat and lon query parameters are required"))
		return
	}
	lat, err1 := strconv.ParseFloat(latRaw, 64)
	lon, err2 := strconv.ParseFloat(lonRaw, 64)
	if err1 != nil || err2 != nil {
		httpx.WriteError(w, r, httpx.BadRequest("coordinates_invalid", "lat/lon must be numbers"))
		return
	}
	if err := geo.Validate(lat, lon); err != nil {
		writeErr(w, r, err)
		return
	}
	radius := 5000.0
	if raw := queryParam(r, "radius_m"); raw != "" {
		v, perr := strconv.ParseFloat(raw, 64)
		if perr != nil || v < 0 || v > geo.MaxRadiusM {
			httpx.WriteError(w, r, httpx.BadRequest("radius_invalid", "radius_m must be between 0 and 100000"))
			return
		}
		radius = v
	}
	ctx, cancel := a.queryContext(r)
	defer cancel()
	items, err := a.PG.GeoWithin(ctx, lat, lon, radius)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"lat": lat, "lon": lon, "radius_m": radius, "items": items,
		"synthetic": true,
		"note":      "справочник территорий синтетический (is_synthetic=true), не является официальным реестром",
	})
}

// grantScopeRequest — выдача лицензированного scope арендатору.
type grantScopeRequest struct {
	ScopeKey string `json:"scope_key"`
	TenantID string `json:"tenant_id"`
}

func (a *API) handleGrantScope(w http.ResponseWriter, r *http.Request) {
	var body grantScopeRequest
	if err := decodeJSONAllowScope(w, r, 64*1024, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	sc, err := domain.ParseScopeKey(strings.TrimSpace(body.ScopeKey))
	if err != nil {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_scope", err.Error()))
		return
	}
	if sc.Kind != domain.ScopeKindLicensed {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_scope", "only licensed scopes can be granted"))
		return
	}
	tenantID, err := parseTenantID(body.TenantID)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	if err := a.PG.AddScopeGrant(ctx, tenantID, sc.Key, p.ActorID); err != nil {
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{
		"scope_key": sc.Key, "tenant_id": tenantID.String(), "granted_by": p.ActorID.String(),
	})
}
