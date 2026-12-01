package policy

import (
	"time"

	"ocenka/services/control/internal/model"
)

// Decision — результат проверки одного действия.
type Decision struct {
	Allow  bool
	Reason string
	Detail string
}

// DecisionInput — входные данные для чистой функции принятия решения.
// Заполняется из БД (service.Authorize) и в тестах — напрямую.
type DecisionInput struct {
	Permission string
	ActorID    string

	// project_owner_id — опциональная проверка владельца проекта.
	ProjectOwnerID string

	TenantFound  bool
	TenantStatus string

	UserFound  bool
	UserStatus string

	MembershipFound  bool
	MembershipStatus string

	// MembershipRoles — роли членства в целевой организации.
	MembershipRoles []string
	// RolePermissions — разрешения членства в целевой организации (из БД).
	RolePermissions []string
	// PlatformRoles — роли пользователя в системном tenant.
	PlatformRoles []string

	LicenseStatus string

	SubscriptionFound  bool
	SubscriptionActive bool

	Now time.Time
}

var reasonDetails = map[string]string{
	ReasonUnknownPermission:    "Неизвестное разрешение",
	ReasonTenantNotFound:       "Организация не найдена",
	ReasonTenantSuspended:      "Организация приостановлена",
	ReasonUserNotFound:         "Пользователь не найден",
	ReasonUserDisabled:         "Учётная запись отключена",
	ReasonMembershipRequired:   "Нет членства в организации",
	ReasonMembershipInvited:    "Приглашение ещё не активировано",
	ReasonMembershipDisabled:   "Членство в организации отключено",
	ReasonPermissionDenied:     "Разрешение не выдано (deny by default)",
	ReasonLicenseRequired:      "Не назначена лицензия (именованное рабочее место)",
	ReasonSubscriptionInactive: "Подписка организации неактивна",
	ReasonNotProjectOwner:      "Проект закреплён за другим сотрудником",
}

// DetailFor возвращает человекочитаемую причину отказа.
func DetailFor(reason string) string { return reasonDetails[reason] }

// Decide принимает решение allow/deny по конкретному разрешению.
//
// Порядок проверок: каталог разрешений → существование организации/
// пользователя → платформенный путь → статус организации → членство → явное
// разрешение → лицензия и подписка → владелец проекта. Deny by default.
func Decide(in DecisionInput) Decision {
	deny := func(reason string) Decision {
		return Decision{Allow: false, Reason: reason, Detail: DetailFor(reason)}
	}

	if !KnownPermission(in.Permission) {
		return deny(ReasonUnknownPermission)
	}
	if !in.TenantFound {
		return deny(ReasonTenantNotFound)
	}
	if !in.UserFound {
		return deny(ReasonUserNotFound)
	}
	if in.UserStatus != model.UserActive {
		return deny(ReasonUserDisabled)
	}

	// Администратор платформы выполняет платформенные действия в любой
	// организации без членства в ней. Доступ к содержимому проектов сюда не
	// входит, поэтому клиентские операции этот путь не открывает.
	if PlatformScoped(in.Permission) && ContainsRole(in.PlatformRoles, model.RolePlatformAdmin) {
		return Decision{Allow: true, Reason: ReasonOK}
	}

	if in.TenantStatus != model.TenantActive {
		return deny(ReasonTenantSuspended)
	}
	if !in.MembershipFound {
		return deny(ReasonMembershipRequired)
	}
	switch in.MembershipStatus {
	case model.MembershipActive:
	case model.MembershipInvited:
		return deny(ReasonMembershipInvited)
	default:
		return deny(ReasonMembershipDisabled)
	}

	effective := in.RolePermissions
	if len(in.PlatformRoles) > 0 {
		effective = append(append([]string{}, in.RolePermissions...),
			EffectivePermissions(in.PlatformRoles)...)
	}
	if !HasPermission(effective, in.Permission) {
		return deny(ReasonPermissionDenied)
	}

	if RequiresLicense(in.Permission) {
		if in.LicenseStatus != model.LicenseAssigned {
			return deny(ReasonLicenseRequired)
		}
		if !in.SubscriptionFound || !in.SubscriptionActive {
			return deny(ReasonSubscriptionInactive)
		}
	}

	if !ProjectOwnerAllowed(in.ActorID, in.ProjectOwnerID, in.MembershipRoles) {
		return deny(ReasonNotProjectOwner)
	}
	return Decision{Allow: true, Reason: ReasonOK}
}
