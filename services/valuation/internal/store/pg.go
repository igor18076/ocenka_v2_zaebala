package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"ocenka/libs/go/outbox"
	"ocenka/libs/go/pgdb"
	"ocenka/services/valuation/internal/methodology"
	"ocenka/services/valuation/internal/numeric"
)

// PG — реализация Store на PostgreSQL.
type PG struct {
	pool *pgxpool.Pool
}

// NewPG создаёт хранилище на пуле соединений.
func NewPG(pool *pgxpool.Pool) *PG { return &PG{pool: pool} }

// Ping проверяет доступность БД.
func (s *PG) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Close закрывает пул.
func (s *PG) Close() { s.pool.Close() }

const methodsSQL = `
SELECT m.code, m.name, m.domain, m.approach, m.status,
       v.id, v.version, v.spec, v.source_note, v.checksum, v.effective_from
FROM methods m
JOIN method_versions v ON v.method_code = m.code
ORDER BY m.code, v.version DESC`

// Methods возвращает каталог методик с версиями.
func (s *PG) Methods(ctx context.Context) ([]MethodRecord, error) {
	rows, err := s.pool.Query(ctx, methodsSQL)
	if err != nil {
		return nil, fmt.Errorf("query methods: %w", err)
	}
	defer rows.Close()
	return scanMethods(rows)
}

// Method возвращает одну методику с версиями.
func (s *PG) Method(ctx context.Context, code string) (MethodRecord, error) {
	rows, err := s.pool.Query(ctx, `
SELECT m.code, m.name, m.domain, m.approach, m.status,
       v.id, v.version, v.spec, v.source_note, v.checksum, v.effective_from
FROM methods m
JOIN method_versions v ON v.method_code = m.code
WHERE m.code = $1
ORDER BY v.version DESC`, code)
	if err != nil {
		return MethodRecord{}, fmt.Errorf("query method %s: %w", code, err)
	}
	defer rows.Close()
	items, err := scanMethods(rows)
	if err != nil {
		return MethodRecord{}, err
	}
	if len(items) == 0 {
		return MethodRecord{}, ErrMethodNotFound
	}
	return items[0], nil
}

func scanMethods(rows pgx.Rows) ([]MethodRecord, error) {
	var out []MethodRecord
	index := map[string]int{}
	for rows.Next() {
		var (
			code, name, domain, approach, status string
			version                              MethodVersionRecord
			spec                                 []byte
		)
		if err := rows.Scan(&code, &name, &domain, &approach, &status,
			&version.ID, &version.Version, &spec, &version.SourceNote, &version.Checksum, &version.EffectiveFrom); err != nil {
			return nil, fmt.Errorf("scan method: %w", err)
		}
		version.MethodCode = code
		version.Spec = json.RawMessage(spec)
		i, ok := index[code]
		if !ok {
			out = append(out, MethodRecord{Code: code, Name: name, Domain: domain, Approach: approach, Status: status})
			i = len(out) - 1
			index[code] = i
		}
		out[i].Versions = append(out[i].Versions, version)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// MethodVersion возвращает конкретную версию методики.
func (s *PG) MethodVersion(ctx context.Context, code string, version int) (MethodVersionRecord, error) {
	var (
		rec  MethodVersionRecord
		spec []byte
	)
	err := s.pool.QueryRow(ctx, `
SELECT id, method_code, version, spec, source_note, checksum, effective_from
FROM method_versions WHERE method_code = $1 AND version = $2`, code, version).
		Scan(&rec.ID, &rec.MethodCode, &rec.Version, &spec, &rec.SourceNote, &rec.Checksum, &rec.EffectiveFrom)
	if errors.Is(err, pgx.ErrNoRows) {
		return MethodVersionRecord{}, ErrMethodNotFound
	}
	if err != nil {
		return MethodVersionRecord{}, fmt.Errorf("query method version: %w", err)
	}
	rec.Spec = json.RawMessage(spec)
	return rec, nil
}

const calculationSelect = `
SELECT c.id, c.tenant_id, c.project_id, c.input_snapshot_id, c.method_code, c.method_version,
       c.input_hash, c.status, c.result, c.warnings, c.error_code, c.duration_ms, c.created_at,
       s.payload
FROM calculations c
JOIN input_snapshots s ON s.id = c.input_snapshot_id`

// Save выполняет атомарную запись снимка, расчёта, шагов и события outbox.
func (s *PG) Save(ctx context.Context, req SaveRequest) (CalculationRecord, bool, error) {
	if req.Status != StatusComputed && req.Status != StatusFailed {
		return CalculationRecord{}, false, fmt.Errorf("save: invalid status %q", req.Status)
	}

	var (
		rec     CalculationRecord
		created bool
	)
	err := pgdb.Tenant(ctx, s.pool, req.TenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		if req.Inbox != nil {
			if req.Inbox.MessageID == "" || req.Inbox.Consumer == "" {
				return fmt.Errorf("save: incomplete inbox reference")
			}
			seen, err := outbox.Seen(ctx, tx, "inbox", req.Inbox.MessageID, req.Inbox.Consumer)
			if err != nil {
				return err
			}
			if seen {
				return ErrDuplicate
			}
		}

		snapshotID, err := ensureSnapshot(ctx, tx, req)
		if err != nil {
			return err
		}

		var resultPtr *methodology.Result
		if req.Outcome != nil {
			resultPtr = &req.Outcome.Result
		}
		resultJSON, err := ResultJSON(resultPtr)
		if err != nil {
			return err
		}
		var warnings []string
		if req.Outcome != nil {
			warnings = req.Outcome.Result.Warnings
		}
		warningsJSON, err := WarningsJSON(warnings)
		if err != nil {
			return err
		}
		var errorCode any
		if req.ErrorCode != "" {
			errorCode = req.ErrorCode
		}

		newID := req.CalculationID
		if newID == uuid.Nil {
			newID = uuid.New()
		}
		var insertedID uuid.UUID
		err = tx.QueryRow(ctx, `
INSERT INTO calculations (id, tenant_id, project_id, input_snapshot_id, method_code, method_version,
                          input_hash, status, result, warnings, error_code, duration_ms)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10::jsonb, $11, $12)
ON CONFLICT (tenant_id, method_code, method_version, input_hash) DO NOTHING
RETURNING id`,
			newID, req.TenantID, req.ProjectID, snapshotID, req.MethodCode, req.MethodVersion,
			req.InputHash, req.Status, nullableJSON(resultJSON), string(warningsJSON), errorCode, req.DurationMS).
			Scan(&insertedID)

		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// Идемпотентный повтор: возвращаем уже сохранённый расчёт.
			existed, ferr := loadCalculationByHash(ctx, tx, req.TenantID, req.MethodCode, req.MethodVersion, req.InputHash)
			if ferr != nil {
				return ferr
			}
			rec = existed
			created = false
			return nil
		case err != nil:
			return fmt.Errorf("insert calculation: %w", err)
		}

		if req.Outcome != nil {
			if err := insertSteps(ctx, tx, req.TenantID, insertedID, req.Outcome.Steps); err != nil {
				return err
			}
		}
		for _, e := range req.Outbox {
			if err := outbox.Insert(ctx, tx, "outbox", e.Envelope, e.Exchange, e.RoutingKey); err != nil {
				return err
			}
		}
		loaded, err := loadCalculationByID(ctx, tx, insertedID)
		if err != nil {
			return err
		}
		rec = loaded
		created = true
		return nil
	})
	if err != nil {
		return CalculationRecord{}, false, err
	}
	return rec, created, nil
}

func ensureSnapshot(ctx context.Context, tx pgx.Tx, req SaveRequest) (uuid.UUID, error) {
	payload, err := methodology.CanonicalJSON(req.Input)
	if err != nil {
		return uuid.Nil, fmt.Errorf("marshal input snapshot: %w", err)
	}
	var id uuid.UUID
	err = tx.QueryRow(ctx, `
INSERT INTO input_snapshots (id, tenant_id, project_id, input_hash, payload)
VALUES ($1, $2, $3, $4, $5::jsonb)
ON CONFLICT (tenant_id, input_hash) DO NOTHING
RETURNING id`, uuid.New(), req.TenantID, req.ProjectID, req.InputHash, string(payload)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `
SELECT id FROM input_snapshots WHERE tenant_id = $1 AND input_hash = $2`,
			req.TenantID, req.InputHash).Scan(&id)
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("ensure input snapshot: %w", err)
	}
	return id, nil
}

func nullableJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

func insertSteps(ctx context.Context, tx pgx.Tx, tenantID, calculationID uuid.UUID, steps []methodology.Step) error {
	for _, st := range steps {
		inputs := st.Inputs
		if inputs == nil {
			inputs = map[string]string{}
		}
		rawInputs, err := json.Marshal(inputs)
		if err != nil {
			return fmt.Errorf("marshal step inputs: %w", err)
		}
		var output any
		if st.Output != nil {
			output = st.Output.String()
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO calculation_steps (tenant_id, calculation_id, step_no, code, label, formula, inputs, output, unit, note)
VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::numeric, $9, $10)`,
			tenantID, calculationID, st.StepNo, st.Code, st.Label, st.Formula, string(rawInputs), output, st.Unit, st.Note); err != nil {
			return fmt.Errorf("insert calculation step %d: %w", st.StepNo, err)
		}
	}
	return nil
}

// Calculation возвращает расчёт по идентификатору в контексте тенанта.
func (s *PG) Calculation(ctx context.Context, tenantID, id uuid.UUID) (CalculationRecord, error) {
	var rec CalculationRecord
	err := pgdb.Tenant(ctx, s.pool, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		loaded, err := loadCalculationByID(ctx, tx, id)
		if err != nil {
			return err
		}
		rec = loaded
		return nil
	})
	if err != nil {
		return CalculationRecord{}, err
	}
	return rec, nil
}

// Find ищет расчёт по ключу идемпотентности.
func (s *PG) Find(ctx context.Context, tenantID uuid.UUID, methodCode string, version int, inputHash string) (CalculationRecord, error) {
	var rec CalculationRecord
	err := pgdb.Tenant(ctx, s.pool, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		found, err := loadCalculationByHash(ctx, tx, tenantID, methodCode, version, inputHash)
		if err != nil {
			return err
		}
		rec = found
		return nil
	})
	if err != nil {
		return CalculationRecord{}, err
	}
	return rec, nil
}

// EnqueueEvent пишет событие в outbox отдельной транзакцией.
func (s *PG) EnqueueEvent(ctx context.Context, tenantID uuid.UUID, e Event) error {
	return pgdb.Tenant(ctx, s.pool, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		return outbox.Insert(ctx, tx, "outbox", e.Envelope, e.Exchange, e.RoutingKey)
	})
}

func loadCalculationByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (CalculationRecord, error) {
	return scanCalculation(ctx, tx, tx.QueryRow(ctx, calculationSelect+` WHERE c.id = $1`, id))
}

func loadCalculationByHash(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, methodCode string, version int, inputHash string) (CalculationRecord, error) {
	row := tx.QueryRow(ctx, calculationSelect+`
WHERE c.tenant_id = $1 AND c.method_code = $2 AND c.method_version = $3 AND c.input_hash = $4`,
		tenantID, methodCode, version, inputHash)
	return scanCalculation(ctx, tx, row)
}

func scanCalculation(ctx context.Context, tx pgx.Tx, row pgx.Row) (CalculationRecord, error) {
	var (
		rec         CalculationRecord
		projectID   pgtype.UUID
		resultRaw   []byte
		warningsRaw []byte
		payloadRaw  []byte
		errorCode   sql.NullString
		createdAt   time.Time
	)
	err := row.Scan(&rec.ID, &rec.TenantID, &projectID, &rec.SnapshotID, &rec.MethodCode, &rec.MethodVersion,
		&rec.InputHash, &rec.Status, &resultRaw, &warningsRaw, &errorCode, &rec.DurationMS, &createdAt, &payloadRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return CalculationRecord{}, ErrNotFound
	}
	if err != nil {
		return CalculationRecord{}, fmt.Errorf("scan calculation: %w", err)
	}
	rec.CreatedAt = createdAt.UTC()
	if len(payloadRaw) > 0 {
		var in methodology.Input
		if err := json.Unmarshal(payloadRaw, &in); err != nil {
			return CalculationRecord{}, fmt.Errorf("unmarshal input snapshot: %w", err)
		}
		rec.Input = &in
	}
	if projectID.Valid {
		u, err := uuid.FromBytes(projectID.Bytes[:])
		if err != nil {
			return CalculationRecord{}, fmt.Errorf("scan project id: %w", err)
		}
		rec.ProjectID = &u
	}
	if len(resultRaw) > 0 {
		var res methodology.Result
		if err := json.Unmarshal(resultRaw, &res); err != nil {
			return CalculationRecord{}, fmt.Errorf("unmarshal result: %w", err)
		}
		rec.Result = &res
		rec.Warnings = res.Warnings
	}
	if rec.Warnings == nil && len(warningsRaw) > 0 {
		if err := json.Unmarshal(warningsRaw, &rec.Warnings); err != nil {
			return CalculationRecord{}, fmt.Errorf("unmarshal warnings: %w", err)
		}
	}
	if rec.Warnings == nil {
		rec.Warnings = []string{}
	}
	if errorCode.Valid {
		code := errorCode.String
		rec.ErrorCode = &code
	}
	steps, err := loadSteps(ctx, tx, rec.ID)
	if err != nil {
		return CalculationRecord{}, err
	}
	rec.Steps = steps
	return rec, nil
}

func loadSteps(ctx context.Context, tx pgx.Tx, calculationID uuid.UUID) ([]StepRecord, error) {
	rows, err := tx.Query(ctx, `
SELECT step_no, code, label, formula, inputs, output::text, unit, note
FROM calculation_steps WHERE calculation_id = $1 ORDER BY step_no`, calculationID)
	if err != nil {
		return nil, fmt.Errorf("query steps: %w", err)
	}
	defer rows.Close()
	var out []StepRecord
	for rows.Next() {
		var (
			st        StepRecord
			inputsRaw []byte
			outputRaw sql.NullString
		)
		if err := rows.Scan(&st.StepNo, &st.Code, &st.Label, &st.Formula, &inputsRaw, &outputRaw, &st.Unit, &st.Note); err != nil {
			return nil, fmt.Errorf("scan step: %w", err)
		}
		if len(inputsRaw) > 0 {
			if err := json.Unmarshal(inputsRaw, &st.Inputs); err != nil {
				return nil, fmt.Errorf("unmarshal step inputs: %w", err)
			}
		}
		if st.Inputs == nil {
			st.Inputs = map[string]string{}
		}
		if outputRaw.Valid {
			v, err := numeric.Parse(outputRaw.String)
			if err != nil {
				return nil, fmt.Errorf("parse step output: %w", err)
			}
			st.Output = &v
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []StepRecord{}
	}
	return out, nil
}
