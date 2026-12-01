package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"ocenka/libs/go/httpx"
	"ocenka/services/control/internal/db"
	"ocenka/services/control/internal/model"
)

// ListTenants возвращает организации платформы (без системной по умолчанию).
func (s *Service) ListTenants(ctx context.Context, includeSystem bool) ([]TenantView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text FROM tenants
		WHERE ($1::boolean OR id <> $2::uuid)
		ORDER BY name, id
		LIMIT 200`, includeSystem, model.SystemTenantID)
	if err != nil {
		return nil, internalErr(fmt.Errorf("list tenants: %w", err))
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, internalErr(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, internalErr(err)
	}

	return db.InTxValue(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) ([]TenantView, error) {
		out := make([]TenantView, 0, len(ids))
		for _, id := range ids {
			if err := db.SetTenant(ctx, tx, id); err != nil {
				return nil, internalErr(err)
			}
			tenant, planCode, seats, err := s.loadTenant(ctx, tx, id)
			if err != nil {
				return nil, internalErr(err)
			}
			out = append(out, tenantView(tenant, planCode, seats))
		}
		return out, nil
	})
}

// ListActorTenants возвращает организации, в которых пользователь состоит.
// Нужно для администратора организации: он не видит все организации платформы,
// но должен видеть свою (панель администрирования запрашивает список).
func (s *Service) ListActorTenants(ctx context.Context, actorID string, includeSystem bool) ([]TenantView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT t.id::text
		FROM tenants t
		JOIN memberships m ON m.tenant_id = t.id
		WHERE m.user_id = $1::uuid AND m.status = 'active'
		  AND ($2::boolean OR t.id <> $3::uuid)
		ORDER BY t.name, t.id
		LIMIT 200`, actorID, includeSystem, model.SystemTenantID)
	if err != nil {
		return nil, internalErr(fmt.Errorf("list actor tenants: %w", err))
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, internalErr(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, internalErr(err)
	}
	return db.InTxValue(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) ([]TenantView, error) {
		out := make([]TenantView, 0, len(ids))
		for _, id := range ids {
			if err := db.SetTenant(ctx, tx, id); err != nil {
				return nil, internalErr(err)
			}
			tenant, planCode, seats, err := s.loadTenant(ctx, tx, id)
			if err != nil {
				return nil, internalErr(err)
			}
			out = append(out, tenantView(tenant, planCode, seats))
		}
		return out, nil
	})
}

// CreateTenant создаёт организацию с пробной подпиской (platform_admin).
func (s *Service) CreateTenant(ctx context.Context, name, slug, planCode, actorID string) (*TenantView, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 {
		return nil, unprocessable("validation_error", "Название организации обязательно (до 200 символов)",
			[]httpx.FieldError{fieldError("name", "invalid", "Укажите название до 200 символов")})
	}
	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug == "" {
		slug = "org-" + strings.ReplaceAll(strings.ToLower(uuid.NewString()), "-", "")[:12]
	} else if !validSlug(slug) {
		return nil, unprocessable("validation_error", "Некорректный slug",
			[]httpx.FieldError{fieldError("slug", "invalid", "Допустимы a-z, 0-9 и дефис, 2–63 символа")})
	}
	if planCode == "" {
		planCode = "trial"
	}

	return db.InTxValue(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) (*TenantView, error) {
		var planID string
		var seats int
		err := tx.QueryRow(ctx, `SELECT id::text, seats FROM plans WHERE lower(code) = lower($1)`, planCode).
			Scan(&planID, &seats)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, unprocessable("unknown_plan", "Тариф не найден",
				[]httpx.FieldError{fieldError("plan_code", "unknown", "Такой тариф отсутствует")})
		}
		if err != nil {
			return nil, internalErr(fmt.Errorf("load plan: %w", err))
		}

		var tenant model.Tenant
		err = tx.QueryRow(ctx, `
			INSERT INTO tenants (slug, name) VALUES ($1, $2)
			RETURNING id::text, slug, name, status, created_at`, slug, name).
			Scan(&tenant.ID, &tenant.Slug, &tenant.Name, &tenant.Status, &tenant.CreatedAt)
		if db.IsUniqueViolation(err) {
			return nil, conflict("organization_exists", "Организация с таким slug уже существует")
		}
		if err != nil {
			return nil, internalErr(fmt.Errorf("create tenant: %w", err))
		}

		if err := db.SetTenant(ctx, tx, tenant.ID); err != nil {
			return nil, internalErr(err)
		}
		periodStart := s.Now()
		periodEnd := periodStart.Add(14 * 24 * time.Hour)
		if _, err := tx.Exec(ctx, `
			INSERT INTO subscriptions (tenant_id, plan_id, status, period_start, period_end)
			VALUES ($1::uuid, $2::uuid, 'trial', $3, $4)`,
			tenant.ID, planID, periodStart, periodEnd); err != nil {
			return nil, internalErr(fmt.Errorf("create trial subscription: %w", err))
		}
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: tenant.ID, ActorID: actorID, Action: "tenant.create",
			TargetType: "tenant", TargetID: tenant.ID, Result: model.AuditSuccess,
			Metadata: map[string]any{"name": name, "slug": slug, "plan_code": planCode},
		}); err != nil {
			return nil, internalErr(err)
		}
		v := tenantView(tenant, planCode, seats)
		return &v, nil
	})
}

// GetTenant возвращает организацию с подпиской, местами, членством и квотами.
func (s *Service) GetTenant(ctx context.Context, tenantID string) (*TenantDetail, error) {
	id, err := db.UUID(tenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	return db.InTenantValue(ctx, s.pool, id, "", func(ctx context.Context, tx pgx.Tx) (*TenantDetail, error) {
		tenant, planCode, seats, err := s.loadTenant(ctx, tx, id)
		if errors.Is(err, db.ErrNotFound) {
			return nil, notFound("tenant_not_found", "Организация не найдена")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		sub, err := s.loadSubscription(ctx, tx, id)
		if err != nil && !errors.Is(err, db.ErrNotFound) {
			return nil, internalErr(err)
		}
		seatLimit := seats
		if sub != nil {
			seatLimit = sub.Seats
		}
		licenses, err := s.seatInfo(ctx, tx, id, seatLimit)
		if err != nil {
			return nil, internalErr(err)
		}
		members, err := s.memberCounts(ctx, tx, id)
		if err != nil {
			return nil, internalErr(err)
		}
		quotas, _, err := s.quotaSnapshot(ctx, tx, id)
		if err != nil {
			return nil, internalErr(err)
		}
		detail := &TenantDetail{
			ID:        tenant.ID,
			Slug:      tenant.Slug,
			Name:      tenant.Name,
			Status:    tenant.Status,
			CreatedAt: tenant.CreatedAt,
			PlanCode:  planCode,
			Seats:     seatLimit,
			Licenses:  licenses,
			Members:   members,
			Quotas:    quotas,
		}
		if sub != nil {
			sv := subscriptionView(*sub)
			detail.Subscription = &sv
		}
		return detail, nil
	})
}

// Entitlements возвращает план, лицензию и квоты организации.
// userID опционален: если задан, в ответе будет статус его лицензии.
func (s *Service) Entitlements(ctx context.Context, tenantID, userID string) (*Entitlements, error) {
	id, err := db.UUID(tenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	var user string
	if userID != "" {
		user, err = db.UUID(userID)
		if err != nil {
			return nil, unprocessable("validation_error", "Некорректный user_id",
				[]httpx.FieldError{fieldError("user_id", "invalid_uuid", "Ожидается UUID")})
		}
	}
	return db.InTenantValue(ctx, s.pool, id, "", func(ctx context.Context, tx pgx.Tx) (*Entitlements, error) {
		if user != "" {
			if err := db.SetUser(ctx, tx, user); err != nil {
				return nil, internalErr(err)
			}
		}
		tenant, planCode, seats, err := s.loadTenant(ctx, tx, id)
		if errors.Is(err, db.ErrNotFound) {
			return nil, notFound("tenant_not_found", "Организация не найдена")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		out := &Entitlements{
			TenantID: id,
			Tenant:   tenantView(tenant, planCode, seats),
			License:  LicenseInfo{Status: model.LicenseNone},
			Quotas:   []QuotaView{},
		}
		sub, err := s.loadSubscription(ctx, tx, id)
		if err == nil {
			sv := subscriptionView(*sub)
			out.Subscription = &sv
			out.Plan = &PlanView{
				Code: sub.PlanCode, Name: sub.PlanName,
				PriceMonth: sub.PriceMonth.StringFixed(2),
				Currency:   sub.Currency, Seats: sub.Seats,
			}
			seats = sub.Seats
		} else if !errors.Is(err, db.ErrNotFound) {
			return nil, internalErr(err)
		}
		seatLimit := seats
		out.Licenses, err = s.seatInfo(ctx, tx, id, seatLimit)
		if err != nil {
			return nil, internalErr(err)
		}
		if user != "" {
			status, licenseID, assignedAt, err := s.licenseStatus(ctx, tx, id, user)
			if err != nil {
				return nil, internalErr(err)
			}
			out.License = LicenseInfo{Status: status, LicenseID: licenseID, AssignedAt: assignedAt}
		}
		out.Quotas, _, err = s.quotaSnapshot(ctx, tx, id)
		if err != nil {
			return nil, internalErr(err)
		}
		return out, nil
	})
}

// Usage возвращает квоты и потребление организации.
func (s *Service) Usage(ctx context.Context, tenantID string) ([]QuotaView, error) {
	id, err := db.UUID(tenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	return db.InTenantValue(ctx, s.pool, id, "", func(ctx context.Context, tx pgx.Tx) ([]QuotaView, error) {
		if _, _, _, err := s.loadTenant(ctx, tx, id); err != nil {
			if errors.Is(err, db.ErrNotFound) {
				return nil, notFound("tenant_not_found", "Организация не найдена")
			}
			return nil, internalErr(err)
		}
		quotas, _, err := s.quotaSnapshot(ctx, tx, id)
		if err != nil {
			return nil, internalErr(err)
		}
		return quotas, nil
	})
}

// ---------------------------------------------------------------- helpers

// seatInfo считает занятые места и лимит тарифа.
func (s *Service) seatInfo(ctx context.Context, q db.Querier, tenantID string, limit int) (SeatInfo, error) {
	var assigned int
	if err := q.QueryRow(ctx, `
		SELECT count(*) FROM licenses WHERE tenant_id = $1::uuid AND status = 'assigned'`, tenantID).
		Scan(&assigned); err != nil {
		return SeatInfo{}, fmt.Errorf("count licenses: %w", err)
	}
	available := limit - assigned
	if available < 0 {
		available = 0
	}
	return SeatInfo{Assigned: assigned, Limit: limit, Available: available}, nil
}

// memberCounts считает сотрудников по статусам.
func (s *Service) memberCounts(ctx context.Context, q db.Querier, tenantID string) (MemberCounts, error) {
	var c MemberCounts
	if err := q.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status = 'active'),
		       count(*) FILTER (WHERE status = 'invited'),
		       count(*)
		FROM memberships WHERE tenant_id = $1::uuid`, tenantID).
		Scan(&c.Active, &c.Invited, &c.Total); err != nil {
		return MemberCounts{}, fmt.Errorf("count members: %w", err)
	}
	return c, nil
}

// quotaSnapshot строит срез по операциям плана и фактическим операциям
// потребления. Возвращает также подписку (nil, если её нет).
func (s *Service) quotaSnapshot(ctx context.Context, q db.Querier, tenantID string) ([]QuotaView, *model.Subscription, error) {
	limits, periodStart, periodEnd, err := s.loadPlanQuota(ctx, q, tenantID)
	if errors.Is(err, db.ErrNotFound) {
		return []QuotaView{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}

	used := map[string]decimal.Decimal{}
	rows, err := q.Query(ctx, `
		SELECT operation, coalesce(sum(units), 0)::text
		FROM usage_ledger
		WHERE tenant_id = $1::uuid AND event = 'commit'
		  AND created_at >= $2 AND created_at < $3
		GROUP BY operation`, tenantID, periodStart, periodEnd)
	if err != nil {
		return nil, nil, fmt.Errorf("sum committed usage: %w", err)
	}
	for rows.Next() {
		var op, raw string
		if err := rows.Scan(&op, &raw); err != nil {
			rows.Close()
			return nil, nil, err
		}
		used[op] = db.Dec(raw)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	reserved := map[string]decimal.Decimal{}
	rows, err = q.Query(ctx, `
		SELECT operation, coalesce(sum(units), 0)::text
		FROM quota_reservations
		WHERE tenant_id = $1::uuid AND state = 'reserved'
		GROUP BY operation`, tenantID)
	if err != nil {
		return nil, nil, fmt.Errorf("sum reserved: %w", err)
	}
	for rows.Next() {
		var op, raw string
		if err := rows.Scan(&op, &raw); err != nil {
			rows.Close()
			return nil, nil, err
		}
		reserved[op] = db.Dec(raw)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	ops := make([]string, 0, len(limits)+len(used)+len(reserved))
	seen := map[string]bool{}
	for op := range limits {
		ops = append(ops, op)
		seen[op] = true
	}
	for op := range used {
		if !seen[op] {
			ops = append(ops, op)
			seen[op] = true
		}
	}
	for op := range reserved {
		if !seen[op] {
			ops = append(ops, op)
			seen[op] = true
		}
	}
	sort.Strings(ops)

	out := make([]QuotaView, 0, len(ops))
	for _, op := range ops {
		limit := decimal.Zero
		if l, ok := limits[op]; ok {
			limit = l.Limit
		}
		u := used[op]
		r := reserved[op]
		out = append(out, QuotaView{
			Operation:   op,
			Limit:       limit.String(),
			Used:        u.String(),
			Reserved:    r.String(),
			Remaining:   quotaRemaining(limit, u, r).String(),
			PeriodStart: periodStart,
			PeriodEnd:   periodEnd,
		})
	}
	return out, nil, nil
}

func subscriptionView(sub model.Subscription) SubscriptionView {
	return SubscriptionView{
		TenantID:    sub.TenantID,
		PlanCode:    sub.PlanCode,
		PlanName:    sub.PlanName,
		Status:      sub.Status,
		Seats:       sub.Seats,
		Currency:    sub.Currency,
		PriceMonth:  sub.PriceMonth.StringFixed(2),
		PeriodStart: sub.PeriodStart,
		PeriodEnd:   sub.PeriodEnd,
	}
}

func validSlug(slug string) bool {
	if len(slug) < 2 || len(slug) > 63 {
		return false
	}
	for i, r := range slug {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-':
			if i == 0 || i == len(slug)-1 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func newID() string {
	return uuid.NewString()
}
