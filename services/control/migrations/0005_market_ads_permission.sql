-- Право управления глобальным ADS-импортом (ads-api.ru): администратор
-- платформы и администратор организации. Право не требует назначенной
-- лицензии (licenseExempt) и не даёт доступа к содержимому проектов.
INSERT INTO permissions (key)
VALUES ('market.ads')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_key, permission_key)
VALUES ('platform_admin', 'market.ads'),
       ('org_admin', 'market.ads')
ON CONFLICT DO NOTHING;