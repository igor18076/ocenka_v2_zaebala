// Package store — хранение каталога методик, снимков входа и расчётов в
// PostgreSQL (БД ocenka_valuation). Тенант-таблицы защищены RLS; контекст
// тенанта выставляется через pgdb.Tenant внутри транзакции.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"ocenka/libs/go/evt"
	"ocenka/services/valuation/internal/methodology"
	"ocenka/services/valuation/internal/numeric"
)

// Статусы расчёта.
const (
	StatusComputed = "computed"
	StatusFailed   = "failed"
)

// Ошибки хранилища.
var (
	// ErrNotFound — расчёт/снимок не найден.
	ErrNotFound = errors.New("store: not found")
	// ErrMethodNotFound — методика/версия не найдена в каталоге БД.
	ErrMethodNotFound = errors.New("store: method not found")
	// ErrDuplicate — сообщение уже обработано (inbox), расчёт не создавался.
	ErrDuplicate = errors.New("store: duplicate message")
)

// MethodRecord — методика каталога вместе с версиями.
type MethodRecord struct {
	Code     string
	Name     string
	Domain   string
	Approach string
	Status   string
	Versions []MethodVersionRecord
}

// MethodVersionRecord — версия методики.
type MethodVersionRecord struct {
	ID            uuid.UUID
	MethodCode    string
	Version       int
	Spec          json.RawMessage
	SourceNote    string
	Checksum      string
	EffectiveFrom time.Time
}

// StepRecord — сохранённый шаг расчёта.
type StepRecord struct {
	StepNo  int
	Code    string
	Label   string
	Formula string
	Inputs  map[string]string
	Output  *numeric.Dec
	Unit    string
	Note    string
}

// CalculationRecord — сохранённый расчёт.
type CalculationRecord struct {
	ID            uuid.UUID
	TenantID      uuid.UUID
	ProjectID     *uuid.UUID
	SnapshotID    uuid.UUID
	MethodCode    string
	MethodVersion int
	InputHash     string
	Status        string
	Result        *methodology.Result
	Input         *methodology.Input
	Warnings      []string
	ErrorCode     *string
	DurationMS    int
	CreatedAt     time.Time
	Steps         []StepRecord
}

// Value возвращает итоговую стоимость (nil для неуспешного расчёта).
func (c CalculationRecord) Value() *numeric.Dec {
	if c.Result == nil {
		return nil
	}
	v := c.Result.Value
	return &v
}

// Event — событие для Transactional Outbox.
type Event struct {
	Exchange   string
	RoutingKey string
	Envelope   evt.Envelope
}

// InboxRef — дедупликация входящего сообщения в той же транзакции, что и запись
// расчёта. Пустая ссылка означает «без дедупликации» (синхронный HTTP).
type InboxRef struct {
	MessageID string
	Consumer  string
}

// SaveRequest — атомарная запись снимка, расчёта, шагов и (опционально) события.
type SaveRequest struct {
	TenantID uuid.UUID
	// CalculationID — заранее известный id расчёта (нужен, чтобы событие в той же
	// транзакции ссылалось на calculation_id). Пусто — генерируется хранилищем.
	CalculationID uuid.UUID
	ProjectID     *uuid.UUID
	MethodCode    string
	MethodVersion int
	InputHash     string
	Input         methodology.Input
	Status        string
	Outcome       *methodology.Outcome
	ErrorCode     string
	DurationMS    int
	// Outbox — события, записываемые в одной транзакции с расчётом.
	Outbox []Event
	Inbox  *InboxRef
}

// Store — хранилище сервиса valuation.
type Store interface {
	Ping(ctx context.Context) error
	Methods(ctx context.Context) ([]MethodRecord, error)
	Method(ctx context.Context, code string) (MethodRecord, error)
	MethodVersion(ctx context.Context, code string, version int) (MethodVersionRecord, error)
	// Save идемпотентен по (tenant, method_code, method_version, input_hash):
	// повторный вызов возвращает существующий расчёт и created=false.
	Save(ctx context.Context, req SaveRequest) (CalculationRecord, bool, error)
	Calculation(ctx context.Context, tenantID, id uuid.UUID) (CalculationRecord, error)
	Find(ctx context.Context, tenantID uuid.UUID, methodCode string, version int, inputHash string) (CalculationRecord, error)
	// EnqueueEvent пишет событие в outbox отдельной транзакцией. Нужен, когда
	// расчёт уже существует (идемпотентный повтор), а результат нужно отправить.
	EnqueueEvent(ctx context.Context, tenantID uuid.UUID, e Event) error
	Close()
}

// ResultJSON сериализует результат расчёта для хранения в jsonb.
func ResultJSON(res *methodology.Result) (json.RawMessage, error) {
	if res == nil {
		return nil, nil
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return nil, fmt.Errorf("marshal calculation result: %w", err)
	}
	return raw, nil
}

// WarningsJSON сериализует предупреждения.
func WarningsJSON(ws []string) (json.RawMessage, error) {
	if ws == nil {
		ws = []string{}
	}
	raw, err := json.Marshal(ws)
	if err != nil {
		return nil, fmt.Errorf("marshal warnings: %w", err)
	}
	return raw, nil
}
