//go:build integration

// Интеграционные тесты valuation против реального PostgreSQL / запущенного
// сервиса. Используют только публичные пакеты (libs/go, services/valuation,
// pgx), поэтому лежат вне каталога internal.
//
// Окружение:
//
//	VALUATION_TEST_MIGRATE_DB_URL — owner DSN (роль ocenka_valuation_owner)
//	VALUATION_TEST_DB_URL         — runtime DSN (роль ocenka_valuation)
//	VALUATION_TEST_BASE_URL       — опционально: адрес запущенного сервиса,
//	                                например http://127.0.0.1:8084
//	VALUATION_TEST_SERVICE_TOKEN  — INTERNAL_SERVICE_TOKEN сервиса
//
// Без DSN тесты пропускаются. В среде разработки агента Docker недоступен,
// поэтому фактический прогон этих тестов НЕ выполнялся (см. отчёт).
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"ocenka/libs/go/pgdb"
	"ocenka/services/valuation"
)

func envOrSkip(t *testing.T) (runtimeDSN, ownerDSN string) {
	t.Helper()
	runtimeDSN = os.Getenv("VALUATION_TEST_DB_URL")
	ownerDSN = os.Getenv("VALUATION_TEST_MIGRATE_DB_URL")
	if runtimeDSN == "" || ownerDSN == "" {
		t.Skip("VALUATION_TEST_DB_URL / VALUATION_TEST_MIGRATE_DB_URL не заданы: интеграционный тест пропущен")
	}
	return runtimeDSN, ownerDSN
}

// TestMigrationsCreateValuationSchema проверяет, что встроенные миграции
// создают схему, включая RLS с FORCE и политики тенанта.
func TestMigrationsCreateValuationSchema(t *testing.T) {
	_, ownerDSN := envOrSkip(t)
	ctx := context.Background()

	applied, err := pgdb.Migrate(ctx, ownerDSN, valuation.Migrations, "migrations", pgdb.LockKey("valuation"))
	require.NoError(t, err)
	t.Logf("applied migrations: %v", applied)

	conn, err := pgx.Connect(ctx, ownerDSN)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()

	for _, table := range []string{"methods", "method_versions", "input_snapshots", "calculations", "calculation_steps", "outbox", "inbox"} {
		var exists *string
		require.NoError(t, conn.QueryRow(ctx, `SELECT to_regclass($1)::text`, table).Scan(&exists))
		require.NotNil(t, exists, "таблица %s не создана", table)
	}

	// RLS включена и принудительна для tenant-owned таблиц.
	for _, table := range []string{"input_snapshots", "calculations", "calculation_steps"} {
		var enabled, forced bool
		require.NoError(t, conn.QueryRow(ctx, `
SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = to_regclass($1)`, table).
			Scan(&enabled, &forced))
		require.True(t, enabled, "RLS не включена для %s", table)
		require.True(t, forced, "FORCE RLS не включён для %s", table)
	}

	// outbox/inbox намеренно без RLS: их читает relay вне tenant-транзакции.
	var outboxRLS bool
	require.NoError(t, conn.QueryRow(ctx, `SELECT relrowsecurity FROM pg_class WHERE oid = to_regclass('outbox')`).Scan(&outboxRLS))
	require.False(t, outboxRLS)
}

// TestRLSHidesForeignTenantRows проверяет изоляцию на уровне runtime-роли.
func TestRLSHidesForeignTenantRows(t *testing.T) {
	runtimeDSN, ownerDSN := envOrSkip(t)
	ctx := context.Background()

	runtimeConn, err := pgx.Connect(ctx, runtimeDSN)
	require.NoError(t, err)
	defer func() { _ = runtimeConn.Close(context.Background()) }()

	ownerConn, err := pgx.Connect(ctx, ownerDSN)
	require.NoError(t, err)
	defer func() { _ = ownerConn.Close(context.Background()) }()

	tenantA := uuid.New()
	tenantB := uuid.New()
	snapshotID := uuid.New()
	hash := fmt.Sprintf("%064d", 0)

	// Вставка снимка в контексте тенанта A (runtime-роль).
	tx, err := runtimeConn.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantA.String())
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `
INSERT INTO input_snapshots (id, tenant_id, input_hash, payload)
VALUES ($1, $2, $3, '{}'::jsonb)`, snapshotID, tenantA, hash)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))

	defer func() {
		for _, tenant := range []uuid.UUID{tenantA, tenantB} {
			_, _ = ownerConn.Exec(context.Background(), `SELECT set_config('app.tenant_id', $1, false)`, tenant.String())
			_, _ = ownerConn.Exec(context.Background(), `DELETE FROM input_snapshots WHERE tenant_id = $1`, tenant)
		}
	}()

	// Тенант A видит свой снимок.
	var count int
	tx, err = runtimeConn.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantA.String())
	require.NoError(t, err)
	require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM input_snapshots WHERE id = $1`, snapshotID).Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, tx.Rollback(ctx))

	// Тенант B — не видит.
	tx, err = runtimeConn.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantB.String())
	require.NoError(t, err)
	require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM input_snapshots WHERE id = $1`, snapshotID).Scan(&count))
	require.Equal(t, 0, count)
	require.NoError(t, tx.Rollback(ctx))

	// Без контекста — не видит.
	require.NoError(t, runtimeConn.QueryRow(ctx, `SELECT count(*) FROM input_snapshots WHERE id = $1`, snapshotID).Scan(&count))
	require.Equal(t, 0, count)
}

// TestHTTPGoldenAgainstRunningService — сквозная проверка запущенного сервиса:
// POST → 201, повтор → 200 (идемпотентность), verify → match.
func TestHTTPGoldenAgainstRunningService(t *testing.T) {
	baseURL := os.Getenv("VALUATION_TEST_BASE_URL")
	token := os.Getenv("VALUATION_TEST_SERVICE_TOKEN")
	if baseURL == "" || token == "" {
		t.Skip("VALUATION_TEST_BASE_URL / VALUATION_TEST_SERVICE_TOKEN не заданы: HTTP-проверка пропущена")
	}
	tenant := uuid.New()

	input, err := os.ReadFile("../../tests/fixtures/valuation/seed-input.json")
	require.NoError(t, err)
	body := fmt.Sprintf(`{"method_code":"combined.real_estate.v1","input":%s}`, string(input))

	client := &http.Client{Timeout: 10 * time.Second}
	do := func(method, path string, payload []byte) (*http.Response, []byte) {
		req, err := http.NewRequest(method, baseURL+path, bytes.NewReader(payload))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Tenant-Id", tenant.String())
		req.Header.Set("X-Permissions", "calculation.run")
		req.Header.Set("X-Caller-Service", "core")
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, err = buf.ReadFrom(resp.Body)
		require.NoError(t, err)
		return resp, buf.Bytes()
	}

	resp, payload := do(http.MethodPost, "/internal/v1/calculations", []byte(body))
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(payload))
	var created struct {
		ID    string `json:"id"`
		Value string `json:"value"`
		Steps []struct {
			Code string `json:"code"`
		} `json:"steps"`
	}
	require.NoError(t, json.Unmarshal(payload, &created))
	require.Equal(t, "25267216", created.Value, "golden: 60/10/30 → 25 267 216")
	require.NotEmpty(t, created.Steps)

	resp, payload = do(http.MethodPost, "/internal/v1/calculations", []byte(body))
	require.Equal(t, http.StatusOK, resp.StatusCode, string(payload))
	require.Equal(t, "true", resp.Header.Get("X-Idempotent-Replay"))

	resp, payload = do(http.MethodPost, "/internal/v1/calculations/verify",
		[]byte(fmt.Sprintf(`{"calculation_id":%q}`, created.ID)))
	require.Equal(t, http.StatusOK, resp.StatusCode, string(payload))
	var verified struct {
		Match       bool  `json:"match"`
		Differences []any `json:"differences"`
	}
	require.NoError(t, json.Unmarshal(payload, &verified))
	require.True(t, verified.Match)
	require.Empty(t, verified.Differences)

	resp, payload = do(http.MethodGet, "/internal/v1/methods", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(payload))
}
