-- 0004_outbox_inbox.sql — Transactional Outbox и Inbox-дедупликация.
--
-- RLS намеренно НЕ включается: outbox читает relay всех тенантов и не отдаётся
-- через API; inbox — техническая таблица дедупликации message_id. Пользовательских
-- чтений по этим таблицам нет, поэтому tenant-политика здесь не добавляет защиты,
-- но заблокировала бы relay (он работает вне tenant-транзакции).

CREATE TABLE IF NOT EXISTS outbox (
    id           uuid PRIMARY KEY,
    tenant_id    uuid,
    exchange     text NOT NULL,
    routing_key  text NOT NULL,
    envelope     jsonb NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    attempts     integer NOT NULL DEFAULT 0,
    last_error   text
);

CREATE INDEX IF NOT EXISTS outbox_pending_idx
    ON outbox (created_at) WHERE published_at IS NULL;

CREATE TABLE IF NOT EXISTS inbox (
    message_id   uuid PRIMARY KEY,
    consumer     text NOT NULL,
    processed_at timestamptz NOT NULL DEFAULT now()
);

COMMENT ON TABLE outbox IS 'Transactional Outbox: событие пишется в одной транзакции с расчётом, relay публикует at-least-once.';
COMMENT ON TABLE inbox IS 'Inbox: дедупликация сообщений по message_id (at-least-once, не exactly-once).';
