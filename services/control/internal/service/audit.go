package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"ocenka/libs/go/httpx"
	"ocenka/services/control/internal/db"
)

// ListAudit возвращает журнал платформенных действий организации
// (append-only, только чтение).
func (s *Service) ListAudit(ctx context.Context, tenantID string, limit int, beforeID int64) ([]AuditView, error) {
	id, err := db.UUID(tenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return db.InTenantValue(ctx, s.pool, id, "", func(ctx context.Context, tx pgx.Tx) ([]AuditView, error) {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id::text, actor_id::text, action,
			       coalesce(target_type, ''), coalesce(target_id, ''),
			       result, coalesce(reason, ''), coalesce(correlation_id, ''),
			       coalesce(request_id, ''), metadata::text, created_at
			FROM audit_events
			WHERE tenant_id = $1::uuid AND ($2::bigint = 0 OR id < $2::bigint)
			ORDER BY id DESC
			LIMIT $3`, id, beforeID, limit)
		if err != nil {
			return nil, internalErr(fmt.Errorf("list audit: %w", err))
		}
		defer rows.Close()

		out := make([]AuditView, 0, limit)
		for rows.Next() {
			var (
				v     AuditView
				actor pgtype.Text
				meta  string
			)
			if err := rows.Scan(&v.ID, &v.TenantID, &actor, &v.Action,
				&v.TargetType, &v.TargetID, &v.Result, &v.Reason,
				&v.CorrelationID, &v.RequestID, &meta, &v.CreatedAt); err != nil {
				return nil, internalErr(fmt.Errorf("scan audit: %w", err))
			}
			v.ActorID = db.Text(actor)
			v.Metadata = map[string]any{}
			if meta != "" {
				if err := json.Unmarshal([]byte(meta), &v.Metadata); err != nil {
					// Повреждённые метаданные не должны ломать чтение журнала.
					v.Metadata = map[string]any{"unparsed": true}
				}
			}
			out = append(out, v)
		}
		if err := rows.Err(); err != nil {
			return nil, internalErr(err)
		}
		return out, nil
	})
}

// AuditCount — число записей аудита по действию (для тестов).
func (s *Service) AuditCount(ctx context.Context, tenantID, action string) (int, error) {
	id, err := db.UUID(tenantID)
	if err != nil {
		return 0, err
	}
	return db.InTenantValue(ctx, s.pool, id, "", func(ctx context.Context, tx pgx.Tx) (int, error) {
		var count int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM audit_events WHERE tenant_id = $1::uuid AND action = $2`,
			id, action).Scan(&count); err != nil {
			return 0, fmt.Errorf("count audit events: %w", err)
		}
		return count, nil
	})
}
