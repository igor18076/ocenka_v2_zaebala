-- 0003_clients_permissions.sql — разрешения справочника клиентов (CORE-09).
--
-- Выделены в отдельную миграцию, чтобы изменение каталога не переписывало
-- bootstrap-миграцию 0002. Значения должны совпадать с Go-матрицей в
-- services/control/internal/policy (проверяется интеграционным тестом).

INSERT INTO permissions (key)
VALUES ('client.read'),
       ('client.write')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_key, permission_key)
VALUES ('org_admin', 'client.read'),
       ('org_admin', 'client.write'),
       ('appraiser', 'client.read'),
       ('appraiser', 'client.write'),
       ('reviewer', 'client.read')
ON CONFLICT (role_key, permission_key) DO NOTHING;
