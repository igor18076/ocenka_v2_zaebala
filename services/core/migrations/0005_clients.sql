-- 0005_clients.sql — справочник клиентов (legacy CORE-09).
--
-- Заказчик оценки раньше хранился строкой в assignments.customer. Теперь есть
-- tenant-справочник клиентов (ИНН, юр. адрес, контакт), а в задании хранится
-- ссылка client_id и снимок реквизитов на момент задания (client_snapshot):
-- изменение карточки клиента не переписывает историю уже созданных заданий.

CREATE TABLE IF NOT EXISTS clients (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL,
    name          text NOT NULL,
    kind          text NOT NULL DEFAULT 'company',
    inn           text NOT NULL DEFAULT '',
    legal_address text NOT NULL DEFAULT '',
    contact_name  text NOT NULL DEFAULT '',
    email         text NOT NULL DEFAULT '',
    phone         text NOT NULL DEFAULT '',
    notes         text NOT NULL DEFAULT '',
    created_by    uuid NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    archived_at   timestamptz,
    CONSTRAINT clients_name_len CHECK (char_length(btrim(name)) BETWEEN 1 AND 300),
    CONSTRAINT clients_kind_chk CHECK (kind IN ('company', 'individual')),
    CONSTRAINT clients_inn_fmt CHECK (inn = '' OR inn ~ '^[0-9]{10,12}$'),
    CONSTRAINT clients_email_len CHECK (char_length(email) <= 254)
);

-- ИНН уникален внутри организации среди активных клиентов; пустой ИНН не
-- конфликтует (у физлиц его может не быть).
CREATE UNIQUE INDEX IF NOT EXISTS clients_tenant_inn_uq
    ON clients (tenant_id, inn) WHERE inn <> '' AND archived_at IS NULL;
CREATE INDEX IF NOT EXISTS clients_tenant_name_idx ON clients (tenant_id, name);

ALTER TABLE assignments ADD COLUMN IF NOT EXISTS client_id uuid REFERENCES clients(id) ON DELETE SET NULL;
ALTER TABLE assignments ADD COLUMN IF NOT EXISTS client_snapshot jsonb NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE clients ENABLE ROW LEVEL SECURITY;
ALTER TABLE clients FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON clients;
CREATE POLICY tenant_isolation ON clients
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ocenka_core') THEN
        EXECUTE 'GRANT SELECT, INSERT, UPDATE ON clients TO ocenka_core';
    END IF;
END $$;
