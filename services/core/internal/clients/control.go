package clients

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/google/uuid"

	"ocenka/libs/go/httpx"
	"ocenka/libs/go/oidcx"
)

// User — пользователь платформы.
type User struct {
	ID          uuid.UUID `json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
}

// Tenant — организация (краткое представление из control).
type Tenant struct {
	ID        uuid.UUID `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt string    `json:"created_at"`
	PlanCode  string    `json:"plan_code"`
	Seats     int       `json:"seats"`
}

// Membership — членство пользователя в организации.
type Membership struct {
	MembershipID  uuid.UUID `json:"membership_id"`
	TenantID      uuid.UUID `json:"tenant_id"`
	TenantSlug    string    `json:"tenant_slug"`
	TenantName    string    `json:"tenant_name"`
	TenantStatus  string    `json:"tenant_status"`
	Status        string    `json:"status"`
	Roles         []string  `json:"roles"`
	LicenseStatus string    `json:"license_status"`
	CreatedAt     string    `json:"created_at"`
}

// Session — проверенная серверная сессия (SessionValidation control).
type Session struct {
	Valid         bool         `json:"valid"`
	Reason        string       `json:"reason"`
	SessionID     uuid.UUID    `json:"session_id"`
	ActorID       uuid.UUID    `json:"actor_id"`
	UserID        uuid.UUID    `json:"user_id"`
	TenantID      *uuid.UUID   `json:"tenant_id"`
	User          *User        `json:"user,omitempty"`
	Email         string       `json:"email"`
	DisplayName   string       `json:"display_name"`
	Roles         []string     `json:"roles"`
	Permissions   []string     `json:"permissions"`
	LicenseStatus string       `json:"license_status"`
	Tenant        *Tenant      `json:"tenant"`
	Memberships   []Membership `json:"memberships"`
	ExpiresAt     string       `json:"expires_at"`
	LastSeenAt    string       `json:"last_seen_at"`
	Token         string       `json:"token,omitempty"`
}

// DisplayUser ���������� ������������ ������ � ������ ���� (validate �����
// ���� �� ������� ������, �������� ������ � ��������� ������ user).
func (s *Session) DisplayUser() User {
	if s.User != nil {
		return *s.User
	}
	id := s.ActorID
	if id == uuid.Nil {
		id = s.UserID
	}
	return User{ID: id, Email: s.Email, DisplayName: s.DisplayName}
}

// SessionCreateRequest — запрос создания сессии после OIDC-логина.
// tenant_id обязателен по контракту control: сессия всегда создаётся в
// конкретной организации (пользователь выбирает её до входа).
type SessionCreateRequest struct {
	Issuer    string `json:"issuer"`
	Subject   string `json:"subject"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	TenantID  string `json:"tenant_id"`
	IP        string `json:"ip,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`
}

type sessionValidateRequest struct {
	Token     string `json:"token"`
	IP        string `json:"ip,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`
}

type revokeRequest struct {
	Token     string `json:"token,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type activeTenantRequest struct {
	Token    string `json:"token"`
	TenantID string `json:"tenant_id"`
}

// AuthorizeRequest — проверка права на операцию в control.
type AuthorizeRequest struct {
	ActorID        uuid.UUID `json:"actor_id"`
	TenantID       uuid.UUID `json:"tenant_id"`
	Permission     string    `json:"permission"`
	ProjectOwnerID string    `json:"project_owner_id,omitempty"`
	Action         string    `json:"action,omitempty"`
	CorrelationID  string    `json:"correlation_id,omitempty"`
}

// AuthorizeResponse — результат проверки права.
type AuthorizeResponse struct {
	Allow      bool   `json:"allow"`
	Reason     string `json:"reason"`
	Detail     string `json:"detail"`
	Permission string `json:"permission"`
}

// ValidateSession проверяет cookie-токен в control. Control всегда отвечает
// 200; отказ выражается полем valid=false с причиной.
func (c *Client) ValidateSession(ctx context.Context, token, ip, userAgent string) (*Session, error) {
	var session Session
	err := c.PostJSON(ctx, Principal{}, "/internal/v1/sessions/validate",
		sessionValidateRequest{Token: token, IP: ip, UserAgent: userAgent}, &session)
	if err != nil {
		var he *httpx.Error
		if errors.As(err, &he) && (he.Status == http.StatusUnauthorized || he.Status == http.StatusNotFound) {
			return nil, httpx.Unauthorized("invalid_session", "Сессия недействительна или истекла")
		}
		return nil, err
	}
	if !session.Valid {
		reason := session.Reason
		if reason == "" {
			reason = "invalid_session"
		}
		return nil, httpx.Unauthorized("session_invalid",
			"Сессия недействительна: "+reason)
	}
	if session.SessionID == uuid.Nil {
		return nil, httpx.New(http.StatusBadGateway, "upstream_invalid_response",
			"control вернул сессию без идентификатора")
	}
	return &session, nil
}

// CreateSession создаёт серверную сессию после успешного OIDC-обмена.
func (c *Client) CreateSession(ctx context.Context, claims *oidcx.Claims, issuer, tenantID, ip, userAgent string) (*Session, error) {
	req := SessionCreateRequest{
		Issuer: issuer, Subject: claims.Subject, Email: claims.Email,
		Name: claims.Name, TenantID: tenantID, IP: ip, UserAgent: userAgent,
	}
	var session Session
	if err := c.PostJSON(ctx, Principal{}, "/internal/v1/sessions", req, &session); err != nil {
		return nil, err
	}
	if session.Token == "" {
		return nil, httpx.New(http.StatusBadGateway, "upstream_invalid_response",
			"control не выдал токен сессии")
	}
	return &session, nil
}

// RevokeSession отзывает сессию по токену (идемпотентно).
func (c *Client) RevokeSession(ctx context.Context, token, reason string) error {
	return c.PostJSON(ctx, Principal{}, "/internal/v1/sessions/revoke",
		revokeRequest{Token: token, Reason: reason}, nil)
}

// SetActiveTenant переключает активную организацию. Control ротирует токен:
// старое значение cookie становится недействительным.
func (c *Client) SetActiveTenant(ctx context.Context, token, tenantID string) (*Session, error) {
	var session Session
	if err := c.PostJSON(ctx, Principal{}, "/internal/v1/sessions/active-tenant",
		activeTenantRequest{Token: token, TenantID: tenantID}, &session); err != nil {
		return nil, err
	}
	if session.Token == "" {
		return nil, httpx.New(http.StatusBadGateway, "upstream_invalid_response",
			"control не вернул новый токен сессии")
	}
	return &session, nil
}

// Authorize проверяет право на конкретную операцию (лицензия, подписка,
// членство, project ownership). Вызывается на защищённые операции.
func (c *Client) Authorize(ctx context.Context, p Principal, permission string, projectOwnerID *uuid.UUID) error {
	req := AuthorizeRequest{
		ActorID:    p.ActorID,
		TenantID:   p.TenantID,
		Permission: permission,
		Action:     permission,
	}
	if projectOwnerID != nil {
		req.ProjectOwnerID = projectOwnerID.String()
	}
	var resp AuthorizeResponse
	if err := c.PostJSON(ctx, p, "/internal/v1/authorize", req, &resp); err != nil {
		return err
	}
	if !resp.Allow {
		reason := resp.Reason
		if reason == "" {
			reason = "permission_denied"
		}
		detail := resp.Detail
		if detail == "" {
			detail = "Операция запрещена политикой доступа"
		}
		return httpx.Forbidden(reason, detail)
	}
	return nil
}

// Organizations проксирует список организаций пользователя (control).
func (c *Client) Organizations(ctx context.Context, p Principal) (*http.Response, error) {
	return c.Forward(ctx, p, http.MethodGet, "/internal/v1/tenants", url.Values{}, nil, "", nil)
}

// Entitlements возвращает entitlement организации (тариф, лицензии, квоты).
func (c *Client) Entitlements(ctx context.Context, p Principal) (map[string]any, error) {
	var out map[string]any
	query := url.Values{}
	query.Set("tenant_id", p.TenantID.String())
	query.Set("user_id", p.ActorID.String())
	if err := c.GetJSON(ctx, p, "/internal/v1/entitlements", query, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ValuationCalculation загружает детальный результат расчёта из valuation.
func (c *Client) ValuationCalculation(ctx context.Context, p Principal, calculationID string) (map[string]any, error) {
	var out map[string]any
	if err := c.GetJSON(ctx, p, "/internal/v1/calculations/"+calculationID, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ValuationValidate проверяет вход расчёта по методике без создания расчёта
// и задания (POST /internal/v1/validate). 422 возвращается как *httpx.Error
// с Fields — их использует readiness.
func (c *Client) ValuationValidate(ctx context.Context, p Principal, body any) (map[string]any, error) {
	var out map[string]any
	if err := c.PostJSON(ctx, p, "/internal/v1/validate", body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DefaultTenant запрашивает у control организацию по умолчанию для
// подтверждённого OIDC-контекста (первое активное членство).
func (c *Client) DefaultTenant(ctx context.Context, claims *oidcx.Claims, issuer string) (string, error) {
	// Отдельная структура: control строго запрещает неизвестные поля,
	// поэтому tenant_id/ip/user_agent здесь не отправляются.
	req := struct {
		Issuer  string `json:"issuer"`
		Subject string `json:"subject"`
		Email   string `json:"email"`
		Name    string `json:"name"`
	}{
		Issuer: issuer, Subject: claims.Subject, Email: claims.Email, Name: claims.Name,
	}
	var resp struct {
		TenantID string `json:"tenant_id"`
	}
	if err := c.PostJSON(ctx, Principal{}, "/internal/v1/sessions/default-tenant", req, &resp); err != nil {
		return "", err
	}
	if resp.TenantID == "" {
		return "", httpx.New(http.StatusBadGateway, "upstream_invalid_response",
			"control не вернул организацию по умолчанию")
	}
	return resp.TenantID, nil
}
