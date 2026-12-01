package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"ocenka/services/valuation/internal/methodology"
	"ocenka/services/valuation/internal/numeric"
)

// Memory — in-memory реализация Store для unit-тестов API и вычислителя.
// Не используется в production (main собирает pg-хранилище).
type Memory struct {
	mu        sync.Mutex
	methods   map[string]MethodRecord
	snapshots map[string]uuid.UUID
	byKey     map[string]CalculationRecord
	byID      map[uuid.UUID]CalculationRecord
	inbox     map[string]struct{}
	// Events — записанные события outbox (для проверок в тестах).
	Events []Event
}

// NewMemory собирает in-memory хранилище из каталога методик.
func NewMemory(cat *methodology.Catalog) *Memory {
	m := &Memory{
		methods:   map[string]MethodRecord{},
		snapshots: map[string]uuid.UUID{},
		byKey:     map[string]CalculationRecord{},
		byID:      map[uuid.UUID]CalculationRecord{},
		inbox:     map[string]struct{}{},
	}
	for _, def := range cat.Definitions() {
		spec, _ := json.Marshal(def.Spec)
		m.methods[def.Code] = MethodRecord{
			Code: def.Code, Name: def.Name, Domain: def.Domain,
			Approach: def.Approach, Status: def.Status,
			Versions: []MethodVersionRecord{{
				ID: uuid.New(), MethodCode: def.Code, Version: def.Version,
				Spec: spec, SourceNote: def.SourceNote, Checksum: def.Checksum,
				EffectiveFrom: time.Now().UTC(),
			}},
		}
	}
	return m
}

// Ping всегда успешен.
func (m *Memory) Ping(context.Context) error { return nil }

// Close ничего не делает.
func (m *Memory) Close() {}

// Methods возвращает каталог.
func (m *Memory) Methods(context.Context) ([]MethodRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	codes := make([]string, 0, len(m.methods))
	for code := range m.methods {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	out := make([]MethodRecord, 0, len(codes))
	for _, code := range codes {
		out = append(out, m.methods[code])
	}
	return out, nil
}

// Method возвращает методику по коду.
func (m *Memory) Method(_ context.Context, code string) (MethodRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.methods[code]
	if !ok {
		return MethodRecord{}, ErrMethodNotFound
	}
	return rec, nil
}

// MethodVersion возвращает версию методики.
func (m *Memory) MethodVersion(_ context.Context, code string, version int) (MethodVersionRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.methods[code]
	if !ok {
		return MethodVersionRecord{}, ErrMethodNotFound
	}
	for _, v := range rec.Versions {
		if v.Version == version {
			return v, nil
		}
	}
	return MethodVersionRecord{}, ErrMethodNotFound
}

func memKey(tenantID uuid.UUID, methodCode string, version int, hash string) string {
	return fmt.Sprintf("%s|%s|%d|%s", tenantID, methodCode, version, hash)
}

// Save идемпотентно сохраняет расчёт.
func (m *Memory) Save(_ context.Context, req SaveRequest) (CalculationRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if req.Status != StatusComputed && req.Status != StatusFailed {
		return CalculationRecord{}, false, fmt.Errorf("save: invalid status %q", req.Status)
	}
	if req.Inbox != nil {
		if req.Inbox.MessageID == "" || req.Inbox.Consumer == "" {
			return CalculationRecord{}, false, fmt.Errorf("save: incomplete inbox reference")
		}
		inboxKey := req.Inbox.Consumer + "|" + req.Inbox.MessageID
		if _, ok := m.inbox[inboxKey]; ok {
			return CalculationRecord{}, false, ErrDuplicate
		}
		m.inbox[inboxKey] = struct{}{}
	}
	key := memKey(req.TenantID, req.MethodCode, req.MethodVersion, req.InputHash)
	if existing, ok := m.byKey[key]; ok {
		return existing, false, nil
	}

	snapKey := fmt.Sprintf("%s|%s", req.TenantID, req.InputHash)
	snapID, ok := m.snapshots[snapKey]
	if !ok {
		snapID = uuid.New()
		m.snapshots[snapKey] = snapID
	}

	newID := req.CalculationID
	if newID == uuid.Nil {
		newID = uuid.New()
	}
	rec := CalculationRecord{
		ID:            newID,
		TenantID:      req.TenantID,
		ProjectID:     req.ProjectID,
		SnapshotID:    snapID,
		MethodCode:    req.MethodCode,
		MethodVersion: req.MethodVersion,
		InputHash:     req.InputHash,
		Status:        req.Status,
		DurationMS:    req.DurationMS,
		CreatedAt:     time.Now().UTC(),
		Warnings:      []string{},
	}
	if req.Outcome != nil {
		res := req.Outcome.Result
		rec.Result = &res
		rec.Warnings = res.Warnings
		if rec.Warnings == nil {
			rec.Warnings = []string{}
		}
		for _, st := range req.Outcome.Steps {
			var out *numeric.Dec
			if st.Output != nil {
				v := *st.Output
				out = &v
			}
			rec.Steps = append(rec.Steps, StepRecord{
				StepNo: st.StepNo, Code: st.Code, Label: st.Label, Formula: st.Formula,
				Inputs: st.Inputs, Output: out, Unit: st.Unit, Note: st.Note,
			})
		}
	}
	if req.ErrorCode != "" {
		code := req.ErrorCode
		rec.ErrorCode = &code
	}
	in := req.Input
	rec.Input = &in
	m.byKey[key] = rec
	m.byID[rec.ID] = rec
	m.Events = append(m.Events, req.Outbox...)
	return rec, true, nil
}

// EnqueueEvent записывает событие (для идемпотентного повтора).
func (m *Memory) EnqueueEvent(_ context.Context, _ uuid.UUID, e Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Events = append(m.Events, e)
	return nil
}

// Calculation возвращает расчёт по id с проверкой тенанта.
func (m *Memory) Calculation(_ context.Context, tenantID, id uuid.UUID) (CalculationRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.byID[id]
	if !ok || rec.TenantID != tenantID {
		return CalculationRecord{}, ErrNotFound
	}
	return rec, nil
}

// Find ищет расчёт по ключу идемпотентности.
func (m *Memory) Find(_ context.Context, tenantID uuid.UUID, methodCode string, version int, hash string) (CalculationRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.byKey[memKey(tenantID, methodCode, version, hash)]
	if !ok {
		return CalculationRecord{}, ErrNotFound
	}
	return rec, nil
}
