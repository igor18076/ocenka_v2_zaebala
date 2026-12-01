// Package service — прикладная логика Control Service: сессии, авторизация,
// организации, членство, лицензии, подписки, квоты и аудит платформы.
//
// Все операции с tenant-owned таблицами выполняются в транзакции с
// set_config('app.tenant_id'), иначе RLS (ENABLE + FORCE) не вернёт строк.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"ocenka/libs/go/httpx"
	"ocenka/libs/go/obs"
	"ocenka/services/control/internal/config"
	"ocenka/services/control/internal/db"
	"ocenka/services/control/internal/model"
	"ocenka/services/control/internal/ratelimit"
)

// Service — зависимости и состояние прикладного слоя.
type Service struct {
	pool    *pgxpool.Pool
	cfg     config.Config
	log     *slog.Logger
	limiter *ratelimit.Limiter
	now     func() time.Time
}

// New создаёт сервис.
func New(pool *pgxpool.Pool, cfg config.Config, log *slog.Logger) *Service {
	return &Service{
		pool:    pool,
		cfg:     cfg,
		log:     log,
		limiter: ratelimit.New(cfg.LoginRateMax, cfg.LoginRateWindow),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

// WithClock подменяет часы (тесты).
func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

// Now возвращает текущее время сервиса (UTC).
func (s *Service) Now() time.Time { return s.now().UTC() }

// MaxBodyBytes — предел тела внутреннего запроса (env MAX_BODY_BYTES).
func (s *Service) MaxBodyBytes() int64 {
	if s.cfg.MaxBodyBytes <= 0 {
		return 64 << 10
	}
	return s.cfg.MaxBodyBytes
}

// ---------------------------------------------------------------- caller / audit

type ctxKey int

const callerKey ctxKey = iota

// Caller — контекст исполнителя для аудита.
type Caller struct {
	ActorID       string
	CorrelationID string
	IP            string
}

// WithCaller кладёт контекст исполнителя.
func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey, c)
}

// CallerFrom достаёт контекст исполнителя.
func CallerFrom(ctx context.Context) Caller {
	c, _ := ctx.Value(callerKey).(Caller)
	return c
}

// AuditEntry — запись журнала платформенных действий.
type AuditEntry struct {
	TenantID   string
	ActorID    string
	Action     string
	TargetType string
	TargetID   string
	Result     string
	Reason     string
	IP         string
	Metadata   map[string]any
}

// writeAudit пишет append-only запись аудита в текущей транзакции.
func (s *Service) writeAudit(ctx context.Context, q db.Querier, e AuditEntry) error {
	caller := CallerFrom(ctx)
	actor := e.ActorID
	if actor == "" {
		actor = caller.ActorID
	}
	ip := e.IP
	if ip == "" {
		ip = caller.IP
	}
	result := e.Result
	if result == "" {
		result = model.AuditSuccess
	}
	meta := e.Metadata
	if meta == nil {
		meta = map[string]any{}
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("marshal audit metadata: %w", err)
	}
	_, err = q.Exec(ctx, `
		INSERT INTO audit_events
			(tenant_id, actor_id, action, target_type, target_id, result, reason,
			 correlation_id, request_id, ip, metadata)
		VALUES ($1::uuid, nullif($2::text, '')::uuid, $3, nullif($4::text, ''), nullif($5::text, ''),
		        $6, nullif($7::text, ''), nullif($8::text, ''), nullif($9::text, ''),
		        nullif($10::text, '')::inet, $11::jsonb)`,
		e.TenantID, actor, e.Action, e.TargetType, e.TargetID, result,
		e.Reason, caller.CorrelationID, obs.RequestIDFrom(ctx), ip, string(raw))
	if err != nil {
		return fmt.Errorf("insert audit event: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------- metrics

var (
	authorizeDecisions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "control_authorize_decisions_total",
		Help: "Решения authorize: allow/deny по причине.",
	}, []string{"decision", "reason"})

	sessionsCreated = promauto.NewCounter(prometheus.CounterOpts{
		Name: "control_sessions_created_total",
		Help: "Созданные сессии.",
	})

	loginFailureCounter = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "control_login_failures_total",
		Help: "Неудачные попытки входа по причине.",
	}, []string{"reason"})

	quotaOperations = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "control_quota_operations_total",
		Help: "Операции квот: reserve/commit/release и результат.",
	}, []string{"event", "result"})
)

// ---------------------------------------------------------------- errors

func badRequest(code, detail string) *httpx.Error { return httpx.BadRequest(code, detail) }

func unprocessable(code, detail string, fields []httpx.FieldError) *httpx.Error {
	return httpx.Unprocessable(code, detail, fields)
}

func forbidden(code, detail string) *httpx.Error { return httpx.Forbidden(code, detail) }

func notFound(code, detail string) *httpx.Error { return httpx.NotFound(code, detail) }

func conflict(code, detail string) *httpx.Error { return httpx.Conflict(code, detail) }

func internalErr(err error) *httpx.Error { return httpx.Internal(err) }

// errorCode достаёт код Problem из ошибки (для журнала и метрик).
func errorCode(err error) string {
	var apiErr *httpx.Error
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}
	return "internal_error"
}

// fieldError — ошибка одного поля.
func fieldError(field, code, message string) httpx.FieldError {
	return httpx.FieldError{Field: field, Code: code, Message: message}
}

// validateIP нормализует IP для inet-колонки; невалидный → пусто.
func validateIP(raw string) string {
	if raw == "" {
		return ""
	}
	if ip := net.ParseIP(raw); ip != nil {
		return ip.String()
	}
	return ""
}

// ---------------------------------------------------------------- shared queries

// loadTenant загружает организацию; ErrNotFound, если нет.
func (s *Service) loadTenant(ctx context.Context, q db.Querier, tenantID string) (model.Tenant, string, int, error) {
	var (
		t        model.Tenant
		planCode pgtype.Text
		seats    pgtype.Int4
	)
	err := q.QueryRow(ctx, `
		SELECT t.id::text, t.slug, t.name, t.status, t.created_at,
		       p.code, p.seats
		FROM tenants t
		LEFT JOIN subscriptions s ON s.tenant_id = t.id
		LEFT JOIN plans p ON p.id = s.plan_id
		WHERE t.id = $1::uuid`, tenantID).
		Scan(&t.ID, &t.Slug, &t.Name, &t.Status, &t.CreatedAt, &planCode, &seats)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Tenant{}, "", 0, db.ErrNotFound
	}
	if err != nil {
		return model.Tenant{}, "", 0, fmt.Errorf("load tenant: %w", err)
	}
	return t, planCode.String, int(seats.Int32), nil
}

// loadSubscription читает подписку организации (nil, если нет).
func (s *Service) loadSubscription(ctx context.Context, q db.Querier, tenantID string) (*model.Subscription, error) {
	var (
		sub    model.Subscription
		price  string
		planID pgtype.Text
	)
	err := q.QueryRow(ctx, `
		SELECT s.id::text, s.tenant_id::text, s.status, s.period_start, s.period_end, s.created_at,
		       p.id::text, p.code, p.name, p.price_month::text, p.currency, p.seats
		FROM subscriptions s
		JOIN plans p ON p.id = s.plan_id
		WHERE s.tenant_id = $1::uuid`, tenantID).
		Scan(&sub.ID, &sub.TenantID, &sub.Status, &sub.PeriodStart, &sub.PeriodEnd, &sub.CreatedAt,
			&planID, &sub.PlanCode, &sub.PlanName, &price, &sub.Currency, &sub.Seats)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, db.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load subscription: %w", err)
	}
	sub.PlanID = planID.String
	sub.PriceMonth = db.Dec(price)
	return &sub, nil
}

// loadPlanQuota читает map операция→лимит тарифа подписки.
func (s *Service) loadPlanQuota(ctx context.Context, q db.Querier, tenantID string) (map[string]model.QuotaUsage, time.Time, time.Time, error) {
	var (
		raw         string
		periodStart time.Time
		periodEnd   time.Time
	)
	err := q.QueryRow(ctx, `
		SELECT p.quota::text, s.period_start, s.period_end
		FROM subscriptions s
		JOIN plans p ON p.id = s.plan_id
		WHERE s.tenant_id = $1::uuid`, tenantID).
		Scan(&raw, &periodStart, &periodEnd)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, time.Time{}, db.ErrNotFound
	}
	if err != nil {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("load plan quota: %w", err)
	}
	var limits map[string]string
	if err := json.Unmarshal([]byte(raw), &limits); err != nil {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("parse plan quota: %w", err)
	}
	out := make(map[string]model.QuotaUsage, len(limits))
	for op, limit := range limits {
		out[op] = model.QuotaUsage{
			Operation:   op,
			Limit:       db.Dec(limit),
			PeriodStart: periodStart,
			PeriodEnd:   periodEnd,
		}
	}
	return out, periodStart, periodEnd, nil
}

// rolesAndPermissions читает роли членства и эффективные разрешения (из БД).
func (s *Service) rolesAndPermissions(ctx context.Context, q db.Querier, membershipID string) ([]string, []string, error) {
	var roles, perms []string
	err := q.QueryRow(ctx, `
		SELECT coalesce((SELECT array_agg(mr.role_key ORDER BY mr.role_key)
		                 FROM membership_roles mr WHERE mr.membership_id = $1::uuid), '{}'::text[]),
		       coalesce((SELECT array_agg(DISTINCT rp.permission_key ORDER BY rp.permission_key)
		                 FROM membership_roles mr2
		                 JOIN role_permissions rp ON rp.role_key = mr2.role_key
		                 WHERE mr2.membership_id = $1::uuid), '{}'::text[])`, membershipID).
		Scan(&roles, &perms)
	if err != nil {
		return nil, nil, fmt.Errorf("load membership roles: %w", err)
	}
	return roles, perms, nil
}

// membership читает членство (tenant,user).
func (s *Service) membership(ctx context.Context, q db.Querier, tenantID, userID string) (*model.Membership, error) {
	var m model.Membership
	var licenseStatus pgtype.Text
	err := q.QueryRow(ctx, `
		SELECT m.id::text, m.tenant_id::text, m.user_id::text, m.status, m.created_at,
		       coalesce(l.status, 'none')
		FROM memberships m
		LEFT JOIN licenses l ON l.tenant_id = m.tenant_id AND l.user_id = m.user_id AND l.status = 'assigned'
		WHERE m.tenant_id = $1::uuid AND m.user_id = $2::uuid`, tenantID, userID).
		Scan(&m.ID, &m.TenantID, &m.UserID, &m.Status, &m.CreatedAt, &licenseStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, db.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load membership: %w", err)
	}
	m.LicenseStatus = licenseStatus.String
	return &m, nil
}

// licenseStatus возвращает статус активной лицензии пользователя в организации.
func (s *Service) licenseStatus(ctx context.Context, q db.Querier, tenantID, userID string) (string, *string, *time.Time, error) {
	var (
		id         pgtype.Text
		status     string
		assignedAt pgtype.Timestamptz
	)
	err := q.QueryRow(ctx, `
		SELECT id::text, status, assigned_at
		FROM licenses
		WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND status = 'assigned'
		LIMIT 1`, tenantID, userID).Scan(&id, &status, &assignedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.LicenseNone, nil, nil, nil
	}
	if err != nil {
		return "", nil, nil, fmt.Errorf("load license: %w", err)
	}
	return status, db.Text(id), db.Time(assignedAt), nil
}

// membershipsForUser отдаёт все членства пользователя (RLS: свои членства).
func (s *Service) membershipsForUser(ctx context.Context, q db.Querier, userID string) ([]MembershipView, error) {
	rows, err := q.Query(ctx, `
		SELECT m.id::text, m.tenant_id::text, m.status, m.created_at,
		       t.slug, t.name, t.status,
		       coalesce(l.status, 'none'),
		       coalesce((SELECT array_agg(mr.role_key ORDER BY mr.role_key)
		                 FROM membership_roles mr WHERE mr.membership_id = m.id), '{}'::text[])
		FROM memberships m
		JOIN tenants t ON t.id = m.tenant_id
		LEFT JOIN licenses l ON l.tenant_id = m.tenant_id AND l.user_id = m.user_id AND l.status = 'assigned'
		WHERE m.user_id = $1::uuid
		ORDER BY t.name, m.tenant_id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list memberships: %w", err)
	}
	defer rows.Close()

	out := make([]MembershipView, 0, 4)
	for rows.Next() {
		var (
			v          MembershipView
			license    string
			tenantStat string
		)
		if err := rows.Scan(&v.MembershipID, &v.TenantID, &v.Status, &v.CreatedAt,
			&v.TenantSlug, &v.TenantName, &tenantStat, &license, &v.Roles); err != nil {
			return nil, fmt.Errorf("scan membership: %w", err)
		}
		v.TenantStatus = tenantStat
		v.LicenseStatus = license
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// tenantView собирает представление организации.
func tenantView(t model.Tenant, planCode string, seats int) TenantView {
	return TenantView{
		ID:        t.ID,
		Slug:      t.Slug,
		Name:      t.Name,
		Status:    t.Status,
		CreatedAt: t.CreatedAt,
		PlanCode:  planCode,
		Seats:     seats,
	}
}
