package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/control/internal/service"
)

// ---------------------------------------------------------------- организации

// listTenants — GET /internal/v1/tenants (platform_admin).
func (a *API) listTenants(w http.ResponseWriter, r *http.Request) {
	includeSystem := r.URL.Query().Get("include_system") == "true"
	// platform_admin видит все организации; администратор организации — только те,
	// в которых состоит (иначе панель администрирования получала 403).
	if requirePermission(r, "platform.admin") == nil {
		list, err := a.svc.ListTenants(r.Context(), includeSystem)
		if err != nil {
			a.writeServiceError(w, r, err)
			return
		}
		httpx.JSON(w, http.StatusOK, listOf(list))
		return
	}
	if err := requirePermission(r, "org.manage"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	p, _ := authz.PrincipalFrom(r.Context())
	if p.ActorID == uuid.Nil {
		a.writeServiceError(w, r, httpx.Forbidden("actor_required", "actor is required"))
		return
	}
	list, err := a.svc.ListActorTenants(r.Context(), p.ActorID.String(), includeSystem)
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, listOf(list))
}

type createTenantRequest struct {
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	PlanCode string `json:"plan_code"`
}

// createTenant — POST /internal/v1/tenants (platform_admin).
func (a *API) createTenant(w http.ResponseWriter, r *http.Request) {
	if err := requirePermission(r, "platform.admin"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	var req createTenantRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	view, err := a.svc.CreateTenant(ctx, req.Name, req.Slug, req.PlanCode, caller.ActorID)
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, view)
}

// getTenant — GET /internal/v1/tenants/{id}.
func (a *API) getTenant(w http.ResponseWriter, r *http.Request) {
	if err := requireTenantScope(r, pathTenant(r)); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	detail, err := a.svc.GetTenant(r.Context(), pathTenant(r))
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, detail)
}

// entitlements — GET /internal/v1/entitlements?tenant_id=&user_id=.
func (a *API) entitlements(w http.ResponseWriter, r *http.Request) {
	tenantID := tenantFromQuery(r)
	if tenantID == "" {
		a.writeServiceError(w, r, httpx.BadRequest("tenant_required", "tenant_id обязателен"))
		return
	}
	if err := requireTenantScope(r, tenantID); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	ent, err := a.svc.Entitlements(r.Context(), tenantID, userFromQuery(r))
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, ent)
}

// getUsage — GET /internal/v1/tenants/{id}/usage.
func (a *API) getUsage(w http.ResponseWriter, r *http.Request) {
	if err := requirePermission(r, "org.manage"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	if err := requireTenantScope(r, pathTenant(r)); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	quotas, err := a.svc.Usage(r.Context(), pathTenant(r))
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"tenant_id": pathTenant(r), "quotas": quotas})
}

// listAudit — GET /internal/v1/audit?tenant_id=&limit=&before_id=.
func (a *API) listAudit(w http.ResponseWriter, r *http.Request) {
	if err := requirePermission(r, "audit.read"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	tenantID := tenantFromQuery(r)
	if tenantID == "" {
		a.writeServiceError(w, r, httpx.BadRequest("tenant_required", "tenant_id обязателен"))
		return
	}
	if err := requireTenantScope(r, tenantID); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	limit := httpx.ParseLimit(r.URL.Query().Get("limit"), 50, 200)
	beforeID, _ := strconv.ParseInt(r.URL.Query().Get("before_id"), 10, 64)
	events, err := a.svc.ListAudit(r.Context(), tenantID, limit, beforeID)
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, listOf(events))
}

// ---------------------------------------------------------------- членство

// listMembers — GET /internal/v1/tenants/{id}/members.
func (a *API) listMembers(w http.ResponseWriter, r *http.Request) {
	if err := requirePermission(r, "org.manage"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	if err := requireTenantScope(r, pathTenant(r)); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	members, err := a.svc.ListMembers(r.Context(), pathTenant(r))
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, listOf(members))
}

type inviteMemberRequest struct {
	Email       string   `json:"email"`
	DisplayName string   `json:"display_name"`
	Roles       []string `json:"roles"`
}

// inviteMember — POST /internal/v1/tenants/{id}/members.
func (a *API) inviteMember(w http.ResponseWriter, r *http.Request) {
	if err := requirePermission(r, "org.manage"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	var req inviteMemberRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	if err := requireTenantScope(r, pathTenant(r)); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, roles, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	view, created, err := a.svc.InviteMember(ctx, service.InviteMemberInput{
		TenantID:    pathTenant(r),
		Email:       req.Email,
		DisplayName: req.DisplayName,
		Roles:       req.Roles,
		ActorID:     caller.ActorID,
		CallerRoles: roles,
	})
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	httpx.JSON(w, status, view)
}

type updateMemberRequest struct {
	Roles  *[]string `json:"roles"`
	Status string    `json:"status"`
}

// updateMember — PATCH /internal/v1/tenants/{id}/members/{user_id}.
func (a *API) updateMember(w http.ResponseWriter, r *http.Request) {
	if err := requirePermission(r, "org.manage"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	var req updateMemberRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	if err := requireTenantScope(r, pathTenant(r)); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, roles, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	var roleList []string
	if req.Roles != nil {
		roleList = *req.Roles
	}
	view, err := a.svc.UpdateMember(ctx, service.UpdateMemberInput{
		TenantID:    pathTenant(r),
		UserID:      r.PathValue("user_id"),
		Roles:       roleList,
		Status:      req.Status,
		ActorID:     caller.ActorID,
		CallerRoles: roles,
	})
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, view)
}

// ---------------------------------------------------------------- лицензии

// listLicenses — GET /internal/v1/tenants/{id}/licenses.
func (a *API) listLicenses(w http.ResponseWriter, r *http.Request) {
	if err := requirePermission(r, "org.manage"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	if err := requireTenantScope(r, pathTenant(r)); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	licenses, err := a.svc.ListLicenses(r.Context(), pathTenant(r))
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, listOf(licenses))
}

type assignLicenseRequest struct {
	UserID string `json:"user_id"`
}

// assignLicense — POST /internal/v1/tenants/{id}/licenses.
func (a *API) assignLicense(w http.ResponseWriter, r *http.Request) {
	if err := requirePermission(r, "license.manage"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	var req assignLicenseRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	if err := requireTenantScope(r, pathTenant(r)); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	view, err := a.svc.AssignLicense(ctx, service.AssignLicenseInput{
		TenantID: pathTenant(r),
		UserID:   req.UserID,
		ActorID:  caller.ActorID,
	})
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, view)
}

// revokeLicense — DELETE /internal/v1/tenants/{id}/licenses/{license_id}.
func (a *API) revokeLicense(w http.ResponseWriter, r *http.Request) {
	if err := requirePermission(r, "license.manage"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	if err := requireTenantScope(r, pathTenant(r)); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	if err := a.svc.RevokeLicense(ctx, service.RevokeLicenseInput{
		TenantID:  pathTenant(r),
		LicenseID: r.PathValue("license_id"),
		ActorID:   caller.ActorID,
	}); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------- подписка

// getSubscription — GET /internal/v1/tenants/{id}/subscription.
func (a *API) getSubscription(w http.ResponseWriter, r *http.Request) {
	if err := requirePermission(r, "org.manage"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	if err := requireTenantScope(r, pathTenant(r)); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	sub, err := a.svc.GetSubscription(r.Context(), pathTenant(r))
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, sub)
}

type updateSubscriptionRequest struct {
	PlanCode  *string `json:"plan_code"`
	Status    *string `json:"status"`
	PeriodEnd *string `json:"period_end"`
}

// updateSubscription — PATCH /internal/v1/tenants/{id}/subscription (platform_admin).
func (a *API) updateSubscription(w http.ResponseWriter, r *http.Request) {
	if err := requirePermission(r, "platform.admin"); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	var req updateSubscriptionRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	patch := service.SubscriptionPatch{
		TenantID: pathTenant(r),
		PlanCode: req.PlanCode,
		Status:   req.Status,
	}
	if req.PeriodEnd != nil {
		raw := strings.TrimSpace(*req.PeriodEnd)
		ts, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			a.writeServiceError(w, r, httpx.NewWithFields(http.StatusUnprocessableEntity,
				"validation_error", "Некорректный period_end",
				[]httpx.FieldError{{Field: "period_end", Code: "invalid", Message: "Ожидается RFC 3339"}}))
			return
		}
		patch.PeriodEnd = &ts
	}
	if err := requireTenantScope(r, pathTenant(r)); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	patch.ActorID = caller.ActorID
	ctx := service.WithCaller(r.Context(), caller)
	sub, err := a.svc.UpdateSubscription(ctx, patch)
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, sub)
}

// listOf — обёртка списка для ответа {"items": [...]}.
func listOf[T any](items []T) map[string]any {
	if items == nil {
		items = []T{}
	}
	return map[string]any{"items": items}
}
