-- 0002_catalog.sql — каталог ролей, разрешений и тарифов.
-- Является начальным (bootstrap) наполнением RBAC. Runtime читает матрицу из БД,
-- поэтому изменение role_permissions действует без перезапуска сервиса.
-- Значения должны совпадать с Go-матрицей в internal/policy (проверяется
-- интеграционным тестом tests/integration/control_test.go).

INSERT INTO roles (key, name)
VALUES ('platform_admin', 'Администратор платформы'),
       ('org_admin', 'Администратор организации'),
       ('appraiser', 'Оценщик'),
       ('reviewer', 'Эксперт-рецензент')
ON CONFLICT (key) DO UPDATE SET name = EXCLUDED.name;

INSERT INTO permissions (key)
VALUES ('project.read'),
       ('project.write'),
       ('document.write'),
       ('evidence.write'),
       ('evidence.approve'),
       ('comparable.write'),
       ('comparable.approve'),
       ('calculation.run'),
       ('calculation.approve'),
       ('draft.write'),
       ('validation.run'),
       ('report.finalize'),
       ('report.read'),
       ('org.manage'),
       ('license.manage'),
       ('market.import'),
       ('market.read'),
       ('knowledge.manage'),
       ('audit.read'),
       ('platform.admin')
ON CONFLICT (key) DO NOTHING;

-- platform_admin: только платформенные действия. Содержимое клиентских проектов
-- (project.*, evidence.*, report.*, calculation.*) намеренно не выдаётся.
INSERT INTO role_permissions (role_key, permission_key)
VALUES ('platform_admin', 'platform.admin'),
       ('platform_admin', 'org.manage'),
       ('platform_admin', 'license.manage'),
       ('platform_admin', 'audit.read'),
       ('org_admin', 'project.read'),
       ('org_admin', 'project.write'),
       ('org_admin', 'document.write'),
       ('org_admin', 'evidence.write'),
       ('org_admin', 'evidence.approve'),
       ('org_admin', 'comparable.write'),
       ('org_admin', 'comparable.approve'),
       ('org_admin', 'calculation.run'),
       ('org_admin', 'calculation.approve'),
       ('org_admin', 'draft.write'),
       ('org_admin', 'validation.run'),
       ('org_admin', 'report.finalize'),
       ('org_admin', 'report.read'),
       ('org_admin', 'org.manage'),
       ('org_admin', 'license.manage'),
       ('org_admin', 'market.import'),
       ('org_admin', 'market.read'),
       ('org_admin', 'audit.read'),
       ('appraiser', 'project.read'),
       ('appraiser', 'project.write'),
       ('appraiser', 'document.write'),
       ('appraiser', 'evidence.write'),
       ('appraiser', 'comparable.write'),
       ('appraiser', 'calculation.run'),
       ('appraiser', 'draft.write'),
       ('appraiser', 'validation.run'),
       ('appraiser', 'report.read'),
       ('appraiser', 'market.read'),
       ('reviewer', 'project.read'),
       ('reviewer', 'evidence.approve'),
       ('reviewer', 'comparable.approve'),
       ('reviewer', 'calculation.approve'),
       ('reviewer', 'report.finalize'),
       ('reviewer', 'report.read'),
       ('reviewer', 'market.read')
ON CONFLICT (role_key, permission_key) DO NOTHING;

-- Тарифы. quota — лимиты по операциям в единицах операции за период подписки.
-- Значения — decimal-строки (как и в API), чтобы не терять точность.
INSERT INTO plans (id, code, name, price_month, currency, seats, quota)
VALUES ('10000000-0000-4000-8000-000000000001', 'trial', 'Пробный', 0, 'RUB', 2,
        '{"market.import.rows": "50000", "llm.tokens": "100000", "report.render": "20", "valuation.calculation": "20"}'::jsonb),
       ('10000000-0000-4000-8000-000000000002', 'standard', 'Стандарт', 9990.00, 'RUB', 5,
        '{"market.import.rows": "500000", "llm.tokens": "2000000", "report.render": "200", "valuation.calculation": "500"}'::jsonb),
       ('10000000-0000-4000-8000-000000000003', 'enterprise', 'Корпоративный', 29990.00, 'RUB', 25,
        '{"market.import.rows": "5000000", "llm.tokens": "20000000", "report.render": "2000", "valuation.calculation": "5000"}'::jsonb)
ON CONFLICT (id) DO UPDATE
    SET code        = EXCLUDED.code,
        name        = EXCLUDED.name,
        price_month = EXCLUDED.price_month,
        currency    = EXCLUDED.currency,
        seats       = EXCLUDED.seats,
        quota       = EXCLUDED.quota;
