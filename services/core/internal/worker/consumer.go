// Package worker — потребитель результатов core.events.
//
// Очередь core.events подписана на доменные события других сервисов.
// Дедупликация по message_id выполняется в таблице inbox внутри той же
// транзакции, что и применение результата (см. store.applyResult).
package worker

import (
	"context"
	"log/slog"

	amqp "github.com/rabbitmq/amqp091-go"

	"ocenka/libs/go/evt"
	"ocenka/services/core/internal/store"
)

// QueueName — очередь результатов core.
const QueueName = "core.events"

// ResultRoutingKeys — типы сообщений, которые применяет core.
var ResultRoutingKeys = []string{
	"document.extracted.v1",
	"market.imported.v1",
	"comparables.found.v1",
	"valuation.completed.v1",
	"draft.generated.v1",
	"validation.completed.v1",
	"report.finalized.v1",
	"report.draft.created.v1",
	"job.failed.v1",
	"job.progress.v1",
}

// Consumer применяет результаты заданий к сущностям core.
type Consumer struct {
	store *store.Store
	conn  *evt.Conn
	log   *slog.Logger
}

// New создаёт потребителя.
func New(st *store.Store, conn *evt.Conn, log *slog.Logger) *Consumer {
	return &Consumer{store: st, conn: conn, log: log}
}

// Declare объявляет очередь core.events и общие exchange.
func (c *Consumer) Declare() error {
	return c.conn.Declare([]evt.QueueSpec{{
		Name:        QueueName,
		Exchange:    evt.EventsExchange,
		RoutingKeys: ResultRoutingKeys,
	}})
}

// Run запускает потребление до отмены контекста.
func (c *Consumer) Run(ctx context.Context) error {
	return c.conn.Consume(ctx, QueueName, "core-results", 8, 5, c.handle)
}

func (c *Consumer) handle(ctx context.Context, env evt.Envelope, _ amqp.Delivery) error {
	switch env.Type {
	case "document.extracted.v1":
		return c.store.ApplyDocumentExtracted(ctx, env)
	case "market.imported.v1":
		return c.store.ApplyMarketImported(ctx, env)
	case "comparables.found.v1":
		return c.store.ApplyComparablesFound(ctx, env)
	case "valuation.completed.v1":
		return c.store.ApplyValuationCompleted(ctx, env)
	case "draft.generated.v1":
		return c.store.ApplyDraftGenerated(ctx, env)
	case "validation.completed.v1":
		return c.store.ApplyValidationCompleted(ctx, env)
	case "report.finalized.v1", "report.draft.created.v1":
		return c.store.ApplyReportFinalized(ctx, env)
	case "job.failed.v1":
		return c.store.ApplyJobFailed(ctx, env)
	case "job.progress.v1":
		return c.store.ApplyJobProgress(ctx, env)
	default:
		c.log.Warn("core.events: unsupported message type", "type", env.Type, "message_id", env.MessageID)
		return nil
	}
}
