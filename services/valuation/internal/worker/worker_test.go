package worker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/require"

	"ocenka/libs/go/evt"
	"ocenka/services/valuation/internal/methodology"
	"ocenka/services/valuation/internal/numeric"
	"ocenka/services/valuation/internal/store"
)

const (
	testTenant = "11111111-1111-1111-1111-111111111111"
	testJob    = "33333333-3333-3333-3333-333333333333"
)

func seedInput(t *testing.T) methodology.Input {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			raw, err := os.ReadFile(filepath.Join(dir, "tests", "fixtures", "valuation", "seed-input.json"))
			require.NoError(t, err)
			var in methodology.Input
			require.NoError(t, json.Unmarshal(raw, &in))
			return in
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, dir, parent, "go.mod not found")
		dir = parent
	}
}

func newWorker(t *testing.T) (*Worker, *store.Memory) {
	t.Helper()
	engine, err := methodology.NewEngine()
	require.NoError(t, err)
	mem := store.NewMemory(engine.Catalog())
	return New(engine, mem, nil, "valuation.commands"), mem
}

func requestedEnvelope(t *testing.T, methodCode string, in methodology.Input) evt.Envelope {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"calculation_request_id": uuid.NewString(),
		"method_code":            methodCode,
		"method_version":         1,
		"input":                  in,
	})
	require.NoError(t, err)
	env := evt.Envelope{
		SchemaVersion:   1,
		MessageID:       uuid.NewString(),
		Type:            RequestedRoutingKey,
		OccurredAt:      time.Now().UTC(),
		TenantID:        testTenant,
		ProjectID:       uuid.NewString(),
		ProjectRevision: 3,
		JobID:           testJob,
		Payload:         payload,
	}
	require.NoError(t, env.Validate())
	return env
}

func eventsByKey(events []store.Event, key string) []store.Event {
	var out []store.Event
	for _, e := range events {
		if e.RoutingKey == key {
			out = append(out, e)
		}
	}
	return out
}

func TestHandleComputedPublishesCompletion(t *testing.T) {
	w, mem := newWorker(t)
	in := seedInput(t)
	env := requestedEnvelope(t, methodology.MethodCombined, in)

	require.NoError(t, w.handle(context.Background(), env, amqp.Delivery{}))

	hash, err := methodology.InputHash(in)
	require.NoError(t, err)
	rec, err := mem.Find(context.Background(), uuid.MustParse(testTenant), methodology.MethodCombined, 1, hash)
	require.NoError(t, err)
	require.Equal(t, store.StatusComputed, rec.Status)
	require.Equal(t, "25267216", rec.Result.Value.String())

	completed := eventsByKey(mem.Events, CompletedRoutingKey)
	require.Len(t, completed, 1)
	require.Equal(t, evt.EventsExchange, completed[0].Exchange)
	require.Equal(t, CompletedRoutingKey, completed[0].Envelope.Type)
	require.Equal(t, testTenant, completed[0].Envelope.TenantID)
	require.Equal(t, testJob, completed[0].Envelope.JobID)

	// Payload соответствует contracts/events/messages.v1.schema.json
	// ($defs.ValuationCompleted, additionalProperties: false).
	var payload map[string]any
	require.NoError(t, json.Unmarshal(completed[0].Envelope.Payload, &payload))
	allowed := map[string]bool{
		"calculation_request_id": true, "calculation_id": true, "status": true,
		"input_hash": true, "method_code": true, "method_version": true,
		"value": true, "currency": true, "warnings": true, "error_code": true,
	}
	for key := range payload {
		require.True(t, allowed[key], "неизвестное поле payload: %s", key)
	}
	require.Equal(t, "computed", payload["status"])
	require.Equal(t, "25267216", payload["value"])
	require.Equal(t, "RUB", payload["currency"])
	require.Equal(t, methodology.MethodCombined, payload["method_code"])
	require.Equal(t, hash, payload["input_hash"])
	require.Equal(t, rec.ID.String(), payload["calculation_id"])
}

func TestHandleDuplicateMessageIsIdempotent(t *testing.T) {
	w, mem := newWorker(t)
	in := seedInput(t)
	env := requestedEnvelope(t, methodology.MethodCombined, in)

	require.NoError(t, w.handle(context.Background(), env, amqp.Delivery{}))
	firstEvents := len(mem.Events)

	require.NoError(t, w.handle(context.Background(), env, amqp.Delivery{}))
	require.Len(t, mem.Events, firstEvents, "повторная доставка не должна публиковать второе событие")
}

func TestHandleValidationFailurePublishesJobFailed(t *testing.T) {
	w, mem := newWorker(t)
	in := seedInput(t)
	negative := "-9"
	in.Income.CapRatePct = mustDec(t, negative)
	env := requestedEnvelope(t, methodology.MethodIncome, in)

	require.NoError(t, w.handle(context.Background(), env, amqp.Delivery{}))

	hash, err := methodology.InputHash(in)
	require.NoError(t, err)
	rec, err := mem.Find(context.Background(), uuid.MustParse(testTenant), methodology.MethodIncome, 1, hash)
	require.NoError(t, err)
	require.Equal(t, store.StatusFailed, rec.Status)
	require.NotNil(t, rec.ErrorCode)
	require.Equal(t, "invalid_income_input", *rec.ErrorCode)

	completed := eventsByKey(mem.Events, CompletedRoutingKey)
	require.Len(t, completed, 1)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(completed[0].Envelope.Payload, &payload))
	require.Equal(t, "failed", payload["status"])
	require.Equal(t, "invalid_income_input", payload["error_code"])

	failed := eventsByKey(mem.Events, FailedRoutingKey)
	require.Len(t, failed, 1)
	var job map[string]any
	require.NoError(t, json.Unmarshal(failed[0].Envelope.Payload, &job))
	require.Equal(t, testJob, job["job_id"])
	require.Equal(t, "invalid_income_input", job["error_code"])
	require.Equal(t, false, job["retryable"])
	require.NotEmpty(t, job["error_detail"])
}

func TestHandleUnknownMethodGoesToRetry(t *testing.T) {
	w, mem := newWorker(t)
	env := requestedEnvelope(t, "no.such.method.v1", seedInput(t))

	err := w.handle(context.Background(), env, amqp.Delivery{})
	require.Error(t, err)
	require.Empty(t, mem.Events)
}

func TestHandleExistingCalculationEnqueuesEvent(t *testing.T) {
	w, mem := newWorker(t)
	in := seedInput(t)
	env := requestedEnvelope(t, methodology.MethodIncome, in)

	// Синхронный POST уже сохранил расчёт с тем же входом.
	outcome, err := w.engine.Compute(methodology.MethodIncome, 1, in)
	require.NoError(t, err)
	hash, err := methodology.InputHash(in)
	require.NoError(t, err)
	existing, created, err := mem.Save(context.Background(), store.SaveRequest{
		TenantID:      uuid.MustParse(testTenant),
		MethodCode:    methodology.MethodIncome,
		MethodVersion: 1,
		InputHash:     hash,
		Input:         in,
		Status:        store.StatusComputed,
		Outcome:       outcome,
	})
	require.NoError(t, err)
	require.True(t, created)

	require.NoError(t, w.handle(context.Background(), env, amqp.Delivery{}))

	// Расчёт не пересоздан, событие отправлено и ссылается на существующий id.
	rec, err := mem.Find(context.Background(), uuid.MustParse(testTenant), methodology.MethodIncome, 1, hash)
	require.NoError(t, err)
	require.Equal(t, existing.ID, rec.ID)

	completed := eventsByKey(mem.Events, CompletedRoutingKey)
	require.Len(t, completed, 1)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(completed[0].Envelope.Payload, &payload))
	require.Equal(t, existing.ID.String(), payload["calculation_id"])
	require.Equal(t, "13093461", payload["value"])
}

func TestHandleInvalidPayload(t *testing.T) {
	w, _ := newWorker(t)
	env := evt.Envelope{
		SchemaVersion: 1,
		MessageID:     uuid.NewString(),
		Type:          RequestedRoutingKey,
		OccurredAt:    time.Now().UTC(),
		TenantID:      testTenant,
		Payload:       json.RawMessage(`{not json`),
	}
	require.Error(t, w.handle(context.Background(), env, amqp.Delivery{}))

	env2 := evt.Envelope{
		SchemaVersion: 1,
		MessageID:     uuid.NewString(),
		Type:          RequestedRoutingKey,
		OccurredAt:    time.Now().UTC(),
		TenantID:      "",
		Payload:       json.RawMessage(`{"calculation_request_id":"` + uuid.NewString() + `","method_code":"x"}`),
	}
	require.Error(t, w.handle(context.Background(), env2, amqp.Delivery{}))
}

func mustDec(t *testing.T, raw string) *numeric.Dec {
	t.Helper()
	v := numeric.MustParse(raw)
	return &v
}
