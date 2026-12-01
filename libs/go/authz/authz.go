// Package authz — проверка межсервисного доверия и контекст исполнителя.
//
// Модель: внешний трафик приходит только в core (через Caddy). Core проверяет
// пользовательскую сессию, вычисляет tenant/actor/permissions и вызывает
// внутренние сервисы по внутренней сети, передавая подписанный служебный токен
// и контекст. Внутренние сервисы не публикуются наружу.
package authz

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"ocenka/libs/go/httpx"
	"ocenka/libs/go/obs"
)

type ctxKey int

const principalKey ctxKey = iota

// Principal — проверенный контекст исполнителя.
type Principal struct {
	ActorID     uuid.UUID
	TenantID    uuid.UUID
	Roles       []string
	Permissions []string
	RequestID   string
	Service     string
}

// Has проверяет наличие разрешения.
func (p Principal) Has(perm string) bool {
	for _, x := range p.Permissions {
		if x == perm || x == "*" {
			return true
		}
	}
	return false
}

// HasRole проверяет роль.
func (p Principal) HasRole(role string) bool {
	for _, r := range p.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// WithPrincipal кладёт контекст в request context.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey, p)
}

// PrincipalFrom достаёт контекст.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey).(Principal)
	return p, ok
}

// InternalAuth проверяет служебный токен и разбирает контекст из заголовков.
// Вызывается только на внутренних маршрутах (/internal/v1/...).
func InternalAuth(token string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			auth := r.Header.Get("Authorization")
			if !strings.HasPrefix(auth, "Bearer ") {
				httpx.WriteError(w, r, httpx.Unauthorized("missing_service_token", "service token required"))
				return
			}
			got := strings.TrimPrefix(auth, "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				httpx.WriteError(w, r, httpx.Unauthorized("invalid_service_token", "invalid service token"))
				return
			}

			p := Principal{
				RequestID: obs.RequestIDFrom(r.Context()),
				Service:   r.Header.Get("X-Caller-Service"),
				Roles:     splitCSV(r.Header.Get("X-Roles")),
			}
			p.Permissions = splitCSV(r.Header.Get("X-Permissions"))
			if raw := r.Header.Get("X-Actor-Id"); raw != "" {
				id, err := uuid.Parse(raw)
				if err != nil {
					httpx.WriteError(w, r, httpx.BadRequest("invalid_actor_id", "X-Actor-Id is not a UUID"))
					return
				}
				p.ActorID = id
			}
			if raw := r.Header.Get("X-Tenant-Id"); raw != "" {
				id, err := uuid.Parse(raw)
				if err != nil {
					httpx.WriteError(w, r, httpx.BadRequest("invalid_tenant_id", "X-Tenant-Id is not a UUID"))
					return
				}
				p.TenantID = id
			}
			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
		})
	}
}

// RequirePermission требует разрешение у внутреннего вызова.
func RequirePermission(perm string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFrom(r.Context())
			if !ok {
				httpx.WriteError(w, r, httpx.Unauthorized("no_principal", "no principal in context"))
				return
			}
			if !p.Has(perm) {
				httpx.WriteError(w, r, httpx.Forbidden("permission_denied", "permission denied: "+perm))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireTenant требует наличие tenant в контексте.
func RequireTenant(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFrom(r.Context())
		if !ok || p.TenantID == uuid.Nil {
			httpx.WriteError(w, r, httpx.Forbidden("tenant_required", "tenant context is required"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func splitCSV(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// OutgoingHeaders заполняет заголовки внутреннего вызова по контексту.
func OutgoingHeaders(req *http.Request, p Principal, serviceToken string) {
	req.Header.Set("Authorization", "Bearer "+serviceToken)
	req.Header.Set("X-Request-Id", p.RequestID)
	if p.ActorID != uuid.Nil {
		req.Header.Set("X-Actor-Id", p.ActorID.String())
	}
	if p.TenantID != uuid.Nil {
		req.Header.Set("X-Tenant-Id", p.TenantID.String())
	}
	if len(p.Roles) > 0 {
		req.Header.Set("X-Roles", strings.Join(p.Roles, ","))
	}
	if len(p.Permissions) > 0 {
		req.Header.Set("X-Permissions", strings.Join(p.Permissions, ","))
	}
	req.Header.Set("X-Caller-Service", "core")
}
