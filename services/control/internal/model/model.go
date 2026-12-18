// Package model содержит доменные структуры Control Service. Это не ORM:
// структуры заполняются явными SQL-запросами в пакете service.
package model

import (
	"time"

	"github.com/shopspring/decimal"
)

// SystemTenantID — системный (платформенный) tenant. Не содержит клиентских
// данных: в нём живут только администраторы платформы.
const SystemTenantID = "00000000-0000-0000-0000-000000000000"

// Роли. Ровно три роли платформы; роль reviewer удалена миграцией 0006,
// её права перешли оценщику (appraiser).
const (
	RolePlatformAdmin = "platform_admin"
	RoleOrgAdmin      = "org_admin"
	RoleAppraiser     = "appraiser"
)

// Статусы.
const (
	UserActive   = "active"
	UserDisabled = "disabled"

	TenantActive    = "active"
	TenantSuspended = "suspended"

	MembershipInvited  = "invited"
	MembershipActive   = "active"
	MembershipDisabled = "disabled"

	LicenseAssigned = "assigned"
	LicenseRevoked  = "revoked"
	LicenseNone     = "none"

	StateReserved  = "reserved"
	StateCommitted = "committed"
	StateReleased  = "released"

	SubscriptionTrial     = "trial"
	SubscriptionActive    = "active"
	SubscriptionPastDue   = "past_due"
	SubscriptionCancelled = "cancelled"

	AuditSuccess = "success"
	AuditFailure = "failure"
	AuditDeny    = "deny"
)

// User — пользователь платформы.
type User struct {
	ID          string
	Email       string
	DisplayName string
	Status      string
	CreatedAt   time.Time
	LastLoginAt *time.Time
}

// Tenant — организация.
type Tenant struct {
	ID        string
	Slug      string
	Name      string
	Status    string
	CreatedAt time.Time
}

// Membership — членство пользователя в организации.
type Membership struct {
	ID            string
	TenantID      string
	UserID        string
	Status        string
	Roles         []string
	LicenseStatus string
	Tenant        Tenant
	CreatedAt     time.Time
}

// Member — член организации для выдачи наружу.
type Member struct {
	UserID        string
	Email         string
	DisplayName   string
	UserStatus    string
	MembershipID  string
	Status        string
	Roles         []string
	LicenseStatus string
	CreatedAt     time.Time
}

// Plan — тариф.
type Plan struct {
	ID         string
	Code       string
	Name       string
	PriceMonth decimal.Decimal
	Currency   string
	Seats      int
	Quota      map[string]decimal.Decimal
}

// Subscription — подписка организации на тариф.
type Subscription struct {
	ID          string
	TenantID    string
	PlanID      string
	PlanCode    string
	PlanName    string
	Status      string
	Seats       int
	Currency    string
	PriceMonth  decimal.Decimal
	PeriodStart time.Time
	PeriodEnd   time.Time
	CreatedAt   time.Time
}

// Active сообщает, действует ли подписка на момент now.
func (s Subscription) Active(now time.Time) bool {
	switch s.Status {
	case SubscriptionTrial, SubscriptionActive, SubscriptionPastDue:
		return !now.After(s.PeriodEnd)
	default:
		return false
	}
}

// License — именованное рабочее место.
type License struct {
	ID              string
	TenantID        string
	UserID          string
	UserEmail       string
	UserDisplayName string
	Status          string
	AssignedAt      time.Time
	AssignedBy      *string
	RevokedAt       *time.Time
	RevokedBy       *string
}

// Reservation — резервирование квоты.
type Reservation struct {
	ID             string
	TenantID       string
	Operation      string
	Units          decimal.Decimal
	CommittedUnits decimal.Decimal
	IdempotencyKey string
	State          string
	CreatedAt      time.Time
	SettledAt      *time.Time
}

// QuotaUsage — срез потребления по операции за период подписки.
type QuotaUsage struct {
	Operation   string
	Limit       decimal.Decimal
	Used        decimal.Decimal
	Reserved    decimal.Decimal
	PeriodStart time.Time
	PeriodEnd   time.Time
}

// Remaining — остаток лимита (не меньше нуля).
func (q QuotaUsage) Remaining() decimal.Decimal {
	rem := q.Limit.Sub(q.Used).Sub(q.Reserved)
	if rem.IsNegative() {
		return decimal.Zero
	}
	return rem
}

// AuditEvent — запись журнала платформенных действий.
type AuditEvent struct {
	ID            int64
	TenantID      string
	ActorID       *string
	Action        string
	TargetType    string
	TargetID      string
	Result        string
	Reason        string
	CorrelationID string
	RequestID     string
	Metadata      map[string]any
	CreatedAt     time.Time
}

// Session — серверная сессия. Хеш токена наружу не выдаётся.
type Session struct {
	ID           string
	UserID       string
	TenantID     string
	OIDCSubject  string
	ExpiresAt    time.Time
	RevokedAt    *time.Time
	RevokeReason string
	CreatedAt    time.Time
	LastSeenAt   time.Time
}

// LicenseStatus нормализует статус лицензии ("none" при отсутствии).
func LicenseStatus(raw string) string {
	if raw == "" {
		return LicenseNone
	}
	return raw
}
