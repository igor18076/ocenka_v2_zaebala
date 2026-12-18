package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"ocenka/libs/go/httpx"
	"ocenka/services/control/internal/db"
	"ocenka/services/control/internal/model"
	"ocenka/services/control/internal/token"
)

// CreateSession создаёт серверную сессию по подтверждённому OIDC-контексту.
// Токен возвращается один раз; в БД хранится только sha256-хеш.
func (s *Service) CreateSession(ctx context.Context, in CreateSessionInput) (*SessionView, error) {
	issuer := strings.TrimRight(strings.TrimSpace(in.Issuer), "/")
	email := strings.ToLower(strings.TrimSpace(in.Email))
	subject := strings.TrimSpace(in.Subject)
	// Системная организация (нулевой UUID) — допустимый tenant для сессии
	// администратора платформы: это его рабочая организация, а не общий scope
	// данных. Поэтому здесь uuid.Parse вместо db.UUID (тот отвергает Nil).
	parsedTenant, perr := uuid.Parse(strings.TrimSpace(in.TenantID))
	if perr != nil {
		return nil, unprocessable("validation_error", "Некорректный идентификатор организации",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	tenantID := parsedTenant.String()

	var fields []httpx.FieldError
	if issuer == "" {
		fields = append(fields, fieldError("issuer", "required", "issuer обязателен"))
	} else if s.cfg.OIDCIssuer != "" && issuer != s.cfg.OIDCIssuer {
		return nil, unprocessable("issuer_mismatch", "issuer не совпадает с настроенным OIDC-провайдером",
			[]httpx.FieldError{fieldError("issuer", "issuer_mismatch", "Неверный issuer")})
	}
	if subject == "" || len(subject) > 255 {
		fields = append(fields, fieldError("subject", "invalid", "subject обязателен (до 255 символов)"))
	}
	if !validEmail(email) {
		fields = append(fields, fieldError("email", "invalid", "Некорректный email"))
	}
	if len(fields) > 0 {
		return nil, unprocessable("validation_error", "Некорректные данные OIDC-контекста", fields)
	}

	name := strings.TrimSpace(in.Name)
	if len(name) > 200 {
		name = name[:200]
	}
	userAgent := strings.TrimSpace(in.UserAgent)
	if len(userAgent) > 500 {
		userAgent = userAgent[:500]
	}
	ip := validateIP(in.IP)

	rateKey := email + "|" + ip
	if allowed, _ := s.limiter.Allow(rateKey); !allowed {
		s.log.Warn("session create rate limited", "tenant_id", tenantID)
		return nil, httpx.New(429, "rate_limited", "Слишком много попыток входа, повторите позже")
	}

	rawToken, hash, err := token.Generate()
	if err != nil {
		return nil, internalErr(err)
	}
	expiresAt := token.Expiry(s.Now(), s.cfg.SessionTTL)

	view, err := db.InTxValue(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) (*SessionView, error) {
		if err := db.SetTenant(ctx, tx, tenantID); err != nil {
			return nil, internalErr(err)
		}
		tenant, planCode, seats, err := s.loadTenant(ctx, tx, tenantID)
		if errors.Is(err, db.ErrNotFound) {
			return nil, forbidden("tenant_not_found", "Организация не найдена")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		if tenant.Status != model.TenantActive {
			return nil, forbidden("tenant_suspended", "Организация приостановлена")
		}

		user, err := s.ensureUser(ctx, tx, issuer, subject, email, name)
		if err != nil {
			return nil, err
		}
		if user.Status != model.UserActive {
			return nil, forbidden("user_disabled", "Учётная запись отключена")
		}
		if err := db.SetUser(ctx, tx, user.ID); err != nil {
			return nil, internalErr(err)
		}

		mb, err := s.membership(ctx, tx, tenantID, user.ID)
		if errors.Is(err, db.ErrNotFound) {
			return nil, forbidden("no_membership", "Пользователь не является членом организации")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		if mb.Status == model.MembershipDisabled {
			return nil, forbidden("membership_disabled", "Членство в организации отключено")
		}
		if mb.Status == model.MembershipInvited {
			// Подтверждённый OIDC-вход по приглашённому email активирует членство.
			if _, err := tx.Exec(ctx, `
				UPDATE memberships SET status = 'active', updated_at = now()
				WHERE id = $1::uuid AND status = 'invited'`, mb.ID); err != nil {
				return nil, internalErr(fmt.Errorf("activate membership: %w", err))
			}
			mb.Status = model.MembershipActive
		}

		roles, permissions, err := s.rolesAndPermissions(ctx, tx, mb.ID)
		if err != nil {
			return nil, internalErr(err)
		}
		if len(roles) == 0 {
			return nil, forbidden("no_roles", "Пользователю не назначены роли в организации")
		}
		licenseStatus, _, _, err := s.licenseStatus(ctx, tx, tenantID, user.ID)
		if err != nil {
			return nil, internalErr(err)
		}
		var sessionID string
		var createdAt time.Time
		if err := tx.QueryRow(ctx, `
			INSERT INTO sessions (user_id, tenant_id, token_hash, oidc_subject, expires_at, ip, user_agent)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, nullif($6::text, '')::inet, nullif($7::text, ''))
			RETURNING id::text, created_at`,
			user.ID, tenantID, hash, subject, expiresAt, ip, userAgent).Scan(&sessionID, &createdAt); err != nil {
			return nil, internalErr(fmt.Errorf("insert session: %w", err))
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET last_login_at = now() WHERE id = $1::uuid`, user.ID); err != nil {
			return nil, internalErr(fmt.Errorf("touch last_login_at: %w", err))
		}

		memberships, err := s.membershipsForUser(ctx, tx, user.ID)
		if err != nil {
			return nil, internalErr(err)
		}

		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID:   tenantID,
			ActorID:    user.ID,
			Action:     "session.create",
			TargetType: "session",
			TargetID:   sessionID,
			Result:     model.AuditSuccess,
			Metadata: map[string]any{
				"issuer":         issuer,
				"license_status": licenseStatus,
				"roles":          roles,
			},
		}); err != nil {
			return nil, internalErr(err)
		}

		return &SessionView{
			SessionID:     sessionID,
			Token:         rawToken,
			ExpiresAt:     expiresAt,
			User:          UserView{ID: user.ID, Email: user.Email, DisplayName: user.DisplayName},
			Tenant:        tenantView(tenant, planCode, seats),
			Roles:         roles,
			Permissions:   permissions,
			LicenseStatus: licenseStatus,
			Memberships:   memberships,
		}, nil
	})
	if err != nil {
		code := errorCode(err)
		s.recordLoginFailure(ctx, email, ip, code)
		if _, ok := err.(*httpx.Error); ok {
			return nil, err
		}
		return nil, err
	}

	s.limiter.Reset(rateKey)
	sessionsCreated.Inc()
	return view, nil
}

// ValidateSession проверяет токен, продлевает last_seen_at и отзывает
// недействительные сессии. Возвращает valid=false с причиной при отказе.
func (s *Service) ValidateSession(ctx context.Context, in ValidateSessionInput) (*SessionValidation, error) {
	raw := token.Normalize(in.Token)
	if raw == "" {
		return nil, unprocessable("validation_error", "Токен обязателен",
			[]httpx.FieldError{fieldError("token", "required", "token обязателен")})
	}
	if !token.CheckShape(raw) {
		return &SessionValidation{Valid: false, Reason: "invalid_token", Roles: []string{}, Permissions: []string{}, Memberships: []MembershipView{}}, nil
	}
	now := s.Now()

	return db.InTxValue(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) (*SessionValidation, error) {
		if err := db.SetSessionLookup(ctx, tx, true); err != nil {
			return nil, internalErr(err)
		}
		var sess model.Session
		var revokedAt pgtype.Timestamptz
		var reason pgtype.Text
		err := tx.QueryRow(ctx, `
			SELECT id::text, user_id::text, tenant_id::text, oidc_subject,
			       expires_at, revoked_at, coalesce(revoke_reason, ''), created_at, last_seen_at
			FROM sessions WHERE token_hash = $1`, token.Hash(raw)).
			Scan(&sess.ID, &sess.UserID, &sess.TenantID, &sess.OIDCSubject,
				&sess.ExpiresAt, &revokedAt, &reason, &sess.CreatedAt, &sess.LastSeenAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("not_found"), nil
		}
		if err != nil {
			return nil, internalErr(fmt.Errorf("load session: %w", err))
		}
		sess.RevokedAt = db.Time(revokedAt)
		sess.RevokeReason = reason.String

		// Дальнейшие действия — в tenant-контексте сессии (RLS).
		if err := db.SetTenant(ctx, tx, sess.TenantID); err != nil {
			return nil, internalErr(err)
		}
		if err := db.SetUser(ctx, tx, sess.UserID); err != nil {
			return nil, internalErr(err)
		}
		// После установки tenant узкая lookup-политика больше не нужна.
		if err := db.SetSessionLookup(ctx, tx, false); err != nil {
			return nil, internalErr(err)
		}

		if sess.RevokedAt != nil {
			return invalid("revoked"), nil
		}
		if !now.Before(sess.ExpiresAt) {
			_, _ = tx.Exec(ctx, `UPDATE sessions SET revoked_at = now(), revoke_reason = 'expired'
				WHERE id = $1::uuid AND revoked_at IS NULL`, sess.ID)
			return invalid("expired"), nil
		}

		var user model.User
		var lastLogin pgtype.Timestamptz
		err = tx.QueryRow(ctx, `
			SELECT id::text, email, display_name, status, created_at, last_login_at
			FROM users WHERE id = $1::uuid`, sess.UserID).
			Scan(&user.ID, &user.Email, &user.DisplayName, &user.Status, &user.CreatedAt, &lastLogin)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("user_not_found"), nil
		}
		if err != nil {
			return nil, internalErr(fmt.Errorf("load user: %w", err))
		}
		user.LastLoginAt = db.Time(lastLogin)
		if user.Status != model.UserActive {
			_, _ = s.revokeSessionsForUser(ctx, tx, sess.TenantID, sess.UserID, "user_disabled")
			return invalid("user_disabled"), nil
		}

		mb, err := s.membership(ctx, tx, sess.TenantID, sess.UserID)
		if errors.Is(err, db.ErrNotFound) {
			_, _ = s.revokeSessionsForUser(ctx, tx, sess.TenantID, sess.UserID, "membership_removed")
			return invalid("membership_required"), nil
		}
		if err != nil {
			return nil, internalErr(err)
		}
		if mb.Status != model.MembershipActive {
			_, _ = s.revokeSessionsForUser(ctx, tx, sess.TenantID, sess.UserID, "membership_"+mb.Status)
			return invalid("membership_disabled"), nil
		}

		tenant, planCode, seats, err := s.loadTenant(ctx, tx, sess.TenantID)
		if errors.Is(err, db.ErrNotFound) {
			return invalid("tenant_not_found"), nil
		}
		if err != nil {
			return nil, internalErr(err)
		}
		if tenant.Status != model.TenantActive {
			_, _ = s.revokeSessionsForUser(ctx, tx, sess.TenantID, sess.UserID, "tenant_suspended")
			return invalid("tenant_suspended"), nil
		}

		roles, permissions, err := s.rolesAndPermissions(ctx, tx, mb.ID)
		if err != nil {
			return nil, internalErr(err)
		}
		if len(roles) == 0 {
			_, _ = s.revokeSessionsForUser(ctx, tx, sess.TenantID, sess.UserID, "no_roles")
			return invalid("no_roles"), nil
		}
		licenseStatus, _, _, err := s.licenseStatus(ctx, tx, sess.TenantID, sess.UserID)
		if err != nil {
			return nil, internalErr(err)
		}

		// last_seen_at — не чаще раза в 30 с: каждый validate иначе делает
		// UPDATE одной и той же строки сессии, и параллельные запросы страницы
		// (несколько вкладок/виджетов) сериализуются на блокировке, занимая
		// соединения пула control. Это ускоряет всплески и снижает нагрузку на PG.
		lastSeen := sess.LastSeenAt
		if now.Sub(sess.LastSeenAt) > 30*time.Second {
			if _, err := tx.Exec(ctx, `UPDATE sessions SET last_seen_at = now() WHERE id = $1::uuid`, sess.ID); err != nil {
				return nil, internalErr(fmt.Errorf("touch session: %w", err))
			}
			lastSeen = now
		}
		memberships, err := s.membershipsForUser(ctx, tx, sess.UserID)
		if err != nil {
			return nil, internalErr(err)
		}

		tenantV := tenantView(tenant, planCode, seats)
		expires := sess.ExpiresAt
		return &SessionValidation{
			Valid:         true,
			Reason:        "ok",
			SessionID:     sess.ID,
			ActorID:       user.ID,
			UserID:        user.ID,
			TenantID:      sess.TenantID,
			Email:         user.Email,
			DisplayName:   user.DisplayName,
			Roles:         roles,
			Permissions:   permissions,
			LicenseStatus: licenseStatus,
			Tenant:        &tenantV,
			Memberships:   memberships,
			ExpiresAt:     &expires,
			LastSeenAt:    &lastSeen,
		}, nil
	})
}

// RevokeSession отзывает сессию по токену, session_id или пользователю.
// Идемпотентно: повторный отзыв возвращает 0 без ошибки.
func (s *Service) RevokeSession(ctx context.Context, in RevokeSessionInput) (int64, error) {
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "manual"
	}
	if len(reason) > 200 {
		reason = reason[:200]
	}
	hasToken := token.Normalize(in.Token) != ""
	hasSession := strings.TrimSpace(in.SessionID) != ""
	hasUser := strings.TrimSpace(in.UserID) != ""
	if hasToken && (hasSession || hasUser) || hasSession && hasUser {
		return 0, badRequest("invalid_selector", "Укажите ровно один селектор: token, session_id или user_id")
	}
	if !hasToken && !hasSession && !hasUser {
		return 0, badRequest("invalid_selector", "Укажите token, session_id или user_id")
	}

	return db.InTxValue(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) (int64, error) {
		if err := db.SetSessionLookup(ctx, tx, true); err != nil {
			return 0, internalErr(err)
		}

		if hasToken {
			raw := token.Normalize(in.Token)
			if !token.CheckShape(raw) {
				return 0, nil
			}
			var id, tenantID string
			err := tx.QueryRow(ctx, `SELECT id::text, tenant_id::text FROM sessions WHERE token_hash = $1`,
				token.Hash(raw)).Scan(&id, &tenantID)
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, nil
			}
			if err != nil {
				return 0, internalErr(fmt.Errorf("find session by token: %w", err))
			}
			return s.revokeByID(ctx, tx, tenantID, id, reason)
		}
		if hasSession {
			id, err := db.UUID(in.SessionID)
			if err != nil {
				return 0, unprocessable("validation_error", "Некорректный session_id",
					[]httpx.FieldError{fieldError("session_id", "invalid_uuid", "Ожидается UUID")})
			}
			var tenantID string
			err = tx.QueryRow(ctx, `SELECT tenant_id::text FROM sessions WHERE id = $1::uuid`, id).Scan(&tenantID)
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, nil
			}
			if err != nil {
				return 0, internalErr(fmt.Errorf("find session: %w", err))
			}
			return s.revokeByID(ctx, tx, tenantID, id, reason)
		}

		userID, err := db.UUID(in.UserID)
		if err != nil {
			return 0, unprocessable("validation_error", "Некорректный user_id",
				[]httpx.FieldError{fieldError("user_id", "invalid_uuid", "Ожидается UUID")})
		}
		if in.AllTenants {
			// RLS не даёт обновлять сессии всех организаций одной командой:
			// перебираем организации, в которых пользователь состоит. Политика
			// memberships_self_read требует app.user_id.
			if err := db.SetUser(ctx, tx, userID); err != nil {
				return 0, internalErr(err)
			}
			var tenantIDs []string
			rows, err := tx.Query(ctx, `
				SELECT m.tenant_id::text FROM memberships m
				WHERE m.user_id = $1::uuid`, userID)
			if err != nil {
				return 0, internalErr(fmt.Errorf("list memberships: %w", err))
			}
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return 0, internalErr(err)
				}
				tenantIDs = append(tenantIDs, id)
			}
			rows.Close()
			var total int64
			for _, tenantID := range tenantIDs {
				if err := db.SetTenant(ctx, tx, tenantID); err != nil {
					return 0, internalErr(err)
				}
				n, err := s.revokeSessionsForUser(ctx, tx, tenantID, userID, reason)
				if err != nil {
					return 0, internalErr(err)
				}
				total += n
				if err := s.writeAudit(ctx, tx, AuditEntry{
					TenantID: tenantID, Action: "session.revoke_user", TargetType: "user",
					TargetID: userID, Result: model.AuditSuccess, Reason: reason,
					Metadata: map[string]any{"revoked": n},
				}); err != nil {
					return 0, internalErr(err)
				}
			}
			return total, nil
		}

		tenantID, err := db.UUID(in.TenantID)
		if err != nil {
			return 0, unprocessable("validation_error", "tenant_id обязателен для отзыва по пользователю",
				[]httpx.FieldError{fieldError("tenant_id", "required", "Ожидается UUID")})
		}
		if err := db.SetTenant(ctx, tx, tenantID); err != nil {
			return 0, internalErr(err)
		}
		n, err := s.revokeSessionsForUser(ctx, tx, tenantID, userID, reason)
		if err != nil {
			return 0, internalErr(err)
		}
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: tenantID, Action: "session.revoke_user", TargetType: "user",
			TargetID: userID, Result: model.AuditSuccess, Reason: reason,
			Metadata: map[string]any{"revoked": n},
		}); err != nil {
			return 0, internalErr(err)
		}
		return n, nil
	})
}

func (s *Service) revokeByID(ctx context.Context, tx pgx.Tx, tenantID, sessionID, reason string) (int64, error) {
	if err := db.SetTenant(ctx, tx, tenantID); err != nil {
		return 0, internalErr(err)
	}
	tag, err := tx.Exec(ctx, `
		UPDATE sessions SET revoked_at = now(), revoke_reason = $2
		WHERE id = $1::uuid AND revoked_at IS NULL`, sessionID, reason)
	if err != nil {
		return 0, internalErr(fmt.Errorf("revoke session: %w", err))
	}
	if tag.RowsAffected() > 0 {
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: tenantID, Action: "session.revoke", TargetType: "session",
			TargetID: sessionID, Result: model.AuditSuccess, Reason: reason,
		}); err != nil {
			return 0, internalErr(err)
		}
	}
	return tag.RowsAffected(), nil
}

// SwitchTenant меняет активную организацию сессии. Сессия ротируется:
// старая отзывается, создаётся новая с новым токеном (core заменяет cookie).
func (s *Service) SwitchTenant(ctx context.Context, in SwitchTenantInput) (*SessionView, error) {
	raw := token.Normalize(in.Token)
	if raw == "" || !token.CheckShape(raw) {
		return nil, httpx.Unauthorized("invalid_session", "Сессия недействительна")
	}
	newTenantID, err := db.UUID(in.TenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	ip := validateIP(in.IP)
	now := s.Now()

	return db.InTxValue(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) (*SessionView, error) {
		if err := db.SetSessionLookup(ctx, tx, true); err != nil {
			return nil, internalErr(err)
		}
		var sess model.Session
		var revokedAt pgtype.Timestamptz
		var lastSeen pgtype.Timestamptz
		err := tx.QueryRow(ctx, `
			SELECT id::text, user_id::text, tenant_id::text, oidc_subject, expires_at, revoked_at, last_seen_at
			FROM sessions WHERE token_hash = $1`, token.Hash(raw)).
			Scan(&sess.ID, &sess.UserID, &sess.TenantID, &sess.OIDCSubject, &sess.ExpiresAt, &revokedAt, &lastSeen)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.Unauthorized("invalid_session", "Сессия недействительна")
		}
		if err != nil {
			return nil, internalErr(fmt.Errorf("load session: %w", err))
		}
		if revokedAt.Valid || !now.Before(sess.ExpiresAt) {
			return nil, httpx.Unauthorized("invalid_session", "Сессия недействительна")
		}
		if err := db.SetSessionLookup(ctx, tx, false); err != nil {
			return nil, internalErr(err)
		}
		if err := db.SetTenant(ctx, tx, sess.TenantID); err != nil {
			return nil, internalErr(err)
		}

		// Проверяем членство в новой организации (RLS: её tenant-контекст).
		if err := db.SetTenant(ctx, tx, newTenantID); err != nil {
			return nil, internalErr(err)
		}
		if err := db.SetUser(ctx, tx, sess.UserID); err != nil {
			return nil, internalErr(err)
		}
		mb, err := s.membership(ctx, tx, newTenantID, sess.UserID)
		if errors.Is(err, db.ErrNotFound) {
			return nil, forbidden("no_membership", "Нет членства в выбранной организации")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		if mb.Status != model.MembershipActive {
			return nil, forbidden("membership_disabled", "Членство в выбранной организации неактивно")
		}
		roles, permissions, err := s.rolesAndPermissions(ctx, tx, mb.ID)
		if err != nil {
			return nil, internalErr(err)
		}
		if len(roles) == 0 {
			return nil, forbidden("no_roles", "Пользователю не назначены роли в организации")
		}
		tenant, planCode, seats, err := s.loadTenant(ctx, tx, newTenantID)
		if err != nil {
			return nil, internalErr(err)
		}
		if tenant.Status != model.TenantActive {
			return nil, forbidden("tenant_suspended", "Организация приостановлена")
		}
		var user model.User
		var lastLogin pgtype.Timestamptz
		if err := tx.QueryRow(ctx, `
			SELECT id::text, email, display_name, status, created_at, last_login_at
			FROM users WHERE id = $1::uuid`, sess.UserID).
			Scan(&user.ID, &user.Email, &user.DisplayName, &user.Status, &user.CreatedAt, &lastLogin); err != nil {
			return nil, internalErr(fmt.Errorf("load user: %w", err))
		}
		if user.Status != model.UserActive {
			return nil, forbidden("user_disabled", "Учётная запись отключена")
		}
		licenseStatus, _, _, err := s.licenseStatus(ctx, tx, newTenantID, sess.UserID)
		if err != nil {
			return nil, internalErr(err)
		}

		// Ротация: старую сессию отзываем в её tenant-контексте.
		if err := db.SetTenant(ctx, tx, sess.TenantID); err != nil {
			return nil, internalErr(err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE sessions SET revoked_at = now(), revoke_reason = 'tenant_switch'
			WHERE id = $1::uuid AND revoked_at IS NULL`, sess.ID); err != nil {
			return nil, internalErr(fmt.Errorf("revoke old session: %w", err))
		}

		newRaw, newHash, err := token.Generate()
		if err != nil {
			return nil, internalErr(err)
		}
		expiresAt := token.Expiry(now, s.cfg.SessionTTL)
		var newID string
		if err := db.SetTenant(ctx, tx, newTenantID); err != nil {
			return nil, internalErr(err)
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO sessions (user_id, tenant_id, token_hash, oidc_subject, expires_at, ip, user_agent)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, nullif($6::text, '')::inet, NULL)
			RETURNING id::text`, user.ID, newTenantID, newHash, sess.OIDCSubject, expiresAt, ip).Scan(&newID); err != nil {
			return nil, internalErr(fmt.Errorf("insert rotated session: %w", err))
		}
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: newTenantID, ActorID: user.ID, Action: "session.switch_tenant",
			TargetType: "session", TargetID: newID, Result: model.AuditSuccess,
			Metadata: map[string]any{"previous_tenant_id": sess.TenantID},
		}); err != nil {
			return nil, internalErr(err)
		}
		memberships, err := s.membershipsForUser(ctx, tx, user.ID)
		if err != nil {
			return nil, internalErr(err)
		}
		return &SessionView{
			SessionID:     newID,
			Token:         newRaw,
			ExpiresAt:     expiresAt,
			User:          UserView{ID: user.ID, Email: user.Email, DisplayName: user.DisplayName},
			Tenant:        tenantView(tenant, planCode, seats),
			Roles:         roles,
			Permissions:   permissions,
			LicenseStatus: licenseStatus,
			Memberships:   memberships,
		}, nil
	})
}

// ---------------------------------------------------------------- helpers

// ensureUser upsert пользователя по (issuer, subject). При первом входе
// пользователь сопоставляется с существующей записью по email (seed/Dex),
// иначе создаётся новый.
func (s *Service) ensureUser(ctx context.Context, tx pgx.Tx, issuer, subject, email, name string) (model.User, error) {
	var subjectID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO idp_subjects (issuer, subject, email, name)
		VALUES ($1, $2, nullif($3, ''), nullif($4, ''))
		ON CONFLICT (issuer, subject) DO UPDATE
			SET email = coalesce(nullif(EXCLUDED.email, ''), idp_subjects.email),
			    name = coalesce(nullif(EXCLUDED.name, ''), idp_subjects.name),
			    updated_at = now()
		RETURNING id::text`, issuer, subject, email, name).Scan(&subjectID); err != nil {
		return model.User{}, internalErr(fmt.Errorf("upsert idp subject: %w", err))
	}

	var user model.User
	var lastLogin pgtype.Timestamptz
	err := tx.QueryRow(ctx, `
		SELECT u.id::text, u.email, u.display_name, u.status, u.created_at, u.last_login_at
		FROM user_idp_subjects us
		JOIN users u ON u.id = us.user_id
		WHERE us.idp_subject_id = $1::uuid`, subjectID).
		Scan(&user.ID, &user.Email, &user.DisplayName, &user.Status, &user.CreatedAt, &lastLogin)
	switch {
	case err == nil:
		user.LastLoginAt = db.Time(lastLogin)
		if name != "" && name != user.DisplayName {
			if _, err := tx.Exec(ctx, `UPDATE users SET display_name = $2 WHERE id = $1::uuid AND display_name <> $2`,
				user.ID, name); err != nil {
				return model.User{}, internalErr(fmt.Errorf("update display_name: %w", err))
			}
			user.DisplayName = name
		}
		return user, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return model.User{}, internalErr(fmt.Errorf("load user by subject: %w", err))
	}

	// Сопоставление с существующим пользователем по email.
	err = tx.QueryRow(ctx, `
		SELECT id::text, email, display_name, status, created_at, last_login_at
		FROM users WHERE lower(email) = lower($1) LIMIT 1`, email).
		Scan(&user.ID, &user.Email, &user.DisplayName, &user.Status, &user.CreatedAt, &lastLogin)
	if err == nil {
		user.LastLoginAt = db.Time(lastLogin)
		if _, err := tx.Exec(ctx, `
			INSERT INTO user_idp_subjects (user_id, idp_subject_id) VALUES ($1::uuid, $2::uuid)
			ON CONFLICT DO NOTHING`, user.ID, subjectID); err != nil {
			return model.User{}, internalErr(fmt.Errorf("link idp subject: %w", err))
		}
		if name != "" {
			if _, err := tx.Exec(ctx, `UPDATE users SET display_name = $2 WHERE id = $1::uuid`,
				user.ID, name); err != nil {
				return model.User{}, internalErr(fmt.Errorf("update display_name: %w", err))
			}
			user.DisplayName = name
		}
		return user, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return model.User{}, internalErr(fmt.Errorf("load user by email: %w", err))
	}

	displayName := name
	if displayName == "" {
		if at := strings.IndexByte(email, '@'); at > 0 {
			displayName = email[:at]
		} else {
			displayName = email
		}
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO users (email, display_name) VALUES ($1, $2)
		RETURNING id::text, email, display_name, status, created_at`,
		email, displayName).Scan(&user.ID, &user.Email, &user.DisplayName, &user.Status, &user.CreatedAt); err != nil {
		return model.User{}, internalErr(fmt.Errorf("create user: %w", err))
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO user_idp_subjects (user_id, idp_subject_id) VALUES ($1::uuid, $2::uuid)`,
		user.ID, subjectID); err != nil {
		return model.User{}, internalErr(fmt.Errorf("link new idp subject: %w", err))
	}
	return user, nil
}

// revokeSessionsForUser отзывает все живые сессии пользователя в организации.
func (s *Service) revokeSessionsForUser(ctx context.Context, tx pgx.Tx, tenantID, userID, reason string) (int64, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE sessions SET revoked_at = now(), revoke_reason = $3
		WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND revoked_at IS NULL`,
		tenantID, userID, reason)
	if err != nil {
		return 0, fmt.Errorf("revoke user sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}

func (s *Service) recordLoginFailure(ctx context.Context, email, ip, reason string) {
	if reason == "" {
		reason = "unknown"
	}
	loginFailureCounter.WithLabelValues(reason).Inc()
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO login_failures (email, ip, reason)
		VALUES (nullif($1::text, ''), nullif($2::text, '')::inet, $3)`,
		email, ip, reason); err != nil {
		s.log.Warn("record login failure", "reason", reason, "error", err)
	}
}

func invalid(reason string) *SessionValidation {
	return &SessionValidation{
		Valid:       false,
		Reason:      reason,
		Roles:       []string{},
		Permissions: []string{},
		Memberships: []MembershipView{},
	}
}

func validEmail(email string) bool {
	if len(email) < 3 || len(email) > 320 {
		return false
	}
	at := strings.IndexByte(email, '@')
	if at <= 0 || at == len(email)-1 {
		return false
	}
	return !strings.ContainsAny(email, " \t\r\n")
}

// ensureUser... end

// DefaultTenant выбирает организацию по умолчанию для подтверждённого
// OIDC-контекста: первое активное членство пользователя. Используется, когда
// вход выполнен без явного ?tenant= (мультиорганизационный пользователь
// выбирает активную организацию позже, после входа).
func (s *Service) DefaultTenant(ctx context.Context, issuer, subject, email, name string) (string, error) {
	issuer = strings.TrimRight(strings.TrimSpace(issuer), "/")
	email = strings.ToLower(strings.TrimSpace(email))
	subject = strings.TrimSpace(subject)
	if s.cfg.OIDCIssuer != "" && issuer != s.cfg.OIDCIssuer {
		return "", unprocessable("issuer_mismatch", "issuer не совпадает с настроенным OIDC-провайдером",
			[]httpx.FieldError{fieldError("issuer", "issuer_mismatch", "Неверный issuer")})
	}
	if subject == "" || !validEmail(email) {
		return "", unprocessable("validation_error", "Некорректные данные OIDC-контекста",
			[]httpx.FieldError{
				fieldError("subject", "invalid", "subject обязателен"),
				fieldError("email", "invalid", "Некорректный email"),
			})
	}
	if len(name) > 200 {
		name = name[:200]
	}

	return db.InTxValue(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) (string, error) {
		user, err := s.ensureUser(ctx, tx, issuer, subject, email, name)
		if err != nil {
			return "", err
		}
		if user.Status != model.UserActive {
			return "", forbidden("user_disabled", "Учётная запись отключена")
		}
		if err := db.SetUser(ctx, tx, user.ID); err != nil {
			return "", internalErr(err)
		}
		mbs, err := s.membershipsForUser(ctx, tx, user.ID)
		if err != nil {
			return "", internalErr(err)
		}
		for _, m := range mbs {
			if m.Status == model.MembershipActive {
				return m.TenantID, nil
			}
		}
		return "", forbidden("no_membership", "Пользователь не является членом ни одной организации")
	})
}
