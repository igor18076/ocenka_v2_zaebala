package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/clients"
	"ocenka/services/core/internal/config"
	"ocenka/services/core/internal/store"
)

type fakeResolver struct {
	session *clients.Session
	err     error
}

func (f fakeResolver) Validate(context.Context, string) (*clients.Session, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.session, nil
}

// testServer создаёт Server без реальной БД: запросы, которые должны быть
// отклонены до бизнес-логики, не обращаются к хранилищу.
func testServer(t *testing.T, resolver SessionResolver) *Server {
	t.Helper()
	pool, err := pgxpool.New(context.Background(),
		"postgres://none:none@127.0.0.1:1/none?connect_timeout=1&sslmode=disable")
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	cfg := &config.Config{
		InternalToken:     "test-internal-token",
		SessionCookieName: "ocenka_session",
		PublicBaseURL:     "http://localhost:8080",
		IdempotencyExpiry: time.Hour,
		HTTPAddr:          ":8081",
	}
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{
		Config: cfg, Store: store.New(pool, "test-bucket"),
		Sessions: resolver, Logger: discard,
	})
}

func sessionWith(tenant *uuid.UUID, perms ...string) *clients.Session {
	user := clients.User{ID: uuid.New(), Email: "appraiser@ocenka.local", DisplayName: "Оценщик"}
	session := &clients.Session{
		Valid:       true,
		SessionID:   uuid.New(),
		ActorID:     user.ID,
		UserID:      user.ID,
		User:        &user,
		TenantID:    tenant,
		Roles:       []string{"appraiser"},
		Permissions: perms,
		Memberships: []clients.Membership{},
	}
	if tenant != nil {
		session.Tenant = &clients.Tenant{ID: *tenant, Slug: "org", Name: "Org", Status: "active"}
		session.Memberships = append(session.Memberships, clients.Membership{
			MembershipID: uuid.New(), TenantID: *tenant, TenantSlug: "org",
			TenantName: "Org", TenantStatus: "active", Status: "active", Roles: []string{"appraiser"},
		})
	}
	return session
}

func doRequest(t *testing.T, s *Server, method, path string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, body)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func problemCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var problem struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("ответ не является Problem Details: %s", rec.Body.String())
	}
	return problem.Code
}

func TestRequiresAuthentication(t *testing.T) {
	s := testServer(t, fakeResolver{session: sessionWith(nil)})
	rec := doRequest(t, s, http.MethodGet, "/api/v1/projects", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("без cookie ожидался 401, получен %d (%s)", rec.Code, rec.Body.String())
	}
	if code := problemCode(t, rec); code != "not_authenticated" {
		t.Fatalf("ожидался код not_authenticated, получен %q", code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("неожиданный Content-Type: %s", ct)
	}
}

func TestInvalidSession(t *testing.T) {
	s := testServer(t, fakeResolver{err: errFakeSession})
	rec := doRequest(t, s, http.MethodGet, "/api/v1/me", nil, map[string]string{
		"Cookie": "ocenka_session=abc",
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("ожидался 401, получен %d", rec.Code)
	}
}

var errFakeSession = httpx.Unauthorized("invalid_session", "Сессия недействительна или истекла")

func TestTenantRequired(t *testing.T) {
	session := sessionWith(nil, "project.read")
	s := testServer(t, fakeResolver{session: session})
	rec := doRequest(t, s, http.MethodGet, "/api/v1/projects", nil, map[string]string{
		"Cookie": "ocenka_session=token",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("без активной организации ожидался 403, получен %d", rec.Code)
	}
	if code := problemCode(t, rec); code != "tenant_required" {
		t.Fatalf("ожидался tenant_required, получен %q", code)
	}
}

func TestPermissionDenied(t *testing.T) {
	tenant := uuid.New()
	session := sessionWith(&tenant, "project.read")
	s := testServer(t, fakeResolver{session: session})
	rec := doRequest(t, s, http.MethodPost, "/api/v1/projects",
		jsonBody(`{"title":"Проект"}`), map[string]string{
			"Cookie":       "ocenka_session=token",
			"Content-Type": "application/json",
		})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("ожидался 403, получен %d (%s)", rec.Code, rec.Body.String())
	}
	if code := problemCode(t, rec); code != "permission_denied" {
		t.Fatalf("ожидался permission_denied, получен %q", code)
	}
}

func TestCSRFRejectedForForeignOrigin(t *testing.T) {
	tenant := uuid.New()
	session := sessionWith(&tenant, "project.write")
	s := testServer(t, fakeResolver{session: session})
	rec := doRequest(t, s, http.MethodPost, "/api/v1/projects",
		jsonBody(`{"title":"Проект"}`), map[string]string{
			"Cookie":       "ocenka_session=token",
			"Content-Type": "application/json",
			"Origin":       "https://evil.example",
		})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("ожидался 403 для чужого Origin, получен %d (%s)", rec.Code, rec.Body.String())
	}
	if code := problemCode(t, rec); code != "csrf_rejected" {
		t.Fatalf("ожидался csrf_rejected, получен %q", code)
	}
}

func TestIdempotencyKeyRequired(t *testing.T) {
	tenant := uuid.New()
	session := sessionWith(&tenant, "calculation.run")
	s := testServer(t, fakeResolver{session: session})
	projectID := uuid.New()
	rec := doRequest(t, s, http.MethodPost,
		"/api/v1/projects/"+projectID.String()+"/calculations",
		jsonBody(`{"method_code":"comparative_market"}`), map[string]string{
			"Cookie":       "ocenka_session=token",
			"Content-Type": "application/json",
			"Origin":       "http://localhost:8080",
		})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("без X-Idempotency-Key ожидался 400, получен %d (%s)", rec.Code, rec.Body.String())
	}
	if code := problemCode(t, rec); code != "idempotency_key_required" {
		t.Fatalf("ожидался idempotency_key_required, получен %q", code)
	}
}

func TestNotFoundRoute(t *testing.T) {
	s := testServer(t, fakeResolver{session: sessionWith(nil)})
	rec := doRequest(t, s, http.MethodGet, "/api/v1/unknown", nil, map[string]string{
		"Cookie": "ocenka_session=token",
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("неизвестный маршрут должен давать 404, получен %d", rec.Code)
	}
}

func jsonBody(s string) io.Reader { return newStringReader(s) }

type stringReader struct {
	s string
	i int
}

func newStringReader(s string) *stringReader { return &stringReader{s: s} }

func (r *stringReader) Read(p []byte) (int, error) {
	if r.i >= len(r.s) {
		return 0, io.EOF
	}
	n := copy(p, r.s[r.i:])
	r.i += n
	return n, nil
}
