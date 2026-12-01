-- 0001_init.sql — базовая схема Control Service (БД ocenka_control).
-- Источник истины: организации, пользователи, членство, роли, лицензии,
-- подписки, квоты, сессии, журнал неудачных входов и аудит платформы.
-- Владелец схемы (миграции) — ocenka_control_owner; runtime-роль — ocenka_control.
-- Tenant-owned таблицы защищены RLS (ENABLE + FORCE) по current_setting('app.tenant_id').

CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- ---------------------------------------------------------------- идентичность

CREATE TABLE idp_subjects (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    issuer     text NOT NULL,
    subject    text NOT NULL,
    email      text,
    name       text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT idp_subjects_issuer_subject_key UNIQUE (issuer, subject)
);

CREATE TABLE users (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email         text NOT NULL,
    display_name  text NOT NULL DEFAULT '',
    status        text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz
);

-- Регистронезависимая уникальность email без расширения citext
-- (не требует прав суперпользователя при миграции).
CREATE UNIQUE INDEX users_email_lower_key ON users (lower(email));

CREATE TABLE user_idp_subjects (
    user_id        uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    idp_subject_id uuid NOT NULL REFERENCES idp_subjects (id) ON DELETE CASCADE,
    linked_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, idp_subject_id)
);

CREATE INDEX user_idp_subjects_subject_idx ON user_idp_subjects (idp_subject_id);

-- ---------------------------------------------------------------- организации

CREATE TABLE tenants (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    slug       text NOT NULL,
    name       text NOT NULL,
    status     text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended')),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX tenants_slug_lower_key ON tenants (lower(slug));

CREATE TABLE roles (
    key  text PRIMARY KEY,
    name text NOT NULL
);

CREATE TABLE permissions (
    key text PRIMARY KEY
);

CREATE TABLE role_permissions (
    role_key       text NOT NULL REFERENCES roles (key) ON DELETE CASCADE,
    permission_key text NOT NULL REFERENCES permissions (key) ON DELETE CASCADE,
    PRIMARY KEY (role_key, permission_key)
);

CREATE TABLE memberships (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    status     text NOT NULL DEFAULT 'invited' CHECK (status IN ('invited', 'active', 'disabled')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT memberships_tenant_user_key UNIQUE (tenant_id, user_id)
);

CREATE INDEX memberships_user_idx ON memberships (user_id, status);
CREATE INDEX memberships_tenant_status_idx ON memberships (tenant_id, status);

CREATE TABLE membership_roles (
    membership_id uuid NOT NULL REFERENCES memberships (id) ON DELETE CASCADE,
    role_key      text NOT NULL REFERENCES roles (key) ON DELETE RESTRICT,
    PRIMARY KEY (membership_id, role_key)
);

CREATE INDEX membership_roles_role_idx ON membership_roles (role_key);

-- ---------------------------------------------------------------- тарифы, подписки, лицензии

CREATE TABLE plans (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    code        text NOT NULL,
    name        text NOT NULL,
    price_month numeric(12, 2) NOT NULL DEFAULT 0 CHECK (price_month >= 0),
    currency    char(3) NOT NULL DEFAULT 'RUB',
    seats       integer NOT NULL CHECK (seats > 0),
    quota       jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX plans_code_lower_key ON plans (lower(code));

CREATE TABLE subscriptions (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    plan_id      uuid NOT NULL REFERENCES plans (id) ON DELETE RESTRICT,
    status       text NOT NULL CHECK (status IN ('trial', 'active', 'past_due', 'cancelled')),
    period_start timestamptz NOT NULL,
    period_end   timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT subscriptions_period_check CHECK (period_end > period_start),
    CONSTRAINT subscriptions_tenant_key UNIQUE (tenant_id)
);

CREATE INDEX subscriptions_status_period_idx ON subscriptions (status, period_end);

CREATE TABLE licenses (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    status      text NOT NULL DEFAULT 'assigned' CHECK (status IN ('assigned', 'revoked')),
    assigned_at timestamptz NOT NULL DEFAULT now(),
    assigned_by uuid REFERENCES users (id),
    revoked_at  timestamptz,
    revoked_by  uuid REFERENCES users (id)
);

-- Одно активное именованное рабочее место на пользователя в организации.
CREATE UNIQUE INDEX licenses_one_assigned_per_user
    ON licenses (tenant_id, user_id) WHERE status = 'assigned';
CREATE INDEX licenses_tenant_status_idx ON licenses (tenant_id, status, assigned_at);

-- ---------------------------------------------------------------- квоты (append-only ledger)

CREATE TABLE quota_reservations (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    operation       text NOT NULL,
    units           numeric(20, 3) NOT NULL CHECK (units > 0),
    idempotency_key text NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 200),
    state           text NOT NULL DEFAULT 'reserved' CHECK (state IN ('reserved', 'committed', 'released')),
    committed_units numeric(20, 3) CHECK (committed_units IS NULL OR committed_units > 0),
    created_at      timestamptz NOT NULL DEFAULT now(),
    settled_at      timestamptz,
    CONSTRAINT quota_reservations_idempotency_key UNIQUE (tenant_id, idempotency_key)
);

CREATE INDEX quota_reservations_open_idx
    ON quota_reservations (tenant_id, operation, state);
CREATE INDEX quota_reservations_created_idx ON quota_reservations (tenant_id, created_at);

CREATE TABLE usage_ledger (
    id             bigserial PRIMARY KEY,
    tenant_id      uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    operation      text NOT NULL,
    units          numeric(20, 3) NOT NULL CHECK (units > 0),
    reservation_id uuid REFERENCES quota_reservations (id) ON DELETE RESTRICT,
    event          text NOT NULL CHECK (event IN ('reserve', 'commit', 'release')),
    actor_id       uuid,
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX usage_ledger_tenant_created_idx ON usage_ledger (tenant_id, created_at);
CREATE INDEX usage_ledger_tenant_operation_idx
    ON usage_ledger (tenant_id, operation, event, created_at);

-- ---------------------------------------------------------------- сессии и вход

CREATE TABLE sessions (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    tenant_id     uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    token_hash    bytea NOT NULL,
    oidc_subject  text NOT NULL,
    expires_at    timestamptz NOT NULL,
    revoked_at    timestamptz,
    revoke_reason text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_seen_at  timestamptz NOT NULL DEFAULT now(),
    ip            inet,
    user_agent    text,
    CONSTRAINT sessions_token_hash_key UNIQUE (token_hash)
);

CREATE INDEX sessions_tenant_user_idx ON sessions (tenant_id, user_id, revoked_at);
CREATE INDEX sessions_expires_idx ON sessions (expires_at) WHERE revoked_at IS NULL;

CREATE TABLE login_failures (
    id          bigserial PRIMARY KEY,
    email       text,
    ip          inet,
    reason      text NOT NULL,
    occurred_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX login_failures_email_idx ON login_failures (lower(email), occurred_at DESC);
CREATE INDEX login_failures_ip_idx ON login_failures (ip, occurred_at DESC);

-- ---------------------------------------------------------------- аудит платформы

CREATE TABLE audit_events (
    id             bigserial PRIMARY KEY,
    tenant_id      uuid NOT NULL,
    actor_id       uuid,
    action         text NOT NULL,
    target_type    text,
    target_id      text,
    result         text NOT NULL CHECK (result IN ('success', 'failure', 'deny')),
    reason         text,
    correlation_id text,
    request_id     text,
    ip             inet,
    metadata       jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX audit_events_tenant_created_idx ON audit_events (tenant_id, created_at DESC);
CREATE INDEX audit_events_actor_idx ON audit_events (actor_id, created_at DESC);
CREATE INDEX audit_events_correlation_idx ON audit_events (correlation_id);

-- ---------------------------------------------------------------- append-only защита

CREATE FUNCTION reject_mutation() RETURNS trigger
    LANGUAGE plpgsql AS
$$
BEGIN
    RAISE EXCEPTION 'table % is append-only: % is not allowed', TG_TABLE_NAME, TG_OP;
END;
$$;

CREATE TRIGGER usage_ledger_append_only
    BEFORE UPDATE OR DELETE ON usage_ledger
    FOR EACH ROW EXECUTE FUNCTION reject_mutation();

CREATE TRIGGER audit_events_append_only
    BEFORE UPDATE OR DELETE ON audit_events
    FOR EACH ROW EXECUTE FUNCTION reject_mutation();

-- ---------------------------------------------------------------- RLS (tenant-owned)

ALTER TABLE memberships ENABLE ROW LEVEL SECURITY;
ALTER TABLE memberships FORCE ROW LEVEL SECURITY;
CREATE POLICY memberships_tenant_isolation ON memberships
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);
-- Пользователь видит свои членства в любых организациях (нужно для выбора
-- активной организации и ответа /me). Управление чужими членствами запрещено.
CREATE POLICY memberships_self_read ON memberships FOR SELECT
    USING (user_id = nullif(current_setting('app.user_id', true), '')::uuid);

ALTER TABLE licenses ENABLE ROW LEVEL SECURITY;
ALTER TABLE licenses FORCE ROW LEVEL SECURITY;
CREATE POLICY licenses_tenant_isolation ON licenses
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY licenses_self_read ON licenses FOR SELECT
    USING (user_id = nullif(current_setting('app.user_id', true), '')::uuid);

ALTER TABLE subscriptions ENABLE ROW LEVEL SECURITY;
ALTER TABLE subscriptions FORCE ROW LEVEL SECURITY;
CREATE POLICY subscriptions_tenant_isolation ON subscriptions
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);

ALTER TABLE quota_reservations ENABLE ROW LEVEL SECURITY;
ALTER TABLE quota_reservations FORCE ROW LEVEL SECURITY;
CREATE POLICY quota_reservations_tenant_isolation ON quota_reservations
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);

ALTER TABLE usage_ledger ENABLE ROW LEVEL SECURITY;
ALTER TABLE usage_ledger FORCE ROW LEVEL SECURITY;
CREATE POLICY usage_ledger_tenant_isolation ON usage_ledger
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);

ALTER TABLE audit_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_events FORCE ROW LEVEL SECURITY;
CREATE POLICY audit_events_tenant_isolation ON audit_events
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);

ALTER TABLE sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE sessions FORCE ROW LEVEL SECURITY;
CREATE POLICY sessions_tenant_isolation ON sessions
    USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);
-- Поиск сессии по хешу токена выполняется до того, как известен tenant:
-- validate/revoke вызываются core только со служебным токеном, сам токен —
-- 256-битный секрет, а выборка дополнительно фильтруется по token_hash.
CREATE POLICY sessions_token_lookup ON sessions FOR SELECT
    USING (current_setting('app.session_lookup', true) = 'on');
