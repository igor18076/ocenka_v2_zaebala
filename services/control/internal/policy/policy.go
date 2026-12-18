// Package policy описывает матрицу ролей и разрешений Control Service.
//
// Правила:
//   - deny by default: разрешение выдаётся только явной записью матрицы;
//   - platform_admin получает только платформенные действия и НЕ получает
//     доступ к содержимому клиентских проектов;
//   - ролей ровно три: platform_admin, org_admin, appraiser. Роль reviewer
//     удалена (миграция 0006): права approve/finalize перешли appraiser, и
//     оценщик один проходит цикл проекта — факты → аналоги → расчёт →
//     черновик → проверка → финализация → отчёты;
//   - защищённые (операционные) действия требуют назначенной лицензии.
//
// Матрица здесь — эталон для тестов и документации; runtime вычисляет
// эффективные разрешения из БД (role_permissions), чтобы изменения применялись
// без перезапуска. Соответствие БД и этой матрицы проверяет интеграционный тест.
package policy

import (
	"sort"
	"strings"

	"ocenka/services/control/internal/model"
)

// Причины отказа (коды для ответа authorize).
const (
	ReasonOK                   = "ok"
	ReasonUnknownPermission    = "unknown_permission"
	ReasonTenantNotFound       = "tenant_not_found"
	ReasonTenantSuspended      = "tenant_suspended"
	ReasonUserNotFound         = "user_not_found"
	ReasonUserDisabled         = "user_disabled"
	ReasonMembershipRequired   = "membership_required"
	ReasonMembershipInvited    = "membership_invited"
	ReasonMembershipDisabled   = "membership_disabled"
	ReasonPermissionDenied     = "permission_denied"
	ReasonLicenseRequired      = "license_required"
	ReasonSubscriptionInactive = "subscription_inactive"
	ReasonNotProjectOwner      = "not_project_owner"
)

// Permissions — полный каталог разрешений (SERVICE_CONVENTIONS §4).
var Permissions = []string{
	"profile.read",
	"profile.write",
	"client.read",
	"client.write",
	"project.read",
	"project.write",
	"document.write",
	"evidence.write",
	"evidence.approve",
	"comparable.write",
	"comparable.approve",
	"calculation.run",
	"calculation.approve",
	"draft.write",
	"validation.run",
	"report.finalize",
	"report.read",
	"org.manage",
	"license.manage",
	"market.import",
	"market.read",
	"market.ads",
	"knowledge.manage",
	"audit.read",
	"platform.admin",
}

// Matrix — роль → разрешения.
var Matrix = map[string][]string{
	model.RolePlatformAdmin: {
		"platform.admin",
		"org.manage",
		"license.manage",
		"audit.read",
		// Управление глобальным ADS-импортом — платформенная операция
		// (агрегаты и очередь, не содержимое клиентских проектов).
		"market.ads",
	},
	model.RoleOrgAdmin: {
		"profile.read",
		"profile.write",
		"client.read",
		"client.write",
		"project.read",
		"project.write",
		"document.write",
		"evidence.write",
		"evidence.approve",
		"comparable.write",
		"comparable.approve",
		"calculation.run",
		"calculation.approve",
		"draft.write",
		"validation.run",
		"report.finalize",
		"report.read",
		"org.manage",
		"license.manage",
		"market.import",
		"market.read",
		"market.ads",
		"audit.read",
	},
	// appraiser проходит весь цикл проекта один: создаёт и утверждает факты и
	// аналоги, запускает и утверждает расчёт, готовит черновик, проверяет и
	// финализирует ревизию, читает отчёты. Административные права
	// (org.manage, license.manage, market.import, platform.admin) ему не выданы.
	model.RoleAppraiser: {
		"profile.read",
		"profile.write",
		"client.read",
		"client.write",
		"project.read",
		"project.write",
		"document.write",
		"evidence.write",
		"evidence.approve",
		"comparable.write",
		"comparable.approve",
		"calculation.run",
		"calculation.approve",
		"draft.write",
		"validation.run",
		"report.finalize",
		"report.read",
		"market.read",
	},
}

// licenseExempt — разрешения, не требующие именованного рабочего места.
// Всё остальное — «защищённая операция» (см. ТЗ §4.2/AC04).
var licenseExempt = map[string]bool{
	"profile.read":   true,
	"profile.write":  true,
	"org.manage":     true,
	"license.manage": true,
	"audit.read":     true,
	"platform.admin": true,
	// Глобальный ADS-импорт — платформенная операция, не требует рабочего места.
	"market.ads": true,
}

// platformScope — разрешения, которые администратор платформы может выполнять
// в любой организации без членства в ней. Доступ к содержимому проектов сюда
// намеренно не входит.
var platformScope = map[string]bool{
	"platform.admin": true,
	"org.manage":     true,
	"license.manage": true,
	"audit.read":     true,
}

// KnownPermission сообщает, входит ли разрешение в каталог.
func KnownPermission(permission string) bool {
	for _, p := range Permissions {
		if p == permission {
			return true
		}
	}
	return false
}

// RequiresLicense сообщает, требует ли разрешение назначенной лицензии.
func RequiresLicense(permission string) bool {
	if !KnownPermission(permission) {
		return false
	}
	return !licenseExempt[permission]
}

// PlatformScoped сообщает, является ли разрешение платформенным (действует
// без членства в целевой организации).
func PlatformScoped(permission string) bool { return platformScope[permission] }

// KnownRole сообщает, входит ли роль в матрицу.
func KnownRole(role string) bool {
	_, ok := Matrix[role]
	return ok
}

// Roles — отсортированный список известных ролей.
func Roles() []string {
	out := make([]string, 0, len(Matrix))
	for r := range Matrix {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// EffectivePermissions объединяет разрешения ролей (deny by default).
func EffectivePermissions(roles []string) []string {
	set := map[string]bool{}
	for _, role := range roles {
		for _, p := range Matrix[role] {
			set[p] = true
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// HasPermission проверяет разрешение в эффективном наборе.
func HasPermission(permissions []string, permission string) bool {
	for _, p := range permissions {
		if p == permission || p == "*" {
			return true
		}
	}
	return false
}

// NormalizeRoles проверяет и нормализует роли (trim, lowercase, dedupe, sort).
// Возвращает ошибку при неизвестной или пустой роли.
func NormalizeRoles(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, ErrNoRoles
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		role := strings.ToLower(strings.TrimSpace(r))
		if role == "" {
			return nil, ErrNoRoles
		}
		if !KnownRole(role) {
			return nil, &UnknownRoleError{Role: role}
		}
		if seen[role] {
			continue
		}
		seen[role] = true
		out = append(out, role)
	}
	sort.Strings(out)
	return out, nil
}

// ContainsRole проверяет наличие роли.
func ContainsRole(roles []string, role string) bool {
	for _, r := range roles {
		if r == role {
			return true
		}
	}
	return false
}

// CanAssignRoles проверяет право выдавать указанный набор ролей.
// platform_admin назначает только администратор платформы; остальные роли —
// администратор организации или платформы.
func CanAssignRoles(actorRoles, targetRoles []string) bool {
	actorIsPlatform := ContainsRole(actorRoles, model.RolePlatformAdmin)
	actorIsOrgAdmin := ContainsRole(actorRoles, model.RoleOrgAdmin)
	for _, role := range targetRoles {
		if !KnownRole(role) {
			return false
		}
		switch role {
		case model.RolePlatformAdmin:
			if !actorIsPlatform {
				return false
			}
		default:
			if !actorIsPlatform && !actorIsOrgAdmin {
				return false
			}
		}
	}
	return true
}

// ProjectOwnerAllowed проверяет правило доступа к чужому проекту.
// Если core передал project_owner_id и он не совпадает с исполнителем, действие
// разрешено администратору организации и оценщику: после объединения роли
// reviewer в appraiser оценщик наследует возможность утверждать/финализировать
// проекты коллег в своей организации. Изоляция организаций (tenant_id, RLS и
// членство) сохраняется. Для остальных ролей — deny not_project_owner.
func ProjectOwnerAllowed(actorID, projectOwnerID string, roles []string) bool {
	if projectOwnerID == "" || actorID == projectOwnerID {
		return true
	}
	for _, role := range roles {
		switch role {
		case model.RoleOrgAdmin, model.RoleAppraiser:
			return true
		}
	}
	return false
}

// UnknownRoleError — роль отсутствует в матрице.
type UnknownRoleError struct{ Role string }

func (e *UnknownRoleError) Error() string { return "unknown role: " + e.Role }
