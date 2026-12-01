// Package pgstore — доступ к PostgreSQL ocenka_market: источники, партии,
// checkpoint'ы, манифесты, агрегаты ошибок, watermark публикации, справочник
// территорий (PostGIS) и реестр ML-датасетов.
//
// Все операции над tenant-owned таблицами выполняются в транзакции с
// установленным app.tenant_id (RLS enforced). Полного массива наблюдений в
// PostgreSQL нет — только метаданные.
package pgstore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ocenka/libs/go/pgdb"
	"ocenka/services/market/migrations"
)

// ErrNotFound — запись не найдена.
var ErrNotFound = errors.New("not found")

// ErrLeaseLost — worker потерял lease/fencing: писать нельзя.
var ErrLeaseLost = errors.New("lease lost")

// Store — обёртка над пулом PostgreSQL.
type Store struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

// Open создаёт пул.
func Open(ctx context.Context, dsn string, maxConns int32, log *slog.Logger) (*Store, error) {
	pool, err := pgdb.Open(ctx, dsn, maxConns)
	if err != nil {
		return nil, err
	}
	return &Store{pool: pool, log: log}, nil
}

// Close закрывает пул.
func (s *Store) Close() {
	if s != nil && s.pool != nil {
		s.pool.Close()
	}
}

// Pool возвращает пул (только для служебных проверок).
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Ping проверяет доступность БД.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Migrate применяет forward-only миграции PostgreSQL под owner-ролью.
func Migrate(ctx context.Context, dsn string, log *slog.Logger) ([]string, error) {
	applied, err := pgdb.Migrate(ctx, dsn, migrations.Postgres, migrations.PostgresDir, pgdb.LockKey("market"))
	if err != nil {
		return nil, err
	}
	if log != nil {
		log.Info("postgres migrations applied", "count", len(applied), "versions", applied)
	}
	return applied, nil
}

// withTenant выполняет fn в транзакции с tenant/actor-контекстом для RLS.
func (s *Store) withTenant(ctx context.Context, tenantID, actorID string, fn func(context.Context, pgx.Tx) error) error {
	return pgdb.Tenant(ctx, s.pool, tenantID, actorID, fn)
}

// healthCheckTimeout ограничивает служебные запросы.
const healthCheckTimeout = 5 * time.Second

// Ready проверяет готовность PostgreSQL.
func (s *Store) Ready(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, healthCheckTimeout)
	defer cancel()
	if err := s.pool.Ping(cctx); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	return nil
}

func mapErr(err error, what string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return fmt.Errorf("%s: %w", what, err)
}
