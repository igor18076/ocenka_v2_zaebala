package api

import (
	"net/http"

	"ocenka/libs/go/httpx"
	"ocenka/services/market/internal/search"
)

// handleAnalyticsSeries — POST /internal/v1/analytics/series: ряды по месяцам и
// срез по типу объекта для графиков (legacy MKT-10).
func (a *API) handleAnalyticsSeries(w http.ResponseWriter, r *http.Request) {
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
			ObservedFrom: body.Filters.ObservedFrom,
			ObservedTo:   body.Filters.ObservedTo,
			Currency:     body.Filters.Currency,
		},
	})
	if err != nil {
		writeErr(w, r, err)
		return
	}
	result, err := a.CH.AnalyticsSeries(ctx, domainReq)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, result)
}
