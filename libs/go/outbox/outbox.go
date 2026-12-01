// Package outbox — Transactional Outbox и Inbox-дедупликация.
//
// Публикация события выполняется relay-процессом после подтверждения записи
// в БД (at-least-once). Потребители дедуплицируют по message_id.
package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ocenka/libs/go/evt"
)

var safeTable = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// Insert записывает событие в outbox внутри существующей транзакции.
// Таблица должна иметь колонки: id uuid, tenant_id uuid, routing_key text,
// exchange text, envelope jsonb, created_at timestamptz, published_at timestamptz,
// attempts int, last_error text.
func Insert(ctx context.Context, tx pgx.Tx, table string, env evt.Envelope, exchange, routingKey string) error {
	if !safeTable.MatchString(table) {
		return fmt.Errorf("unsafe outbox table name %q", table)
	}
	body, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("marshal envelope: %w", err)
	}
	var tenant any
	if env.TenantID != "" {
		tenant = env.TenantID
	}
	_, err = tx.Exec(ctx, fmt.Sprintf(`
		INSERT INTO %s (id, tenant_id, exchange, routing_key, envelope)
		VALUES ($1, $2, $3, $4, $5)`, table),
		env.MessageID, tenant, exchange, routingKey, body)
	if err != nil {
		return fmt.Errorf("insert outbox: %w", err)
	}
	return nil
}

// Relay публикует неотправленные события. Запускается горутиной в каждом сервисе,
// который пишет outbox. Ошибки логируются и повторяются на следующей итерации.
func Relay(ctx context.Context, pool *pgxpool.Pool, pub *evt.Conn, table string, interval time.Duration, logger *slog.Logger) {
	if !safeTable.MatchString(table) {
		logger.Error("outbox relay: unsafe table name", "table", table)
		return
	}
	if interval <= 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := relayBatch(ctx, pool, pub, table, logger); err != nil {
				logger.Error("outbox relay batch failed", "table", table, "error", err)
			}
		}
	}
}

func relayBatch(ctx context.Context, pool *pgxpool.Pool, pub *evt.Conn, table string, logger *slog.Logger) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	rows, err := tx.Query(ctx, fmt.Sprintf(`
		SELECT id, exchange, routing_key, envelope
		FROM %s
		WHERE published_at IS NULL
		ORDER BY created_at
		LIMIT 50
		FOR UPDATE SKIP LOCKED`, table))
	if err != nil {
		return err
	}

	type item struct {
		id         string
		exchange   string
		routingKey string
		body       []byte
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.exchange, &it.routingKey, &it.body); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(items) == 0 {
		return tx.Commit(ctx)
	}

	for _, it := range items {
		var env evt.Envelope
		if err := json.Unmarshal(it.body, &env); err != nil {
			_, _ = tx.Exec(ctx, fmt.Sprintf(
				"UPDATE %s SET last_error = $2, attempts = attempts + 1 WHERE id = $1", table),
				it.id, "invalid envelope: "+err.Error())
			continue
		}
		if err := pub.Publish(ctx, it.exchange, it.routingKey, env); err != nil {
			_, _ = tx.Exec(ctx, fmt.Sprintf(
				"UPDATE %s SET last_error = $2, attempts = attempts + 1 WHERE id = $1", table),
				it.id, err.Error())
			logger.Warn("outbox publish failed", "table", table, "id", it.id, "error", err)
			continue
		}
		if _, err := tx.Exec(ctx, fmt.Sprintf(
			"UPDATE %s SET published_at = now(), attempts = attempts + 1, last_error = NULL WHERE id = $1", table),
			it.id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Seen проверяет и фиксирует message_id в inbox-таблице потребителя.
// Возвращает true, если сообщение уже было обработано (дубликат).
func Seen(ctx context.Context, tx pgx.Tx, table string, messageID string, consumer string) (bool, error) {
	if !safeTable.MatchString(table) {
		return false, fmt.Errorf("unsafe inbox table name %q", table)
	}
	tag, err := tx.Exec(ctx, fmt.Sprintf(`
		INSERT INTO %s (message_id, consumer) VALUES ($1, $2)
		ON CONFLICT (message_id) DO NOTHING`, table), messageID, consumer)
	if err != nil {
		return false, fmt.Errorf("inbox insert: %w", err)
	}
	return tag.RowsAffected() == 0, nil
}
