package api

import (
	"fmt"
	"net/http"

	"ocenka/libs/go/httpx"
	"ocenka/services/market/internal/search"
)

// Файл новых обработчиков расширенного поиска аналогов и карты.
// Маршрут (добавляется в api.go root-агентом):
//
//	{"POST", "/internal/v1/search/map", read(a.handleSearchMap)},
//
// Существующий POST /internal/v1/search расширен в api/search.go.

// mapBBox — прямоугольник карты. Те же четыре границы, что и у
// filters.lat_min/lat_max/lon_min/lon_max; можно передать либо там, либо здесь.
type mapBBox struct {
	MinLat *float64 `json:"min_lat"`
	MaxLat *float64 `json:"max_lat"`
	MinLon *float64 `json:"min_lon"`
	MaxLon *float64 `json:"max_lon"`
}

// searchMapRequest — тело POST /internal/v1/search/map: тот же DTO фильтров,
// что у /internal/v1/search, плюс zoom/bbox/limit. limit — максимум H3-ячеек
// в ответе (не число объявлений), по умолчанию 500, максимум 2000.
// subject/sort/cursor/count в map-запросе не принимаются (строгий decode).
type searchMapRequest struct {
	Domain  string        `json:"domain"`
	Scope   string        `json:"scope,omitempty"`
	Filters searchFilters `json:"filters,omitempty"`
	Zoom    int           `json:"zoom,omitempty"`
	BBox    *mapBBox      `json:"bbox,omitempty"`
	Limit   int           `json:"limit,omitempty"`
}

// handleSearchMap — серверная агрегация аналогов для карты: H3-ячейки с
// count и медианами, total/truncated, без выгрузки точек в браузер. Фильтры —
// те же, что у поиска (тот же allowlist/валидация/buildRequest); требуется
// географический скоуп (region_code/city/district/bbox/lat-lon), иначе 400.
func (a *API) handleSearchMap(w http.ResponseWriter, r *http.Request) {
	var body searchMapRequest
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()

	filters := body.Filters
	if body.BBox != nil {
		if filters.LatMin != nil || filters.LatMax != nil || filters.LonMin != nil || filters.LonMax != nil {
			writeErr(w, r, fmt.Errorf("bbox must be provided either in filters or at the top level, not both"))
			return
		}
		filters.LatMin, filters.LatMax = body.BBox.MinLat, body.BBox.MaxLat
		filters.LonMin, filters.LonMax = body.BBox.MinLon, body.BBox.MaxLon
	}
	req := search.Request{
		Domain:  body.Domain,
		Scope:   body.Scope,
		Filters: search.Filters(filters),
		Sort:    []string{"observed_at_desc"},
		Limit:   1,
	}
	res, err := a.Search.Map(ctx, p.TenantID, nil, req, body.Zoom, body.Limit)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	watermark := res.WatermarkAt
	if watermark.IsZero() {
		watermark = res.SnapshotAt
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"resolution":        res.Resolution,
		"cells":             res.Cells,
		"total":             res.Total,
		"total_cells":       res.TotalCells,
		"truncated":         res.Truncated,
		"limit":             res.Limit,
		"bounds":            res.Bounds,
		"path":              res.Path,
		"slow":              res.Slow,
		"algorithm_version": res.AlgorithmVer,
		"snapshot_at":       jsonTime(res.SnapshotAt),
		"watermark_at":      jsonTime(watermark),
	})
}
