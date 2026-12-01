// Package queue — потребитель очереди market.commands.
//
// Обрабатывается только команда market.import.requested.v1: payload содержит
// batch_id (а не все объявления), поэтому сообщение маленькое. Ack ставится
// после надёжной постановки партии в очередь воркеров; повторная доставка
// безопасна (lease + терминальные статусы + inbox).
package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	amqp "github.com/rabbitmq/amqp091-go"

	"ocenka/libs/go/evt"
	"ocenka/services/market/internal/ingest"
	"ocenka/services/market/internal/pgstore"
	"ocenka/services/market/internal/search"
)

// Consumer обрабатывает команды рынка.
type Consumer struct {
	PG     *pgstore.Store
	Ingest *ingest.Service
	Search *search.Service
	Pub    *evt.Conn
	Log    *slog.Logger
	Name   string
}

// importRequestedPayload — payload market.import.requested.v1
// (contracts/events/messages.v1.schema.json, MarketImportRequested).
type importRequestedPayload struct {
	BatchID         string `json:"batch_id"`
	ResumeFromChunk *int   `json:"resume_from_chunk,omitempty"`
	DryRun          *bool  `json:"dry_run,omitempty"`
}

// Handle реализует evt.Handler.
func (c *Consumer) Handle(ctx context.Context, env evt.Envelope, _ amqp.Delivery) error {
	if env.Type == "comparables.search.requested.v1" {
		return c.handleComparablesSearch(ctx, env)
	}
	if env.Type != "market.import.requested.v1" {
		c.Log.Warn("unexpected message type on market.commands", "type", env.Type, "message_id", env.MessageID)
		return nil
	}
	var payload importRequestedPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("decode market.import.requested payload: %w", err)
	}
	batchID, err := uuid.Parse(payload.BatchID)
	if err != nil {
		return fmt.Errorf("invalid batch_id in message: %w", err)
	}
	tenantID, err := uuid.Parse(env.TenantID)
	if err != nil {
		return fmt.Errorf("message has no valid tenant_id: %w", err)
	}
	// Проверяем, что партия существует и принадлежит tenant из конверта:
	// tenant из сообщения — проверенный контекст core, но объект всё равно
	// проверяется на принадлежность (RLS + явный tenant_id).
	batch, err := c.PG.GetBatch(ctx, tenantID, batchID)
	if err != nil {
		if err == pgstore.ErrNotFound {
			c.Log.Warn("import command references unknown batch", "batch_id", batchID, "tenant_id", tenantID)
			return nil // ack: повтор не поможет
		}
		return err
	}
	if err := c.Ingest.Enqueue(ctx, tenantID, batchID, payload.ResumeFromChunk != nil); err != nil {
		// Очередь переполнена — отдаём сообщение в retry/DLQ по политике evt.
		return err
	}
	// Inbox: фиксируем обработку после успешной постановки. Повторная доставка
	// после падения между enqueue и записью безопасна: Process идемпотентен по
	// lease и статусу партии.
	seen := false
	if err := c.PG.WithTenantTx(ctx, tenantID.String(), "", func(txCtx context.Context, tx pgx.Tx) error {
		dup, err := c.PG.InboxSeen(txCtx, tx, env.MessageID, c.Name)
		if err != nil {
			return err
		}
		seen = dup
		return nil
	}); err != nil {
		return fmt.Errorf("inbox record: %w", err)
	}
	if seen {
		c.Log.Info("duplicate import command ignored", "batch_id", batchID, "message_id", env.MessageID)
		return nil
	}
	c.Log.Info("import command accepted", "batch_id", batchID, "status", batch.Status, "message_id", env.MessageID)
	return nil
}
