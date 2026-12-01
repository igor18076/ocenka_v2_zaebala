package store

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/pgdb"
	"ocenka/services/core/internal/domain"
)

// GetProfile возвращает настройки пользователя в организации.
// Если строки нет, возвращаются значения по умолчанию (формат docx):
// отсутствие настроек — не ошибка.
func (s *Store) GetProfile(ctx context.Context, tenantID, userID uuid.UUID) (*domain.Profile, error) {
	profile := domain.DefaultProfile()
	err := s.InTenantByTenant(ctx, tenantID, userID, func(ctx context.Context, tx pgx.Tx) error {
		var (
			fullName, sroRegistry, sroNumber, email, phone, format string
			collapsed                                              bool
		)
		err := tx.QueryRow(ctx, `
			SELECT full_name, sro_registry, sro_number, email, phone,
			       default_report_format, sidebar_collapsed, updated_at
			FROM user_profiles WHERE tenant_id = $1 AND user_id = $2`, tenantID, userID).
			Scan(&fullName, &sroRegistry, &sroNumber, &email, &phone, &format, &collapsed, &profile.UpdatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		profile.FullName = fullName
		profile.SROregistry = sroRegistry
		profile.SRONumber = sroNumber
		profile.Email = email
		profile.Phone = phone
		profile.DefaultReportFormat = format
		profile.SidebarCollapsed = collapsed
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &profile, nil
}

// SaveProfile сохраняет настройки пользователя (идемпотентный upsert).
func (s *Store) SaveProfile(ctx context.Context, tenantID, userID uuid.UUID, in domain.ProfileInput, meta RequestMeta) (*domain.Profile, error) {
	format := strings.TrimSpace(in.DefaultReportFormat)
	if format == "" {
		format = "docx"
	}
	profile := domain.DefaultProfile()
	err := s.InTenantByTenant(ctx, tenantID, userID, func(ctx context.Context, tx pgx.Tx) error {
		args := []any{tenantID, userID, strings.TrimSpace(in.FullName), strings.TrimSpace(in.SROregistry),
			strings.TrimSpace(in.SRONumber), strings.TrimSpace(in.Email), strings.TrimSpace(in.Phone), format}
		query := `
			INSERT INTO user_profiles (tenant_id, user_id, full_name, sro_registry, sro_number,
			                           email, phone, default_report_format, sidebar_collapsed, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, false, now())
			ON CONFLICT (tenant_id, user_id) DO UPDATE SET
				full_name = EXCLUDED.full_name,
				sro_registry = EXCLUDED.sro_registry,
				sro_number = EXCLUDED.sro_number,
				email = EXCLUDED.email,
				phone = EXCLUDED.phone,
				default_report_format = EXCLUDED.default_report_format,
				sidebar_collapsed = CASE WHEN $9::boolean IS NULL THEN user_profiles.sidebar_collapsed
				                         ELSE $9::boolean END,
				updated_at = now()
			RETURNING full_name, sro_registry, sro_number, email, phone,
			          default_report_format, sidebar_collapsed, updated_at`
		var updateCollapsed any
		if in.SidebarCollapsed != nil {
			updateCollapsed = *in.SidebarCollapsed
		}
		args = append(args[:8], updateCollapsed)
		var (
			fullName, sroRegistry, sroNumber, email, phone, savedFormat string
			savedCollapsed                                              bool
		)
		if err := tx.QueryRow(ctx, query, args...).Scan(&fullName, &sroRegistry, &sroNumber,
			&email, &phone, &savedFormat, &savedCollapsed, &profile.UpdatedAt); err != nil {
			return err
		}
		profile.FullName = fullName
		profile.SROregistry = sroRegistry
		profile.SRONumber = sroNumber
		profile.Email = email
		profile.Phone = phone
		profile.DefaultReportFormat = savedFormat
		profile.SidebarCollapsed = savedCollapsed
		return InsertAudit(ctx, tx, tenantID, AuditInput{
			ActorID: &userID, Action: "profile.updated",
			TargetType: "user", TargetID: userID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{"default_report_format": savedFormat},
		})
	})
	if err != nil {
		return nil, err
	}
	return &profile, nil
}

// InTenantByTenant выполняет fn в tenant-контексте от имени пользователя,
// которого нет в Principal (например, личные настройки из /me).
func (s *Store) InTenantByTenant(ctx context.Context, tenantID, actorID uuid.UUID, fn func(context.Context, pgx.Tx) error) error {
	return pgdb.Tenant(ctx, s.pool, tenantID.String(), actorID.String(), fn)
}
