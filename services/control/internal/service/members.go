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
	"ocenka/services/control/internal/policy"
)

// ListMembers возвращает сотрудников организации.
func (s *Service) ListMembers(ctx context.Context, tenantID string) ([]MemberView, error) {
	id, err := db.UUID(tenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	return db.InTenantValue(ctx, s.pool, id, "", func(ctx context.Context, tx pgx.Tx) ([]MemberView, error) {
		if _, _, _, err := s.loadTenant(ctx, tx, id); err != nil {
			if errors.Is(err, db.ErrNotFound) {
				return nil, notFound("tenant_not_found", "Организация не найдена")
			}
			return nil, internalErr(err)
		}
		rows, err := tx.Query(ctx, `
			SELECT u.id::text, u.email, u.display_name, u.status,
			       m.id::text, m.status, m.created_at,
			       coalesce((SELECT array_agg(mr.role_key ORDER BY mr.role_key)
			                 FROM membership_roles mr WHERE mr.membership_id = m.id), '{}'::text[]),
			       coalesce(l.status, 'none')
			FROM memberships m
			JOIN users u ON u.id = m.user_id
			LEFT JOIN licenses l ON l.tenant_id = m.tenant_id AND l.user_id = m.user_id AND l.status = 'assigned'
			WHERE m.tenant_id = $1::uuid
			ORDER BY u.display_name, u.email`, id)
		if err != nil {
			return nil, internalErr(fmt.Errorf("list members: %w", err))
		}
		defer rows.Close()

		out := make([]MemberView, 0, 8)
		for rows.Next() {
			var (
				email, displayName, userStatus string
				membershipID, membershipStatus string
				createdAt                      time.Time
				roles                          []string
				license                        string
			)
			var userID string
			if err := rows.Scan(&userID, &email, &displayName, &userStatus,
				&membershipID, &membershipStatus, &createdAt, &roles, &license); err != nil {
				return nil, internalErr(fmt.Errorf("scan member: %w", err))
			}
			out = append(out, MemberView{
				ID: userID, Email: email, DisplayName: displayName,
				Roles: roles, Status: membershipStatus,
				LicenseStatus: model.LicenseStatus(license), CreatedAt: createdAt,
			})
		}
		if err := rows.Err(); err != nil {
			return nil, internalErr(err)
		}
		return out, nil
	})
}

// InviteMember приглашает сотрудника по email или обновляет его роли.
// Возвращает created=false, если членство уже существовало (идемпотентный повтор).
func (s *Service) InviteMember(ctx context.Context, in InviteMemberInput) (*MemberView, bool, error) {
	tenantID, err := db.UUID(in.TenantID)
	if err != nil {
		return nil, false, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	if tenantID == model.SystemTenantID {
		return nil, false, forbidden("system_tenant_protected", "Системная организация не может управляться через API организаций")
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !validEmail(email) {
		return nil, false, unprocessable("validation_error", "Некорректный email",
			[]httpx.FieldError{fieldError("email", "invalid", "Укажите корректный email")})
	}
	roles, err := policy.NormalizeRoles(in.Roles)
	if err != nil {
		return nil, false, unprocessable("validation_error", "Некорректные роли",
			[]httpx.FieldError{fieldError("roles", "invalid", err.Error())})
	}
	if !policy.CanAssignRoles(in.CallerRoles, roles) {
		return nil, false, forbidden("role_assignment_denied", "Недостаточно прав для назначения этих ролей")
	}
	displayName := strings.TrimSpace(in.DisplayName)
	if len(displayName) > 200 {
		displayName = displayName[:200]
	}

	type outcome struct {
		view    *MemberView
		created bool
	}
	res, err := db.InTenantValue(ctx, s.pool, tenantID, in.ActorID, func(ctx context.Context, tx pgx.Tx) (outcome, error) {
		if _, _, _, err := s.loadTenant(ctx, tx, tenantID); err != nil {
			if errors.Is(err, db.ErrNotFound) {
				return outcome{}, notFound("tenant_not_found", "Организация не найдена")
			}
			return outcome{}, internalErr(err)
		}
		userID, userStatus, err := s.findOrCreateUser(ctx, tx, email, displayName)
		if err != nil {
			return outcome{}, err
		}
		if userStatus == model.UserDisabled {
			return outcome{}, conflict("user_disabled", "Учётная запись пользователя отключена")
		}

		mb, err := s.membership(ctx, tx, tenantID, userID)
		created := false
		switch {
		case errors.Is(err, db.ErrNotFound):
			created = true
			// membership вернул nil — создаём запись и заполняем структуру,
			// иначе обращение к mb.ID падает (найдено интеграционным тестом).
			mb = &model.Membership{TenantID: tenantID, UserID: userID}
			if err := tx.QueryRow(ctx, `
				INSERT INTO memberships (tenant_id, user_id, status) VALUES ($1::uuid, $2::uuid, 'invited')
				RETURNING id::text`, tenantID, userID).Scan(&mb.ID); err != nil {
				return outcome{}, internalErr(fmt.Errorf("create membership: %w", err))
			}
			mb.Status = model.MembershipInvited
		case err != nil:
			return outcome{}, internalErr(err)
		case mb.Status == model.MembershipDisabled:
			return outcome{}, conflict("member_disabled", "Членство отключено; включите его изменением сотрудника")
		default:
			if err := s.assertNotLastOrgAdmin(ctx, tx, tenantID, mb.ID, roles); err != nil {
				return outcome{}, err
			}
			if _, err := tx.Exec(ctx, `UPDATE memberships SET updated_at = now() WHERE id = $1::uuid`, mb.ID); err != nil {
				return outcome{}, internalErr(fmt.Errorf("touch membership: %w", err))
			}
		}
		if err := s.replaceRoles(ctx, tx, mb.ID, roles); err != nil {
			return outcome{}, internalErr(err)
		}
		action := "member.invite"
		if !created {
			action = "member.roles_update"
		}
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: tenantID, ActorID: in.ActorID, Action: action,
			TargetType: "user", TargetID: userID, Result: model.AuditSuccess,
			Metadata: map[string]any{"roles": roles, "status": mb.Status, "created": created},
		}); err != nil {
			return outcome{}, internalErr(err)
		}
		view, err := s.memberView(ctx, tx, tenantID, userID)
		if err != nil {
			return outcome{}, internalErr(err)
		}
		return outcome{view: view, created: created}, nil
	})
	if err != nil {
		return nil, false, err
	}
	return res.view, res.created, nil
}

// UpdateMember меняет роли и/или статус сотрудника. Отключение немедленно
// отзывает сессии и активную лицензию.
func (s *Service) UpdateMember(ctx context.Context, in UpdateMemberInput) (*MemberView, error) {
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
		return nil, forbidden("system_tenant_protected", "Системная организация не может управляться через API организаций")
	}
	var roles []string
	if in.Roles != nil {
		roles, err = policy.NormalizeRoles(in.Roles)
		if err != nil {
			return nil, unprocessable("validation_error", "Некорректные роли",
				[]httpx.FieldError{fieldError("roles", "invalid", err.Error())})
		}
		if !policy.CanAssignRoles(in.CallerRoles, roles) {
			return nil, forbidden("role_assignment_denied", "Недостаточно прав для назначения этих ролей")
		}
	}
	status := strings.TrimSpace(in.Status)
	if status != "" && status != model.MembershipInvited && status != model.MembershipActive && status != model.MembershipDisabled {
		return nil, unprocessable("validation_error", "Некорректный статус",
			[]httpx.FieldError{fieldError("status", "invalid", "Допустимо: invited, active, disabled")})
	}
	if roles == nil && status == "" {
		return nil, unprocessable("validation_error", "Нечего изменять",
			[]httpx.FieldError{fieldError("roles", "required", "Укажите roles и/или status")})
	}

	return db.InTenantValue(ctx, s.pool, tenantID, in.ActorID, func(ctx context.Context, tx pgx.Tx) (*MemberView, error) {
		if _, _, _, err := s.loadTenant(ctx, tx, tenantID); err != nil {
			if errors.Is(err, db.ErrNotFound) {
				return nil, notFound("tenant_not_found", "Организация не найдена")
			}
			return nil, internalErr(err)
		}
		mb, err := s.membership(ctx, tx, tenantID, userID)
		if errors.Is(err, db.ErrNotFound) {
			return nil, notFound("member_not_found", "Сотрудник не найден в организации")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		if roles == nil {
			roles, _, err = s.rolesAndPermissions(ctx, tx, mb.ID)
			if err != nil {
				return nil, internalErr(err)
			}
		}
		if err := s.assertNotLastOrgAdmin(ctx, tx, tenantID, mb.ID, roles); err != nil {
			return nil, err
		}

		revokedSessions := int64(0)
		revokedLicenses := int64(0)
		if status == model.MembershipDisabled && mb.Status != model.MembershipDisabled {
			revokedSessions, err = s.revokeSessionsForUser(ctx, tx, tenantID, userID, "membership_disabled")
			if err != nil {
				return nil, internalErr(err)
			}
			tag, err := tx.Exec(ctx, `
				UPDATE licenses SET status = 'revoked', revoked_at = now(),
				       revoked_by = nullif($3::text, '')::uuid
				WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND status = 'assigned'`,
				tenantID, userID, in.ActorID)
			if err != nil {
				return nil, internalErr(fmt.Errorf("revoke license on disable: %w", err))
			}
			revokedLicenses = tag.RowsAffected()
		}
		if status != "" && status != mb.Status {
			if _, err := tx.Exec(ctx, `UPDATE memberships SET status = $2, updated_at = now() WHERE id = $1::uuid`,
				mb.ID, status); err != nil {
				return nil, internalErr(fmt.Errorf("update membership status: %w", err))
			}
		}
		if roles != nil {
			if err := s.replaceRoles(ctx, tx, mb.ID, roles); err != nil {
				return nil, internalErr(err)
			}
		}
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: tenantID, ActorID: in.ActorID, Action: "member.update",
			TargetType: "user", TargetID: userID, Result: model.AuditSuccess,
			Metadata: map[string]any{
				"roles":            roles,
				"status":           status,
				"revoked_sessions": revokedSessions,
				"revoked_licenses": revokedLicenses,
			},
		}); err != nil {
			return nil, internalErr(err)
		}
		view, err := s.memberView(ctx, tx, tenantID, userID)
		if err != nil {
			return nil, internalErr(err)
		}
		return view, nil
	})
}

// ---------------------------------------------------------------- helpers

func (s *Service) memberView(ctx context.Context, q db.Querier, tenantID, userID string) (*MemberView, error) {
	var (
		v          MemberView
		license    pgtype.Text
		userStatus pgtype.Text
	)
	err := q.QueryRow(ctx, `
		SELECT u.id::text, u.email, u.display_name, u.status, m.status, m.created_at,
		       coalesce((SELECT array_agg(mr.role_key ORDER BY mr.role_key)
		                 FROM membership_roles mr WHERE mr.membership_id = m.id), '{}'::text[]),
		       coalesce(l.status, 'none')
		FROM memberships m
		JOIN users u ON u.id = m.user_id
		LEFT JOIN licenses l ON l.tenant_id = m.tenant_id AND l.user_id = m.user_id AND l.status = 'assigned'
		WHERE m.tenant_id = $1::uuid AND m.user_id = $2::uuid`, tenantID, userID).
		Scan(&v.ID, &v.Email, &v.DisplayName, &userStatus, &v.Status, &v.CreatedAt, &v.Roles, &license)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, db.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load member view: %w", err)
	}
	v.LicenseStatus = model.LicenseStatus(license.String)
	return &v, nil
}

func (s *Service) findOrCreateUser(ctx context.Context, tx pgx.Tx, email, displayName string) (string, string, error) {
	var id, status string
	err := tx.QueryRow(ctx, `SELECT id::text, status FROM users WHERE lower(email) = lower($1)`, email).
		Scan(&id, &status)
	if err == nil {
		if displayName != "" {
			if _, err := tx.Exec(ctx, `UPDATE users SET display_name = $2 WHERE id = $1::uuid`, id, displayName); err != nil {
				return "", "", internalErr(fmt.Errorf("update display_name: %w", err))
			}
		}
		return id, status, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", "", internalErr(fmt.Errorf("find user by email: %w", err))
	}
	if displayName == "" {
		if at := strings.IndexByte(email, '@'); at > 0 {
			displayName = email[:at]
		} else {
			displayName = email
		}
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO users (email, display_name) VALUES ($1, $2)
		RETURNING id::text, status`, email, displayName).Scan(&id, &status)
	if db.IsUniqueViolation(err) {
		// Параллельное создание: повторно читаем существующую запись.
		if err := tx.QueryRow(ctx, `SELECT id::text, status FROM users WHERE lower(email) = lower($1)`, email).
			Scan(&id, &status); err != nil {
			return "", "", internalErr(fmt.Errorf("re-read user: %w", err))
		}
		return id, status, nil
	}
	if err != nil {
		return "", "", internalErr(fmt.Errorf("create user: %w", err))
	}
	return id, status, nil
}

func (s *Service) replaceRoles(ctx context.Context, tx pgx.Tx, membershipID string, roles []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM membership_roles WHERE membership_id = $1::uuid`, membershipID); err != nil {
		return fmt.Errorf("clear membership roles: %w", err)
	}
	for _, role := range roles {
		if _, err := tx.Exec(ctx, `
			INSERT INTO membership_roles (membership_id, role_key) VALUES ($1::uuid, $2)
			ON CONFLICT DO NOTHING`, membershipID, role); err != nil {
			return fmt.Errorf("insert membership role: %w", err)
		}
	}
	return nil
}

// assertNotLastOrgAdmin запрещает оставить организацию без администратора.
func (s *Service) assertNotLastOrgAdmin(ctx context.Context, tx pgx.Tx, tenantID, membershipID string, newRoles []string) error {
	if policy.ContainsRole(newRoles, model.RoleOrgAdmin) {
		return nil
	}
	var isOrgAdmin bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM membership_roles
		               WHERE membership_id = $1::uuid AND role_key = 'org_admin')`, membershipID).
		Scan(&isOrgAdmin); err != nil {
		return internalErr(fmt.Errorf("check org_admin role: %w", err))
	}
	if !isOrgAdmin {
		return nil
	}
	var others int
	if err := tx.QueryRow(ctx, `
		SELECT count(*)
		FROM memberships m
		JOIN membership_roles mr ON mr.membership_id = m.id AND mr.role_key = 'org_admin'
		WHERE m.tenant_id = $1::uuid AND m.id <> $2::uuid AND m.status = 'active'`, tenantID, membershipID).
		Scan(&others); err != nil {
		return internalErr(fmt.Errorf("count org admins: %w", err))
	}
	if others == 0 {
		return conflict("last_org_admin", "Нельзя оставить организацию без администратора")
	}
	return nil
}
