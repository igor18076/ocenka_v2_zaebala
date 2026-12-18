package policy

import (
	"testing"

	"github.com/stretchr/testify/require"

	"ocenka/services/control/internal/model"
)

func TestPermissionsCatalog(t *testing.T) {
	require.NotEmpty(t, Permissions)
	for _, p := range Permissions {
		require.True(t, KnownPermission(p), "permission %s must be recognised", p)
	}
	require.False(t, KnownPermission("project.delete"))
	require.False(t, KnownPermission(""))
}

func TestMatrixDenyByDefault(t *testing.T) {
	// Роль reviewer удалена: она не входит в матрицу и не даёт разрешений.
	require.False(t, KnownRole("reviewer"))
	require.Empty(t, EffectivePermissions([]string{"reviewer"}))
	// appraiser не получает административных прав.
	for _, p := range []string{"org.manage", "license.manage", "market.import", "market.ads", "platform.admin"} {
		require.False(t, HasPermission(EffectivePermissions([]string{model.RoleAppraiser}), p),
			"appraiser must not receive %s", p)
	}
	// Неизвестная роль не даёт ничего.
	require.Empty(t, EffectivePermissions([]string{"unknown_role"}))
	// Пустой набор ролей — пустой набор разрешений.
	require.Empty(t, EffectivePermissions(nil))
}

func TestMatrixRoleSets(t *testing.T) {
	perms := func(roles ...string) []string { return EffectivePermissions(roles) }

	// В матрице ровно три роли.
	require.Equal(t, []string{model.RoleAppraiser, model.RoleOrgAdmin, model.RolePlatformAdmin}, Roles())

	// platform_admin не получает доступ к содержимому клиентских проектов.
	for _, p := range []string{"project.read", "project.write", "report.read", "calculation.run", "evidence.approve"} {
		require.False(t, HasPermission(perms(model.RolePlatformAdmin), p),
			"platform_admin must not receive %s", p)
	}
	require.True(t, HasPermission(perms(model.RolePlatformAdmin), "platform.admin"))
	require.True(t, HasPermission(perms(model.RolePlatformAdmin), "org.manage"))
	require.True(t, HasPermission(perms(model.RolePlatformAdmin), "audit.read"))

	// org_admin управляет организацией и лицензиями, сохраняет права на проект.
	require.True(t, HasPermission(perms(model.RoleOrgAdmin), "license.manage"))
	require.True(t, HasPermission(perms(model.RoleOrgAdmin), "org.manage"))
	require.True(t, HasPermission(perms(model.RoleOrgAdmin), "report.finalize"))
	require.True(t, HasPermission(perms(model.RoleOrgAdmin), "evidence.approve"))

	// appraiser один проходит весь цикл: создаёт, запускает, утверждает, финализирует.
	for _, p := range []string{
		"project.write", "document.write", "evidence.write", "evidence.approve",
		"comparable.write", "comparable.approve", "calculation.run",
		"calculation.approve", "draft.write", "validation.run",
		"report.finalize", "report.read", "market.read", "client.read",
		"client.write", "profile.read", "profile.write", "project.read",
	} {
		require.True(t, HasPermission(perms(model.RoleAppraiser), p),
			"appraiser must receive %s", p)
	}
	// ... но не получает администрирование, импорт рынка и платформенные права.
	for _, p := range []string{
		"org.manage", "license.manage", "market.import", "market.ads",
		"audit.read", "platform.admin", "knowledge.manage",
	} {
		require.False(t, HasPermission(perms(model.RoleAppraiser), p),
			"appraiser must not receive %s", p)
	}
}

func TestRequiresLicense(t *testing.T) {
	// Защищённые операции требуют именованного рабочего места.
	for _, p := range []string{
		"project.read", "project.write", "document.write", "evidence.write",
		"evidence.approve", "comparable.write", "comparable.approve",
		"calculation.run", "calculation.approve", "draft.write", "validation.run",
		"report.finalize", "report.read", "market.import", "market.read",
		"knowledge.manage",
	} {
		require.True(t, RequiresLicense(p), "permission %s must require a license", p)
	}
	// Платформенные и административные действия лицензию не требуют.
	for _, p := range []string{"org.manage", "license.manage", "audit.read", "platform.admin"} {
		require.False(t, RequiresLicense(p), "permission %s must not require a license", p)
	}
	require.False(t, RequiresLicense("nope"))
}

func TestPlatformScoped(t *testing.T) {
	require.True(t, PlatformScoped("platform.admin"))
	require.True(t, PlatformScoped("org.manage"))
	require.False(t, PlatformScoped("project.read"))
	require.False(t, PlatformScoped("report.read"))
}

func TestNormalizeRoles(t *testing.T) {
	roles, err := NormalizeRoles([]string{" Appraiser ", "appraiser", "org_admin"})
	require.NoError(t, err)
	require.Equal(t, []string{"appraiser", "org_admin"}, roles)

	// Роль reviewer удалена — назначить её нельзя.
	_, err = NormalizeRoles([]string{"reviewer"})
	require.Error(t, err)
	var unknown *UnknownRoleError
	require.ErrorAs(t, err, &unknown)
	require.Equal(t, "reviewer", unknown.Role)

	_, err = NormalizeRoles([]string{"root"})
	require.Error(t, err)
	require.ErrorAs(t, err, &unknown)
	require.Equal(t, "root", unknown.Role)

	_, err = NormalizeRoles(nil)
	require.ErrorIs(t, err, ErrNoRoles)

	_, err = NormalizeRoles([]string{" "})
	require.ErrorIs(t, err, ErrNoRoles)
}

func TestCanAssignRoles(t *testing.T) {
	orgAdmin := []string{model.RoleOrgAdmin}
	platform := []string{model.RolePlatformAdmin}

	require.True(t, CanAssignRoles(orgAdmin, []string{model.RoleAppraiser}))
	require.True(t, CanAssignRoles(orgAdmin, []string{model.RoleOrgAdmin, model.RoleAppraiser}))
	require.False(t, CanAssignRoles(orgAdmin, []string{model.RolePlatformAdmin}),
		"org_admin must not grant platform_admin")
	require.False(t, CanAssignRoles(orgAdmin, []string{"reviewer"}),
		"удалённую роль reviewer нельзя назначить")
	require.True(t, CanAssignRoles(platform, []string{model.RolePlatformAdmin}))
	require.False(t, CanAssignRoles([]string{model.RoleAppraiser}, []string{model.RoleOrgAdmin}),
		"appraiser must not grant org_admin")
}

func TestProjectOwnerAllowed(t *testing.T) {
	const actor = "11111111-1111-4111-8111-111111111111"
	const owner = "22222222-2222-4222-8222-222222222222"

	require.True(t, ProjectOwnerAllowed(actor, "", []string{model.RoleAppraiser}), "no owner passed")
	require.True(t, ProjectOwnerAllowed(actor, actor, []string{model.RoleAppraiser}), "own project")
	// reviewer удалён, его возможность работать с проектами коллег перешла
	// appraiser: оценщик может утверждать/финализировать чужие проекты в своей
	// организации (изоляция tenant'ов обеспечивается членством и RLS).
	require.True(t, ProjectOwnerAllowed(actor, owner, []string{model.RoleAppraiser}),
		"appraiser наследует обход project_owner от reviewer")
	require.True(t, ProjectOwnerAllowed(actor, owner, []string{model.RoleOrgAdmin}))
	require.False(t, ProjectOwnerAllowed(actor, owner, []string{"custom_role"}),
		"неизвестная роль не получает обход правила владельца")
}

func TestDecide(t *testing.T) {
	const actor = "11111111-1111-4111-8111-111111111111"

	base := func() DecisionInput {
		return DecisionInput{
			Permission:         "project.read",
			ActorID:            actor,
			TenantFound:        true,
			TenantStatus:       model.TenantActive,
			UserFound:          true,
			UserStatus:         model.UserActive,
			MembershipFound:    true,
			MembershipStatus:   model.MembershipActive,
			MembershipRoles:    []string{model.RoleAppraiser},
			RolePermissions:    EffectivePermissions([]string{model.RoleAppraiser}),
			LicenseStatus:      model.LicenseAssigned,
			SubscriptionFound:  true,
			SubscriptionActive: true,
		}
	}

	t.Run("allow", func(t *testing.T) {
		d := Decide(base())
		require.True(t, d.Allow)
		require.Equal(t, ReasonOK, d.Reason)
	})

	t.Run("unknown permission", func(t *testing.T) {
		in := base()
		in.Permission = "project.explode"
		d := Decide(in)
		require.False(t, d.Allow)
		require.Equal(t, ReasonUnknownPermission, d.Reason)
	})

	t.Run("tenant missing", func(t *testing.T) {
		in := base()
		in.TenantFound = false
		in.TenantStatus = ""
		require.Equal(t, ReasonTenantNotFound, Decide(in).Reason)
	})

	t.Run("user disabled", func(t *testing.T) {
		in := base()
		in.UserStatus = model.UserDisabled
		require.Equal(t, ReasonUserDisabled, Decide(in).Reason)
	})

	t.Run("no membership", func(t *testing.T) {
		in := base()
		in.MembershipFound = false
		in.MembershipStatus = ""
		require.Equal(t, ReasonMembershipRequired, Decide(in).Reason)
	})

	t.Run("invited membership", func(t *testing.T) {
		in := base()
		in.MembershipStatus = model.MembershipInvited
		require.Equal(t, ReasonMembershipInvited, Decide(in).Reason)
	})

	t.Run("tenant suspended", func(t *testing.T) {
		in := base()
		in.TenantStatus = model.TenantSuspended
		require.Equal(t, ReasonTenantSuspended, Decide(in).Reason)
	})

	t.Run("appraiser approves own project", func(t *testing.T) {
		in := base()
		in.Permission = "evidence.approve" // право reviewer перешло оценщику
		d := Decide(in)
		require.True(t, d.Allow, "appraiser должен утверждать факты")
		require.Equal(t, ReasonOK, d.Reason)
	})

	t.Run("permission not granted", func(t *testing.T) {
		in := base()
		in.Permission = "org.manage" // административное право оценщику не выдано
		require.Equal(t, ReasonPermissionDenied, Decide(in).Reason)
	})

	t.Run("license required", func(t *testing.T) {
		in := base()
		in.LicenseStatus = model.LicenseNone
		require.Equal(t, ReasonLicenseRequired, Decide(in).Reason)
	})

	t.Run("subscription inactive", func(t *testing.T) {
		in := base()
		in.SubscriptionActive = false
		require.Equal(t, ReasonSubscriptionInactive, Decide(in).Reason)
	})

	t.Run("org manage does not need license", func(t *testing.T) {
		in := base()
		in.Permission = "org.manage"
		in.MembershipRoles = []string{model.RoleOrgAdmin}
		in.RolePermissions = EffectivePermissions([]string{model.RoleOrgAdmin})
		in.LicenseStatus = model.LicenseNone
		in.SubscriptionFound = false
		d := Decide(in)
		require.True(t, d.Allow, "org.manage must not require a license/subscription")
	})

	t.Run("appraiser inherits project owner override", func(t *testing.T) {
		in := base()
		in.Permission = "calculation.approve"
		in.ProjectOwnerID = "33333333-3333-4333-8333-333333333333"
		d := Decide(in)
		require.True(t, d.Allow, "appraiser может утверждать проект коллеги в своей организации")
		require.Equal(t, ReasonOK, d.Reason)
	})

	t.Run("project owner enforced for role without override", func(t *testing.T) {
		in := base()
		in.Permission = "calculation.approve"
		in.MembershipRoles = []string{"custom_role"}
		in.ProjectOwnerID = "33333333-3333-4333-8333-333333333333"
		require.Equal(t, ReasonNotProjectOwner, Decide(in).Reason)
	})

	t.Run("platform admin acts in any tenant for platform ops", func(t *testing.T) {
		in := base()
		in.Permission = "org.manage"
		in.MembershipFound = false
		in.MembershipStatus = ""
		in.PlatformRoles = []string{model.RolePlatformAdmin}
		d := Decide(in)
		require.True(t, d.Allow)
		require.Equal(t, ReasonOK, d.Reason)
	})

	t.Run("platform admin gets no project content", func(t *testing.T) {
		in := base()
		in.Permission = "project.read"
		in.MembershipFound = false
		in.MembershipStatus = ""
		in.PlatformRoles = []string{model.RolePlatformAdmin}
		d := Decide(in)
		require.False(t, d.Allow)
		require.Equal(t, ReasonMembershipRequired, d.Reason)
	})

	t.Run("platform admin cannot read project even with membership", func(t *testing.T) {
		in := base()
		in.Permission = "project.read"
		in.MembershipRoles = []string{model.RolePlatformAdmin}
		in.RolePermissions = EffectivePermissions([]string{model.RolePlatformAdmin})
		in.PlatformRoles = []string{model.RolePlatformAdmin}
		require.Equal(t, ReasonPermissionDenied, Decide(in).Reason)
	})
}

func TestDetailForKnownReasons(t *testing.T) {
	for _, reason := range []string{
		ReasonUnknownPermission, ReasonTenantNotFound, ReasonTenantSuspended,
		ReasonUserNotFound, ReasonUserDisabled, ReasonMembershipRequired,
		ReasonMembershipInvited, ReasonMembershipDisabled, ReasonPermissionDenied,
		ReasonLicenseRequired, ReasonSubscriptionInactive, ReasonNotProjectOwner,
	} {
		require.NotEmpty(t, DetailFor(reason), "missing detail for %s", reason)
	}
}
