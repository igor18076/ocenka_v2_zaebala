package api

import (
	"net/http"

	"ocenka/libs/go/httpx"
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
	domainReq, _, err := a.Search.BuildAnalyticsRequest(ctx, p.TenantID, analyticsSearchRequest(body))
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
