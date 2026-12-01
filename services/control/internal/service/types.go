package service

import "time"

// ---------------------------------------------------------------- сессии

// CreateSessionInput — подтверждённый OIDC-контекст + выбранная организация.
type CreateSessionInput struct {
	Issuer    string
	Subject   string
	Email     string
	Name      string
	TenantID  string
	IP        string
	UserAgent string
}

// ValidateSessionInput — предъявленный токен.
type ValidateSessionInput struct {
	Token     string
	IP        string
	UserAgent string
}

// RevokeSessionInput — селектор отзыва: token | session_id | user_id+tenant_id.
type RevokeSessionInput struct {
	Token     string
	SessionID string
	UserID    string
	TenantID  string
	Reason    string
	// AllTenants — отозвать все сессии пользователя во всех организациях.
	AllTenants bool
}

// SwitchTenantInput — смена активной организации (ротация сессии).
type SwitchTenantInput struct {
	Token    string
	TenantID string
	IP       string
}

// UserView — минимальное представление пользователя.
type UserView struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
}

// TenantView — организация (совместимо с Organization в core.v1.yaml).
type TenantView struct {
	ID        string    `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	PlanCode  string    `json:"plan_code,omitempty"`
	Seats     int       `json:"seats,omitempty"`
}

// MembershipView — членство для /me/organizations.
type MembershipView struct {
	MembershipID  string    `json:"membership_id"`
	TenantID      string    `json:"tenant_id"`
	TenantSlug    string    `json:"tenant_slug"`
	TenantName    string    `json:"tenant_name"`
	TenantStatus  string    `json:"tenant_status"`
	Status        string    `json:"status"`
	Roles         []string  `json:"roles"`
	LicenseStatus string    `json:"license_status"`
	CreatedAt     time.Time `json:"created_at"`
}

// SessionView — результат создания/смены сессии. Token отдаётся один раз.
type SessionView struct {
	SessionID     string           `json:"session_id"`
	Token         string           `json:"token"`
	ExpiresAt     time.Time        `json:"expires_at"`
	User          UserView         `json:"user"`
	Tenant        TenantView       `json:"tenant"`
	Roles         []string         `json:"roles"`
	Permissions   []string         `json:"permissions"`
	LicenseStatus string           `json:"license_status"`
	Memberships   []MembershipView `json:"memberships"`
}

// SessionValidation — результат проверки сессии. HTTP 200 даже при valid=false.
type SessionValidation struct {
	Valid         bool             `json:"valid"`
	Reason        string           `json:"reason,omitempty"`
	SessionID     string           `json:"session_id,omitempty"`
	ActorID       string           `json:"actor_id,omitempty"`
	UserID        string           `json:"user_id,omitempty"`
	TenantID      string           `json:"tenant_id,omitempty"`
	Email         string           `json:"email,omitempty"`
	DisplayName   string           `json:"display_name,omitempty"`
	Roles         []string         `json:"roles"`
	Permissions   []string         `json:"permissions"`
	LicenseStatus string           `json:"license_status,omitempty"`
	Tenant        *TenantView      `json:"tenant,omitempty"`
	Memberships   []MembershipView `json:"memberships"`
	ExpiresAt     *time.Time       `json:"expires_at,omitempty"`
	LastSeenAt    *time.Time       `json:"last_seen_at,omitempty"`
}

// ---------------------------------------------------------------- authorize

// AuthorizeInput — проверка конкретного действия.
type AuthorizeInput struct {
	ActorID        string
	TenantID       string
	Permission     string
	ProjectOwnerID string
	Action         string
	CorrelationID  string
}

// AuthorizeResult — решение allow/deny с причиной.
type AuthorizeResult struct {
	Allow         bool     `json:"allow"`
	Reason        string   `json:"reason"`
	Detail        string   `json:"detail,omitempty"`
	ActorID       string   `json:"actor_id"`
	UserID        string   `json:"user_id"`
	TenantID      string   `json:"tenant_id"`
	Roles         []string `json:"roles"`
	Permissions   []string `json:"permissions"`
	LicenseStatus string   `json:"license_status"`
	Permission    string   `json:"permission"`
}

// ---------------------------------------------------------------- квоты

// ReserveInput — атомарное резервирование квоты.
type ReserveInput struct {
	TenantID       string
	Operation      string
	Units          string
	IdempotencyKey string
	ActorID        string
	CorrelationID  string
}

// CommitInput — подтверждение резервирования (полное или частичное).
type CommitInput struct {
	TenantID      string
	ReservationID string
	Units         string
	ActorID       string
	CorrelationID string
}

// ReleaseInput — освобождение резервирования.
type ReleaseInput struct {
	TenantID      string
	ReservationID string
	ActorID       string
	CorrelationID string
}

// QuotaView — срез лимита/потребления по операции.
type QuotaView struct {
	Operation   string    `json:"operation"`
	Limit       string    `json:"limit"`
	Used        string    `json:"used"`
	Reserved    string    `json:"reserved"`
	Remaining   string    `json:"remaining"`
	PeriodStart time.Time `json:"period_start"`
	PeriodEnd   time.Time `json:"period_end"`
}

// ReservationView — состояние резервирования и срез квоты.
type ReservationView struct {
	ReservationID    string     `json:"reservation_id"`
	TenantID         string     `json:"tenant_id"`
	Operation        string     `json:"operation"`
	Units            string     `json:"units"`
	CommittedUnits   string     `json:"committed_units,omitempty"`
	State            string     `json:"state"`
	IdempotencyKey   string     `json:"idempotency_key"`
	IdempotentReplay bool       `json:"idempotent_replay"`
	Quota            QuotaView  `json:"quota"`
	CreatedAt        time.Time  `json:"created_at"`
	SettledAt        *time.Time `json:"settled_at,omitempty"`
}

// ---------------------------------------------------------------- организации

// PlanView — тариф.
type PlanView struct {
	Code       string `json:"code"`
	Name       string `json:"name"`
	PriceMonth string `json:"price_month"`
	Currency   string `json:"currency"`
	Seats      int    `json:"seats"`
}

// SubscriptionView — подписка.
type SubscriptionView struct {
	TenantID    string    `json:"tenant_id"`
	PlanCode    string    `json:"plan_code"`
	PlanName    string    `json:"plan_name"`
	Status      string    `json:"status"`
	Seats       int       `json:"seats"`
	Currency    string    `json:"currency"`
	PriceMonth  string    `json:"price_month"`
	PeriodStart time.Time `json:"period_start"`
	PeriodEnd   time.Time `json:"period_end"`
}

// LicenseInfo — лицензия конкретного пользователя.
type LicenseInfo struct {
	Status     string     `json:"status"`
	LicenseID  *string    `json:"license_id,omitempty"`
	AssignedAt *time.Time `json:"assigned_at,omitempty"`
}

// SeatInfo — занятость мест.
type SeatInfo struct {
	Assigned  int `json:"assigned"`
	Limit     int `json:"limit"`
	Available int `json:"available"`
}

// Entitlements — права организации: план, лицензия, квоты.
type Entitlements struct {
	TenantID     string            `json:"tenant_id"`
	Tenant       TenantView        `json:"tenant"`
	Plan         *PlanView         `json:"plan,omitempty"`
	Subscription *SubscriptionView `json:"subscription,omitempty"`
	License      LicenseInfo       `json:"license"`
	Licenses     SeatInfo          `json:"licenses"`
	Quotas       []QuotaView       `json:"quotas"`
}

// MemberCounts — счётчики членства.
type MemberCounts struct {
	Active  int `json:"active"`
	Invited int `json:"invited"`
	Total   int `json:"total"`
}

// TenantDetail — организация с подпиской, местами, членством и квотами.
type TenantDetail struct {
	ID           string            `json:"id"`
	Slug         string            `json:"slug"`
	Name         string            `json:"name"`
	Status       string            `json:"status"`
	CreatedAt    time.Time         `json:"created_at"`
	PlanCode     string            `json:"plan_code,omitempty"`
	Seats        int               `json:"seats"`
	Subscription *SubscriptionView `json:"subscription,omitempty"`
	Licenses     SeatInfo          `json:"licenses"`
	Members      MemberCounts      `json:"members"`
	Quotas       []QuotaView       `json:"quotas"`
}

// ---------------------------------------------------------------- членство и лицензии

// InviteMemberInput — приглашение/обновление ролей сотрудника.
type InviteMemberInput struct {
	TenantID    string
	Email       string
	DisplayName string
	Roles       []string
	ActorID     string
	CallerRoles []string
}

// UpdateMemberInput — изменение ролей/статуса члена организации.
type UpdateMemberInput struct {
	TenantID    string
	UserID      string
	Roles       []string
	Status      string
	ActorID     string
	CallerRoles []string
}

// MemberView — сотрудник организации.
type MemberView struct {
	ID            string    `json:"id"`
	Email         string    `json:"email"`
	DisplayName   string    `json:"display_name"`
	Roles         []string  `json:"roles"`
	Status        string    `json:"status"`
	LicenseStatus string    `json:"license_status"`
	CreatedAt     time.Time `json:"created_at"`
}

// LicenseView — именованное рабочее место.
type LicenseView struct {
	ID              string     `json:"id"`
	TenantID        string     `json:"tenant_id"`
	UserID          string     `json:"user_id"`
	UserEmail       string     `json:"user_email,omitempty"`
	UserDisplayName string     `json:"user_display_name,omitempty"`
	Status          string     `json:"status"`
	AssignedAt      time.Time  `json:"assigned_at"`
	AssignedBy      *string    `json:"assigned_by,omitempty"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
	RevokedBy       *string    `json:"revoked_by,omitempty"`
}

// RevokeLicenseInput — отзыв лицензии.
type RevokeLicenseInput struct {
	TenantID  string
	LicenseID string
	ActorID   string
}

// AssignLicenseInput — назначение лицензии.
type AssignLicenseInput struct {
	TenantID string
	UserID   string
	ActorID  string
}

// SubscriptionPatch — ручное изменение тарифа/срока.
type SubscriptionPatch struct {
	TenantID  string
	PlanCode  *string
	Status    *string
	PeriodEnd *time.Time
	ActorID   string
}

// AuditView — запись журнала для выдачи.
type AuditView struct {
	ID            int64          `json:"id"`
	TenantID      string         `json:"tenant_id"`
	ActorID       *string        `json:"actor_id,omitempty"`
	Action        string         `json:"action"`
	TargetType    string         `json:"target_type,omitempty"`
	TargetID      string         `json:"target_id,omitempty"`
	Result        string         `json:"result"`
	Reason        string         `json:"reason,omitempty"`
	CorrelationID string         `json:"correlation_id,omitempty"`
	RequestID     string         `json:"request_id,omitempty"`
	Metadata      map[string]any `json:"metadata"`
	CreatedAt     time.Time      `json:"created_at"`
}
