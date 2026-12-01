package api

import (
	"net/http"
	"strings"

	"ocenka/libs/go/httpx"
	"ocenka/services/control/internal/service"
)

type createSessionRequest struct {
	Issuer    string `json:"issuer"`
	Subject   string `json:"subject"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	TenantID  string `json:"tenant_id"`
	IP        string `json:"ip"`
	UserAgent string `json:"user_agent"`
}

// createSession — POST /internal/v1/sessions.
func (a *API) createSession(w http.ResponseWriter, r *http.Request) {
	var req createSessionRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	ip := req.IP
	if strings.TrimSpace(ip) == "" {
		ip = caller.IP
	}
	ua := req.UserAgent
	if strings.TrimSpace(ua) == "" {
		ua = r.UserAgent()
	}
	view, err := a.svc.CreateSession(ctx, service.CreateSessionInput{
		Issuer:    req.Issuer,
		Subject:   req.Subject,
		Email:     req.Email,
		Name:      req.Name,
		TenantID:  req.TenantID,
		IP:        ip,
		UserAgent: ua,
	})
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.NoStore(w)
	httpx.JSON(w, http.StatusCreated, view)
}

type validateSessionRequest struct {
	Token     string `json:"token"`
	IP        string `json:"ip"`
	UserAgent string `json:"user_agent"`
}

// validateSession — POST /internal/v1/sessions/validate.
func (a *API) validateSession(w http.ResponseWriter, r *http.Request) {
	var req validateSessionRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	ip := req.IP
	if strings.TrimSpace(ip) == "" {
		ip = caller.IP
	}
	res, err := a.svc.ValidateSession(ctx, service.ValidateSessionInput{
		Token:     req.Token,
		IP:        ip,
		UserAgent: req.UserAgent,
	})
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.NoStore(w)
	httpx.JSON(w, http.StatusOK, res)
}

type revokeSessionRequest struct {
	Token      string `json:"token"`
	SessionID  string `json:"session_id"`
	UserID     string `json:"user_id"`
	TenantID   string `json:"tenant_id"`
	Reason     string `json:"reason"`
	AllTenants bool   `json:"all_tenants"`
}

// revokeSession — POST /internal/v1/sessions/revoke.
func (a *API) revokeSession(w http.ResponseWriter, r *http.Request) {
	var req revokeSessionRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	n, err := a.svc.RevokeSession(ctx, service.RevokeSessionInput{
		Token:      req.Token,
		SessionID:  req.SessionID,
		UserID:     req.UserID,
		TenantID:   req.TenantID,
		Reason:     req.Reason,
		AllTenants: req.AllTenants,
	})
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"revoked": n})
}

type switchTenantRequest struct {
	Token    string `json:"token"`
	TenantID string `json:"tenant_id"`
	IP       string `json:"ip"`
}

// switchTenant — POST /internal/v1/sessions/active-tenant.
// Сессия ротируется: core обязан заменить cookie новым токеном из ответа.
func (a *API) switchTenant(w http.ResponseWriter, r *http.Request) {
	var req switchTenantRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	ip := req.IP
	if strings.TrimSpace(ip) == "" {
		ip = caller.IP
	}
	view, err := a.svc.SwitchTenant(ctx, service.SwitchTenantInput{
		Token:    req.Token,
		TenantID: req.TenantID,
		IP:       ip,
	})
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.NoStore(w)
	httpx.JSON(w, http.StatusOK, view)
}

type authorizeRequest struct {
	ActorID        string `json:"actor_id"`
	TenantID       string `json:"tenant_id"`
	Permission     string `json:"permission"`
	ProjectOwnerID string `json:"project_owner_id"`
	Action         string `json:"action"`
	CorrelationID  string `json:"correlation_id"`
}

// authorize — POST /internal/v1/authorize.
func (a *API) authorize(w http.ResponseWriter, r *http.Request) {
	var req authorizeRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	res, err := a.svc.Authorize(ctx, service.AuthorizeInput{
		ActorID:        req.ActorID,
		TenantID:       req.TenantID,
		Permission:     req.Permission,
		ProjectOwnerID: req.ProjectOwnerID,
		Action:         req.Action,
		CorrelationID:  req.CorrelationID,
	})
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, res)
}

type defaultTenantRequest struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	Email   string `json:"email"`
	Name    string `json:"name"`
}

// defaultTenant — POST /internal/v1/sessions/default-tenant.
// Возвращает организацию по умолчанию для подтверждённого OIDC-контекста,
// чтобы core мог создать сессию без явного выбора организации.
func (a *API) defaultTenant(w http.ResponseWriter, r *http.Request) {
	var req defaultTenantRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	tenantID, err := a.svc.DefaultTenant(ctx, req.Issuer, req.Subject, req.Email, req.Name)
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.NoStore(w)
	httpx.JSON(w, http.StatusOK, map[string]any{"tenant_id": tenantID})
}
