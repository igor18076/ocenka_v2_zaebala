// Package seed — идемпотентный демонстрационный seed Control Service.
//
// Создаёт две организации, пользователей Dex (сопоставление по email),
// членство, роли, лицензии, подписки и платформенного администратора.
// Данные синтетические; запуск запрещён при ENV=production.
package seed

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ocenka/services/control/internal/config"
	"ocenka/services/control/internal/db"
	"ocenka/services/control/internal/model"
)

// Детерминированные идентификаторы: повторный запуск не создаёт дублей.
const (
	// SystemTenantID — системный scope общих данных (не организация).
	SystemTenantID = model.SystemTenantID
	// PlatformTenantID — организация администратора платформы.
	// Отдельный UUID: системный scope нельзя использовать как организацию
	// (нулевой UUID запрещён в сессиях и RLS-контексте).
	PlatformTenantID = "33333333-3333-4333-8333-333333333333"
	TenantStolica    = "11111111-1111-4111-8111-111111111111"
	TenantBalt       = "22222222-2222-4222-8222-222222222222"

	UserAppraiser  = "7f1b0d2c-1a1e-4b7e-9a2f-000000000001"
	UserReviewer   = "7f1b0d2c-1a1e-4b7e-9a2f-000000000002"
	UserOrgAdmin   = "7f1b0d2c-1a1e-4b7e-9a2f-000000000003"
	UserPlatform   = "7f1b0d2c-1a1e-4b7e-9a2f-000000000004"
	UserAppraiser2 = "7f1b0d2c-1a1e-4b7e-9a2f-000000000005"

	SubjectAppraiser  = "a0000000-0000-4000-8000-000000000001"
	SubjectReviewer   = "a0000000-0000-4000-8000-000000000002"
	SubjectOrgAdmin   = "a0000000-0000-4000-8000-000000000003"
	SubjectPlatform   = "a0000000-0000-4000-8000-000000000004"
	SubjectAppraiser2 = "a0000000-0000-4000-8000-000000000005"
)

type tenantSeed struct {
	ID    string
	Slug  string
	Name  string
	Plan  string
	Users []userSeed
}

type userSeed struct {
	UserID      string
	SubjectID   string
	Email       string
	DisplayName string
	Roles       []string
	License     bool
}

// Run создаёт демо-данные. Идемпотентен.
func Run(ctx context.Context, pool *pgxpool.Pool, cfg config.Config, log *slog.Logger) error {
	if cfg.Env == "production" {
		return fmt.Errorf("seed-demo запрещён при ENV=production")
	}
	issuer := cfg.OIDCIssuer

	tenants := []tenantSeed{
		{
			ID: TenantStolica, Slug: "ocenka-stolica", Name: "Оценка-Столица", Plan: "standard",
			Users: []userSeed{
				{UserAppraiser, SubjectAppraiser, "appraiser@ocenka.local", "Оценщик (демо)", []string{model.RoleAppraiser}, true},
				// reviewer@ — бывший рецензент: роль reviewer удалена (0006),
				// учётная запись и лицензия сохранены, в обеих организациях — appraiser.
				{UserReviewer, SubjectReviewer, "reviewer@ocenka.local", "Рецензент (демо)", []string{model.RoleAppraiser}, true},
				{UserOrgAdmin, SubjectOrgAdmin, "orgadmin@ocenka.local", "Администратор организации (демо)", []string{model.RoleOrgAdmin}, false},
			},
		},
		{
			ID: TenantBalt, Slug: "baltexpert", Name: "БалтЭксперт", Plan: "enterprise",
			Users: []userSeed{
				{UserAppraiser2, SubjectAppraiser2, "appraiser2@ocenka.local", "Оценщик 2 (демо)", []string{model.RoleAppraiser}, true},
				// Один пользователь в двух организациях; в обеих роль appraiser.
				{UserReviewer, SubjectReviewer, "reviewer@ocenka.local", "Рецензент (демо)", []string{model.RoleAppraiser}, true},
			},
		},
	}

	now := time.Now().UTC().Truncate(time.Second)
	created := map[string]int{}

	return db.InTx(ctx, pool, func(ctx context.Context, tx pgx.Tx) error {
		// Системная организация и администратор платформы.
		if _, err := tx.Exec(ctx, `
			INSERT INTO tenants (id, slug, name, status) VALUES ($1::uuid, 'platform', 'Платформа Ocenka', 'active')
			ON CONFLICT DO NOTHING`, SystemTenantID); err != nil {
			return fmt.Errorf("seed system tenant: %w", err)
		}
		platformUser, err := ensureUser(ctx, tx, UserPlatform, "platform@ocenka.local", "Администратор платформы (демо)")
		if err != nil {
			return err
		}
		platformSubject, err := ensureSubject(ctx, tx, SubjectPlatform, issuer, "platform@ocenka.local", "Администратор платформы (демо)")
		if err != nil {
			return err
		}
		if err := linkSubject(ctx, tx, platformUser, platformSubject); err != nil {
			return err
		}
		if err := ensureMembership(ctx, tx, SystemTenantID, platformUser, model.MembershipActive, []string{model.RolePlatformAdmin}); err != nil {
			return err
		}

		for _, t := range tenants {
			if _, err := tx.Exec(ctx, `
				INSERT INTO tenants (id, slug, name, status) VALUES ($1::uuid, $2, $3, 'active')
				ON CONFLICT DO NOTHING`, t.ID, t.Slug, t.Name); err != nil {
				return fmt.Errorf("seed tenant %s: %w", t.Slug, err)
			}
			if err := db.SetTenant(ctx, tx, t.ID); err != nil {
				return err
			}
			var planID string
			var seats int
			if err := tx.QueryRow(ctx, `SELECT id::text, seats FROM plans WHERE lower(code) = lower($1)`, t.Plan).
				Scan(&planID, &seats); err != nil {
				return fmt.Errorf("seed plan %s (выполните migrate): %w", t.Plan, err)
			}
			var subExists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM subscriptions WHERE tenant_id = $1::uuid)`, t.ID).
				Scan(&subExists); err != nil {
				return err
			}
			if !subExists {
				if _, err := tx.Exec(ctx, `
					INSERT INTO subscriptions (tenant_id, plan_id, status, period_start, period_end)
					VALUES ($1::uuid, $2::uuid, 'active', $3::timestamptz, $3::timestamptz + interval '365 days')`,
					t.ID, planID, now.Add(-30*24*time.Hour)); err != nil {
					return fmt.Errorf("seed subscription %s: %w", t.Slug, err)
				}
				created["subscriptions"]++
			}
			for _, u := range t.Users {
				userID, err := ensureUser(ctx, tx, u.UserID, u.Email, u.DisplayName)
				if err != nil {
					return err
				}
				subjectID, err := ensureSubject(ctx, tx, u.SubjectID, issuer, u.Email, u.DisplayName)
				if err != nil {
					return err
				}
				if err := linkSubject(ctx, tx, userID, subjectID); err != nil {
					return err
				}
				if err := ensureMembership(ctx, tx, t.ID, userID, model.MembershipActive, u.Roles); err != nil {
					return err
				}
				if u.License {
					n, err := ensureLicense(ctx, tx, t.ID, userID, platformUser)
					if err != nil {
						return err
					}
					created["licenses"] += int(n)
				}
			}
		}
		log.Info("seed-demo завершён",
			"tenants", 3, "users", 5, "new_licenses", created["licenses"],
			"new_subscriptions", created["subscriptions"], "issuer", issuer, "env", cfg.Env)
		return nil
	})
}

func ensureUser(ctx context.Context, tx pgx.Tx, id, email, displayName string) (string, error) {
	if _, err := tx.Exec(ctx, `
		INSERT INTO users (id, email, display_name, status) VALUES ($1::uuid, $2, $3, 'active')
		ON CONFLICT DO NOTHING`, id, email, displayName); err != nil {
		return "", fmt.Errorf("seed user %s: %w", email, err)
	}
	var actual string
	// Пользователь мог быть создан ранее входом по OIDC — используем его id.
	if err := tx.QueryRow(ctx, `SELECT id::text FROM users WHERE lower(email) = lower($1)`, email).
		Scan(&actual); err != nil {
		return "", fmt.Errorf("seed user lookup %s: %w", email, err)
	}
	return actual, nil
}

func ensureSubject(ctx context.Context, tx pgx.Tx, id, issuer, email, name string) (string, error) {
	// Seed идемпотентен по стабильному id (Dex userID). При смене issuer
	// (например, dev → другое имя хоста) запись обновляется, а не дублируется:
	// конфликт первичного ключа иначе прерывал бы повторный seed.
	if _, err := tx.Exec(ctx, `
		INSERT INTO idp_subjects (id, issuer, subject, email, name)
		VALUES ($1::uuid, $2, $3, $4, $5)
		ON CONFLICT (id) DO UPDATE
		  SET issuer = EXCLUDED.issuer,
		      subject = EXCLUDED.subject,
		      email = EXCLUDED.email,
		      name = EXCLUDED.name`, id, issuer, id, email, name); err != nil {
		return "", fmt.Errorf("seed idp subject %s: %w", email, err)
	}
	var actual string
	if err := tx.QueryRow(ctx, `
		SELECT id::text FROM idp_subjects WHERE issuer = $1 AND subject = $2`, issuer, id).Scan(&actual); err != nil {
		return "", fmt.Errorf("seed idp subject lookup: %w", err)
	}
	return actual, nil
}

func linkSubject(ctx context.Context, tx pgx.Tx, userID, subjectID string) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO user_idp_subjects (user_id, idp_subject_id) VALUES ($1::uuid, $2::uuid)
		ON CONFLICT DO NOTHING`, userID, subjectID); err != nil {
		return fmt.Errorf("seed link subject: %w", err)
	}
	return nil
}

func ensureMembership(ctx context.Context, tx pgx.Tx, tenantID, userID, status string, roles []string) error {
	if err := db.SetTenant(ctx, tx, tenantID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO memberships (tenant_id, user_id, status) VALUES ($1::uuid, $2::uuid, $3)
		ON CONFLICT (tenant_id, user_id) DO NOTHING`, tenantID, userID, status); err != nil {
		return fmt.Errorf("seed membership: %w", err)
	}
	var membershipID string
	if err := tx.QueryRow(ctx, `
		SELECT id::text FROM memberships WHERE tenant_id = $1::uuid AND user_id = $2::uuid`,
		tenantID, userID).Scan(&membershipID); err != nil {
		return fmt.Errorf("seed membership lookup: %w", err)
	}
	for _, role := range roles {
		if _, err := tx.Exec(ctx, `
			INSERT INTO membership_roles (membership_id, role_key) VALUES ($1::uuid, $2)
			ON CONFLICT DO NOTHING`, membershipID, role); err != nil {
			return fmt.Errorf("seed membership role: %w", err)
		}
	}
	return nil
}

func ensureLicense(ctx context.Context, tx pgx.Tx, tenantID, userID, assignedBy string) (int64, error) {
	tag, err := tx.Exec(ctx, `
		INSERT INTO licenses (tenant_id, user_id, status, assigned_by)
		SELECT $1::uuid, $2::uuid, 'assigned', $3::uuid
		WHERE NOT EXISTS (
			SELECT 1 FROM licenses WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND status = 'assigned'
		)`, tenantID, userID, assignedBy)
	if err != nil {
		return 0, fmt.Errorf("seed license: %w", err)
	}
	return tag.RowsAffected(), nil
}
