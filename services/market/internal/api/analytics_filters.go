package api

import "ocenka/services/market/internal/search"

// analyticsSearchRequest переносит все фильтры запроса аналитики в search.Request
// без потерь: series/dimensions должны учитывать те же city/region/price/area/geo,
// что и /analytics, а не молча их игнорировать.
func analyticsSearchRequest(body analyticsRequest) search.Request {
	return search.Request{
		Domain:  body.Domain,
		Scope:   body.Scope,
		Sort:    []string{"observed_at_desc"},
		Limit:   1,
		Filters: search.Filters(body.Filters),
	}
}
