package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ocenka/services/market/internal/config"
)

func newObjectCardTestAPI() *API {
	return New(Deps{Cfg: config.Config{InternalToken: "test-token"}})
}

func objectCardRequest(t *testing.T, a *API, method, target, body string, auth bool, perms string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, target, bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	if auth {
		r.Header.Set("Authorization", "Bearer test-token")
		r.Header.Set("X-Tenant-Id", "11111111-1111-1111-1111-111111111111")
		r.Header.Set("X-Actor-Id", "22222222-2222-2222-2222-222222222222")
		r.Header.Set("X-Permissions", perms)
	}
	rec := httptest.NewRecorder()
	a.Router().ServeHTTP(rec, r)
	return rec
}

func problemCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var p struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("problem response is not JSON: %v; body=%s", err, rec.Body.String())
	}
	return p.Code
}

// TestObjectCardRouteMatchesColonID проверяет, что Go 1.22+ ServeMux матчит
// список/наблюдение с двоеточиями в одном сегменте {id} (а не отдаёт 404).
func TestObjectCardRouteMatchesColonID(t *testing.T) {
	a := newObjectCardTestAPI()
	cases := []struct {
		name   string
		target string
		want   int
		code   string
	}{
		{"listing id with colon reaches handler", "/internal/v1/objects/ads:not-a-number", http.StatusBadRequest, "invalid_id"},
		{"obs prefix invalid", "/internal/v1/objects/obs:ab", http.StatusBadRequest, "invalid_id"},
		{"query observation invalid", "/internal/v1/objects/_?observation_id=a%20b", http.StatusBadRequest, "invalid_id"},
		{"ads id bad avitoid", "/internal/v1/objects/ads:1:a%20b", http.StatusBadRequest, "invalid_id"},
		{"no auth", "/internal/v1/objects/ads:1:1021192411", http.StatusUnauthorized, "missing_service_token"},
		{"bad token", "/internal/v1/objects/ads:1:1021192411", http.StatusUnauthorized, "invalid_service_token"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			auth := c.name != "no auth" && c.name != "bad token"
			rec := objectCardRequest(t, a, http.MethodGet, c.target, "", auth, "market.read")
			if c.name == "bad token" {
				// Перезапрос с неверным токеном: проверяем именно invalid_service_token.
				r := httptest.NewRequest(http.MethodGet, c.target, nil)
				r.Header.Set("Authorization", "Bearer wrong-token")
				r.Header.Set("X-Tenant-Id", "11111111-1111-1111-1111-111111111111")
				r.Header.Set("X-Permissions", "market.read")
				rec = httptest.NewRecorder()
				a.Router().ServeHTTP(rec, r)
			}
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, c.want, rec.Body.String())
			}
			if got := problemCode(t, rec); got != c.code {
				t.Errorf("code = %q, want %q", got, c.code)
			}
		})
	}
}

func TestObjectCardRequiresReadPermission(t *testing.T) {
	a := newObjectCardTestAPI()
	rec := objectCardRequest(t, a, http.MethodGet, "/internal/v1/objects/ads:1:1", "", true, "market.import")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if got := problemCode(t, rec); got != "permission_denied" {
		t.Errorf("code = %q", got)
	}
}

func TestObjectCardBatchValidation(t *testing.T) {
	a := newObjectCardTestAPI()
	cases := []struct {
		name string
		body string
		want int
		code string
	}{
		{"empty body object", `{}`, http.StatusBadRequest, "ids_required"},
		{"empty ids", `{"ids":[]}`, http.StatusBadRequest, "ids_required"},
		{"blank ids", `{"ids":["  ",""]}`, http.StatusBadRequest, "ids_required"},
		{"limit too big", `{"ids":["ads:1:1"],"limit":51}`, http.StatusBadRequest, "invalid_limit"},
		{"limit negative", `{"ids":["ads:1:1"],"limit":-1}`, http.StatusBadRequest, "invalid_limit"},
		{"ids wrong type", `{"ids":"ads:1:1"}`, http.StatusBadRequest, "invalid_json"},
		{"unknown field", `{"ids":["ads:1:1"],"foo":1}`, http.StatusBadRequest, "invalid_json"},
		{"scope injection tenant_id", `{"ids":["ads:1:1"],"tenant_id":"11111111-1111-1111-1111-111111111111"}`, http.StatusUnprocessableEntity, "scope_injection_rejected"},
		{"scope injection in ids object", `{"ids":[{"scope_key":"tenant:x"}]}`, http.StatusUnprocessableEntity, "scope_injection_rejected"},
		{"invalid json", `{"ids":`, http.StatusBadRequest, "invalid_json"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := objectCardRequest(t, a, http.MethodPost, "/internal/v1/objects/batch", c.body, true, "market.read")
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, c.want, rec.Body.String())
			}
			if got := problemCode(t, rec); got != c.code {
				t.Errorf("code = %q, want %q", got, c.code)
			}
		})
	}
}

func TestObjectCardBatchRouteAuth(t *testing.T) {
	a := newObjectCardTestAPI()
	rec := objectCardRequest(t, a, http.MethodPost, "/internal/v1/objects/batch", `{"ids":[]}`, false, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no auth: status = %d, want 401", rec.Code)
	}
	rec = objectCardRequest(t, a, http.MethodPost, "/internal/v1/objects/batch", `{"ids":[]}`, true, "market.import")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("no market.read: status = %d, want 403", rec.Code)
	}
}

func TestObjectCardRoutesRegistered(t *testing.T) {
	a := newObjectCardTestAPI()
	got := map[string]bool{}
	for _, rt := range a.routes() {
		got[rt.method+" "+rt.path] = true
	}
	for _, want := range []string{
		"GET /internal/v1/objects/{id}",
		"POST /internal/v1/objects/batch",
	} {
		if !got[want] {
			t.Errorf("route %q is not registered", want)
		}
	}
}

// TestObjectCardBatchLimitIsLocal проверяет, что limit проверяется до обращения
// к БД (сервис с nil PG не падает на невалидном limit).
func TestObjectCardBatchLimitIsLocal(t *testing.T) {
	a := newObjectCardTestAPI()
	rec := objectCardRequest(t, a, http.MethodPost, "/internal/v1/objects/batch", `{"ids":["ads:1:1"],"limit":51}`, true, "market.read")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_limit") {
		t.Fatalf("unexpected: %d %s", rec.Code, rec.Body.String())
	}
}
