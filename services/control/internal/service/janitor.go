package service

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"ocenka/services/control/internal/db"
)

// RunJanitor периодически отзывает истёкшие сессии и чистит журнал неудачных
// входов. RLS не позволяет обновлять сессии всех организаций одной командой,
// поэтому организации обходятся по списку.
func (s *Service) RunJanitor(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.JanitorOnce(ctx); err != nil {
				s.log.Warn("janitor failed", "error", err)
			}
		}
	}
}

// JanitorOnce выполняет один проход обслуживания.
func (s *Service) JanitorOnce(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT id::text FROM tenants ORDER BY id`)
	if err != nil {
		return fmt.Errorf("janitor list tenants: %w", err)
	}
	var tenantIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		tenantIDs = append(tenantIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, tenantID := range tenantIDs {
		if err := db.InTenant(ctx, s.pool, tenantID, "", func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `
				UPDATE sessions SET revoked_at = now(), revoke_reason = 'expired'
				WHERE tenant_id = $1::uuid AND revoked_at IS NULL AND expires_at <= now()`, tenantID); err != nil {
				return err
			}
			return nil
		}); err != nil {
			return fmt.Errorf("janitor sessions: %w", err)
		}
	}

	// Журнал неудачных входов не tenant-owned: храним 30 дней.
	if _, err := s.pool.Exec(ctx, `
		DELETE FROM login_failures WHERE occurred_at < now() - interval '30 days'`); err != nil {
		return fmt.Errorf("janitor login failures: %w", err)
	}
	s.limiter.Sweep()
	return nil
}
