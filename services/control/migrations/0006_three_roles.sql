-- 0006_three_roles.sql — сокращение ролей до трёх: platform_admin, org_admin, appraiser.
--
-- Роль reviewer удаляется, её права переходят оценщику: appraiser получает
-- evidence.approve, comparable.approve, calculation.approve, report.finalize
-- (остальные права reviewer — project.read, report.read, market.read,
-- client.read, profile.read/write — у appraiser уже были; перечисляем полный
-- набор reviewer явно, чтобы миграция была самодостаточной).
--
-- Учётные записи, членства и лицензии НЕ удаляются: каждому членству с ролью
-- reviewer добавляется appraiser, после чего связь membership_roles(reviewer)
-- удаляется. platform_admin и org_admin сохраняют свои разрешения.
-- Миграция идемпотентна: повторный запуск не создаёт дублей и не падает.

-- 1. appraiser получает полный набор прав reviewer (идемпотентно).
INSERT INTO role_permissions (role_key, permission_key)
VALUES ('appraiser', 'project.read'),
       ('appraiser', 'evidence.approve'),
       ('appraiser', 'comparable.approve'),
       ('appraiser', 'calculation.approve'),
       ('appraiser', 'report.finalize'),
       ('appraiser', 'report.read'),
       ('appraiser', 'market.read'),
       ('appraiser', 'client.read'),
       ('appraiser', 'profile.read'),
       ('appraiser', 'profile.write')
ON CONFLICT (role_key, permission_key) DO NOTHING;

-- 2. Переносим членства: каждому membership с reviewer добавляем appraiser.
--    ON CONFLICT сохраняет уже существующую роль appraiser (например, у
--    reviewer@ в «БалтЭксперте» роли appraiser+reviewer → остаётся appraiser).
INSERT INTO membership_roles (membership_id, role_key)
SELECT mr.membership_id, 'appraiser'
FROM membership_roles mr
WHERE mr.role_key = 'reviewer'
ON CONFLICT (membership_id, role_key) DO NOTHING;

-- 3. Удаляем назначения reviewer (пользователи, членства и лицензии остаются).
DELETE FROM membership_roles WHERE role_key = 'reviewer';

-- 4. Удаляем разрешения и саму роль reviewer.
DELETE FROM role_permissions WHERE role_key = 'reviewer';
DELETE FROM roles WHERE key = 'reviewer';

-- 5. Контроль целостности: роль reviewer не должна остаться ни в одной таблице.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM roles WHERE key = 'reviewer') THEN
        RAISE EXCEPTION 'migration 0006: role reviewer still exists in roles';
    END IF;
    IF EXISTS (SELECT 1 FROM role_permissions WHERE role_key = 'reviewer') THEN
        RAISE EXCEPTION 'migration 0006: role reviewer still has permissions';
    END IF;
    IF EXISTS (SELECT 1 FROM membership_roles WHERE role_key = 'reviewer') THEN
        RAISE EXCEPTION 'migration 0006: role reviewer is still assigned to a membership';
    END IF;
    IF (SELECT count(*) FROM roles) <> 3 THEN
        RAISE EXCEPTION 'migration 0006: expected exactly 3 roles, got %', (SELECT count(*) FROM roles);
    END IF;
    IF (SELECT count(*) FROM role_permissions
        WHERE role_key = 'appraiser'
          AND permission_key IN ('evidence.approve', 'comparable.approve',
                                 'calculation.approve', 'report.finalize')) <> 4 THEN
        RAISE EXCEPTION 'migration 0006: appraiser is missing approve/finalize permissions';
    END IF;
END $$;
