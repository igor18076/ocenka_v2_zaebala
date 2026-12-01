// Package worker — потребитель очереди valuation.commands.
//
// Сообщение valuation.requested.v1 несёт неизменяемый снимок входа. Worker
// считает стоимость, сохраняет расчёт и события valuation.completed.v1 /
// job.failed.v1 через Transactional Outbox в одной транзакции. Дедупликация —
// inbox по message_id; повторная доставка не создаёт второй расчёт и не
// публикует второе событие. At-least-once, не exactly-once.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"

	"ocenka/libs/go/evt"
	"ocenka/services/valuation/internal/methodology"
	"ocenka/services/valuation/internal/store"
)

const (
	// Consumer — имя потребителя в inbox.
	Consumer = "valuation"
	// RequestedRoutingKey — команда расчёта.
	RequestedRoutingKey = "valuation.requested.v1"
	// CompletedRoutingKey — результат расчёта.
	CompletedRoutingKey = "valuation.completed.v1"
	// FailedRoutingKey — окончательная ошибка задания.
	FailedRoutingKey = "job.failed.v1"
)

// valuationRequested — payload valuation.requested.v1
// (contracts/events/messages.v1.schema.json).
type valuationRequested struct {
	CalculationRequestID string            `json:"calculation_request_id"`
	MethodCode           string            `json:"method_code"`
	MethodVersion        int               `json:"method_version"`
	Input                methodology.Input `json:"input"`
}

// valuationCompleted — payload valuation.completed.v1.
type valuationCompleted struct {
	CalculationRequestID string   `json:"calculation_request_id"`
	CalculationID        string   `json:"calculation_id,omitempty"`
	Status               string   `json:"status"`
	InputHash            string   `json:"input_hash,omitempty"`
	MethodCode           string   `json:"method_code,omitempty"`
	MethodVersion        int      `json:"method_version,omitempty"`
	Value                *string  `json:"value,omitempty"`
	Currency             string   `json:"currency,omitempty"`
	Warnings             []string `json:"warnings,omitempty"`
	ErrorCode            string   `json:"error_code,omitempty"`
}

// jobFailed — payload job.failed.v1.
type jobFailed struct {
	JobID       string `json:"job_id"`
	FailedType  string `json:"failed_type,omitempty"`
	ErrorCode   string `json:"error_code"`
	ErrorDetail string `json:"error_detail"`
	Retryable   bool   `json:"retryable"`
}

// Worker обрабатывает команды расчёта.
type Worker struct {
	engine *methodology.Engine
	store  store.Store
	log    *slog.Logger
	queue  string
}

// New создаёт worker.
func New(engine *methodology.Engine, st store.Store, logger *slog.Logger, queue string) *Worker {
	if queue == "" {
		queue = "valuation.commands"
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{engine: engine, store: st, log: logger, queue: queue}
}

// Run объявляет очередь и запускает потребителя.
func (w *Worker) Run(ctx context.Context, conn *evt.Conn) error {
	spec := evt.QueueSpec{
		Name:        w.queue,
		Exchange:    evt.CommandsExchange,
		RoutingKeys: []string{RequestedRoutingKey},
	}
	if err := conn.Declare([]evt.QueueSpec{spec}); err != nil {
		return fmt.Errorf("declare commands queue: %w", err)
	}
	w.log.Info("worker started", "queue", w.queue, "routing_key", RequestedRoutingKey)
	return conn.Consume(ctx, w.queue, Consumer, 4, 5, w.handle)
}

// completedInfo — сведения для события результата.
type completedInfo struct {
	calculationID string
	methodCode    string
	methodVersion int
	status        string
	errorCode     string
	value         *string
	currency      string
	warnings      []string
}

// handle обрабатывает одно сообщение. Возвращённая ошибка означает повтор
// (после исчерпания попыток — DLQ); nil — ack.
func (w *Worker) handle(ctx context.Context, env evt.Envelope, _ amqp.Delivery) error {
	var req valuationRequested
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		return fmt.Errorf("decode %s: %w", RequestedRoutingKey, err)
	}
	tenantID, err := uuid.Parse(env.TenantID)
	if err != nil {
		return fmt.Errorf("tenant_id is required and must be a UUID: %w", err)
	}
	requestID, err := uuid.Parse(req.CalculationRequestID)
	if err != nil {
		return fmt.Errorf("calculation_request_id must be a UUID: %w", err)
	}
	var projectID *uuid.UUID
	if env.ProjectID != "" {
		id, err := uuid.Parse(env.ProjectID)
		if err != nil {
			return fmt.Errorf("project_id must be a UUID: %w", err)
		}
		projectID = &id
	}

	def, fault := w.engine.ResolveVersion(req.MethodCode, req.MethodVersion)
	if fault != nil {
		// Неизвестную методику нельзя сохранить в calculations (FK на
		// method_versions), поэтому сообщение уходит в retry/DLQ — это видимая
		// ошибка продюсера, а не молчаливая потеря.
		return fmt.Errorf("unsupported method %q v%d: %w", req.MethodCode, req.MethodVersion, fault)
	}

	inputHash, err := methodology.InputHash(req.Input)
	if err != nil {
		return fmt.Errorf("hash input: %w", err)
	}

	// id расчёта известен заранее, чтобы событие в той же транзакции ссылалось
	// на calculation_id.
	calculationID := uuid.New()

	started := time.Now()
	outcome, computeErr := w.engine.Compute(def.Code, def.Version, req.Input)
	duration := time.Since(started)

	info := completedInfo{
		calculationID: calculationID.String(),
		methodCode:    def.Code,
		methodVersion: def.Version,
		status:        store.StatusComputed,
		currency:      methodology.CurrencyRUB,
		warnings:      []string{},
	}
	if computeErr != nil {
		var f *methodology.Fault
		if !errors.As(computeErr, &f) {
			// Внутренняя ошибка: повторяем сообщение, состояние не пишем.
			return fmt.Errorf("compute %s: %w", def.Code, computeErr)
		}
		info.status = store.StatusFailed
		info.errorCode = f.Code
		info.warnings = append(info.warnings, f.Code+": "+f.Detail)
		for _, fe := range f.Fields {
			info.warnings = append(info.warnings, fe.Field+": "+fe.Message)
		}
		outcome = nil
	} else {
		value := outcome.Result.Value.String()
		info.value = &value
		info.currency = outcome.Result.Currency
		info.warnings = outcome.Result.Warnings
		if info.warnings == nil {
			info.warnings = []string{}
		}
	}

	events, err := w.buildEvents(env, requestID, tenantID, projectID, info, inputHash)
	if err != nil {
		return err
	}

	saveReq := store.SaveRequest{
		TenantID:      tenantID,
		CalculationID: calculationID,
		ProjectID:     projectID,
		MethodCode:    def.Code,
		MethodVersion: def.Version,
		InputHash:     inputHash,
		Input:         req.Input,
		Status:        info.status,
		Outcome:       outcome,
		ErrorCode:     info.errorCode,
		DurationMS:    int(duration.Milliseconds()),
		Outbox:        events,
		Inbox:         &store.InboxRef{MessageID: env.MessageID, Consumer: Consumer},
	}

	rec, created, err := w.store.Save(ctx, saveReq)
	if errors.Is(err, store.ErrDuplicate) {
		w.log.Info("duplicate message skipped", "message_id", env.MessageID)
		return nil
	}
	if err != nil {
		return fmt.Errorf("save calculation: %w", err)
	}

	if !created {
		// Расчёт уже существует (например, его создал синхронный POST).
		// Результат всё равно нужно отправить — событие пишется отдельно.
		replay := completedInfo{
			calculationID: rec.ID.String(),
			methodCode:    rec.MethodCode,
			methodVersion: rec.MethodVersion,
			status:        rec.Status,
			currency:      methodology.CurrencyRUB,
			warnings:      rec.Warnings,
		}
		if rec.ErrorCode != nil {
			replay.errorCode = *rec.ErrorCode
		}
		if rec.Result != nil {
			value := rec.Result.Value.String()
			replay.value = &value
			replay.currency = rec.Result.Currency
		}
		repeatEvents, berr := w.buildEvents(env, requestID, tenantID, projectID, replay, rec.InputHash)
		if berr != nil {
			return berr
		}
		for _, e := range repeatEvents {
			if eerr := w.store.EnqueueEvent(ctx, tenantID, e); eerr != nil {
				return fmt.Errorf("enqueue completion event: %w", eerr)
			}
		}
		w.log.Info("calculation already exists, completion event enqueued",
			"calculation_id", rec.ID, "message_id", env.MessageID)
		return nil
	}

	w.log.Info("calculation stored",
		"calculation_id", rec.ID, "method", rec.MethodCode, "version", rec.MethodVersion,
		"status", rec.Status, "input_hash", rec.InputHash, "message_id", env.MessageID)
	return nil
}

// buildEvents собирает valuation.completed.v1 и, при окончательной ошибке с
// известным job_id, job.failed.v1.
func (w *Worker) buildEvents(
	env evt.Envelope,
	requestID, tenantID uuid.UUID,
	projectID *uuid.UUID,
	info completedInfo,
	inputHash string,
) ([]store.Event, error) {
	completed := valuationCompleted{
		CalculationRequestID: requestID.String(),
		CalculationID:        info.calculationID,
		Status:               info.status,
		InputHash:            inputHash,
		MethodCode:           info.methodCode,
		MethodVersion:        info.methodVersion,
		Value:                info.value,
		Currency:             info.currency,
		Warnings:             info.warnings,
		ErrorCode:            info.errorCode,
	}

	opts := []evt.Option{evt.WithTenant(tenantID)}
	if env.ActorID != "" {
		if actor, err := uuid.Parse(env.ActorID); err == nil {
			opts = append(opts, evt.WithActor(actor))
		}
	}
	if projectID != nil && env.ProjectRevision > 0 {
		opts = append(opts, evt.WithProject(*projectID, env.ProjectRevision))
	}
	if env.JobID != "" {
		if jobID, err := uuid.Parse(env.JobID); err == nil {
			opts = append(opts, evt.WithJob(jobID))
		}
	}
	causation, _ := uuid.Parse(env.MessageID)
	var correlation uuid.UUID
	if env.CorrelationID != "" {
		correlation, _ = uuid.Parse(env.CorrelationID)
	}
	opts = append(opts, evt.WithCorrelation(correlation, causation, inputHash))

	completedEnv, err := evt.New(CompletedRoutingKey, completed, opts...)
	if err != nil {
		return nil, fmt.Errorf("build %s: %w", CompletedRoutingKey, err)
	}
	events := []store.Event{{
		Exchange:   evt.EventsExchange,
		RoutingKey: CompletedRoutingKey,
		Envelope:   completedEnv,
	}}

	if info.status == store.StatusFailed && env.JobID != "" {
		jobID, jerr := uuid.Parse(env.JobID)
		if jerr == nil {
			detail := info.errorCode
			if len(info.warnings) > 0 {
				detail = info.warnings[0]
			}
			if len(detail) > 2000 {
				detail = detail[:2000]
			}
			failedEnv, ferr := evt.New(FailedRoutingKey, jobFailed{
				JobID:       jobID.String(),
				FailedType:  RequestedRoutingKey,
				ErrorCode:   info.errorCode,
				ErrorDetail: detail,
				Retryable:   false,
			}, opts...)
			if ferr != nil {
				return nil, fmt.Errorf("build %s: %w", FailedRoutingKey, ferr)
			}
			events = append(events, store.Event{
				Exchange:   evt.EventsExchange,
				RoutingKey: FailedRoutingKey,
				Envelope:   failedEnv,
			})
		}
	}
	return events, nil
}
