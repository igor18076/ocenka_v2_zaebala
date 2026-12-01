-- 0004_profile_permissions.sql — личные настройки пользователя (CORE-15/REP-04).
-- Профиль не является «защищённой операцией»: он не требует именованного
-- рабочего места (см. licenseExempt в policy), но требует членства.

INSERT INTO permissions (key)
VALUES ('profile.read'),
       ('profile.write')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_key, permission_key)
VALUES ('org_admin', 'profile.read'),
       ('org_admin', 'profile.write'),
       ('appraiser', 'profile.read'),
       ('appraiser', 'profile.write'),
       ('reviewer', 'profile.read'),
       ('reviewer', 'profile.write')
ON CONFLICT (role_key, permission_key) DO NOTHING;
