package domain

// Разрешения платформы (SERVICE_CONVENTIONS §4). Deny by default:
// маршрут объявляет одно разрешение, отсутствие его в Principal = 403.
const (
	PermProfileRead        = "profile.read"
	PermProfileWrite       = "profile.write"
	PermClientRead         = "client.read"
	PermClientWrite        = "client.write"
	PermProjectRead        = "project.read"
	PermProjectWrite       = "project.write"
	PermDocumentWrite      = "document.write"
	PermEvidenceWrite      = "evidence.write"
	PermEvidenceApprove    = "evidence.approve"
	PermComparableWrite    = "comparable.write"
	PermComparableApprove  = "comparable.approve"
	PermCalculationRun     = "calculation.run"
	PermCalculationApprove = "calculation.approve"
	PermDraftWrite         = "draft.write"
	PermValidationRun      = "validation.run"
	PermReportFinalize     = "report.finalize"
	PermReportRead         = "report.read"
	PermOrgManage          = "org.manage"
	PermLicenseManage      = "license.manage"
	PermMarketImport       = "market.import"
	PermMarketRead         = "market.read"
	PermMarketAds          = "market.ads"
	PermKnowledgeManage    = "knowledge.manage"
	PermAuditRead          = "audit.read"
	PermPlatformAdmin      = "platform.admin"
)

// RolePermissions — роли по умолчанию. Источник истины на проде — control
// (membership_roles/role_permissions); этот набор используется для
// документирования, сидов и unit-тестов согласованности.
//
// Ролей ровно три: platform_admin, org_admin, appraiser. Роль reviewer
// удалена миграцией control 0006; её права утверждения и финализации перешли
// оценщику — appraiser один проходит цикл проекта.
var RolePermissions = map[string][]string{
	"platform_admin": {PermPlatformAdmin, PermOrgManage, PermLicenseManage, PermAuditRead, PermMarketAds},
	"org_admin": {
		PermProfileRead, PermProfileWrite, PermClientRead, PermClientWrite,
		PermProjectRead, PermProjectWrite,
		PermDocumentWrite, PermEvidenceWrite, PermEvidenceApprove,
		PermComparableWrite, PermComparableApprove, PermCalculationRun,
		PermCalculationApprove, PermDraftWrite, PermValidationRun,
		PermReportFinalize, PermReportRead, PermOrgManage, PermLicenseManage,
		PermMarketImport, PermMarketRead, PermMarketAds, PermAuditRead,
	},
	"appraiser": {
		PermProfileRead, PermProfileWrite, PermClientRead, PermClientWrite,
		PermProjectRead, PermProjectWrite, PermDocumentWrite,
		PermEvidenceWrite, PermEvidenceApprove,
		PermComparableWrite, PermComparableApprove,
		PermCalculationRun, PermCalculationApprove, PermDraftWrite,
		PermValidationRun, PermReportFinalize, PermReportRead, PermMarketRead,
	},
}

// PermissionsForRoles вычисляет объединение разрешений ролей.
func PermissionsForRoles(roles []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, 16)
	for _, role := range roles {
		for _, perm := range RolePermissions[role] {
			if _, ok := seen[perm]; ok {
				continue
			}
			seen[perm] = struct{}{}
			out = append(out, perm)
		}
	}
	return out
}

// HasPermission проверяет наличие разрешения (с поддержкой "*").
func HasPermission(granted []string, perm string) bool {
	for _, g := range granted {
		if g == perm || g == "*" {
			return true
		}
	}
	return false
}
