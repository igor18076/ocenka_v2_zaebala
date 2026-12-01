package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"ocenka/libs/go/httpx"
	"ocenka/services/control/internal/db"
	"ocenka/services/control/internal/model"
)

// ListLicenses возвращает именованные рабочие места организации (включая
// отозванные — история).
func (s *Service) ListLicenses(ctx context.Context, tenantID string) ([]LicenseView, error) {
	id, err := db.UUID(tenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	return db.InTenantValue(ctx, s.pool, id, "", func(ctx context.Context, tx pgx.Tx) ([]LicenseView, error) {
		if _, _, _, err := s.loadTenant(ctx, tx, id); err != nil {
			if errors.Is(err, db.ErrNotFound) {
				return nil, notFound("tenant_not_found", "Организация не найдена")
			}
			return nil, internalErr(err)
		}
		rows, err := tx.Query(ctx, `
			SELECT l.id::text, l.tenant_id::text, l.user_id::text, l.status,
			       l.assigned_at, l.assigned_by::text, l.revoked_at, l.revoked_by::text,
			       u.email, u.display_name
			FROM licenses l
			JOIN users u ON u.id = l.user_id
			WHERE l.tenant_id = $1::uuid
			ORDER BY (l.status = 'assigned') DESC, l.assigned_at DESC
			LIMIT 500`, id)
		if err != nil {
			return nil, internalErr(fmt.Errorf("list licenses: %w", err))
		}
		defer rows.Close()

		out := make([]LicenseView, 0, 8)
		for rows.Next() {
			var (
				v        LicenseView
				assigned pgtype.Text
				revoked  pgtype.Timestamptz
				revBy    pgtype.Text
			)
			if err := rows.Scan(&v.ID, &v.TenantID, &v.UserID, &v.Status, &v.AssignedAt,
				&assigned, &revoked, &revBy, &v.UserEmail, &v.UserDisplayName); err != nil {
				return nil, internalErr(fmt.Errorf("scan license: %w", err))
			}
			v.AssignedBy = db.Text(assigned)
			v.RevokedAt = db.Time(revoked)
			v.RevokedBy = db.Text(revBy)
			out = append(out, v)
		}
		if err := rows.Err(); err != nil {
			return nil, internalErr(err)
		}
		return out, nil
	})
}

// AssignLicense атомарно назначает именованное рабочее место. Превышение
// лимита мест тарифа — 409 seat_limit_exceeded без частичных изменений.
func (s *Service) AssignLicense(ctx context.Context, in AssignLicenseInput) (*LicenseView, error) {
	// Системная организация не использует лицензии: отвечаем 403 до разбора
	// UUID (нулевой UUID отвергается db.UUID как некорректный).
	if strings.TrimSpace(in.TenantID) == model.SystemTenantID {
		return nil, forbidden("system_tenant_protected", "Системная организация не использует лицензии")
	}
	tenantID, err := db.UUID(in.TenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	userID, err := db.UUID(in.UserID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный user_id",
			[]httpx.FieldError{fieldError("user_id", "invalid_uuid", "Ожидается UUID")})
	}
	if tenantID == model.SystemTenantID {
		return nil, forbidden("system_tenant_protected", "Системная организация не использует лицензии")
	}

	return db.InTenantValue(ctx, s.pool, tenantID, in.ActorID, func(ctx context.Context, tx pgx.Tx) (*LicenseView, error) {
		if _, _, _, err := s.loadTenant(ctx, tx, tenantID); err != nil {
			if errors.Is(err, db.ErrNotFound) {
				return nil, notFound("tenant_not_found", "Организация не найдена")
			}
			return nil, internalErr(err)
		}
		sub, err := s.loadSubscription(ctx, tx, tenantID)
		if errors.Is(err, db.ErrNotFound) {
			return nil, conflict("subscription_required", "У организации нет подписки")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		if !sub.Active(s.Now()) {
			return nil, conflict("subscription_inactive", "Подписка организации неактивна или истекла")
		}

		mb, err := s.membership(ctx, tx, tenantID, userID)
		if errors.Is(err, db.ErrNotFound) {
			return nil, notFound("member_not_found", "Пользователь не является членом организации")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		if mb.Status == model.MembershipDisabled {
			return nil, conflict("member_disabled", "Членство пользователя отключено")
		}

		// Сериализация назначений в организации: лимит мест проверяется и
		// изменяется атомарно (без гонки за последнее место).
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"license:"+tenantID); err != nil {
			return nil, internalErr(fmt.Errorf("acquire seat lock: %w", err))
		}
		var assigned int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM licenses WHERE tenant_id = $1::uuid AND status = 'assigned'`, tenantID).
			Scan(&assigned); err != nil {
			return nil, internalErr(fmt.Errorf("count assigned licenses: %w", err))
		}
		if assigned >= sub.Seats {
			return nil, conflict("seat_limit_exceeded",
				fmt.Sprintf("Лимит мест тарифа %s: %d, назначено: %d", sub.PlanCode, sub.Seats, assigned))
		}

		var v LicenseView
		err = tx.QueryRow(ctx, `
			INSERT INTO licenses (tenant_id, user_id, status, assigned_by)
			VALUES ($1::uuid, $2::uuid, 'assigned', nullif($3::text, '')::uuid)
			RETURNING id::text, tenant_id::text, user_id::text, status, assigned_at`,
			tenantID, userID, in.ActorID).
			Scan(&v.ID, &v.TenantID, &v.UserID, &v.Status, &v.AssignedAt)
		if db.IsUniqueViolation(err) {
			return nil, conflict("license_already_assigned", "У пользователя уже есть активная лицензия")
		}
		if err != nil {
			return nil, internalErr(fmt.Errorf("assign license: %w", err))
		}
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: tenantID, ActorID: in.ActorID, Action: "license.assign",
			TargetType: "license", TargetID: v.ID, Result: model.AuditSuccess,
			Metadata: map[string]any{"user_id": userID, "plan_code": sub.PlanCode, "seat_limit": sub.Seats, "assigned": assigned + 1},
		}); err != nil {
			return nil, internalErr(err)
		}
		if err := tx.QueryRow(ctx, `SELECT email, display_name FROM users WHERE id = $1::uuid`, userID).
			Scan(&v.UserEmail, &v.UserDisplayName); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, internalErr(fmt.Errorf("load license user: %w", err))
		}
		return &v, nil
	})
}

// RevokeLicense отзывает лицензию (идемпотентно).
func (s *Service) RevokeLicense(ctx context.Context, in RevokeLicenseInput) error {
	tenantID, err := db.UUID(in.TenantID)
	if err != nil {
		return unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	licenseID, err := db.UUID(in.LicenseID)
	if err != nil {
		return unprocessable("validation_error", "Некорректный license_id",
			[]httpx.FieldError{fieldError("license_id", "invalid_uuid", "Ожидается UUID")})
	}
	return db.InTenant(ctx, s.pool, tenantID, in.ActorID, func(ctx context.Context, tx pgx.Tx) error {
		var status, userID string
		err := tx.QueryRow(ctx, `
			SELECT status, user_id::text FROM licenses WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			licenseID, tenantID).Scan(&status, &userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("license_not_found", "Лицензия не найдена")
		}
		if err != nil {
			return internalErr(fmt.Errorf("load license: %w", err))
		}
		if status == model.LicenseRevoked {
			return nil
		}
		tag, err := tx.Exec(ctx, `
			UPDATE licenses SET status = 'revoked', revoked_at = now(),
			       revoked_by = nullif($2::text, '')::uuid
			WHERE id = $1::uuid AND status = 'assigned'`, licenseID, in.ActorID)
		if err != nil {
			return internalErr(fmt.Errorf("revoke license: %w", err))
		}
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: tenantID, ActorID: in.ActorID, Action: "license.revoke",
			TargetType: "license", TargetID: licenseID, Result: model.AuditSuccess,
			Metadata: map[string]any{"user_id": userID, "revoked": tag.RowsAffected()},
		}); err != nil {
			return internalErr(err)
		}
		return nil
	})
}

// GetSubscription возвращает подписку и тариф.
func (s *Service) GetSubscription(ctx context.Context, tenantID string) (*SubscriptionView, error) {
	id, err := db.UUID(tenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	return db.InTenantValue(ctx, s.pool, id, "", func(ctx context.Context, tx pgx.Tx) (*SubscriptionView, error) {
		sub, err := s.loadSubscription(ctx, tx, id)
		if errors.Is(err, db.ErrNotFound) {
			return nil, notFound("subscription_not_found", "У организации нет подписки")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		v := subscriptionView(*sub)
		return &v, nil
	})
}

// UpdateSubscription вручную меняет тариф, статус и срок подписки.
// Платёжных интеграций нет: изменение фиксируется в аудите.
func (s *Service) UpdateSubscription(ctx context.Context, patch SubscriptionPatch) (*SubscriptionView, error) {
	tenantID, err := db.UUID(patch.TenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	if patch.PlanCode == nil && patch.Status == nil && patch.PeriodEnd == nil {
		return nil, unprocessable("validation_error", "Нечего изменять",
			[]httpx.FieldError{fieldError("plan_code", "required", "Укажите plan_code, status и/или period_end")})
	}
	if patch.Status != nil {
		switch *patch.Status {
		case model.SubscriptionTrial, model.SubscriptionActive, model.SubscriptionPastDue, model.SubscriptionCancelled:
		default:
			return nil, unprocessable("validation_error", "Некорректный статус подписки",
				[]httpx.FieldError{fieldError("status", "invalid", "Допустимо: trial, active, past_due, cancelled")})
		}
	}

	return db.InTenantValue(ctx, s.pool, tenantID, patch.ActorID, func(ctx context.Context, tx pgx.Tx) (*SubscriptionView, error) {
		before, err := s.loadSubscription(ctx, tx, tenantID)
		if errors.Is(err, db.ErrNotFound) {
			return nil, notFound("subscription_not_found", "У организации нет подписки")
		}
		if err != nil {
			return nil, internalErr(err)
		}

		var planID any
		planCode := before.PlanCode
		if patch.PlanCode != nil {
			code := *patch.PlanCode
			var id string
			err := tx.QueryRow(ctx, `SELECT id::text FROM plans WHERE lower(code) = lower($1)`, code).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, unprocessable("unknown_plan", "Тариф не найден",
					[]httpx.FieldError{fieldError("plan_code", "unknown", "Такой тариф отсутствует")})
			}
			if err != nil {
				return nil, internalErr(fmt.Errorf("load plan: %w", err))
			}
			planID = id
			planCode = code
		}
		var status any
		if patch.Status != nil {
			status = *patch.Status
		}
		var periodEnd any
		if patch.PeriodEnd != nil {
			periodEnd = patch.PeriodEnd.UTC()
		}
		tag, err := tx.Exec(ctx, `
			UPDATE subscriptions SET
				plan_id    = coalesce($2::uuid, plan_id),
				status     = coalesce($3::text, status),
				period_end = coalesce($4::timestamptz, period_end),
				updated_at = now()
			WHERE tenant_id = $1::uuid`, tenantID, planID, status, periodEnd)
		if db.IsCheckViolation(err) {
			return nil, conflict("invalid_period", "period_end должен быть позже period_start")
		}
		if err != nil {
			return nil, internalErr(fmt.Errorf("update subscription: %w", err))
		}
		if tag.RowsAffected() == 0 {
			return nil, notFound("subscription_not_found", "У организации нет подписки")
		}
		after, err := s.loadSubscription(ctx, tx, tenantID)
		if err != nil {
			return nil, internalErr(err)
		}
		meta := map[string]any{
			"before": map[string]any{
				"plan_code": before.PlanCode, "status": before.Status,
				"period_end": before.PeriodEnd.Format(time.RFC3339),
			},
			"after": map[string]any{
				"plan_code": after.PlanCode, "status": after.Status,
				"period_end": after.PeriodEnd.Format(time.RFC3339),
			},
			"requested_plan_code": planCode,
		}
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: tenantID, ActorID: patch.ActorID, Action: "subscription.update",
			TargetType: "subscription", TargetID: after.ID, Result: model.AuditSuccess,
			Metadata: meta,
		}); err != nil {
			return nil, internalErr(err)
		}
		v := subscriptionView(*after)
		return &v, nil
	})
}
