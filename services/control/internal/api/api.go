// Package api вЂ” HTTP-СЃР»РѕР№ РІРЅСѓС‚СЂРµРЅРЅРµРіРѕ API Control Service (/internal/v1).
//
// Р’СЃРµ РјР°СЂС€СЂСѓС‚С‹ С‚СЂРµР±СѓСЋС‚ СЃР»СѓР¶РµР±РЅС‹Р№ С‚РѕРєРµРЅ (authz.InternalAuth). РљРѕРЅС‚РµРєСЃС‚
// РёСЃРїРѕР»РЅРёС‚РµР»СЏ (X-Actor-Id, X-Roles, X-Permissions) РїРµСЂРµРґР°С‘С‚ core; РёР· РёРЅС‚РµСЂРЅРµС‚Р°
// СЌС‚Рё Р·Р°РіРѕР»РѕРІРєРё РЅРµ РїСЂРёРЅРёРјР°СЋС‚СЃСЏ, РїРѕС‚РѕРјСѓ С‡С‚Рѕ СЃРµСЂРІРёСЃ РЅРµ РїСѓР±Р»РёРєСѓРµС‚СЃСЏ РЅР°СЂСѓР¶Сѓ.
package api

import (
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/control/internal/service"
)

// API вЂ” РЅР°Р±РѕСЂ РѕР±СЂР°Р±РѕС‚С‡РёРєРѕРІ.
type API struct {
	svc *service.Service
	log *slog.Logger
}

// New СЃРѕР±РёСЂР°РµС‚ РјР°СЂС€СЂСѓС‚РёР·Р°С‚РѕСЂ. internalToken вЂ” РѕР±СЏР·Р°С‚РµР»СЊРЅС‹Р№ СЃР»СѓР¶РµР±РЅС‹Р№ С‚РѕРєРµРЅ.
func New(svc *service.Service, log *slog.Logger, internalToken string) http.Handler {
	a := &API{svc: svc, log: log}

	inner := http.NewServeMux()
	for _, rt := range a.routes() {
		inner.HandleFunc(rt.method+" "+rt.path, rt.handler)
	}
	root := http.NewServeMux()
	root.Handle("/internal/v1/", authz.InternalAuth(internalToken)(problemFallback{next: inner}))
	root.HandleFunc("/", a.notFound)
	return root
}

// callerFrom СЃРѕР±РёСЂР°РµС‚ РєРѕРЅС‚РµРєСЃС‚ РёСЃРїРѕР»РЅРёС‚РµР»СЏ РґР»СЏ СЃРµСЂРІРёСЃР° Рё Р°СѓРґРёС‚Р°.
func callerFrom(r *http.Request) (service.Caller, []string, []string) {
	p, _ := authz.PrincipalFrom(r.Context())
	c := service.Caller{
		CorrelationID: strings.TrimSpace(r.Header.Get("X-Correlation-Id")),
		IP:            clientIP(r),
	}
	if p.ActorID != uuid.Nil {
		c.ActorID = p.ActorID.String()
	}
	return c, p.Roles, p.Permissions
}

// clientIP Р±РµСЂС‘С‚ Р°РґСЂРµСЃ РёР· X-Forwarded-For (core вЂ” РІРЅСѓС‚СЂРµРЅРЅРёР№ РґРѕРІРµСЂРµРЅРЅС‹Р№
// РІС‹Р·С‹РІР°СЋС‰РёР№) Р»РёР±Рѕ РёР· СЃРѕРµРґРёРЅРµРЅРёСЏ.
func clientIP(r *http.Request) string {
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		first := strings.TrimSpace(strings.Split(fwd, ",")[0])
		if ip := net.ParseIP(first); ip != nil {
			return ip.String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return ""
}

// requirePermission РїСЂРѕРІРµСЂСЏРµС‚ СЂР°Р·СЂРµС€РµРЅРёРµ РёР· РєРѕРЅС‚РµРєСЃС‚Р°, РїРµСЂРµРґР°РЅРЅРѕРіРѕ core.
// Defense-in-depth: core СѓР¶Рµ РІС‹Р·РІР°Р» authorize, РЅРѕ Р°РґРјРёРЅРёСЃС‚СЂР°С‚РёРІРЅС‹Рµ РјР°СЂС€СЂСѓС‚С‹
// control РЅРµ РґРѕР»Р¶РЅС‹ Р·Р°РІРёСЃРµС‚СЊ С‚РѕР»СЊРєРѕ РѕС‚ РґРѕРІРµСЂРёСЏ Рє РІС‹Р·С‹РІР°СЋС‰РµРјСѓ.
func requirePermission(r *http.Request, perm string) error {
	_, roles, permissions := callerFrom(r)
	p := authz.Principal{Roles: roles, Permissions: permissions}
	if p.Has(perm) {
		return nil
	}
	// РџР»Р°С‚С„РѕСЂРјРµРЅРЅС‹Рµ РґРµР№СЃС‚РІРёСЏ РґРѕСЃС‚СѓРїРЅС‹ Р°РґРјРёРЅРёСЃС‚СЂР°С‚РѕСЂСѓ РїР»Р°С‚С„РѕСЂРјС‹ РґР°Р¶Рµ РµСЃР»Рё core
	// РЅРµ РїСЂРѕРґСѓР±Р»РёСЂРѕРІР°Р» permission РІ Р·Р°РіРѕР»РѕРІРєРµ (СЂРѕР»СЊ РІ Р·Р°РіРѕР»РѕРІРєРµ РѕР±СЏР·Р°С‚РµР»СЊРЅР°).
	if perm == "platform.admin" && p.HasRole("platform_admin") {
		return nil
	}
	return httpx.Forbidden("permission_denied", "РќРµРґРѕСЃС‚Р°С‚РѕС‡РЅРѕ РїСЂР°РІ РґР»СЏ РѕРїРµСЂР°С†РёРё: "+perm)
}

func (a *API) decode(r *http.Request, dst any) error {
	return httpx.Decode(r, a.svc.MaxBodyBytes(), dst)
}

// requireTenantScope РЅРµ РґР°С‘С‚ core РїРѕРґСЃС‚Р°РІРёС‚СЊ С‡СѓР¶РѕР№ tenant РІ РјР°СЂС€СЂСѓС‚ РѕСЂРіР°РЅРёР·Р°С†РёРё:
// РµСЃР»Рё core РїРµСЂРµРґР°Р» Р°РєС‚РёРІРЅС‹Р№ tenant (X-Tenant-Id), РѕРЅ РґРѕР»Р¶РµРЅ СЃРѕРІРїР°РґР°С‚СЊ СЃ
// tenant РІ РїСѓС‚Рё/Р·Р°РїСЂРѕСЃРµ. РђРґРјРёРЅРёСЃС‚СЂР°С‚РѕСЂ РїР»Р°С‚С„РѕСЂРјС‹ РѕСЃРІРѕР±РѕР¶РґС‘РЅ РѕС‚ РїСЂРѕРІРµСЂРєРё.
func requireTenantScope(r *http.Request, tenantID string) error {
	p, _ := authz.PrincipalFrom(r.Context())
	if p.Has("platform.admin") || p.HasRole("platform_admin") {
		return nil
	}
	if p.TenantID != uuid.Nil && p.TenantID.String() != tenantID {
		return httpx.Forbidden("tenant_mismatch", "Р—Р°РїСЂРѕСЃ РѕС‚РЅРѕСЃРёС‚СЃСЏ Рє РґСЂСѓРіРѕР№ РѕСЂРіР°РЅРёР·Р°С†РёРё")
	}
	return nil
}

func (a *API) writeServiceError(w http.ResponseWriter, r *http.Request, err error) {
	if apiErr, ok := err.(*httpx.Error); ok && apiErr.Code == "rate_limited" {
		w.Header().Set("Retry-After", "60")
	}
	httpx.WriteError(w, r, err)
}

func (a *API) notFound(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, httpx.NotFound("route_not_found", "РњР°СЂС€СЂСѓС‚ РЅРµ РЅР°Р№РґРµРЅ"))
}

func pathTenant(r *http.Request) string { return r.PathValue("id") }

// tenantFromQuery Р±РµСЂС‘С‚ tenant_id РёР· query, РёРЅР°С‡Рµ РёР· РґРѕРІРµСЂРµРЅРЅРѕРіРѕ X-Tenant-Id.
func tenantFromQuery(r *http.Request) string {
	if id := strings.TrimSpace(r.URL.Query().Get("tenant_id")); id != "" {
		return id
	}
	if p, ok := authz.PrincipalFrom(r.Context()); ok && p.TenantID != uuid.Nil {
		return p.TenantID.String()
	}
	return ""
}

func userFromQuery(r *http.Request) string {
	return strings.TrimSpace(r.URL.Query().Get("user_id"))
}

// problemFallback РїСЂРµРІСЂР°С‰Р°РµС‚ С‚РµРєСЃС‚РѕРІС‹Рµ 404/405 СЃС‚Р°РЅРґР°СЂС‚РЅРѕРіРѕ ServeMux РІ
// RFC 9457 Problem Details, РЅРµ С‚СЂРѕРіР°СЏ JSON-РѕС‚РІРµС‚С‹ РѕР±СЂР°Р±РѕС‚С‡РёРєРѕРІ.
type problemFallback struct{ next http.Handler }

func (p problemFallback) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := &bufferedResponse{header: http.Header{}, status: http.StatusOK}
	p.next.ServeHTTP(rec, r)
	ct := rec.header.Get("Content-Type")
	if (rec.status == http.StatusNotFound || rec.status == http.StatusMethodNotAllowed) &&
		strings.HasPrefix(ct, "text/plain") {
		code := "not_found"
		if rec.status == http.StatusMethodNotAllowed {
			code = "method_not_allowed"
			if allow := rec.header.Get("Allow"); allow != "" {
				w.Header().Set("Allow", allow)
			}
		}
		httpx.WriteError(w, r, httpx.New(rec.status, code, http.StatusText(rec.status)))
		return
	}
	for k, v := range rec.header {
		w.Header()[k] = v
	}
	w.WriteHeader(rec.status)
	_, _ = w.Write(rec.body)
}

// bufferedResponse РЅР°РєР°РїР»РёРІР°РµС‚ РЅРµР±РѕР»СЊС€РѕР№ JSON/С‚РµРєСЃС‚ РѕС‚РІРµС‚Р°.
type bufferedResponse struct {
	header http.Header
	status int
	body   []byte
}

func (b *bufferedResponse) Header() http.Header { return b.header }

func (b *bufferedResponse) WriteHeader(status int) {
	b.status = status
}

func (b *bufferedResponse) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	b.body = append(b.body, p...)
	return len(p), nil
}

func (b *bufferedResponse) Flush() {}

// routeSpec — маршрут и обработчик. Таблица нужна контрактному тесту, чтобы
// дрейф между кодом и contracts/openapi/internal/control.v1.yaml ловился в обе
// стороны.
type routeSpec struct {
	method  string
	path    string
	handler http.HandlerFunc
}

func (a *API) routes() []routeSpec {
	return []routeSpec{
		{"POST", "/internal/v1/sessions", a.createSession},
		{"POST", "/internal/v1/sessions/default-tenant", a.defaultTenant},
		{"POST", "/internal/v1/sessions/validate", a.validateSession},
		{"POST", "/internal/v1/sessions/revoke", a.revokeSession},
		{"POST", "/internal/v1/sessions/active-tenant", a.switchTenant},
		{"POST", "/internal/v1/authorize", a.authorize},
		{"POST", "/internal/v1/quota/reservations", a.reserveQuota},
		{"POST", "/internal/v1/quota/commit", a.commitQuota},
		{"POST", "/internal/v1/quota/release", a.releaseQuota},
		{"GET", "/internal/v1/tenants", a.listTenants},
		{"POST", "/internal/v1/tenants", a.createTenant},
		{"GET", "/internal/v1/tenants/{id}", a.getTenant},
		{"GET", "/internal/v1/tenants/{id}/members", a.listMembers},
		{"POST", "/internal/v1/tenants/{id}/members", a.inviteMember},
		{"PATCH", "/internal/v1/tenants/{id}/members/{user_id}", a.updateMember},
		{"GET", "/internal/v1/tenants/{id}/licenses", a.listLicenses},
		{"POST", "/internal/v1/tenants/{id}/licenses", a.assignLicense},
		{"DELETE", "/internal/v1/tenants/{id}/licenses/{license_id}", a.revokeLicense},
		{"GET", "/internal/v1/tenants/{id}/subscription", a.getSubscription},
		{"PATCH", "/internal/v1/tenants/{id}/subscription", a.updateSubscription},
		{"GET", "/internal/v1/tenants/{id}/usage", a.getUsage},
		{"GET", "/internal/v1/entitlements", a.entitlements},
		{"GET", "/internal/v1/audit", a.listAudit},
	}
}
