//go:build integration

// Интеграционные тесты Control Service против реального PostgreSQL.
//
// Запуск:
//
//	$env:CONTROL_TEST_DSN = "postgres://ocenka_control_owner:PASS@127.0.0.1:5432/ocenka_control_test?sslmode=disable"
//	go test -tags integration ./tests/integration/...
//
// Тестовая БД должна быть отдельной: каждый тест очищает tenant-данные и
// заново применяет идемпотентный testkit. Расширение pgcrypto создаётся миграцией.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"ocenka/libs/go/obs"
	"ocenka/services/control/migrations"
	"ocenka/services/control/testkit"
)

const (
	testInternalToken = testkit.TestInternalToken
	testIssuer        = testkit.TestIssuer
	testRequestID     = "req-integration"
)

// ---------------------------------------------------------------- harness

type harness struct {
	env    *testkit.Env
	pool   *pgxpool.Pool
	server *httptest.Server
	client *http.Client
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dsn := os.Getenv("CONTROL_TEST_DSN")
	if strings.TrimSpace(dsn) == "" {
		t.Skip("CONTROL_TEST_DSN не задан — интеграционные тесты пропущены")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	env, err := testkit.NewEnv(ctx, dsn)
	require.NoError(t, err, "migrate/open")

	h := &harness{
		env:    env,
		pool:   env.Pool,
		client: &http.Client{Timeout: 15 * time.Second},
	}
	h.reset(t)

	handler := env.Handler()
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if id == "" {
			id = testRequestID
		}
		handler.ServeHTTP(w, r.WithContext(obs.WithRequestID(r.Context(), id)))
	}))
	t.Cleanup(func() {
		h.server.Close()
		env.Close()
	})
	return h
}

// reset очищает tenant-данные и заново применяет seed. Каталог ролей и тарифов
// создаётся миграцией и сохраняется.
func (h *harness) reset(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	_, err := h.pool.Exec(ctx, `
		TRUNCATE usage_ledger, quota_reservations, audit_events, sessions, licenses,
		         membership_roles, memberships, subscriptions, login_failures,
		         user_idp_subjects, idp_subjects, users, tenants
		RESTART IDENTITY CASCADE`)
	require.NoError(t, err, "truncate")
	require.NoError(t, h.env.Seed(ctx), "seed")
}

type caller struct {
	actor string
	roles []string
	perms []string
}

func asUser(userID string, roles ...string) caller {
	return caller{actor: userID, roles: roles, perms: testkit.EffectivePermissions(roles)}
}

func platformAdmin() caller {
	return caller{actor: testkit.UserPlatform, roles: []string{testkit.RolePlatformAdmin},
		perms: testkit.EffectivePermissions([]string{testkit.RolePlatformAdmin})}
}

func (c caller) headers(tenant string) map[string]string {
	out := map[string]string{}
	if c.actor != "" {
		out["X-Actor-Id"] = c.actor
	}
	if tenant != "" {
		out["X-Tenant-Id"] = tenant
	}
	if len(c.roles) > 0 {
		out["X-Roles"] = strings.Join(c.roles, ",")
	}
	if len(c.perms) > 0 {
		out["X-Permissions"] = strings.Join(c.perms, ",")
	}
	out["X-Caller-Service"] = "core"
	out["X-Forwarded-For"] = "203.0.113.42"
	return out
}

func (h *harness) do(t *testing.T, method, path string, body any, headers map[string]string) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, h.server.URL+path, reader)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+testInternalToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := h.client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, raw
}

func decode[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var out T
	require.NoError(t, json.Unmarshal(raw, &out), "decode %s", string(raw))
	return out
}

// scalar выполняет запрос в tenant-контексте (иначе RLS скроет строки).
func (h *harness) scalar(t *testing.T, tenant, query string, args ...any) string {
	t.Helper()
	var out string
	err := testkit.InTenant(context.Background(), h.pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, args...).Scan(&out)
	})
	require.NoError(t, err)
	return out
}

func (h *harness) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := h.pool.Exec(context.Background(), query, args...)
	require.NoError(t, err)
}

// execTenant выполняет изменение в tenant-контексте: без него RLS отфильтрует
// строки и триггер append-only не сработает.
func (h *harness) execTenant(tenant, query string, args ...any) error {
	return testkit.InTenant(context.Background(), h.pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, query, args...)
		return err
	})
}

// ---------------------------------------------------------------- response types

type problem struct {
	Code   string `json:"code"`
	Status int    `json:"status"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

type sessionView struct {
	SessionID   string   `json:"session_id"`
	Token       string   `json:"token"`
	Roles       []string `json:"roles"`
	Permissions []string `json:"permissions"`
	License     string   `json:"license_status"`
	User        struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	} `json:"user"`
	Tenant struct {
		ID       string `json:"id"`
		Slug     string `json:"slug"`
		PlanCode string `json:"plan_code"`
		Seats    int    `json:"seats"`
	} `json:"tenant"`
	Memberships []membershipEntry `json:"memberships"`
}

type membershipEntry struct {
	TenantID      string   `json:"tenant_id"`
	Roles         []string `json:"roles"`
	LicenseStatus string   `json:"license_status"`
}

type sessionValidation struct {
	Valid         bool              `json:"valid"`
	Reason        string            `json:"reason"`
	SessionID     string            `json:"session_id"`
	ActorID       string            `json:"actor_id"`
	TenantID      string            `json:"tenant_id"`
	Email         string            `json:"email"`
	Roles         []string          `json:"roles"`
	Permissions   []string          `json:"permissions"`
	LicenseStatus string            `json:"license_status"`
	Memberships   []membershipEntry `json:"memberships"`
}

type authorizeResult struct {
	Allow         bool     `json:"allow"`
	Reason        string   `json:"reason"`
	Detail        string   `json:"detail"`
	Roles         []string `json:"roles"`
	LicenseStatus string   `json:"license_status"`
}

type quotaView struct {
	Operation string `json:"operation"`
	Limit     string `json:"limit"`
	Used      string `json:"used"`
	Reserved  string `json:"reserved"`
	Remaining string `json:"remaining"`
}

type reservationView struct {
	ReservationID    string    `json:"reservation_id"`
	State            string    `json:"state"`
	Units            string    `json:"units"`
	CommittedUnits   string    `json:"committed_units"`
	IdempotencyKey   string    `json:"idempotency_key"`
	IdempotentReplay bool      `json:"idempotent_replay"`
	Quota            quotaView `json:"quota"`
}

type entitlementsView struct {
	TenantID string `json:"tenant_id"`
	Plan     struct {
		Code  string `json:"code"`
		Seats int    `json:"seats"`
	} `json:"plan"`
	License struct {
		Status string `json:"status"`
	} `json:"license"`
	Licenses struct {
		Assigned  int `json:"assigned"`
		Limit     int `json:"limit"`
		Available int `json:"available"`
	} `json:"licenses"`
	Quotas []quotaView `json:"quotas"`
}

type licenseView struct {
	ID     string `json:"id"`
	UserID string `json:"user_id"`
	Status string `json:"status"`
}

type memberView struct {
	ID            string   `json:"id"`
	Status        string   `json:"status"`
	Roles         []string `json:"roles"`
	LicenseStatus string   `json:"license_status"`
}

type auditView struct {
	ID        int64  `json:"id"`
	TenantID  string `json:"tenant_id"`
	ActorID   string `json:"actor_id"`
	Action    string `json:"action"`
	Result    string `json:"result"`
	RequestID string `json:"request_id"`
}

// ---------------------------------------------------------------- helpers

func (h *harness) createSession(t *testing.T, subject, email, tenant string) sessionView {
	t.Helper()
	status, raw := h.do(t, http.MethodPost, "/internal/v1/sessions", map[string]any{
		"issuer": testIssuer, "subject": subject, "email": email,
		"name": "Тест (демо)", "tenant_id": tenant,
	}, nil)
	require.Equal(t, http.StatusCreated, status, "create session: %s", string(raw))
	return decode[sessionView](t, raw)
}

func (h *harness) validate(t *testing.T, token string) sessionValidation {
	t.Helper()
	status, raw := h.do(t, http.MethodPost, "/internal/v1/sessions/validate", map[string]any{
		"token": token,
	}, nil)
	require.Equal(t, http.StatusOK, status, "validate: %s", string(raw))
	return decode[sessionValidation](t, raw)
}

func (h *harness) authorize(t *testing.T, actor, tenant, permission, owner string) authorizeResult {
	t.Helper()
	body := map[string]any{"actor_id": actor, "tenant_id": tenant, "permission": permission}
	if owner != "" {
		body["project_owner_id"] = owner
	}
	status, raw := h.do(t, http.MethodPost, "/internal/v1/authorize", body, nil)
	require.Equal(t, http.StatusOK, status, "authorize: %s", string(raw))
	return decode[authorizeResult](t, raw)
}

func (h *harness) licenses(t *testing.T, tenant string, c caller) []licenseView {
	t.Helper()
	status, raw := h.do(t, http.MethodGet, "/internal/v1/tenants/"+tenant+"/licenses", nil, c.headers(tenant))
	require.Equal(t, http.StatusOK, status, "licenses: %s", string(raw))
	var resp struct {
		Items []licenseView `json:"items"`
	}
	require.NoError(t, json.Unmarshal(raw, &resp))
	return resp.Items
}

func (h *harness) invite(t *testing.T, tenant, email string, roles []string, c caller) memberView {
	t.Helper()
	status, raw := h.do(t, http.MethodPost, "/internal/v1/tenants/"+tenant+"/members", map[string]any{
		"email": email, "display_name": "Тестовый сотрудник", "roles": roles,
	}, c.headers(tenant))
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, status, "invite: %s", string(raw))
	return decode[memberView](t, raw)
}

func (h *harness) assignLicense(t *testing.T, tenant, userID string, c caller) (int, []byte) {
	t.Helper()
	return h.do(t, http.MethodPost, "/internal/v1/tenants/"+tenant+"/licenses",
		map[string]any{"user_id": userID}, c.headers(tenant))
}

func (h *harness) entitlements(t *testing.T, tenant, userID string, c caller) entitlementsView {
	t.Helper()
	status, raw := h.do(t, http.MethodGet,
		"/internal/v1/entitlements?tenant_id="+tenant+"&user_id="+userID, nil, c.headers(tenant))
	require.Equal(t, http.StatusOK, status, string(raw))
	return decode[entitlementsView](t, raw)
}

// ---------------------------------------------------------------- tests

func TestControlRolesMatrixMatchesDatabase(t *testing.T) {
	h := newHarness(t)
	rows, err := h.pool.Query(context.Background(),
		`SELECT role_key, permission_key FROM role_permissions ORDER BY role_key, permission_key`)
	require.NoError(t, err)
	defer rows.Close()

	fromDB := map[string][]string{}
	for rows.Next() {
		var role, perm string
		require.NoError(t, rows.Scan(&role, &perm))
		fromDB[role] = append(fromDB[role], perm)
	}
	require.NoError(t, rows.Err())

	for role, perms := range testkit.RoleMatrix() {
		expected := append([]string{}, perms...)
		sortStrings(expected)
		require.Equal(t, expected, fromDB[role], "role %s: матрица в коде и БД должны совпадать", role)
	}
	require.Len(t, fromDB, len(testkit.RoleMatrix()))
}

// TestControlRoleReductionMigrationUpgrade проверяет 0006 на состоянии «до»:
// в БД есть роль reviewer и членства reviewer (только reviewer и appraiser+reviewer,
// как было на сервере). Миграция должна перенести членства на appraiser, выдать
// ему права reviewer, удалить reviewer из ролей/прав/членств и сохранить
// пользователей, членства и лицензии. Повторный запуск SQL должен быть безопасен.
func TestControlRoleReductionMigrationUpgrade(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// Восстанавливаем состояние до 0006.
	h.exec(t, `INSERT INTO roles (key, name) VALUES ('reviewer', 'Эксперт-рецензент')
		ON CONFLICT (key) DO UPDATE SET name = EXCLUDED.name`)
	h.exec(t, `INSERT INTO role_permissions (role_key, permission_key)
		VALUES ('reviewer', 'project.read'), ('reviewer', 'evidence.approve'),
		       ('reviewer', 'comparable.approve'), ('reviewer', 'calculation.approve'),
		       ('reviewer', 'report.finalize'), ('reviewer', 'report.read'),
		       ('reviewer', 'market.read'), ('reviewer', 'client.read'),
		       ('reviewer', 'profile.read'), ('reviewer', 'profile.write')
		ON CONFLICT (role_key, permission_key) DO NOTHING`)
	h.exec(t, `DELETE FROM role_permissions WHERE role_key = 'appraiser'
		AND permission_key IN ('evidence.approve', 'comparable.approve', 'calculation.approve', 'report.finalize')`)

	stolicaMembership := h.scalar(t, testkit.TenantStolica, `
		SELECT m.id::text FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE lower(u.email) = 'reviewer@ocenka.local'`)
	baltMembership := h.scalar(t, testkit.TenantBalt, `
		SELECT m.id::text FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE lower(u.email) = 'reviewer@ocenka.local'`)
	require.NotEmpty(t, stolicaMembership)
	require.NotEmpty(t, baltMembership)
	// До миграции: в Оценке-Столице — только reviewer, в БалтЭксперте — appraiser+reviewer.
	h.exec(t, `DELETE FROM membership_roles WHERE membership_id = $1::uuid AND role_key = 'appraiser'`, stolicaMembership)
	h.exec(t, `INSERT INTO membership_roles (membership_id, role_key)
		VALUES ($1::uuid, 'reviewer'), ($2::uuid, 'reviewer')
		ON CONFLICT (membership_id, role_key) DO NOTHING`, stolicaMembership, baltMembership)

	count := func(query string) string { return h.scalar(t, testkit.TenantStolica, query) }
	usersBefore := count(`SELECT count(*)::text FROM users`)
	membershipsBefore := count(`SELECT count(*)::text FROM memberships`)
	licensesBefore := count(`SELECT count(*)::text FROM licenses`)

	require.Equal(t, "4", count(`SELECT count(*)::text FROM roles`), "до миграции ролей 4")
	require.Equal(t, "reviewer", h.scalar(t, testkit.TenantStolica, `
		SELECT string_agg(mr.role_key, ',' ORDER BY mr.role_key)
		FROM membership_roles mr WHERE mr.membership_id = $1::uuid`, stolicaMembership))
	require.Equal(t, "appraiser,reviewer", h.scalar(t, testkit.TenantStolica, `
		SELECT string_agg(mr.role_key, ',' ORDER BY mr.role_key)
		FROM membership_roles mr WHERE mr.membership_id = $1::uuid`, baltMembership))

	body, err := fs.ReadFile(migrations.FS, "0006_three_roles.sql")
	require.NoError(t, err)
	// Применяем ровно SQL миграции (как это делает pgdb.Migrate).
	_, err = h.pool.Exec(ctx, string(body))
	require.NoError(t, err, "0006 на существующих данных")
	// Повторный запуск должен быть безопасным (идемпотентность).
	_, err = h.pool.Exec(ctx, string(body))
	require.NoError(t, err, "повторный запуск 0006 идемпотентен")

	// Роль reviewer исчезла из каталога, прав и членств.
	require.Equal(t, "3", count(`SELECT count(*)::text FROM roles`))
	require.Equal(t, "0", count(`SELECT count(*)::text FROM roles WHERE key = 'reviewer'`))
	require.Equal(t, "0", count(`SELECT count(*)::text FROM role_permissions WHERE role_key = 'reviewer'`))
	require.Equal(t, "0", count(`SELECT count(*)::text FROM membership_roles WHERE role_key = 'reviewer'`))

	// appraiser получил права reviewer; наборы ролей совпадают с матрицей кода.
	fromDB := map[string][]string{}
	rows, err := h.pool.Query(ctx, `SELECT role_key, permission_key FROM role_permissions ORDER BY role_key, permission_key`)
	require.NoError(t, err)
	for rows.Next() {
		var role, perm string
		require.NoError(t, rows.Scan(&role, &perm))
		fromDB[role] = append(fromDB[role], perm)
	}
	rows.Close()
	require.NoError(t, rows.Err())
	require.Len(t, fromDB, len(testkit.RoleMatrix()), "в БД ровно три роли")
	for role, perms := range testkit.RoleMatrix() {
		expected := append([]string{}, perms...)
		sortStrings(expected)
		require.Equal(t, expected, fromDB[role], "role %s после 0006", role)
	}
	for _, perm := range []string{"evidence.approve", "comparable.approve", "calculation.approve", "report.finalize"} {
		require.Contains(t, fromDB[testkit.RoleAppraiser], perm)
	}

	// Членства перенесены: обе организации — appraiser; пользователи, членства
	// и лицензии сохранены (не удалены).
	require.Equal(t, testkit.RoleAppraiser, h.scalar(t, testkit.TenantStolica, `
		SELECT string_agg(mr.role_key, ',' ORDER BY mr.role_key)
		FROM membership_roles mr WHERE mr.membership_id = $1::uuid`, stolicaMembership))
	require.Equal(t, testkit.RoleAppraiser, h.scalar(t, testkit.TenantStolica, `
		SELECT string_agg(mr.role_key, ',' ORDER BY mr.role_key)
		FROM membership_roles mr WHERE mr.membership_id = $1::uuid`, baltMembership))
	require.Equal(t, usersBefore, count(`SELECT count(*)::text FROM users`), "пользователи не удалены")
	require.Equal(t, membershipsBefore, count(`SELECT count(*)::text FROM memberships`), "членства не удалены")
	require.Equal(t, licensesBefore, count(`SELECT count(*)::text FROM licenses`), "лицензии не удалены")
}

func TestControlSeedIsIdempotent(t *testing.T) {
	h := newHarness(t)
	count := func(table, tenant string) int {
		var raw string
		if tenant == "" {
			require.NoError(t, h.pool.QueryRow(context.Background(),
				"SELECT count(*)::text FROM "+table).Scan(&raw))
		} else {
			raw = h.scalar(t, tenant, "SELECT count(*)::text FROM "+table)
		}
		n, err := strconv.Atoi(raw)
		require.NoError(t, err)
		return n
	}

	before := map[string]int{
		"tenants":     count("tenants", ""),
		"users":       count("users", ""),
		"memberships": count("memberships", testkit.TenantStolica),
		"licenses":    count("licenses", testkit.TenantStolica),
	}
	require.NoError(t, h.env.Seed(context.Background()))
	after := map[string]int{
		"tenants":     count("tenants", ""),
		"users":       count("users", ""),
		"memberships": count("memberships", testkit.TenantStolica),
		"licenses":    count("licenses", testkit.TenantStolica),
	}
	require.Equal(t, before, after, "повторный seed не должен создавать дубли")
	require.Equal(t, 3, after["tenants"], "системная организация + две клиентские")
	require.Equal(t, 5, after["users"])

	// Новые установки получают только три роли; reviewer удалён и из каталога,
	// и из членств, а reviewer@ остаётся оценщиком в обеих организациях.
	require.Equal(t, "3", h.scalar(t, testkit.TenantStolica, `SELECT count(*)::text FROM roles`))
	require.Equal(t, "0", h.scalar(t, testkit.TenantStolica,
		`SELECT count(*)::text FROM roles WHERE key = 'reviewer'`))
	require.Equal(t, "0", h.scalar(t, testkit.TenantStolica,
		`SELECT count(*)::text FROM membership_roles WHERE role_key = 'reviewer'`))
	for _, tenant := range []string{testkit.TenantStolica, testkit.TenantBalt} {
		roles := h.scalar(t, tenant, `
			SELECT coalesce(string_agg(mr.role_key, ',' ORDER BY mr.role_key), '')
			FROM memberships m
			JOIN users u ON u.id = m.user_id
			JOIN membership_roles mr ON mr.membership_id = m.id
			WHERE lower(u.email) = 'reviewer@ocenka.local'`)
		require.Equal(t, testkit.RoleAppraiser, roles, "reviewer@ должен быть appraiser в %s", tenant)
	}
}

func TestControlSessionLifecycle(t *testing.T) {
	h := newHarness(t)

	view := h.createSession(t, testkit.SubjectAppraiser, "appraiser@ocenka.local", testkit.TenantStolica)
	require.NotEmpty(t, view.Token, "токен возвращается один раз при создании")
	require.Equal(t, testkit.TenantStolica, view.Tenant.ID)
	require.Equal(t, "ocenka-stolica", view.Tenant.Slug)
	require.Equal(t, "standard", view.Tenant.PlanCode)
	require.Contains(t, view.Roles, testkit.RoleAppraiser)
	require.Contains(t, view.Permissions, "project.read")
	// После 0006 appraiser один проходит цикл: approve/finalize перешли ему.
	for _, perm := range []string{"evidence.approve", "comparable.approve", "calculation.approve", "report.finalize"} {
		require.Contains(t, view.Permissions, perm, "appraiser должен иметь %s", perm)
	}
	for _, perm := range []string{"org.manage", "license.manage", "market.import", "market.ads", "platform.admin"} {
		require.NotContains(t, view.Permissions, perm, "appraiser не должен иметь %s", perm)
	}
	require.Equal(t, testkit.LicenseAssigned, view.License)
	require.NotEmpty(t, view.Memberships)

	// В БД хранится только sha256-хеш токена, не сам токен.
	hashHex := h.scalar(t, testkit.TenantStolica,
		`SELECT encode(token_hash, 'hex') FROM sessions WHERE id = $1::uuid`, view.SessionID)
	require.Len(t, hashHex, 64, "sha256 в hex")
	require.NotEqual(t, view.Token, hashHex)

	valid := h.validate(t, view.Token)
	require.True(t, valid.Valid)
	require.Equal(t, testkit.UserAppraiser, valid.ActorID)
	require.Equal(t, testkit.TenantStolica, valid.TenantID)
	require.Equal(t, "appraiser@ocenka.local", valid.Email)
	require.Equal(t, testkit.LicenseAssigned, valid.LicenseStatus)
	require.NotEmpty(t, valid.Memberships)
	require.NotEmpty(t, valid.SessionID)

	// last_seen_at не старше created_at.
	require.Equal(t, "true", h.scalar(t, testkit.TenantStolica,
		`SELECT (last_seen_at >= created_at)::text FROM sessions WHERE id = $1::uuid`, view.SessionID))

	// Отзыв: сессия становится недействительной, повтор идемпотентен.
	status, raw := h.do(t, http.MethodPost, "/internal/v1/sessions/revoke",
		map[string]any{"token": view.Token, "reason": "logout"}, nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	require.Equal(t, int64(1), decode[struct {
		Revoked int64 `json:"revoked"`
	}](t, raw).Revoked, "ожидается один отозванный сеанс")
	require.Equal(t, "1", h.scalar(t, testkit.TenantStolica,
		`SELECT count(*)::text FROM sessions WHERE id = $1::uuid AND revoked_at IS NOT NULL`, view.SessionID))

	invalid := h.validate(t, view.Token)
	require.False(t, invalid.Valid)
	require.Equal(t, "revoked", invalid.Reason)

	status, _ = h.do(t, http.MethodPost, "/internal/v1/sessions/revoke",
		map[string]any{"token": view.Token}, nil)
	require.Equal(t, http.StatusOK, status)

	unknown := h.validate(t, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	require.False(t, unknown.Valid)
	require.Equal(t, "not_found", unknown.Reason)

	// Пользователь приглашённый в другую организацию активирует членство входом.
	admin := asUser(testkit.UserOrgAdmin, testkit.RoleOrgAdmin)
	invited := h.invite(t, testkit.TenantStolica, "invited@ocenka.local", []string{"appraiser"}, admin)
	require.Equal(t, testkit.MembershipInvited, invited.Status)
	status, raw = h.do(t, http.MethodPost, "/internal/v1/sessions", map[string]any{
		"issuer": testIssuer, "subject": "44444444-4444-4444-8444-444444444444",
		"email": "invited@ocenka.local", "tenant_id": testkit.TenantStolica,
	}, nil)
	require.Equal(t, http.StatusCreated, status, string(raw))
	require.Equal(t, "active", h.scalar(t, testkit.TenantStolica,
		`SELECT status FROM memberships WHERE user_id = $1::uuid`, invited.ID))
}

func TestControlSwitchTenantRotatesSession(t *testing.T) {
	h := newHarness(t)

	// reviewer@ состоит в обеих организациях; после 0006 в обеих роль appraiser.
	view := h.createSession(t, testkit.SubjectReviewer, "reviewer@ocenka.local", testkit.TenantStolica)
	require.Len(t, view.Memberships, 2, "пользователь в двух организациях")
	for _, m := range view.Memberships {
		require.Equal(t, []string{testkit.RoleAppraiser}, m.Roles, "reviewer@ — appraiser в обеих организациях")
	}
	require.Contains(t, view.Roles, testkit.RoleAppraiser)
	require.NotContains(t, view.Roles, "reviewer", "роль reviewer удалена")

	status, raw := h.do(t, http.MethodPost, "/internal/v1/sessions/active-tenant",
		map[string]any{"token": view.Token, "tenant_id": testkit.TenantBalt}, nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	switched := decode[sessionView](t, raw)
	require.NotEqual(t, view.Token, switched.Token, "сессия ротируется: новый токен")
	require.Equal(t, testkit.TenantBalt, switched.Tenant.ID)
	require.Contains(t, switched.Roles, testkit.RoleAppraiser)
	require.NotContains(t, switched.Roles, "reviewer")

	require.False(t, h.validate(t, view.Token).Valid, "старый токен после смены организации недействителен")
	fresh := h.validate(t, switched.Token)
	require.True(t, fresh.Valid)
	require.Equal(t, testkit.TenantBalt, fresh.TenantID)
	require.Contains(t, fresh.Roles, testkit.RoleAppraiser)
	require.NotContains(t, fresh.Roles, "reviewer")

	// appraiser2@ состоит только в БалтЭксперт: смена на чужую организацию запрещена.
	other := h.createSession(t, testkit.SubjectAppraiser2, "appraiser2@ocenka.local", testkit.TenantBalt)
	status, raw = h.do(t, http.MethodPost, "/internal/v1/sessions/active-tenant",
		map[string]any{"token": other.Token, "tenant_id": testkit.TenantStolica}, nil)
	require.Equal(t, http.StatusForbidden, status, string(raw))
	require.Equal(t, "no_membership", decode[problem](t, raw).Code)
}

func TestControlExpiredSessionIsRevoked(t *testing.T) {
	h := newHarness(t)
	view := h.createSession(t, testkit.SubjectAppraiser, "appraiser@ocenka.local", testkit.TenantStolica)

	require.NoError(t, h.execTenant(testkit.TenantStolica,
		`UPDATE sessions SET expires_at = now() - interval '1 minute' WHERE id = $1::uuid`, view.SessionID))
	res := h.validate(t, view.Token)
	require.False(t, res.Valid)
	require.Equal(t, "expired", res.Reason)
	require.Equal(t, "true", h.scalar(t, testkit.TenantStolica,
		`SELECT (revoked_at IS NOT NULL)::text FROM sessions WHERE id = $1::uuid`, view.SessionID),
		"истёкшая сессия должна быть отозвана")
}

func TestControlDisableMemberRevokesSessionsImmediately(t *testing.T) {
	h := newHarness(t)
	admin := asUser(testkit.UserOrgAdmin, testkit.RoleOrgAdmin)
	view := h.createSession(t, testkit.SubjectAppraiser, "appraiser@ocenka.local", testkit.TenantStolica)
	require.True(t, h.validate(t, view.Token).Valid)

	status, raw := h.do(t, http.MethodPatch,
		"/internal/v1/tenants/"+testkit.TenantStolica+"/members/"+testkit.UserAppraiser,
		map[string]any{"status": "disabled"}, admin.headers(testkit.TenantStolica))
	require.Equal(t, http.StatusOK, status, string(raw))
	member := decode[memberView](t, raw)
	require.Equal(t, testkit.MembershipDisabled, member.Status)

	// Все живые сессии отозваны немедленно.
	require.False(t, h.validate(t, view.Token).Valid)

	// Новый вход невозможен.
	status, raw = h.do(t, http.MethodPost, "/internal/v1/sessions", map[string]any{
		"issuer": testIssuer, "subject": testkit.SubjectAppraiser, "email": "appraiser@ocenka.local",
		"tenant_id": testkit.TenantStolica,
	}, nil)
	require.Equal(t, http.StatusForbidden, status, string(raw))
	require.Equal(t, "membership_disabled", decode[problem](t, raw).Code)

	// Лицензия при отключении освобождается.
	for _, l := range h.licenses(t, testkit.TenantStolica, admin) {
		if l.UserID == testkit.UserAppraiser {
			require.Equal(t, testkit.LicenseRevoked, l.Status)
		}
	}

	// Повторное включение возвращает доступ.
	status, raw = h.do(t, http.MethodPatch,
		"/internal/v1/tenants/"+testkit.TenantStolica+"/members/"+testkit.UserAppraiser,
		map[string]any{"status": "active", "roles": []string{"appraiser"}},
		admin.headers(testkit.TenantStolica))
	require.Equal(t, http.StatusOK, status, string(raw))
	fresh := h.createSession(t, testkit.SubjectAppraiser, "appraiser@ocenka.local", testkit.TenantStolica)
	require.True(t, h.validate(t, fresh.Token).Valid)
}

func TestControlForeignTenantDenied(t *testing.T) {
	h := newHarness(t)

	// appraiser@ состоит только в «Оценке-Столице».
	allowed := h.authorize(t, testkit.UserAppraiser, testkit.TenantStolica, "project.read", "")
	require.True(t, allowed.Allow)
	require.Equal(t, testkit.ReasonOK, allowed.Reason)

	denied := h.authorize(t, testkit.UserAppraiser, testkit.TenantBalt, "project.read", "")
	require.False(t, denied.Allow)
	require.Equal(t, testkit.ReasonMembershipRequired, denied.Reason)

	// Управляющие маршруты чужой организации отклоняются до бизнес-логики.
	admin := asUser(testkit.UserOrgAdmin, testkit.RoleOrgAdmin)
	status, raw := h.do(t, http.MethodGet,
		"/internal/v1/tenants/"+testkit.TenantBalt+"/members", nil, admin.headers(testkit.TenantStolica))
	require.Equal(t, http.StatusForbidden, status, string(raw))
	require.Equal(t, "tenant_mismatch", decode[problem](t, raw).Code)

	status, raw = h.do(t, http.MethodGet,
		"/internal/v1/tenants/"+testkit.TenantStolica+"/members", nil, admin.headers(testkit.TenantStolica))
	require.Equal(t, http.StatusOK, status, string(raw))

	// appraiser@ не имеет org.manage — административный маршрут запрещён.
	appr := asUser(testkit.UserAppraiser, testkit.RoleAppraiser)
	status, _ = h.do(t, http.MethodGet,
		"/internal/v1/tenants/"+testkit.TenantStolica+"/members", nil, appr.headers(testkit.TenantStolica))
	require.Equal(t, http.StatusForbidden, status)

	// project_owner: после объединения reviewer в appraiser обход правила есть
	// у org_admin и appraiser — оценщик может утверждать/финализировать проекты
	// коллег в своей организации. Чужая организация по-прежнему закрыта
	// членством/RLS (выше — membership_required).
	colleague := h.authorize(t, testkit.UserAppraiser, testkit.TenantStolica, "project.write", testkit.UserOrgAdmin)
	require.True(t, colleague.Allow, "appraiser наследует возможность reviewer работать с проектом коллеги")
	require.Equal(t, testkit.ReasonOK, colleague.Reason)
	review := h.authorize(t, testkit.UserReviewer, testkit.TenantStolica, "calculation.approve", testkit.UserOrgAdmin)
	require.True(t, review.Allow, "reviewer@ (appraiser) утверждает проект коллеги в своей организации")
	require.Equal(t, testkit.ReasonOK, review.Reason)
	foreign := h.authorize(t, testkit.UserAppraiser, testkit.TenantBalt, "project.write", testkit.UserOrgAdmin)
	require.False(t, foreign.Allow, "чужой tenant остаётся запрещён")
	require.Equal(t, testkit.ReasonMembershipRequired, foreign.Reason)
}

func TestControlPlatformAdminHasNoProjectContentAccess(t *testing.T) {
	h := newHarness(t)

	require.True(t, h.authorize(t, testkit.UserPlatform, testkit.TenantStolica, "org.manage", "").Allow,
		"platform_admin управляет организациями")
	require.True(t, h.authorize(t, testkit.UserPlatform, testkit.TenantStolica, "license.manage", "").Allow)

	for _, perm := range []string{"project.read", "project.write", "report.read", "evidence.write"} {
		require.False(t, h.authorize(t, testkit.UserPlatform, testkit.TenantStolica, perm, "").Allow,
			"platform_admin не должен получать %s", perm)
	}

	// В системной организации лицензии не используются.
	status, raw := h.assignLicense(t, testkit.SystemTenantID, testkit.UserPlatform, platformAdmin())
	require.Equal(t, http.StatusForbidden, status, string(raw))
	require.Equal(t, "system_tenant_protected", decode[problem](t, raw).Code)

	// Платформенный администратор видит список организаций.
	status, raw = h.do(t, http.MethodGet, "/internal/v1/tenants", nil, platformAdmin().headers(""))
	require.Equal(t, http.StatusOK, status, string(raw))
	var orgs struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(raw, &orgs))
	require.Len(t, orgs.Items, 2, "системный tenant скрыт из списка")
}

func TestControlLicenseSeatLimitAtomic(t *testing.T) {
	h := newHarness(t)
	admin := asUser(testkit.UserOrgAdmin, testkit.RoleOrgAdmin)

	// Тариф «Стандарт»: 5 мест, в seed занято 2 (appraiser, reviewer).
	ent := h.entitlements(t, testkit.TenantStolica, testkit.UserAppraiser, admin)
	require.Equal(t, "standard", ent.Plan.Code)
	require.Equal(t, 5, ent.Plan.Seats)
	require.Equal(t, 2, ent.Licenses.Assigned)
	require.Equal(t, 3, ent.Licenses.Available)

	var extra []string
	for i := 0; i < 3; i++ {
		m := h.invite(t, testkit.TenantStolica, fmt.Sprintf("seat%d@ocenka.local", i), []string{"appraiser"}, admin)
		extra = append(extra, m.ID)
		status, raw := h.assignLicense(t, testkit.TenantStolica, m.ID, admin)
		require.Equal(t, http.StatusCreated, status, string(raw))
	}

	ent = h.entitlements(t, testkit.TenantStolica, testkit.UserAppraiser, admin)
	require.Equal(t, 5, ent.Licenses.Assigned)
	require.Equal(t, 0, ent.Licenses.Available)

	// Шестое место — атомарный отказ 409 без частичных изменений.
	sixth := h.invite(t, testkit.TenantStolica, "seat-overflow@ocenka.local", []string{"appraiser"}, admin)
	status, raw := h.assignLicense(t, testkit.TenantStolica, sixth.ID, admin)
	require.Equal(t, http.StatusConflict, status, string(raw))
	p := decode[problem](t, raw)
	require.Equal(t, "seat_limit_exceeded", p.Code)
	require.Contains(t, p.Detail, "5")
	require.Equal(t, "5", h.scalar(t, testkit.TenantStolica,
		`SELECT count(*)::text FROM licenses WHERE status = 'assigned'`))

	// Освобождаем место и проверяем, что повторное назначение не занимает второе.
	var reviewerLicense string
	for _, l := range h.licenses(t, testkit.TenantStolica, admin) {
		if l.UserID == testkit.UserReviewer && l.Status == testkit.LicenseAssigned {
			reviewerLicense = l.ID
		}
	}
	require.NotEmpty(t, reviewerLicense)
	status, raw = h.do(t, http.MethodDelete,
		"/internal/v1/tenants/"+testkit.TenantStolica+"/licenses/"+reviewerLicense, nil,
		admin.headers(testkit.TenantStolica))
	require.Equal(t, http.StatusNoContent, status, string(raw))

	status, raw = h.assignLicense(t, testkit.TenantStolica, extra[0], admin)
	require.Equal(t, http.StatusConflict, status, string(raw))
	require.Equal(t, "license_already_assigned", decode[problem](t, raw).Code)

	status, raw = h.assignLicense(t, testkit.TenantStolica, sixth.ID, admin)
	require.Equal(t, http.StatusCreated, status, string(raw))

	// Повторный отзыв идемпотентен.
	status, _ = h.do(t, http.MethodDelete,
		"/internal/v1/tenants/"+testkit.TenantStolica+"/licenses/"+reviewerLicense, nil,
		admin.headers(testkit.TenantStolica))
	require.Equal(t, http.StatusNoContent, status)
}

func TestControlLicenseRequiredForProtectedActions(t *testing.T) {
	h := newHarness(t)
	admin := asUser(testkit.UserOrgAdmin, testkit.RoleOrgAdmin)

	before := h.authorize(t, testkit.UserAppraiser, testkit.TenantStolica, "project.write", "")
	require.True(t, before.Allow)
	require.Equal(t, testkit.LicenseAssigned, before.LicenseStatus)

	var licenseID string
	for _, l := range h.licenses(t, testkit.TenantStolica, admin) {
		if l.UserID == testkit.UserAppraiser && l.Status == testkit.LicenseAssigned {
			licenseID = l.ID
		}
	}
	require.NotEmpty(t, licenseID)
	status, raw := h.do(t, http.MethodDelete,
		"/internal/v1/tenants/"+testkit.TenantStolica+"/licenses/"+licenseID, nil,
		admin.headers(testkit.TenantStolica))
	require.Equal(t, http.StatusNoContent, status, string(raw))

	after := h.authorize(t, testkit.UserAppraiser, testkit.TenantStolica, "project.write", "")
	require.False(t, after.Allow)
	require.Equal(t, testkit.ReasonLicenseRequired, after.Reason)
	require.Equal(t, testkit.LicenseNone, after.LicenseStatus)

	// Административные действия лицензию не требуют.
	require.True(t, h.authorize(t, testkit.UserOrgAdmin, testkit.TenantStolica, "license.manage", "").Allow)

	// Возврат лицензии восстанавливает доступ.
	status, raw = h.assignLicense(t, testkit.TenantStolica, testkit.UserAppraiser, admin)
	require.Equal(t, http.StatusCreated, status, string(raw))
	require.True(t, h.authorize(t, testkit.UserAppraiser, testkit.TenantStolica, "project.write", "").Allow)
}

func TestControlQuotaIdempotencyAndLimits(t *testing.T) {
	h := newHarness(t)
	admin := asUser(testkit.UserOrgAdmin, testkit.RoleOrgAdmin)

	// Уменьшаем лимит тарифа, чтобы проверить границу без больших чисел.
	var original string
	require.NoError(t, h.pool.QueryRow(context.Background(),
		`SELECT quota::text FROM plans WHERE code = 'standard'`).Scan(&original))
	t.Cleanup(func() {
		_, err := h.pool.Exec(context.Background(),
			`UPDATE plans SET quota = $1::jsonb WHERE code = 'standard'`, original)
		require.NoError(t, err)
	})
	h.exec(t, `UPDATE plans SET quota = jsonb_set(quota, '{market.import.rows}', '"1500"') WHERE code = 'standard'`)

	reserve := func(units, key string) (int, []byte) {
		return h.do(t, http.MethodPost, "/internal/v1/quota/reservations", map[string]any{
			"tenant_id": testkit.TenantStolica, "operation": "market.import.rows",
			"units": units, "idempotency_key": key,
		}, admin.headers(testkit.TenantStolica))
	}
	commit := func(id string) (int, []byte) {
		return h.do(t, http.MethodPost, "/internal/v1/quota/commit", map[string]any{
			"tenant_id": testkit.TenantStolica, "reservation_id": id,
		}, admin.headers(testkit.TenantStolica))
	}

	status, raw := reserve("1000", "batch-0001")
	require.Equal(t, http.StatusCreated, status, string(raw))
	first := decode[reservationView](t, raw)
	require.Equal(t, testkit.StateReserved, first.State)
	require.False(t, first.IdempotentReplay)
	require.Equal(t, "1000", first.Quota.Reserved)
	require.Equal(t, "0", first.Quota.Used)

	// Повтор с тем же ключом: тот же reservation_id, без второго списания.
	status, raw = reserve("1000", "batch-0001")
	require.Equal(t, http.StatusOK, status, string(raw))
	second := decode[reservationView](t, raw)
	require.True(t, second.IdempotentReplay)
	require.Equal(t, first.ReservationID, second.ReservationID)
	require.Equal(t, "1000", second.Quota.Reserved)
	require.Equal(t, "1", h.scalar(t, testkit.TenantStolica,
		`SELECT count(*)::text FROM quota_reservations WHERE idempotency_key = 'batch-0001'`))
	require.Equal(t, "1", h.scalar(t, testkit.TenantStolica,
		`SELECT count(*)::text FROM usage_ledger WHERE reservation_id = $1::uuid AND event = 'reserve'`,
		first.ReservationID))

	status, raw = commit(first.ReservationID)
	require.Equal(t, http.StatusOK, status, string(raw))
	committed := decode[reservationView](t, raw)
	require.Equal(t, testkit.StateCommitted, committed.State)
	require.Equal(t, "1000", committed.CommittedUnits)
	require.Equal(t, "1000", committed.Quota.Used)
	require.Equal(t, "0", committed.Quota.Reserved)

	// Повторный commit не списывает второй раз.
	status, raw = commit(first.ReservationID)
	require.Equal(t, http.StatusOK, status, string(raw))
	replay := decode[reservationView](t, raw)
	require.True(t, replay.IdempotentReplay)
	require.Equal(t, "1000", replay.Quota.Used)
	require.Equal(t, "1", h.scalar(t, testkit.TenantStolica,
		`SELECT count(*)::text FROM usage_ledger WHERE reservation_id = $1::uuid AND event = 'commit'`,
		first.ReservationID))

	status, raw = reserve("400", "batch-0002")
	require.Equal(t, http.StatusCreated, status, string(raw))
	secondRes := decode[reservationView](t, raw)

	status, raw = reserve("200", "batch-0003")
	require.Equal(t, http.StatusConflict, status, string(raw))
	require.Equal(t, "quota_exceeded", decode[problem](t, raw).Code)
	require.Equal(t, "0", h.scalar(t, testkit.TenantStolica,
		`SELECT count(*)::text FROM quota_reservations WHERE idempotency_key = 'batch-0003'`),
		"при отказе резервирование не создаётся")

	// Освобождение возвращает неизрасходованный резерв.
	status, raw = h.do(t, http.MethodPost, "/internal/v1/quota/release", map[string]any{
		"tenant_id": testkit.TenantStolica, "reservation_id": secondRes.ReservationID,
	}, admin.headers(testkit.TenantStolica))
	require.Equal(t, http.StatusOK, status, string(raw))
	released := decode[reservationView](t, raw)
	require.Equal(t, testkit.StateReleased, released.State)
	require.Equal(t, "0", released.Quota.Reserved)
	require.Equal(t, "1000", released.Quota.Used)

	// Ровно до лимита — можно, на единицу больше — нельзя.
	status, raw = reserve("500", "batch-0004")
	require.Equal(t, http.StatusCreated, status, string(raw))
	fourth := decode[reservationView](t, raw)
	require.Equal(t, "500", fourth.Quota.Reserved)
	require.Equal(t, "0", fourth.Quota.Remaining)
	status, raw = reserve("1", "batch-0005")
	require.Equal(t, http.StatusConflict, status, string(raw))

	// Освобождённое резервирование нельзя подтвердить.
	status, raw = commit(secondRes.ReservationID)
	require.Equal(t, http.StatusConflict, status, string(raw))
	require.Equal(t, "reservation_released", decode[problem](t, raw).Code)
}

func TestControlEntitlements(t *testing.T) {
	h := newHarness(t)
	admin := asUser(testkit.UserOrgAdmin, testkit.RoleOrgAdmin)

	ent := h.entitlements(t, testkit.TenantStolica, testkit.UserAppraiser, admin)
	require.Equal(t, testkit.TenantStolica, ent.TenantID)
	require.Equal(t, "standard", ent.Plan.Code)
	require.Equal(t, 5, ent.Plan.Seats)
	require.Equal(t, testkit.LicenseAssigned, ent.License.Status)
	require.Equal(t, 2, ent.Licenses.Assigned)

	require.NotEmpty(t, ent.Quotas)
	byOp := map[string]quotaView{}
	for _, q := range ent.Quotas {
		byOp[q.Operation] = q
	}
	require.Contains(t, byOp, "market.import.rows")
	require.Equal(t, "500000", byOp["market.import.rows"].Limit)
	require.Equal(t, "0", byOp["market.import.rows"].Used)

	// Подстановка чужого tenant при активной организации в заголовке — 403.
	status, raw := h.do(t, http.MethodGet,
		"/internal/v1/entitlements?tenant_id="+testkit.TenantBalt+"&user_id="+testkit.UserAppraiser,
		nil, admin.headers(testkit.TenantStolica))
	require.Equal(t, http.StatusForbidden, status, string(raw))
}

func TestControlAuditTraceAndAppendOnly(t *testing.T) {
	h := newHarness(t)
	admin := asUser(testkit.UserOrgAdmin, testkit.RoleOrgAdmin)

	status, raw := h.assignLicense(t, testkit.TenantStolica, testkit.UserOrgAdmin, admin)
	require.Equal(t, http.StatusCreated, status, string(raw))

	status, raw = h.do(t, http.MethodGet,
		"/internal/v1/audit?tenant_id="+testkit.TenantStolica+"&limit=50", nil,
		admin.headers(testkit.TenantStolica))
	require.Equal(t, http.StatusOK, status, string(raw))
	var resp struct {
		Items []auditView `json:"items"`
	}
	require.NoError(t, json.Unmarshal(raw, &resp))

	var assign *auditView
	for i := range resp.Items {
		if resp.Items[i].Action == "license.assign" {
			assign = &resp.Items[i]
			break
		}
	}
	require.NotNil(t, assign, "аудит должен содержать license.assign")
	require.Equal(t, testkit.TenantStolica, assign.TenantID)
	require.Equal(t, testkit.UserOrgAdmin, assign.ActorID)
	require.Equal(t, testkit.AuditSuccess, assign.Result)
	require.Equal(t, testRequestID, assign.RequestID, "trace/request id обязателен")

	// Отказ авторизации фиксируется как deny.
	denied := h.authorize(t, testkit.UserAppraiser, testkit.TenantBalt, "project.read", "")
	require.False(t, denied.Allow)
	require.Equal(t, "1", h.scalar(t, testkit.TenantBalt,
		`SELECT count(*)::text FROM audit_events WHERE action = 'authorize.deny' AND reason = $1`,
		testkit.ReasonMembershipRequired))

	// Append-only: UPDATE/DELETE запрещены триггером (в tenant-контексте).
	require.Error(t, h.execTenant(testkit.TenantStolica,
		`UPDATE audit_events SET result = 'failure' WHERE id = $1`, assign.ID),
		"audit_events должен быть append-only")
	require.Error(t, h.execTenant(testkit.TenantStolica,
		`DELETE FROM audit_events WHERE id = $1`, assign.ID),
		"audit_events должен быть append-only")
}

// ---------------------------------------------------------------- utils

func sortStrings(in []string) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j] < in[j-1]; j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}
