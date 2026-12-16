package api

import (
	"errors"
	"net/http"

	"ocenka/libs/go/httpx"
	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/search"
)

// handleAnalyticsDimensions — POST /internal/v1/analytics/dimensions:
// распределение по качественному измерению (стены/состояние/эпоха/комнаты).
func (a *API) handleAnalyticsDimensions(w http.ResponseWriter, r *http.Request) {
	var body struct {
		analyticsRequest
		Dimension string `json:"dimension"`
	}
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
			ObservedFrom: body.Filters.ObservedFrom,
			ObservedTo:   body.Filters.ObservedTo,
			Currency:     body.Filters.Currency,
		},
	})
	if err != nil {
		writeErr(w, r, err)
		return
	}
	result, err := a.CH.DimensionAnalytics(ctx, domainReq, body.Dimension)
	if err != nil {
		if errors.Is(err, chstore.ErrAggregatesUnsupported) {
			httpx.WriteError(w, r, httpx.Unprocessable("dimension_unsupported",
				"Измерение не поддерживается: доступны walls, condition, era, rooms, price_band, area_band, district", nil))
			return
		}
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, result)
}
