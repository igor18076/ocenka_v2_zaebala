// Package api — внутренний HTTP API Market Data Service (/internal/v1/...).
//
// Внешние маршруты /api/v1/market/* проксируются Core; сервис слушает только
// внутреннюю сеть. Каждый запрос проходит InternalAuth (служебный Bearer-токен
// + проверенный контекст tenant/actor/permissions). Tenant и scope берутся
// только из проверенного контекста: подставленные в тело/query tenant_id,
// scope_key и т.п. отклоняются с 422 (scope injection).
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/market/internal/ads"
	"ocenka/services/market/internal/blob"
	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/config"
	"ocenka/services/market/internal/dataset"
	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/ingest"
	"ocenka/services/market/internal/pgstore"
	"ocenka/services/market/internal/search"
)

// Deps — зависимости API.
type Deps struct {
	Cfg     config.Config
	Log     *slog.Logger
	PG      *pgstore.Store
	CH      *chstore.Store
	S3      *blob.Store
	Ingest  *ingest.Service
	Search  *search.Service
	Dataset *dataset.Service
	ADS     *ads.Store
	ADSCfg  ads.Config
}

// API — HTTP-обработчики рынка.
type API struct {
	Deps
}

// New создаёт API.
func New(d Deps) *API { return &API{Deps: d} }

// Router собирает маршруты.
func (a *API) Router() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range a.routes() {
		mux.Handle(rt.method+" "+rt.path, rt.handler)
	}
	return mux
}

// routeSpec — маршрут и его обработчик (уже обёрнутый middleware). Таблица
// нужна, чтобы контрактный тест сверял зарегистрированные маршруты с
// contracts/openapi/internal/market.v1.yaml.
type routeSpec struct {
	method  string
	path    string
	handler http.Handler
}

func (a *API) routes() []routeSpec {
	auth := authz.InternalAuth(a.Cfg.InternalToken)
	read := func(h http.HandlerFunc) http.Handler {
		return auth(authz.RequireTenant(authz.RequirePermission("market.read")(h)))
	}
	imp := func(h http.HandlerFunc) http.Handler {
		return auth(authz.RequireTenant(authz.RequirePermission("market.import")(h)))
	}
	adsAdmin := func(h http.HandlerFunc) http.Handler {
		return auth(authz.RequireTenant(authz.RequirePermission("market.ads")(h)))
	}
	admin := func(h http.HandlerFunc) http.Handler {
		return auth(authz.RequirePermission("platform.admin")(h))
	}
	version := func(w http.ResponseWriter, r *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"service": "market", "env": a.Cfg.Env, "algorithm_version": search.AlgorithmVersion,
		})
	}
	return []routeSpec{
		{"POST", "/internal/v1/imports", imp(a.handleCreateImport)},
		{"GET", "/internal/v1/imports", read(a.handleListImports)},
		{"GET", "/internal/v1/imports/{id}", read(a.handleGetImport)},
		{"POST", "/internal/v1/imports/{id}/cancel", imp(a.handleCancelImport)},
		{"POST", "/internal/v1/imports/{id}/resume", imp(a.handleResumeImport)},
		{"GET", "/internal/v1/imports/{id}/errors", read(a.handleImportErrors)},
		{"GET", "/internal/v1/imports/{id}/manifest", read(a.handleImportManifest)},

		{"POST", "/internal/v1/search", read(a.handleSearch)},
		{"POST", "/internal/v1/search/map", read(a.handleSearchMap)},
		{"POST", "/internal/v1/analytics", read(a.handleAnalytics)},
		{"POST", "/internal/v1/analytics/export", read(a.handleAnalyticsExport)},
		{"POST", "/internal/v1/analytics/districts", read(a.handleDistrictRanges)},
		{"POST", "/internal/v1/analytics/aggregated", read(a.handleAggregatedAnalytics)},
		{"POST", "/internal/v1/analytics/series", read(a.handleAnalyticsSeries)},
		{"POST", "/internal/v1/analytics/dimensions", read(a.handleAnalyticsDimensions)},
		{"POST", "/internal/v1/analytics/v2/meta", read(a.handleAnalyticsV2Meta)},
		{"POST", "/internal/v1/analytics/v2/overview", read(a.handleAnalyticsV2Overview)},
		{"POST", "/internal/v1/analytics/v2/trends", read(a.handleAnalyticsV2Trends)},
		{"POST", "/internal/v1/analytics/v2/compare", read(a.handleAnalyticsV2Compare)},
		{"POST", "/internal/v1/analytics/v2/geo", read(a.handleAnalyticsV2Geo)},
		{"POST", "/internal/v1/analytics/v2/liquidity", read(a.handleAnalyticsV2Liquidity)},
		{"POST", "/internal/v1/analytics/v2/quality", read(a.handleAnalyticsV2Quality)},
		{"POST", "/internal/v1/analytics/v2/export", read(a.handleAnalyticsV2Export)},
		{"GET", "/internal/v1/observations/{id}", read(a.handleGetObservation)},
		{"GET", "/internal/v1/listings/{id}/history", read(a.handleListingHistory)},
		// Полная карточка объекта по локальным данным ADS (PG + точечно CH) и
		// краткий батч для таблицы поиска. id содержит двоеточия (ads:1:...),
		// Go 1.22+ ServeMux корректно матчит их в одном сегменте {id}.
		{"GET", "/internal/v1/objects/{id}", read(a.handleGetObjectCard)},
		{"POST", "/internal/v1/objects/batch", read(a.handleObjectCardBatch)},

		{"POST", "/internal/v1/datasets", imp(a.handleCreateDataset)},
		{"GET", "/internal/v1/datasets", read(a.handleListDatasets)},
		{"GET", "/internal/v1/datasets/{id}", read(a.handleGetDataset)},

		{"GET", "/internal/v1/geo/reference", read(a.handleGeoReference)},
		{"POST", "/internal/v1/scopes/grants", admin(a.handleGrantScope)},

		// ADS API импорт: управление доступно по праву market.import (как и
		// ручной импорт рынка). Вся статистика — агрегаты, без tenant-данных.
		{"GET", "/internal/v1/ads/overview", adsAdmin(a.handleAdsOverview)},
		{"POST", "/internal/v1/ads/control", adsAdmin(a.handleAdsControl)},
		{"POST", "/internal/v1/ads/jobs", adsAdmin(a.handleAdsCreateJob)},
		{"GET", "/internal/v1/version", http.HandlerFunc(version)},
	}
}

// principal возвращает проверенный контекст (middleware гарантирует наличие).
func principal(r *http.Request) authz.Principal {
	p, _ := authz.PrincipalFrom(r.Context())
	return p
}

// scopeForTenant вычисляет scope записи: системный scope доступен только при
// явной передаче scope=system и платформенном разрешении; частный scope всегда
// привязан к tenant из контекста.
func (a *API) scopeForRequest(r *http.Request, explicit string) (domain.Scope, error) {
	p := principal(r)
	switch explicit {
	case "", "tenant":
		return domain.TenantScope(p.TenantID), nil
	case "system":
		if !p.Has("platform.admin") {
			return domain.Scope{}, httpx.Forbidden("scope_not_permitted",
				"system scope requires platform.admin permission")
		}
		return domain.SystemScope(), nil
	default:
		return domain.Scope{}, httpx.BadRequest("scope_invalid", "scope must be tenant or system")
	}
}

// ---- строгое декодирование JSON с защитой от scope injection ----

var forbiddenScopeKeys = map[string]struct{}{
	"tenant_id":       {},
	"tenant_ids":      {},
	"scope_key":       {},
	"scope_keys":      {},
	"owner_tenant_id": {},
	"x_tenant_id":     {},
	"tenant":          {},
}

// scopeInjectionError — попытка подставить tenant/scope в тело или query.
func scopeInjectionError() *httpx.Error {
	return httpx.New(http.StatusUnprocessableEntity, "scope_injection_rejected",
		"tenant/scope must come from the authenticated context, not from the request")
}

func findForbiddenKey(v any) (string, bool) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if _, bad := forbiddenScopeKeys[strings.ToLower(k)]; bad {
				return k, true
			}
			if found, ok := findForbiddenKey(val); ok {
				return found, ok
			}
		}
	case []any:
		for _, item := range t {
			if found, ok := findForbiddenKey(item); ok {
				return found, ok
			}
		}
	}
	return "", false
}

// decodeJSON читает тело с лимитом, проверяет отсутствие tenant/scope-полей и
// декодирует строго (неизвестные поля — ошибка).
func decodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	for key := range r.URL.Query() {
		if _, bad := forbiddenScopeKeys[strings.ToLower(key)]; bad {
			return scopeInjectionError()
		}
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		return httpx.BadRequest("invalid_body", "cannot read request body")
	}
	if int64(len(body)) > maxBytes {
		return httpx.New(http.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
	}
	var probe any
	if err := json.Unmarshal(body, &probe); err != nil {
		return httpx.BadRequest("invalid_json", "invalid JSON body: "+err.Error())
	}
	if key, bad := findForbiddenKey(probe); bad {
		_ = key
		return scopeInjectionError()
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return httpx.BadRequest("invalid_json", "invalid request body: "+err.Error())
	}
	return nil
}

// decodeJSONAllowScope — как decodeJSON, но разрешает поле tenant_id (только
// для административного маршрута выдачи лицензированного scope, где tenant_id —
// цель ACL, а не заявленный контекст).
func decodeJSONAllowScope(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	if maxBytes <= 0 {
		maxBytes = 64 * 1024
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		return httpx.BadRequest("invalid_body", "cannot read request body")
	}
	if int64(len(body)) > maxBytes {
		return httpx.New(http.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return httpx.BadRequest("invalid_json", "invalid request body: "+err.Error())
	}
	return nil
}

// parseTenantID разбирает UUID арендатора.
func parseTenantID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return uuid.Nil, httpx.BadRequest("invalid_tenant_id", "tenant_id must be a UUID")
	}
	return id, nil
}

func queryParam(r *http.Request, name string) string {
	return strings.TrimSpace(r.URL.Query().Get(name))
}

func parseUUIDParam(r *http.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		return uuid.Nil, httpx.BadRequest("invalid_id", name+" must be a UUID")
	}
	return id, nil
}

// writeErr отображает доменные ошибки в Problem Details.
func writeErr(w http.ResponseWriter, r *http.Request, err error) {
	var apiErr *httpx.Error
	if errors.As(err, &apiErr) {
		httpx.WriteError(w, r, apiErr)
		return
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "not found"), strings.Contains(msg, pgstore.ErrNotFound.Error()):
		httpx.WriteError(w, r, httpx.NotFound("not_found", msg))
	case strings.Contains(msg, "cursor"), strings.Contains(msg, "unsupported"), strings.Contains(msg, "must be"),
		strings.Contains(msg, "required"), strings.Contains(msg, "invalid"), strings.Contains(msg, "not available"),
		strings.Contains(msg, "not permitted"), strings.Contains(msg, "does not belong"):
		httpx.WriteError(w, r, httpx.BadRequest("invalid_request", msg))
	case strings.Contains(msg, "queue is full"):
		httpx.WriteError(w, r, httpx.New(http.StatusServiceUnavailable, "queue_full", msg))
	default:
		httpx.WriteError(w, r, httpx.Internal(err))
	}
}

// jsonTime форматирует время в UTC ISO 8601.
func jsonTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func jsonTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := jsonTime(*t)
	return &s
}

func decStr(d interface{ String() string }) string { return d.String() }

func strPtr(s string) *string { return &s }

func parseLimit(r *http.Request, def, max int) int {
	raw := queryParam(r, "limit")
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

// queryContext ограничивает длительность запроса таймаутом конфигурации.
func (a *API) queryContext(r *http.Request) (context.Context, context.CancelFunc) {
	t := a.Cfg.QueryTimeout
	if t <= 0 {
		t = 30 * time.Second
	}
	return context.WithTimeout(r.Context(), t)
}

var _ = fmt.Sprintf
