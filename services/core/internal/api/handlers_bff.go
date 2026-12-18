package api

import (
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/clients"
	"ocenka/services/core/internal/domain"
	"ocenka/services/core/internal/store"
)

// ------------------------------------------------------------ DTO для /me

type meUserDTO struct {
	ID          uuid.UUID `json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
}

type organizationDTO struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"`
	Slug   string    `json:"slug,omitempty"`
	Status string    `json:"status"`
}

type membershipDTO struct {
	Organization organizationDTO `json:"organization"`
	Roles        []string        `json:"roles"`
}

type licenseDTO struct {
	Status string `json:"status"`
}

type meDTO struct {
	User               meUserDTO        `json:"user"`
	ActiveOrganization *organizationDTO `json:"active_organization"`
	Memberships        []membershipDTO  `json:"memberships"`
	Permissions        []string         `json:"permissions"`
	License            *licenseDTO      `json:"license,omitempty"`
	Profile            *domain.Profile  `json:"profile,omitempty"`
}

func orgDTO(m clients.Membership) organizationDTO {
	return organizationDTO{ID: m.TenantID, Name: m.TenantName, Slug: m.TenantSlug, Status: m.TenantStatus}
}

func tenantDTO(t clients.Tenant) organizationDTO {
	return organizationDTO{ID: t.ID, Name: t.Name, Slug: t.Slug, Status: t.Status}
}

func buildMe(session *clients.Session) meDTO {
	user := session.DisplayUser()
	out := meDTO{
		User:        meUserDTO{ID: user.ID, Email: user.Email, DisplayName: user.DisplayName},
		Memberships: []membershipDTO{},
		Permissions: session.Permissions,
	}
	if out.Permissions == nil {
		out.Permissions = []string{}
	}
	if session.Tenant != nil {
		org := tenantDTO(*session.Tenant)
		out.ActiveOrganization = &org
	}
	for _, m := range session.Memberships {
		roles := m.Roles
		if roles == nil {
			roles = []string{}
		}
		out.Memberships = append(out.Memberships, membershipDTO{Organization: orgDTO(m), Roles: roles})
	}
	if session.LicenseStatus != "" {
		out.License = &licenseDTO{Status: session.LicenseStatus}
	}
	return out
}

// handleMe отдаёт текущего пользователя, активную организацию и права.
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, _ authz.Principal, _ store.RequestMeta) {
	session := sessionFrom(r.Context())
	if session == nil {
		s.fail(w, r, httpx.Unauthorized("not_authenticated", "Требуется вход в систему"))
		return
	}
	me := buildMe(session)
	// Профиль — часть /me: UI не делает второй запрос, а формат отчёта по
	// умолчанию (REP-04) виден сразу.
	if session.TenantID != nil {
		if profile, err := s.store.GetProfile(r.Context(), *session.TenantID, session.UserID); err == nil {
			me.Profile = profile
		}
	}
	respond(w, http.StatusOK, me)
}

// handleMyOrganizations отдаёт членство пользователя.
func (s *Server) handleMyOrganizations(w http.ResponseWriter, r *http.Request, _ authz.Principal, _ store.RequestMeta) {
	session := sessionFrom(r.Context())
	if session == nil {
		s.fail(w, r, httpx.Unauthorized("not_authenticated", "Требуется вход в систему"))
		return
	}
	items := []organizationDTO{}
	for _, m := range session.Memberships {
		items = append(items, orgDTO(m))
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

// handleActiveOrganization переключает активную организацию (проверка членства).
// Control ротирует токен сессии — cookie заменяется новым значением.
func (s *Server) handleActiveOrganization(w http.ResponseWriter, r *http.Request, _ authz.Principal, _ store.RequestMeta) {
	session := sessionFrom(r.Context())
	if session == nil {
		s.fail(w, r, httpx.Unauthorized("not_authenticated", "Требуется вход в систему"))
		return
	}
	var body struct {
		TenantID string `json:"tenant_id"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	tenantID, err := uuid.Parse(body.TenantID)
	if err != nil {
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Некорректная организация",
			[]httpx.FieldError{{Field: "tenant_id", Code: "invalid_uuid", Message: "Укажите UUID организации"}}))
		return
	}
	member := false
	for _, m := range session.Memberships {
		if m.TenantID == tenantID && m.Status == "active" {
			member = true
			break
		}
	}
	if !member {
		s.fail(w, r, httpx.Forbidden("not_a_member", "Вы не являетесь участником этой организации"))
		return
	}
	token, ok := tokenFromRequest(r, s.cfg.SessionCookieName)
	if !ok {
		s.fail(w, r, httpx.Unauthorized("not_authenticated", "Сессия не найдена"))
		return
	}
	updated, err := s.control.SetActiveTenant(r.Context(), token, tenantID.String())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if updated.Token != "" {
		expires := time.Now().Add(8 * time.Hour)
		if parsed, parseErr := time.Parse(time.RFC3339, updated.ExpiresAt); parseErr == nil {
			expires = parsed
		}
		s.setSessionCookie(w, updated.Token, expires)
	}
	respond(w, http.StatusOK, buildMe(updated))
}

// tokenFromRequest возвращает значение cookie сессии.
func tokenFromRequest(r *http.Request, name string) (string, bool) {
	cookie, err := r.Cookie(name)
	if err != nil || cookie.Value == "" {
		return "", false
	}
	return cookie.Value, true
}

// ------------------------------------------------- BFF-прокси (сервисы)

// proxyOrganizations проксирует /api/v1/organizations* в control.
// Для маршрутов с {id} контекст операции — сама организация: control требует
// совпадения X-Tenant-Id с организацией запроса (иначе 403 tenant_mismatch),
// а право org.manage/platform.admin уже проверено core.
func (s *Server) proxyOrganizations(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/organizations")
	if raw := r.PathValue("id"); raw != "" {
		if tenantID, err := uuid.Parse(raw); err == nil {
			p.TenantID = tenantID
		}
	}
	s.forward(w, r, p, s.control, "/internal/v1/tenants"+rest)
}

// proxyMarket проксирует /api/v1/market* в market internal API.
func (s *Server) proxyMarket(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/market")
	s.forward(w, r, p, s.market, "/internal/v1"+rest)
}

// proxyKnowledge проксирует /api/v1/knowledge* в intelligence/valuation.
func (s *Server) proxyKnowledge(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	if strings.HasPrefix(r.URL.Path, "/api/v1/knowledge/methods/") ||
		strings.HasPrefix(r.URL.Path, "/api/v1/knowledge/ncs/") {
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/knowledge")
		s.forward(w, r, p, s.valuation, "/internal/v1"+rest)
		return
	}
	switch r.URL.Path {
	case "/api/v1/knowledge/documents":
		s.forward(w, r, p, s.intelligence, "/internal/v1/knowledge/documents")
	case "/api/v1/knowledge/rules":
		s.forward(w, r, p, s.intelligence, "/internal/v1/knowledge/rules")
	default:
		s.fail(w, r, httpx.NotFound("route_not_found", "Маршрут не найден"))
	}
}

// forward передаёт запрос внутреннему сервису, сохраняя тело и query.
func (s *Server) forward(w http.ResponseWriter, r *http.Request, p authz.Principal,
	c *clients.Client, upstreamPath string) {

	var body io.Reader
	if isMutating(r.Method) {
		body = r.Body
	}
	// Пробрасываем ключ идемпотентности: market требует его для создания
	// партии импорта, а клиент передаёт именно core.
	extra := map[string]string{}
	if v := r.Header.Get("X-Idempotency-Key"); v != "" {
		extra["X-Idempotency-Key"] = v
	}
	resp, err := c.Forward(r.Context(), p, r.Method, upstreamPath, r.URL.Query(), body,
		r.Header.Get("Content-Type"), extra)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	for key, values := range resp.Header {
		switch strings.ToLower(key) {
		case "connection", "transfer-encoding", "keep-alive", "content-length":
			continue
		}
		for _, v := range values {
			w.Header().Add(key, v)
		}
	}
	if ct := resp.Header.Get("Content-Type"); ct == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 64<<20))
}

// ------------------------------------------------------------- аудит

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	var projectID *uuid.UUID
	if raw := r.URL.Query().Get("project_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			s.fail(w, r, httpx.BadRequest("invalid_project_id", "project_id должен быть UUID"))
			return
		}
		projectID = &id
	}
	page, err := s.store.AuditPage(r.Context(), p, projectID,
		queryLimit(r, 50, 200), r.URL.Query().Get("cursor"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, page)
}

// handleNotifications отдаёт уведомления пользователя (polling).
func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	items, err := s.store.Notifications(r.Context(), p, queryLimit(r, 50, 200))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}
