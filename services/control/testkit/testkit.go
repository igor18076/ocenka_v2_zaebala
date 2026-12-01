// Package testkit — небольшой фасад для интеграционных тестов Control Service.
//
// Пакет существует потому, что Go запрещает импортировать services/control/internal/*
// из tests/integration. Он не содержит бизнес-логики: только сборку конфигурации,
// миграции, seed и HTTP-обработчика, плюс реэкспорт констант, нужных тестам.
package testkit

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ocenka/libs/go/pgdb"
	"ocenka/services/control/internal/api"
	"ocenka/services/control/internal/config"
	"ocenka/services/control/internal/db"
	"ocenka/services/control/internal/model"
	"ocenka/services/control/internal/policy"
	"ocenka/services/control/internal/seed"
	"ocenka/services/control/internal/service"
	"ocenka/services/control/migrations"
)

// TestIssuer — issuer, который передаёт core после проверки OIDC.
const TestIssuer = "https://issuer.test"

// TestInternalToken — служебный токен для тестового HTTP-клиента.
const TestInternalToken = "test-internal-token-0123456789"

// Re-экспорт доменных констант (тестам недоступен internal/model).
const (
	SystemTenantID = model.SystemTenantID

	TenantStolica = seed.TenantStolica
	TenantBalt    = seed.TenantBalt

	UserAppraiser  = seed.UserAppraiser
	UserReviewer   = seed.UserReviewer
	UserOrgAdmin   = seed.UserOrgAdmin
	UserPlatform   = seed.UserPlatform
	UserAppraiser2 = seed.UserAppraiser2

	SubjectAppraiser  = seed.SubjectAppraiser
	SubjectReviewer   = seed.SubjectReviewer
	SubjectOrgAdmin   = seed.SubjectOrgAdmin
	SubjectPlatform   = seed.SubjectPlatform
	SubjectAppraiser2 = seed.SubjectAppraiser2

	RolePlatformAdmin = model.RolePlatformAdmin
	RoleOrgAdmin      = model.RoleOrgAdmin
	RoleAppraiser     = model.RoleAppraiser
	RoleReviewer      = model.RoleReviewer

	MembershipInvited  = model.MembershipInvited
	MembershipActive   = model.MembershipActive
	MembershipDisabled = model.MembershipDisabled

	LicenseAssigned = model.LicenseAssigned
	LicenseRevoked  = model.LicenseRevoked
	LicenseNone     = model.LicenseNone

	StateReserved  = model.StateReserved
	StateCommitted = model.StateCommitted
	StateReleased  = model.StateReleased

	AuditSuccess = model.AuditSuccess
	AuditDeny    = model.AuditDeny
)

// Причины отказа authorize.
const (
	ReasonOK                   = policy.ReasonOK
	ReasonMembershipRequired   = policy.ReasonMembershipRequired
	ReasonMembershipInvited    = policy.ReasonMembershipInvited
	ReasonMembershipDisabled   = policy.ReasonMembershipDisabled
	ReasonPermissionDenied     = policy.ReasonPermissionDenied
	ReasonLicenseRequired      = policy.ReasonLicenseRequired
	ReasonNotProjectOwner      = policy.ReasonNotProjectOwner
	ReasonTenantSuspended      = policy.ReasonTenantSuspended
	ReasonUserDisabled         = policy.ReasonUserDisabled
	ReasonSubscriptionInactive = policy.ReasonSubscriptionInactive
)

// Env — тестовое окружение: пул, конфигурация и HTTP-обработчик.
// Тип config.Config остаётся внутренним: тест получает Env и не называет его.
type Env struct {
	Pool *pgxpool.Pool
	cfg  config.Config
}

// NewEnv применяет миграции, открывает пул и собирает конфигурацию.
func NewEnv(ctx context.Context, dsn string) (*Env, error) {
	if _, err := Migrate(ctx, dsn); err != nil {
		return nil, err
	}
	pool, err := Open(ctx, dsn)
	if err != nil {
		return nil, err
	}
	return &Env{Pool: pool, cfg: BaseConfig(dsn)}, nil
}

// Seed применяет идемпотентный демо-seed.
func (e *Env) Seed(ctx context.Context) error {
	return seed.Run(ctx, e.Pool, e.cfg, DiscardLogger())
}

// Handler — внутренний HTTP API с production-кодом.
func (e *Env) Handler() http.Handler {
	return Handler(e.Pool, e.cfg, DiscardLogger())
}

// Close закрывает пул.
func (e *Env) Close() { e.Pool.Close() }

// BaseConfig — конфигурация Control Service для тестовой БД.
func BaseConfig(dsn string) config.Config {
	return config.Config{
		Env:             "test",
		LogLevel:        "error",
		HTTPPort:        "0",
		DBURL:           dsn,
		InternalToken:   TestInternalToken,
		OIDCIssuer:      TestIssuer,
		SessionTTL:      time.Hour,
		LoginRateMax:    1000,
		LoginRateWindow: time.Minute,
		MaxBodyBytes:    1 << 20,
		DBMaxConns:      5,
		SeedEnabled:     true,
	}
}

// Migrate применяет миграции Control Service.
func Migrate(ctx context.Context, dsn string) ([]string, error) {
	return pgdb.Migrate(ctx, dsn, migrations.FS, migrations.Dir, pgdb.LockKey("control-integration"))
}

// Open открывает пул соединений.
func Open(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	return pgdb.Open(ctx, dsn, 5)
}

// Seed выполняет идемпотентный демо-seed.
func Seed(ctx context.Context, pool *pgxpool.Pool, cfg config.Config, logger *slog.Logger) error {
	return seed.Run(ctx, pool, cfg, logger)
}

// Handler собирает внутренний HTTP API с тем же кодом, что и в production.
func Handler(pool *pgxpool.Pool, cfg config.Config, logger *slog.Logger) http.Handler {
	svc := service.New(pool, cfg, logger)
	return api.New(svc, logger, cfg.InternalToken)
}

// InTenant выполняет запрос в транзакции с tenant-контекстом (RLS).
func InTenant(ctx context.Context, pool *pgxpool.Pool, tenantID string, fn func(context.Context, pgx.Tx) error) error {
	return db.InTenant(ctx, pool, tenantID, "", fn)
}

// EffectivePermissions — разрешения ролей (для заголовков внутреннего вызова).
func EffectivePermissions(roles []string) []string {
	return policy.EffectivePermissions(roles)
}

// RoleMatrix — копия матрицы роль→разрешения для сверки с БД.
func RoleMatrix() map[string][]string {
	out := make(map[string][]string, len(policy.Matrix))
	for role, perms := range policy.Matrix {
		cp := append([]string{}, perms...)
		sort.Strings(cp)
		out[role] = cp
	}
	return out
}

// DiscardLogger — логгер, не засоряющий вывод тестов.
func DiscardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
