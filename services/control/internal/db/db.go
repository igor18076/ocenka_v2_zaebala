// Package db — тонкий слой доступа к PostgreSQL для Control Service:
// транзакции с tenant/actor-контекстом (RLS), разбор decimal и nullable-полей.
// Никакой ORM и никакой конкатенации пользовательских значений в SQL.
package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

// Querier — общий интерфейс пула и транзакции.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ErrNotFound — строка не найдена.
var ErrNotFound = errors.New("not found")

// InTx выполняет fn в транзакции.
func InTx(ctx context.Context, pool *pgxpool.Pool, fn func(context.Context, pgx.Tx) error) error {
	_, err := InTxValue(ctx, pool, func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, fn(ctx, tx)
	})
	return err
}

// InTxValue выполняет fn в транзакции и возвращает значение.
func InTxValue[T any](ctx context.Context, pool *pgxpool.Pool, fn func(context.Context, pgx.Tx) (T, error)) (T, error) {
	var zero T
	tx, err := pool.Begin(ctx)
	if err != nil {
		return zero, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	v, err := fn(ctx, tx)
	if err != nil {
		return zero, err
	}
	if err := tx.Commit(ctx); err != nil {
		return zero, fmt.Errorf("commit tx: %w", err)
	}
	return v, nil
}

// InTenant выполняет fn в транзакции с выставленным app.tenant_id (RLS).
func InTenant(ctx context.Context, pool *pgxpool.Pool, tenantID, actorID string, fn func(context.Context, pgx.Tx) error) error {
	_, err := InTenantValue(ctx, pool, tenantID, actorID, func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, fn(ctx, tx)
	})
	return err
}

// InTenantValue выполняет fn в транзакции с tenant/actor контекстом и
// возвращает значение.
func InTenantValue[T any](ctx context.Context, pool *pgxpool.Pool, tenantID, actorID string, fn func(context.Context, pgx.Tx) (T, error)) (T, error) {
	return InTxValue(ctx, pool, func(ctx context.Context, tx pgx.Tx) (T, error) {
		if err := SetTenant(ctx, tx, tenantID); err != nil {
			var zero T
			return zero, err
		}
		if actorID != "" {
			if err := SetActor(ctx, tx, actorID); err != nil {
				var zero T
				return zero, err
			}
		}
		return fn(ctx, tx)
	})
}

// SetTenant задаёт app.tenant_id локально для текущей транзакции.
func SetTenant(ctx context.Context, tx pgx.Tx, tenantID string) error {
	if tenantID == "" {
		return fmt.Errorf("tenant id is required")
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
		return fmt.Errorf("set app.tenant_id: %w", err)
	}
	return nil
}

// SetActor задаёт app.actor_id локально для текущей транзакции.
func SetActor(ctx context.Context, tx pgx.Tx, actorID string) error {
	if actorID == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.actor_id', $1, true)", actorID); err != nil {
		return fmt.Errorf("set app.actor_id: %w", err)
	}
	return nil
}

// SetUser задаёт app.user_id (RLS-политика «свои членства/лицензии»).
func SetUser(ctx context.Context, tx pgx.Tx, userID string) error {
	if userID == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.user_id', $1, true)", userID); err != nil {
		return fmt.Errorf("set app.user_id: %w", err)
	}
	return nil
}

// SetSessionLookup включает/выключает узкую RLS-политику поиска сессии по
// хешу токена (только SELECT, только внутри транзакции).
func SetSessionLookup(ctx context.Context, tx pgx.Tx, enabled bool) error {
	value := "off"
	if enabled {
		value = "on"
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.session_lookup', $1, true)", value); err != nil {
		return fmt.Errorf("set app.session_lookup: %w", err)
	}
	return nil
}

// UUID нормализует и валидирует UUID-строку.
func UUID(raw string) (string, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid uuid %q: %w", raw, err)
	}
	if id == uuid.Nil {
		return "", fmt.Errorf("nil uuid is not allowed")
	}
	return id.String(), nil
}

// Dec разбирает decimal-строку из БД (numeric::text). Пустая строка — ноль.
func Dec(raw string) decimal.Decimal {
	if raw == "" {
		return decimal.Zero
	}
	d, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Zero
	}
	return d
}

// DecP разбирает decimal-строку; nil при ошибке или пустом значении.
func DecP(raw string) *decimal.Decimal {
	if raw == "" {
		return nil
	}
	d, err := decimal.NewFromString(raw)
	if err != nil {
		return nil
	}
	return &d
}

// Text превращает nullable text в *string.
func Text(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	v := t.String
	return &v
}

// Time превращает nullable timestamptz в *time.Time.
func Time(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

// IsUniqueViolation сообщает о конфликте уникального индекса.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	return false
}

// IsCheckViolation сообщает о нарушении CHECK-ограничения.
func IsCheckViolation(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23514"
	}
	return false
}

// MetadataJSON — тип для передачи jsonb-параметра.
type MetadataJSON []byte

// Value реализует driver.Valuer для jsonb-параметра.
func (m MetadataJSON) Value() (any, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	return string(m), nil
}
