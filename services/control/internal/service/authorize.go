package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"ocenka/libs/go/httpx"
	"ocenka/services/control/internal/db"
	"ocenka/services/control/internal/model"
	"ocenka/services/control/internal/policy"
)

// authorizeSnapshot — срез организации/пользователя для решения.
type authorizeSnapshot struct {
	Tenant     model.Tenant
	UserFound  bool
	UserStatus string
	UserEmail  string
	UserID     string

	MembershipFound  bool
	MembershipStatus string
	Roles            []string
	RolePermissions  []string

	PlatformRoles []string

	LicenseStatus string

	SubscriptionFound  bool
	SubscriptionActive bool
}

// Authorize проверяет конкретное действие исполнителя в организации.
// Вызывается core на каждую защищённую операцию (не только при входе).
func (s *Service) Authorize(ctx context.Context, in AuthorizeInput) (*AuthorizeResult, error) {
	actorID, err := db.UUID(in.ActorID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный actor_id",
			[]httpx.FieldError{fieldError("actor_id", "invalid_uuid", "Ожидается UUID")})
	}
	tenantID, err := db.UUID(in.TenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	var projectOwnerID string
	if in.ProjectOwnerID != "" {
		projectOwnerID, err = db.UUID(in.ProjectOwnerID)
		if err != nil {
			return nil, unprocessable("validation_error", "Некорректный project_owner_id",
				[]httpx.FieldError{fieldError("project_owner_id", "invalid_uuid", "Ожидается UUID")})
		}
	}
	permission := in.Permission
	if permission == "" {
		return nil, unprocessable("validation_error", "Разрешение обязательно",
			[]httpx.FieldError{fieldError("permission", "required", "Укажите permission")})
	}
	if !policy.KnownPermission(permission) {
		// Опечатка в permission — ошибка вызывающей стороны, а не отказ доступа.
		return nil, unprocessable("unknown_permission", "Неизвестное разрешение",
			[]httpx.FieldError{fieldError("permission", "unknown", "Разрешение отсутствует в каталоге")})
	}

	now := s.Now()
	auditCtx := WithCaller(ctx, Caller{ActorID: actorID, CorrelationID: in.CorrelationID})

	res, err := db.InTxValue(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) (*AuthorizeResult, error) {
		if err := db.SetTenant(ctx, tx, tenantID); err != nil {
			return nil, internalErr(err)
		}
		if err := db.SetUser(ctx, tx, actorID); err != nil {
			return nil, internalErr(err)
		}
		snap, err := s.loadAuthorizeSnapshot(ctx, tx, tenantID, actorID)
		if err != nil {
			return nil, internalErr(err)
		}

		decision := policy.Decide(policy.DecisionInput{
			Permission:         permission,
			ActorID:            actorID,
			ProjectOwnerID:     projectOwnerID,
			TenantFound:        snap.Tenant.ID != "",
			TenantStatus:       snap.Tenant.Status,
			UserFound:          snap.UserFound,
			UserStatus:         snap.UserStatus,
			MembershipFound:    snap.MembershipFound,
			MembershipStatus:   snap.MembershipStatus,
			MembershipRoles:    snap.Roles,
			RolePermissions:    snap.RolePermissions,
			PlatformRoles:      snap.PlatformRoles,
			LicenseStatus:      snap.LicenseStatus,
			SubscriptionFound:  snap.SubscriptionFound,
			SubscriptionActive: snap.SubscriptionActive,
			Now:                now,
		})

		perms := snap.RolePermissions
		if len(snap.PlatformRoles) > 0 {
			perms = append(append([]string{}, perms...), policy.EffectivePermissions(snap.PlatformRoles)...)
		}
		roles := snap.Roles
		if len(snap.PlatformRoles) > 0 {
			roles = append(append([]string{}, roles...), snap.PlatformRoles...)
		}

		result := &AuthorizeResult{
			Allow:         decision.Allow,
			Reason:        decision.Reason,
			Detail:        decision.Detail,
			ActorID:       actorID,
			UserID:        actorID,
			TenantID:      tenantID,
			Roles:         dedupe(roles),
			Permissions:   dedupe(perms),
			LicenseStatus: snap.LicenseStatus,
			Permission:    permission,
		}

		decisionLabel := "deny"
		if decision.Allow {
			decisionLabel = "allow"
		}
		authorizeDecisions.WithLabelValues(decisionLabel, decision.Reason).Inc()
		if !decision.Allow {
			// Значимое событие безопасности: фиксируем отказ в append-only аудите.
			meta := map[string]any{
				"permission":     permission,
				"reason":         decision.Reason,
				"license_status": snap.LicenseStatus,
			}
			if projectOwnerID != "" {
				meta["project_owner_id"] = projectOwnerID
			}
			if err := s.writeAudit(auditCtx, tx, AuditEntry{
				TenantID: tenantID, ActorID: actorID, Action: "authorize.deny",
				TargetType: "permission", TargetID: permission,
				Result: model.AuditDeny, Reason: decision.Reason, Metadata: meta,
			}); err != nil {
				return nil, internalErr(err)
			}
		}
		return result, nil
	})
	return res, err
}

// loadAuthorizeSnapshot собирает данные для policy.Decide.
func (s *Service) loadAuthorizeSnapshot(ctx context.Context, tx pgx.Tx, tenantID, actorID string) (authorizeSnapshot, error) {
	var (
		snap          authorizeSnapshot
		userStatus    pgtype.Text
		userEmail     pgtype.Text
		membershipID  pgtype.Text
		mbStatus      pgtype.Text
		roles         []string
		perms         []string
		licenseStatus pgtype.Text
		subStatus     pgtype.Text
		periodEnd     pgtype.Timestamptz
	)
	err := tx.QueryRow(ctx, `
		SELECT t.id::text, t.slug, t.name, t.status, t.created_at,
		       u.status, u.email,
		       m.id::text, m.status,
		       coalesce((SELECT array_agg(mr.role_key ORDER BY mr.role_key)
		                 FROM membership_roles mr WHERE mr.membership_id = m.id), '{}'::text[]),
		       coalesce((SELECT array_agg(DISTINCT rp.permission_key ORDER BY rp.permission_key)
		                 FROM membership_roles mr2
		                 JOIN role_permissions rp ON rp.role_key = mr2.role_key
		                 WHERE mr2.membership_id = m.id), '{}'::text[]),
		       coalesce(l.status, ''),
		       coalesce(s.status, ''),
		       s.period_end
		FROM tenants t
		LEFT JOIN users u ON u.id = $2::uuid
		LEFT JOIN memberships m ON m.tenant_id = t.id AND m.user_id = $2::uuid
		LEFT JOIN licenses l ON l.tenant_id = t.id AND l.user_id = $2::uuid AND l.status = 'assigned'
		LEFT JOIN subscriptions s ON s.tenant_id = t.id
		WHERE t.id = $1::uuid`, tenantID, actorID).
		Scan(&snap.Tenant.ID, &snap.Tenant.Slug, &snap.Tenant.Name, &snap.Tenant.Status,
			&snap.Tenant.CreatedAt, &userStatus, &userEmail, &membershipID, &mbStatus,
			&roles, &perms, &licenseStatus, &subStatus, &periodEnd)
	if errors.Is(err, pgx.ErrNoRows) {
		// Организации нет.
		return snap, nil
	}
	if err != nil {
		return snap, fmt.Errorf("load authorize snapshot: %w", err)
	}
	snap.UserFound = userStatus.Valid
	snap.UserStatus = userStatus.String
	snap.UserEmail = userEmail.String
	snap.UserID = actorID
	snap.MembershipFound = membershipID.Valid
	snap.MembershipStatus = mbStatus.String
	snap.Roles = roles
	snap.RolePermissions = perms
	snap.LicenseStatus = model.LicenseStatus(licenseStatus.String)
	snap.SubscriptionFound = subStatus.Valid
	if subStatus.Valid && periodEnd.Valid {
		snap.SubscriptionActive = !s.Now().After(periodEnd.Time) &&
			subStatus.String != model.SubscriptionCancelled
	}

	// Роли в системном tenant (RLS: политика «свои членства» + app.user_id).
	globalRows, err := tx.Query(ctx, `
		SELECT mr.role_key
		FROM memberships m
		JOIN membership_roles mr ON mr.membership_id = m.id
		WHERE m.user_id = $1::uuid AND m.tenant_id = $2::uuid AND m.status = 'active'
		ORDER BY mr.role_key`, actorID, model.SystemTenantID)
	if err != nil {
		return snap, fmt.Errorf("load platform roles: %w", err)
	}
	defer globalRows.Close()
	for globalRows.Next() {
		var role string
		if err := globalRows.Scan(&role); err != nil {
			return snap, err
		}
		snap.PlatformRoles = append(snap.PlatformRoles, role)
	}
	if err := globalRows.Err(); err != nil {
		return snap, err
	}
	return snap, nil
}

func dedupe(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}
