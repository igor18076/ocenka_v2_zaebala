package ads

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// TestUpsertChecksNoOrphanListing — интеграционный тест против реальной
// PostgreSQL (запускается только при OCENKA_TEST_DB_URL). Проверяет
// первопричину orphan listings: checkfeed для неизвестного объявления
// сохраняет проверку с listing_id = NULL и НЕ создаёт ads_listings; для
// известного — привязывает проверку и обновляет last_check_at.
func TestUpsertChecksNoOrphanListing(t *testing.T) {
	dsn := os.Getenv("OCENKA_TEST_DB_URL")
	if dsn == "" {
		t.Skip("OCENKA_TEST_DB_URL не задан — интеграционный тест пропущен")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	require.NoError(t, err)
	defer pool.Close()
	store := NewStore(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))

	const src = 999
	unknown := "test-orphan-" + uuid.NewString()
	known := "test-linked-" + uuid.NewString()
	defer func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM ads_actual_checks WHERE source_id=$1 AND avitoid = ANY($2)`, src, []string{unknown, known})
		_, _ = pool.Exec(context.Background(), `DELETE FROM ads_listings WHERE source_id=$1 AND avitoid = ANY($2)`, src, []string{unknown, known})
	}()

	now := time.Now().UTC().Truncate(time.Second)
	n, err := store.UpsertChecks(ctx, []Check{{
		SourceID: src, Avitoid: unknown, ProviderID: "1", IsActual: true,
		CheckedAt: now, APITime: now.Format(time.RFC3339), Raw: map[string]any{"id": 1},
	}})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	var listingCount int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM ads_listings WHERE source_id=$1 AND avitoid=$2`, src, unknown).Scan(&listingCount))
	require.Zero(t, listingCount, "checkfeed не должен создавать ads_listings для неизвестного объявления")

	var linked *uuid.UUID
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT listing_id FROM ads_actual_checks WHERE source_id=$1 AND avitoid=$2 AND checked_at=$3`,
		src, unknown, now).Scan(&linked))
	require.Nil(t, linked, "проверка неизвестного объявления должна иметь listing_id=NULL")

	// Известное объявление: проверка привязывается, listing обновляется.
	var knownID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO ads_listings (source_id, avitoid) VALUES ($1,$2) RETURNING id`, src, known).Scan(&knownID))
	n, err = store.UpsertChecks(ctx, []Check{{
		SourceID: src, Avitoid: known, ProviderID: "2", IsActual: true,
		CheckedAt: now, APITime: now.Format(time.RFC3339), Raw: map[string]any{"id": 2},
	}})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	require.NoError(t, pool.QueryRow(ctx,
		`SELECT listing_id FROM ads_actual_checks WHERE source_id=$1 AND avitoid=$2 AND checked_at=$3`,
		src, known, now).Scan(&linked))
	require.NotNil(t, linked)
	require.Equal(t, knownID, *linked)
	var checkAt *time.Time
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT last_check_at FROM ads_listings WHERE id=$1`, knownID).Scan(&checkAt))
	require.NotNil(t, checkAt)
}
