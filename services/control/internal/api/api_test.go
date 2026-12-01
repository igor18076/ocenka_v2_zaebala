package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
)

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/internal/v1/sessions", nil)
	r.RemoteAddr = "10.1.2.3:54321"
	require.Equal(t, "10.1.2.3", clientIP(r))

	r.Header.Set("X-Forwarded-For", "203.0.113.7, 10.0.0.1")
	require.Equal(t, "203.0.113.7", clientIP(r))

	r.Header.Set("X-Forwarded-For", "not-an-ip")
	require.Equal(t, "10.1.2.3", clientIP(r))
}

func TestTenantFromQuery(t *testing.T) {
	tenant := uuid.MustParse("11111111-1111-4111-8111-111111111111")

	r := httptest.NewRequest(http.MethodGet, "/internal/v1/entitlements?tenant_id="+tenant.String(), nil)
	require.Equal(t, tenant.String(), tenantFromQuery(r))

	r = httptest.NewRequest(http.MethodGet, "/internal/v1/entitlements", nil)
	require.Empty(t, tenantFromQuery(r), "no tenant in query and no principal")

	ctx := authz.WithPrincipal(r.Context(), authz.Principal{TenantID: tenant})
	require.Equal(t, tenant.String(), tenantFromQuery(r.WithContext(ctx)))

	r = httptest.NewRequest(http.MethodGet, "/internal/v1/entitlements?tenant_id=bad", nil)
	require.Equal(t, "bad", tenantFromQuery(r), "query has priority; service validates UUID")
}

func TestRequirePermission(t *testing.T) {
	admin := uuid.MustParse("7f1b0d2c-1a1e-4b7e-9a2f-000000000003")
	r := httptest.NewRequest(http.MethodGet, "/internal/v1/tenants", nil)
	ctx := authz.WithPrincipal(r.Context(), authz.Principal{
		ActorID: admin, Roles: []string{"org_admin"},
		Permissions: []string{"org.manage", "license.manage"},
	})
	r = r.WithContext(ctx)

	require.NoError(t, requirePermission(r, "org.manage"))
	require.NoError(t, requirePermission(r, "license.manage"))
	err := requirePermission(r, "platform.admin")
	require.Error(t, err)
	var apiErr *httpx.Error
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, http.StatusForbidden, apiErr.Status)

	// platform_admin проходит по роли, даже если core не передал permission.
	platformCtx := authz.WithPrincipal(r.Context(), authz.Principal{
		ActorID: admin, Roles: []string{"platform_admin"}, Permissions: nil,
	})
	require.NoError(t, requirePermission(r.WithContext(platformCtx), "platform.admin"))
}

func TestProblemFallback(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /internal/v1/x", func(w http.ResponseWriter, r *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]string{"ok": "yes"})
	})
	h := problemFallback{next: mux}

	t.Run("json passthrough", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/internal/v1/x", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		var body map[string]string
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&body))
		require.Equal(t, "yes", body["ok"])
	})

	t.Run("method not allowed as problem", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/internal/v1/x", nil))
		require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
		require.Equal(t, "application/json; charset=utf-8", rec.Header().Get("Content-Type"))
		var problem httpx.Problem
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&problem))
		require.Equal(t, "method_not_allowed", problem.Code)
		require.Equal(t, http.StatusMethodNotAllowed, problem.Status)
	})

	t.Run("unknown route as problem", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/internal/v1/nope", nil))
		require.Equal(t, http.StatusNotFound, rec.Code)
		var problem httpx.Problem
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&problem))
		require.Equal(t, "not_found", problem.Code)
	})
}

func TestListEnvelope(t *testing.T) {
	// Пустой список должен сериализоваться как [], а не null.
	body, err := json.Marshal(listOf([]string(nil)))
	require.NoError(t, err)
	require.JSONEq(t, `{"items":[]}`, string(body))
}
