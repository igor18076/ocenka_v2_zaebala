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
	for _, role := range []string{"platform_admin", "org_admin", "appraiser", "reviewer"} {
		if len(RolePermissions[role]) == 0 {
			t.Fatalf("роль %s не имеет разрешений", role)
		}
	}
	// Reviewer утверждает, но не создаёт проекты.
	reviewer := PermissionsForRoles([]string{"reviewer"})
	if !HasPermission(reviewer, PermEvidenceApprove) || !HasPermission(reviewer, PermCalculationApprove) {
		t.Fatal("reviewer должен утверждать факты и расчёты")
	}
	if HasPermission(reviewer, PermProjectWrite) {
		t.Fatal("reviewer не должен менять проект")
	}
	// Appraiser создаёт, но не утверждает.
	appraiser := PermissionsForRoles([]string{"appraiser"})
	if !HasPermission(appraiser, PermProjectWrite) || !HasPermission(appraiser, PermCalculationRun) {
		t.Fatal("appraiser должен создавать проекты и запускать расчёт")
	}
	if HasPermission(appraiser, PermEvidenceApprove) {
		t.Fatal("appraiser не должен утверждать факты")
	}
}

func TestPermissionsUnionAndDedup(t *testing.T) {
	perms := PermissionsForRoles([]string{"appraiser", "reviewer"})
	if !HasPermission(perms, PermProjectWrite) || !HasPermission(perms, PermEvidenceApprove) {
		t.Fatal("объединение ролей должно давать оба набора")
	}
	seen := map[string]int{}
	for _, p := range perms {
		seen[p]++
		if seen[p] > 1 {
			t.Fatalf("разрешение %s продублировано", p)
		}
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
