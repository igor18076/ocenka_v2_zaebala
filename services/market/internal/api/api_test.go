package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/market/internal/domain"
)

func TestDecodeJSONRejectsScopeInjection(t *testing.T) {
	cases := []struct {
		name string
		body string
		code int
	}{
		{"tenant_id", `{"domain":"real_estate","tenant_id":"11111111-1111-1111-1111-111111111111"}`, http.StatusUnprocessableEntity},
		{"scope_key nested", `{"domain":"real_estate","filters":{"scope_key":"tenant:x"}}`, http.StatusUnprocessableEntity},
		{"unknown field", `{"domain":"real_estate","whatever":1}`, http.StatusBadRequest},
		{"valid", `{"domain":"real_estate","limit":10}`, http.StatusOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/internal/v1/search", bytes.NewBufferString(c.body))
			rec := httptest.NewRecorder()
			var dst struct {
				Domain string `json:"domain"`
				Limit  int    `json:"limit"`
			}
			err := decodeJSON(rec, req, 1<<20, &dst)
			if c.code == http.StatusOK {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected error")
			}
			var apiErr *httpx.Error
			if !asAPIError(err, &apiErr) {
				t.Fatalf("not an api error: %T", err)
			}
			if apiErr.Status != c.code {
				t.Fatalf("status = %d, want %d (code %s)", apiErr.Status, c.code, apiErr.Code)
			}
		})
	}
}

func TestDecodeJSONRejectsScopeInQuery(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/search?tenant_id=abc", strings.NewReader(`{"domain":"real_estate"}`))
	rec := httptest.NewRecorder()
	var dst map[string]any
	err := decodeJSON(rec, req, 1<<20, &dst)
	if err == nil {
		t.Fatal("tenant_id in query must be rejected")
	}
}

func TestScopeForRequest(t *testing.T) {
	tenant := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	a := &API{}

	t.Run("tenant default", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r = r.WithContext(authz.WithPrincipal(r.Context(), authz.Principal{
			TenantID: tenant, Permissions: []string{"market.import"},
		}))
		sc, err := a.scopeForRequest(r, "")
		if err != nil {
			t.Fatal(err)
		}
		if sc.Kind != domain.ScopeKindTenant || sc.Key != "tenant:"+tenant.String() {
			t.Fatalf("scope = %+v", sc)
		}
	})

	t.Run("system requires permission", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r = r.WithContext(authz.WithPrincipal(r.Context(), authz.Principal{
			TenantID: tenant, Permissions: []string{"market.import"},
		}))
		if _, err := a.scopeForRequest(r, "system"); err == nil {
			t.Fatal("system scope without platform.admin must be rejected")
		}
	})

	t.Run("system with permission", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r = r.WithContext(authz.WithPrincipal(r.Context(), authz.Principal{
			TenantID: tenant, Permissions: []string{"market.import", "platform.admin"},
		}))
		sc, err := a.scopeForRequest(r, "system")
		if err != nil {
			t.Fatal(err)
		}
		if sc.Key != "system" {
			t.Fatalf("scope = %+v", sc)
		}
	})
}

func TestFindForbiddenKey(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{`{"a":1}`, false},
		{`{"tenant_id":"x"}`, true},
		{`{"items":[{"scope_key":"x"}]}`, true},
		{`{"filters":{"tenant":"x"}}`, true},
	}
	for _, c := range cases {
		var v any
		if err := json.Unmarshal([]byte(c.raw), &v); err != nil {
			t.Fatal(err)
		}
		if _, got := findForbiddenKey(v); got != c.want {
			t.Errorf("findForbiddenKey(%s) = %v, want %v", c.raw, got, c.want)
		}
	}
}

func asAPIError(err error, target **httpx.Error) bool {
	e, ok := err.(*httpx.Error)
	if ok {
		*target = e
	}
	return ok
}
