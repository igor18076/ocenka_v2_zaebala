//go:build integration

// Интеграционные тесты хранилища valuation против реального PostgreSQL.
// Запуск: VALUATION_TEST_MIGRATE_DB_URL=... VALUATION_TEST_DB_URL=... go test -tags integration ./services/valuation/internal/store/
package store

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"ocenka/libs/go/pgdb"
	"ocenka/services/valuation"
	"ocenka/services/valuation/internal/methodology"
)

func testDSNs(t *testing.T) (runtimeDSN, ownerDSN string) {
	t.Helper()
	runtimeDSN = os.Getenv("VALUATION_TEST_DB_URL")
	ownerDSN = os.Getenv("VALUATION_TEST_MIGRATE_DB_URL")
	if runtimeDSN == "" || ownerDSN == "" {
		t.Skip("VALUATION_TEST_DB_URL / VALUATION_TEST_MIGRATE_DB_URL не заданы: тест пропущен")
	}
	return runtimeDSN, ownerDSN
}

func migrateAndSync(t *testing.T, ownerDSN string) *methodology.Catalog {
	t.Helper()
	ctx := context.Background()
	_, err := pgdb.Migrate(ctx, ownerDSN, valuation.Migrations, "migrations", pgdb.LockKey("valuation"))
	require.NoError(t, err)
	cat, err := methodology.DefaultCatalog()
	require.NoError(t, err)
	_, err = SyncCatalog(ctx, ownerDSN, cat.Definitions())
	require.NoError(t, err)
	return cat
}

func seedInput(t *testing.T) methodology.Input {
	t.Helper()
	raw, err := os.ReadFile("../../../../../tests/fixtures/valuation/seed-input.json")
	require.NoError(t, err)
	var in methodology.Input
	require.NoError(t, json.Unmarshal(raw, &in))
	return in
}

func cleanupTenant(t *testing.T, ownerDSN string, tenant uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, ownerDSN)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(ctx, `SELECT set_config('app.tenant_id', $1, false)`, tenant.String())
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `DELETE FROM calculation_steps WHERE tenant_id = $1`, tenant)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `DELETE FROM calculations WHERE tenant_id = $1`, tenant)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `DELETE FROM input_snapshots WHERE tenant_id = $1`, tenant)
	require.NoError(t, err)
}

func TestSyncCatalogIsIdempotentAndImmutable(t *testing.T) {
	_, ownerDSN := testDSNs(t)
	ctx := context.Background()
	cat := migrateAndSync(t, ownerDSN)

	created, err := SyncCatalog(ctx, ownerDSN, cat.Definitions())
	require.NoError(t, err)
	require.Equal(t, 0, created, "повторная синхронизация не создаёт версии")

	defs := cat.Definitions()
	tampered := make([]methodology.Definition, len(defs))
	copy(tampered, defs)
	tampered[0].Checksum = "0000000000000000000000000000000000000000000000000000000000000000"
	_, err = SyncCatalog(ctx, ownerDSN, tampered)
	require.Error(t, err, "изменение checksum без новой версии должно быть отвергнуто")
}

func TestSaveIsIdempotentAndTenantIsolated(t *testing.T) {
	runtimeDSN, ownerDSN := testDSNs(t)
	ctx := context.Background()
	migrateAndSync(t, ownerDSN)

	pool, err := pgdb.Open(ctx, runtimeDSN, 4)
	require.NoError(t, err)
	defer pool.Close()

	engine, err := methodology.NewEngine()
	require.NoError(t, err)
	st := NewPG(pool)

	tenantA, tenantB := uuid.New(), uuid.New()
	defer cleanupTenant(t, ownerDSN, tenantA)
	defer cleanupTenant(t, ownerDSN, tenantB)

	in := seedInput(t)
	hash, err := methodology.InputHash(in)
	require.NoError(t, err)
	outcome, err := engine.Compute(methodology.MethodCombined, 1, in)
	require.NoError(t, err)

	req := SaveRequest{
		TenantID:      tenantA,
		MethodCode:    methodology.MethodCombined,
		MethodVersion: 1,
		InputHash:     hash,
		Input:         in,
		Status:        StatusComputed,
		Outcome:       outcome,
	}
	recA, created, err := st.Save(ctx, req)
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, "25267216", recA.Result.Value.String())

	recA2, created, err := st.Save(ctx, req)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, recA.ID, recA2.ID)

	loaded, err := st.Calculation(ctx, tenantA, recA.ID)
	require.NoError(t, err)
	require.NotEmpty(t, loaded.Steps)
	require.NotNil(t, loaded.Input)

	_, err = st.Calculation(ctx, tenantB, recA.ID)
	require.ErrorIs(t, err, ErrNotFound)

	// Без tenant-контекста RLS не отдаёт строки.
	var count int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM calculations WHERE id = $1`, recA.ID).Scan(&count))
	require.Equal(t, 0, count)
}

func TestSaveWithInboxDeduplicates(t *testing.T) {
	runtimeDSN, ownerDSN := testDSNs(t)
	ctx := context.Background()
	migrateAndSync(t, ownerDSN)

	pool, err := pgdb.Open(ctx, runtimeDSN, 4)
	require.NoError(t, err)
	defer pool.Close()

	engine, err := methodology.NewEngine()
	require.NoError(t, err)
	st := NewPG(pool)

	tenant := uuid.New()
	defer cleanupTenant(t, ownerDSN, tenant)
	defer func() {
		conn, cerr := pgx.Connect(context.Background(), ownerDSN)
		if cerr == nil {
			_, _ = conn.Exec(context.Background(), `DELETE FROM inbox WHERE message_id = $1`, "44444444-4444-4444-4444-444444444444")
			_ = conn.Close(context.Background())
		}
	}()

	in := seedInput(t)
	hash, err := methodology.InputHash(in)
	require.NoError(t, err)
	outcome, err := engine.Compute(methodology.MethodIncome, 1, in)
	require.NoError(t, err)

	req := SaveRequest{
		TenantID:      tenant,
		MethodCode:    methodology.MethodIncome,
		MethodVersion: 1,
		InputHash:     hash,
		Input:         in,
		Status:        StatusComputed,
		Outcome:       outcome,
		Inbox:         &InboxRef{MessageID: "44444444-4444-4444-4444-444444444444", Consumer: "valuation"},
	}
	_, created, err := st.Save(ctx, req)
	require.NoError(t, err)
	require.True(t, created)

	_, _, err = st.Save(ctx, req)
	require.ErrorIs(t, err, ErrDuplicate)
}
