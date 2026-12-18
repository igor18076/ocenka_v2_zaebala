package domain

import (
	"strings"
	"testing"
)

func TestHasPermissionDenyByDefault(t *testing.T) {
	if HasPermission(nil, PermProjectRead) {
		t.Fatal("без разрешений доступ должен быть запрещён")
	}
	if HasPermission([]string{PermProjectRead}, PermEvidenceApprove) {
		t.Fatal("чужое разрешение не должно давать доступ")
	}
	if !HasPermission([]string{PermProjectRead}, PermProjectRead) {
		t.Fatal("выданное разрешение должно работать")
	}
	if !HasPermission([]string{"*"}, PermPlatformAdmin) {
		t.Fatal("wildcard должен покрывать любое разрешение")
	}
}

func TestRolePermissionsAreDeclared(t *testing.T) {
	for _, role := range []string{"platform_admin", "org_admin", "appraiser"} {
		if len(RolePermissions[role]) == 0 {
			t.Fatalf("роль %s не имеет разрешений", role)
		}
	}
	if len(RolePermissions) != 3 {
		t.Fatalf("ожидаются ровно три роли, получено %d", len(RolePermissions))
	}
	// Роль reviewer удалена: её нет в матрице, и она не даёт разрешений.
	if _, ok := RolePermissions["reviewer"]; ok {
		t.Fatal("роль reviewer должна отсутствовать в матрице")
	}
	if perms := PermissionsForRoles([]string{"reviewer"}); len(perms) != 0 {
		t.Fatalf("удалённая роль reviewer не должна давать разрешений: %v", perms)
	}

	// Appraiser один проходит весь цикл: создаёт, запускает, утверждает, финализирует.
	appraiser := PermissionsForRoles([]string{"appraiser"})
	for _, perm := range []string{
		PermProjectRead, PermProjectWrite, PermDocumentWrite,
		PermEvidenceWrite, PermEvidenceApprove, PermComparableWrite, PermComparableApprove,
		PermCalculationRun, PermCalculationApprove, PermDraftWrite, PermValidationRun,
		PermReportFinalize, PermReportRead, PermClientRead, PermClientWrite,
		PermProfileRead, PermProfileWrite, PermMarketRead,
	} {
		if !HasPermission(appraiser, perm) {
			t.Fatalf("appraiser должен иметь %s", perm)
		}
	}
	// ... но не получает администрирование и платформенные права.
	for _, perm := range []string{
		PermOrgManage, PermLicenseManage, PermMarketImport, PermMarketAds,
		PermAuditRead, PermPlatformAdmin, PermKnowledgeManage,
	} {
		if HasPermission(appraiser, perm) {
			t.Fatalf("appraiser не должен иметь %s", perm)
		}
	}

	// Platform admin не получает доступ к содержимому проектов.
	platform := PermissionsForRoles([]string{"platform_admin"})
	if HasPermission(platform, PermProjectWrite) || HasPermission(platform, PermProjectRead) {
		t.Fatal("platform_admin не должен получать project.read/project.write")
	}

	// Org admin сохраняет администрирование и права оценщика.
	orgAdmin := PermissionsForRoles([]string{"org_admin"})
	for _, perm := range []string{
		PermOrgManage, PermLicenseManage, PermMarketImport, PermAuditRead,
		PermEvidenceApprove, PermCalculationApprove, PermReportFinalize,
	} {
		if !HasPermission(orgAdmin, perm) {
			t.Fatalf("org_admin должен сохранить %s", perm)
		}
	}
}

func TestPermissionsUnionAndDedup(t *testing.T) {
	perms := PermissionsForRoles([]string{"appraiser", "org_admin"})
	if !HasPermission(perms, PermProjectWrite) || !HasPermission(perms, PermEvidenceApprove) ||
		!HasPermission(perms, PermOrgManage) {
		t.Fatal("объединение ролей должно давать оба набора")
	}
	seen := map[string]int{}
	for _, p := range perms {
		seen[p]++
		if seen[p] > 1 {
			t.Fatalf("разрешение %s продублировано", p)
		}
	}
	// Удалённая роль reviewer ничего не добавляет к набору appraiser.
	withRemoved := PermissionsForRoles([]string{"appraiser", "reviewer"})
	if len(withRemoved) != len(PermissionsForRoles([]string{"appraiser"})) {
		t.Fatal("reviewer не должна добавлять разрешения")
	}
}

func TestEveryPermissionIsKnown(t *testing.T) {
	known := []string{
		PermProjectRead, PermProjectWrite, PermDocumentWrite, PermEvidenceWrite,
		PermEvidenceApprove, PermComparableWrite, PermComparableApprove,
		PermCalculationRun, PermCalculationApprove, PermDraftWrite, PermValidationRun,
		PermReportFinalize, PermReportRead, PermOrgManage, PermLicenseManage,
		PermMarketImport, PermMarketRead, PermKnowledgeManage, PermAuditRead, PermPlatformAdmin,
	}
	for _, perm := range known {
		if !strings.Contains(perm, ".") {
			t.Fatalf("разрешение %q должно иметь формат domain.action", perm)
		}
	}
}
