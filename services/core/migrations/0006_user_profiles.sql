-- 0006_user_profiles.sql — персональные настройки оценщика (legacy CORE-15) и
-- формат отчёта по умолчанию (REP-04).
--
-- Профиль принадлежит пользователю внутри организации: ФИО и реквизиты СРО
-- попадают в отчёт, поэтому они tenant-scoped (у человека может быть несколько
-- организаций с разными реквизитами).

CREATE TABLE IF NOT EXISTS user_profiles (
    tenant_id             uuid NOT NULL,
    user_id               uuid NOT NULL,
    full_name             text NOT NULL DEFAULT '',
    sro_registry          text NOT NULL DEFAULT '',
    sro_number            text NOT NULL DEFAULT '',
    email                 text NOT NULL DEFAULT '',
    phone                 text NOT NULL DEFAULT '',
    default_report_format text NOT NULL DEFAULT 'docx',
    sidebar_collapsed     boolean NOT NULL DEFAULT false,
    updated_at            timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, user_id),
    CONSTRAINT user_profiles_format_chk CHECK (default_report_format IN ('docx', 'pdf')),
    CONSTRAINT user_profiles_full_name_len CHECK (char_length(full_name) <= 300),
    CONSTRAINT user_profiles_email_len CHECK (char_length(email) <= 254)
);

ALTER TABLE user_profiles ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_profiles FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON user_profiles;
CREATE POLICY tenant_isolation ON user_profiles
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ocenka_core') THEN
        EXECUTE 'GRANT SELECT, INSERT, UPDATE ON user_profiles TO ocenka_core';
    END IF;
END $$;
