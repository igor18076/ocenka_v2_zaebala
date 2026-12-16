package ads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store — доступ к PostgreSQL-таблицам ADS-импорта.
type Store struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

// NewStore создаёт хранилище ADS.
func NewStore(pool *pgxpool.Pool, log *slog.Logger) *Store {
	return &Store{pool: pool, log: log}
}

// Pool возвращает пул (для лимитера/клиента).
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Job — задание импорта.
type Job struct {
	ID              uuid.UUID
	Kind            string
	Status          string
	Params          json.RawMessage
	DateFrom        time.Time
	DateTo          time.Time
	Categories      []int
	Sources         []int
	Region          string
	IntervalsTotal  int
	IntervalsDone   int
	IntervalsFailed int
	RowsLoaded      int64
	RowsNew         int64
	RowsUpdated     int64
	RowsSkipped     int64
	Error           string
	CreatedAt       time.Time
	StartedAt       *time.Time
	FinishedAt      *time.Time
	UpdatedAt       time.Time
}

// Interval — интервал загрузки.
type Interval struct {
	ID           int64
	JobID        *uuid.UUID
	Kind         string
	CategoryID   *int
	SourceID     *int
	Region       string
	DateFrom     time.Time
	DateTo       time.Time
	Status       string
	Attempts     int
	RowsReceived int64
	RowsNew      int64
	RowsUpdated  int64
	RowsSkipped  int64
	LastError    string
	NotBefore    time.Time
	LeaseUntil   *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// ---------------------------------------------------------------- state

// GetState читает значение из ads_state.
func (s *Store) GetState(ctx context.Context, key string) (string, error) {
	var value string
	err := s.pool.QueryRow(ctx, `SELECT value FROM ads_state WHERE key = $1`, key).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("ads state %s: %w", key, err)
	}
	return value, nil
}

// SetState записывает значение в ads_state.
func (s *Store) SetState(ctx context.Context, key, value string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ads_state (key, value, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, key, value)
	if err != nil {
		return fmt.Errorf("ads state set %s: %w", key, err)
	}
	return nil
}

// Paused возвращает флаг паузы и причину.
func (s *Store) Paused(ctx context.Context) (bool, string, error) {
	paused, err := s.GetState(ctx, "paused")
	if err != nil {
		return false, "", err
	}
	reason, err := s.GetState(ctx, "pause_reason")
	if err != nil {
		return false, "", err
	}
	return strings.EqualFold(paused, "true"), reason, nil
}

// SetPaused включает/выключает импорт. При снятии паузы причина очищается.
func (s *Store) SetPaused(ctx context.Context, paused bool, reason string) error {
	if !paused {
		reason = ""
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("ads pause tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	val := "false"
	if paused {
		val = "true"
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ads_state (key, value, updated_at) VALUES ('paused', $1, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, val); err != nil {
		return fmt.Errorf("ads set paused: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ads_state (key, value, updated_at) VALUES ('pause_reason', $1, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, reason); err != nil {
		return fmt.Errorf("ads set pause reason: %w", err)
	}
	return tx.Commit(ctx)
}

// Heartbeat отмечает живость воркера.
func (s *Store) Heartbeat(ctx context.Context) error {
	return s.SetState(ctx, "worker_heartbeat", time.Now().UTC().Format(time.RFC3339))
}

// LastHeartbeat возвращает время последнего heartbeat.
func (s *Store) LastHeartbeat(ctx context.Context) (time.Time, error) {
	raw, err := s.GetState(ctx, "worker_heartbeat")
	if err != nil || raw == "" {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, raw)
}

// LogRequest пишет обезличенный журнал запроса.
func (s *Store) LogRequest(ctx context.Context, m RequestMeta) {
	params, err := json.Marshal(m.Params)
	if err != nil {
		params = []byte("{}")
	}
	errText := m.Error
	if len(errText) > 1000 {
		errText = errText[:1000]
	}
	started := m.StartedAt
	if started.IsZero() {
		started = time.Now()
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO ads_api_requests
			(requested_at, method, params, http_status, api_code, duration_ms, rows, outcome, error)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		started.UTC(), m.Method, params, m.HTTPStatus, m.APICode, int(m.Duration/time.Millisecond), m.Rows, m.Outcome, errText); err != nil {
		s.log.Warn("ads request log insert failed", "error", err)
	}
}

// ---------------------------------------------------------------- cursor

// GetCursor возвращает курсор (ok=false, если его нет).
func (s *Store) GetCursor(ctx context.Context, key string) (time.Time, bool, error) {
	var t time.Time
	err := s.pool.QueryRow(ctx, `SELECT cursor_at FROM ads_cursors WHERE key = $1`, key).Scan(&t)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("ads cursor %s: %w", key, err)
	}
	return t, true, nil
}

// SetCursor фиксирует позицию последней успешной загрузки.
func (s *Store) SetCursor(ctx context.Context, key string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ads_cursors (key, cursor_at, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (key) DO UPDATE SET cursor_at = GREATEST(ads_cursors.cursor_at, EXCLUDED.cursor_at), updated_at = now()`,
		key, at)
	if err != nil {
		return fmt.Errorf("ads cursor set %s: %w", key, err)
	}
	return nil
}

// ---------------------------------------------------------------- jobs

func scanJob(row pgx.Row) (*Job, error) {
	var j Job
	var cats, srcs []int32
	var params []byte
	err := row.Scan(&j.ID, &j.Kind, &j.Status, &params, &j.DateFrom, &j.DateTo, &cats, &srcs,
		&j.Region, &j.IntervalsTotal, &j.IntervalsDone, &j.IntervalsFailed,
		&j.RowsLoaded, &j.RowsNew, &j.RowsUpdated, &j.RowsSkipped, &j.Error,
		&j.CreatedAt, &j.StartedAt, &j.FinishedAt, &j.UpdatedAt)
	if err != nil {
		return nil, err
	}
	j.Params = params
	j.Categories = int32sToInts(cats)
	j.Sources = int32sToInts(srcs)
	return &j, nil
}

const jobColumns = `id, kind, status, params, date_from, date_to, categories, sources, region,
	intervals_total, intervals_done, intervals_failed, rows_loaded, rows_new, rows_updated, rows_skipped,
	error, created_at, started_at, finished_at, updated_at`

func int32sToInts(in []int32) []int {
	out := make([]int, 0, len(in))
	for _, v := range in {
		out = append(out, int(v))
	}
	return out
}

// CreateJob создаёт задание и начальные интервалы.
func (s *Store) CreateJob(ctx context.Context, kind string, dateFrom, dateTo time.Time, categories, sources []int, region string, params map[string]any) (*Job, error) {
	if !dateTo.After(dateFrom) {
		return nil, fmt.Errorf("ads job: date_to must be after date_from")
	}
	if kind != "historical" && kind != "incremental" && kind != "checkfeed" {
		return nil, fmt.Errorf("ads job: unknown kind %q", kind)
	}
	paramJSON, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("ads job params: %w", err)
	}
	cats32 := intsToInt32(categories)
	srcs32 := intsToInt32(sources)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id uuid.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO ads_import_jobs (kind, status, params, date_from, date_to, categories, sources, region)
		VALUES ($1, 'queued', $2, $3, $4, $5, $6, $7) RETURNING id`,
		kind, paramJSON, dateFrom, dateTo, cats32, srcs32, region).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("ads job insert: %w", err)
	}

	type ivSpec struct {
		category, source *int
	}
	var specs []ivSpec
	switch kind {
	case "historical", "incremental":
		if len(categories) == 0 {
			return nil, fmt.Errorf("ads job: categories are required")
		}
		for i := range categories {
			c := categories[i]
			if len(sources) > 0 {
				for j := range sources {
					src := sources[j]
					specs = append(specs, ivSpec{category: &c, source: &src})
				}
			} else {
				specs = append(specs, ivSpec{category: &c})
			}
		}
	case "checkfeed":
		if len(sources) == 0 {
			return nil, fmt.Errorf("ads checkfeed job: sources are required")
		}
		for j := range sources {
			src := sources[j]
			specs = append(specs, ivSpec{source: &src})
		}
	}
	for _, sp := range specs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ads_import_intervals (job_id, kind, category_id, source_id, region, date_from, date_to)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT DO NOTHING`,
			id, kind, sp.category, sp.source, region, dateFrom, dateTo); err != nil {
			return nil, fmt.Errorf("ads interval insert: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetJob(ctx, id)
}

func intsToInt32(in []int) []int32 {
	out := make([]int32, 0, len(in))
	for _, v := range in {
		out = append(out, int32(v))
	}
	return out
}

// GetJob возвращает задание по id.
func (s *Store) GetJob(ctx context.Context, id uuid.UUID) (*Job, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+jobColumns+` FROM ads_import_jobs WHERE id = $1`, id)
	j, err := scanJob(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ads get job: %w", err)
	}
	return j, nil
}

// ActiveJob ищет активное задание вида kind (для checkfeed — с source_id).
func (s *Store) ActiveJob(ctx context.Context, kind string, sourceID int) (*Job, error) {
	var row pgx.Row
	if kind == "checkfeed" {
		row = s.pool.QueryRow(ctx, `SELECT `+jobColumns+`
			FROM ads_import_jobs
			WHERE kind = 'checkfeed' AND status IN ('queued', 'running')
			  AND (params->>'source_id')::int = $1
			ORDER BY created_at DESC LIMIT 1`, sourceID)
	} else {
		row = s.pool.QueryRow(ctx, `SELECT `+jobColumns+`
			FROM ads_import_jobs
			WHERE kind = $1 AND status IN ('queued', 'running')
			ORDER BY created_at DESC LIMIT 1`, kind)
	}
	j, err := scanJob(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ads active job: %w", err)
	}
	return j, nil
}

// LastJob возвращает последнее задание вида kind (для расчёта паузы планировщика).
func (s *Store) LastJob(ctx context.Context, kind string, sourceID int) (*Job, error) {
	var row pgx.Row
	if kind == "checkfeed" {
		row = s.pool.QueryRow(ctx, `SELECT `+jobColumns+`
			FROM ads_import_jobs WHERE kind = 'checkfeed' AND (params->>'source_id')::int = $1
			ORDER BY created_at DESC LIMIT 1`, sourceID)
	} else {
		row = s.pool.QueryRow(ctx, `SELECT `+jobColumns+`
			FROM ads_import_jobs WHERE kind = $1 ORDER BY created_at DESC LIMIT 1`, kind)
	}
	j, err := scanJob(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ads last job: %w", err)
	}
	return j, nil
}

// ListJobs возвращает последние задания.
func (s *Store) ListJobs(ctx context.Context, limit int) ([]Job, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `SELECT `+jobColumns+` FROM ads_import_jobs
		WHERE kind = 'historical' ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("ads list jobs: %w", err)
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, rows.Err()
}

// RefreshJob пересчитывает прогресс и статус задания по интервалам.
func (s *Store) RefreshJob(ctx context.Context, id uuid.UUID) (*Job, error) {
	var total, done, failed, pending, failedIncomplete int
	var rowsReceived, rowsNew, rowsUpdated, rowsSkipped int64
	err := s.pool.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE status <> 'split')::int,
			count(*) FILTER (WHERE status = 'done')::int,
			count(*) FILTER (WHERE status IN ('failed', 'incomplete'))::int,
			count(*) FILTER (WHERE status IN ('pending', 'running'))::int,
			count(*) FILTER (WHERE status IN ('failed', 'incomplete'))::int,
			COALESCE(sum(rows_received) FILTER (WHERE status <> 'split'), 0)::bigint,
			COALESCE(sum(rows_new) FILTER (WHERE status <> 'split'), 0)::bigint,
			COALESCE(sum(rows_updated) FILTER (WHERE status <> 'split'), 0)::bigint,
			COALESCE(sum(rows_skipped) FILTER (WHERE status <> 'split'), 0)::bigint
		FROM ads_import_intervals WHERE job_id = $1`, id).Scan(
		&total, &done, &failed, &pending, &failedIncomplete, &rowsReceived, &rowsNew, &rowsUpdated, &rowsSkipped)
	if err != nil {
		return nil, fmt.Errorf("ads job refresh counts: %w", err)
	}
	errText := ""
	if failed > 0 {
		_ = s.pool.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT last_error, '; '), '')
			FROM ads_import_intervals WHERE job_id = $1 AND status IN ('failed', 'incomplete') AND last_error <> ''`, id).Scan(&errText)
	}
	status := "running"
	switch {
	case pending > 0:
		status = "running"
	case failed > 0:
		status = "failed"
	default:
		status = "done"
	}
	if errText == "" && failed > 0 {
		errText = "часть интервалов не загружена"
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE ads_import_jobs
		SET intervals_total = $2, intervals_done = $3, intervals_failed = $4,
			rows_loaded = $5, rows_new = $6, rows_updated = $7, rows_skipped = $8,
			status = CASE WHEN status = 'cancelled' THEN status ELSE $9 END,
			error = CASE WHEN $4 > 0 THEN $10 ELSE error END,
			started_at = COALESCE(started_at, now()),
			finished_at = CASE WHEN $11 = 0 AND $9 IN ('done', 'failed') THEN COALESCE(finished_at, now()) ELSE finished_at END,
			updated_at = now()
		WHERE id = $1`,
		id, total, done, failed, rowsReceived, rowsNew, rowsUpdated, rowsSkipped, status, errText, pending)
	if err != nil {
		return nil, fmt.Errorf("ads job refresh update: %w", err)
	}
	return s.GetJob(ctx, id)
}

// ListJobsAll возвращает последние задания любого вида.
func (s *Store) ListJobsAll(ctx context.Context, limit int) ([]Job, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `SELECT `+jobColumns+` FROM ads_import_jobs
		ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("ads list jobs: %w", err)
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- intervals

// ClaimInterval атомарно берёт один готовый интервал в работу.
func (s *Store) ClaimInterval(ctx context.Context) (*Interval, error) {
	var iv Interval
	var jobID *uuid.UUID
	var cat, src *int
	err := s.pool.QueryRow(ctx, `
		UPDATE ads_import_intervals i
		SET status = 'running', attempts = attempts + 1, updated_at = now(),
			lease_until = now() + interval '15 minutes'
		WHERE i.id = (
			SELECT id FROM ads_import_intervals
			WHERE status IN ('pending', 'running')
			  AND not_before <= now()
			  AND (status = 'pending' OR lease_until IS NULL OR lease_until < now())
			ORDER BY CASE kind WHEN 'incremental' THEN 0 WHEN 'checkfeed' THEN 1 ELSE 2 END, not_before, id
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		RETURNING id, job_id, kind, category_id, source_id, region, date_from, date_to, status,
			attempts, rows_received, rows_new, rows_updated, rows_skipped, last_error,
			not_before, lease_until, created_at, updated_at`).Scan(
		&iv.ID, &jobID, &iv.Kind, &cat, &src, &iv.Region, &iv.DateFrom, &iv.DateTo, &iv.Status,
		&iv.Attempts, &iv.RowsReceived, &iv.RowsNew, &iv.RowsUpdated, &iv.RowsSkipped, &iv.LastError,
		&iv.NotBefore, &iv.LeaseUntil, &iv.CreatedAt, &iv.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ads claim interval: %w", err)
	}
	iv.JobID = jobID
	iv.CategoryID = cat
	iv.SourceID = src
	return &iv, nil
}

// insertIntervalTx вставляет интервал; при конфликте активного интервала
// возвращает 0 (идемпотентно).
func insertIntervalTx(ctx context.Context, tx pgx.Tx, jobID *uuid.UUID, kind string, category, source *int,
	region string, from, to time.Time, status string, rowsReceived, rowsNew, rowsUpdated, rowsSkipped int64) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO ads_import_intervals
			(job_id, kind, category_id, source_id, region, date_from, date_to, status,
			 rows_received, rows_new, rows_updated, rows_skipped)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT DO NOTHING
		RETURNING id`,
		jobID, kind, category, source, region, from, to, status,
		rowsReceived, rowsNew, rowsUpdated, rowsSkipped).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	return id, nil
}

// MarkDone фиксирует успешное завершение интервала.
func (s *Store) MarkDone(ctx context.Context, id int64, rowsReceived, rowsNew, rowsUpdated, rowsSkipped int64) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE ads_import_intervals
		SET status = 'done', rows_received = $2, rows_new = $3, rows_updated = $4, rows_skipped = $5,
			last_error = '', lease_until = NULL, updated_at = now()
		WHERE id = $1`, id, rowsReceived, rowsNew, rowsUpdated, rowsSkipped)
	if err != nil {
		return fmt.Errorf("ads interval done: %w", err)
	}
	return nil
}

// MarkRetry возвращает интервал в очередь с задержкой.
func (s *Store) MarkRetry(ctx context.Context, id int64, attempts int, errText string, notBefore time.Time) error {
	if len(errText) > 1000 {
		errText = errText[:1000]
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE ads_import_intervals
		SET status = 'pending', attempts = $2, last_error = $3, not_before = $4,
			lease_until = NULL, updated_at = now()
		WHERE id = $1`, id, attempts, errText, notBefore)
	if err != nil {
		return fmt.Errorf("ads interval retry: %w", err)
	}
	return nil
}

// MarkFailed переводит интервал в failed.
func (s *Store) MarkFailed(ctx context.Context, id int64, attempts int, errText string) error {
	if len(errText) > 1000 {
		errText = errText[:1000]
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE ads_import_intervals
		SET status = 'failed', attempts = $2, last_error = $3, lease_until = NULL, updated_at = now()
		WHERE id = $1`, id, attempts, errText)
	if err != nil {
		return fmt.Errorf("ads interval failed: %w", err)
	}
	return nil
}

// MarkIncomplete переводит интервал в incomplete: полноту обеспечить нельзя,
// интервал не считается выполненным.
func (s *Store) MarkIncomplete(ctx context.Context, id int64, attempts int, errText string) error {
	if len(errText) > 1000 {
		errText = errText[:1000]
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE ads_import_intervals
		SET status = 'incomplete', attempts = $2, last_error = $3, lease_until = NULL, updated_at = now()
		WHERE id = $1`, id, attempts, errText)
	if err != nil {
		return fmt.Errorf("ads interval incomplete: %w", err)
	}
	return nil
}

// SplitIntervalTime разбивает интервал по времени (алгоритм поставщика):
// [A,B) → обработано [C,B) (done), ожидает [A,C) и граница [C,C+1s).
// Атомарно: родитель помечается split, дочерние интервалы создаются в той же
// транзакции. rows* относятся к успешно обработанным строкам этого запроса.
func (s *Store) SplitIntervalTime(ctx context.Context, iv *Interval, earliest time.Time, rowsReceived, rowsNew, rowsUpdated, rowsSkipped int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		UPDATE ads_import_intervals
		SET status = 'split', rows_received = 0, rows_new = 0, rows_updated = 0, rows_skipped = 0,
			last_error = '', lease_until = NULL, updated_at = now()
		WHERE id = $1`, iv.ID); err != nil {
		return fmt.Errorf("ads split parent: %w", err)
	}
	jobID := iv.JobID
	// Обработанная часть [C,B) — done.
	if _, err := insertIntervalTx(ctx, tx, jobID, iv.Kind, iv.CategoryID, iv.SourceID, iv.Region,
		earliest, iv.DateTo, "done", rowsReceived, rowsNew, rowsUpdated, rowsSkipped); err != nil {
		return fmt.Errorf("ads split done child: %w", err)
	}
	// Оставшаяся старая часть [A,C) — pending.
	if earliest.After(iv.DateFrom) {
		if _, err := insertIntervalTx(ctx, tx, jobID, iv.Kind, iv.CategoryID, iv.SourceID, iv.Region,
			iv.DateFrom, earliest, "pending", 0, 0, 0, 0); err != nil {
			return fmt.Errorf("ads split older child: %w", err)
		}
	}
	// Граница C: страховочный интервал [C, C+1s), чтобы не потерять строки с
	// одинаковым временем C. Пересечение с done-частью безопасно: запись
	// идемпотентна. Если интервал уже меньше секунды, границу не выделить.
	if earliest.Before(iv.DateTo) {
		boundaryEnd := earliest.Add(time.Second)
		if boundaryEnd.After(iv.DateTo) {
			boundaryEnd = iv.DateTo
		}
		if boundaryEnd.After(earliest) {
			if _, err := insertIntervalTx(ctx, tx, jobID, iv.Kind, iv.CategoryID, iv.SourceID, iv.Region,
				earliest, boundaryEnd, "pending", 0, 0, 0, 0); err != nil {
				return fmt.Errorf("ads split boundary child: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return nil
}

// SplitIntervalSources разбивает интервал по источникам (когда 1000 строк
// пришлись на одну секунду и дальнейшее деление по времени невозможно).
func (s *Store) SplitIntervalSources(ctx context.Context, iv *Interval, sources []int) error {
	if iv.SourceID != nil || len(sources) == 0 {
		return fmt.Errorf("ads split sources: interval already has a source or no sources")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		UPDATE ads_import_intervals
		SET status = 'split', rows_received = 0, rows_new = 0, rows_updated = 0, rows_skipped = 0,
			last_error = '', lease_until = NULL, updated_at = now()
		WHERE id = $1`, iv.ID); err != nil {
		return fmt.Errorf("ads split parent: %w", err)
	}
	for _, src := range sources {
		src := src
		if _, err := insertIntervalTx(ctx, tx, iv.JobID, iv.Kind, iv.CategoryID, &src, iv.Region,
			iv.DateFrom, iv.DateTo, "pending", 0, 0, 0, 0); err != nil {
			return fmt.Errorf("ads split source %d: %w", src, err)
		}
	}
	return tx.Commit(ctx)
}

// SplitIntervalCategories разбивает интервал по подкатегориям (если категория
// не задана и 1000 строк попали в одну секунду).
func (s *Store) SplitIntervalCategories(ctx context.Context, iv *Interval, categories []int) error {
	if (iv.CategoryID != nil && *iv.CategoryID != 1) || len(categories) == 0 {
		return fmt.Errorf("ads split categories: interval already narrowed or no categories")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		UPDATE ads_import_intervals
		SET status = 'split', rows_received = 0, rows_new = 0, rows_updated = 0, rows_skipped = 0,
			last_error = '', lease_until = NULL, updated_at = now()
		WHERE id = $1`, iv.ID); err != nil {
		return fmt.Errorf("ads split parent: %w", err)
	}
	for _, cat := range categories {
		cat := cat
		if _, err := insertIntervalTx(ctx, tx, iv.JobID, iv.Kind, &cat, iv.SourceID, iv.Region,
			iv.DateFrom, iv.DateTo, "pending", 0, 0, 0, 0); err != nil {
			return fmt.Errorf("ads split category %d: %w", cat, err)
		}
	}
	return tx.Commit(ctx)
}

// IntervalStats — сводка очереди интервалов.
type IntervalStats struct {
	Pending    int64
	Running    int64
	Failed     int64
	Incomplete int64
	Done       int64
}

// QueueStats возвращает состояние очереди.
func (s *Store) QueueStats(ctx context.Context) (IntervalStats, error) {
	var st IntervalStats
	err := s.pool.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE status = 'pending'),
			count(*) FILTER (WHERE status = 'running'),
			count(*) FILTER (WHERE status = 'failed'),
			count(*) FILTER (WHERE status = 'incomplete'),
			count(*) FILTER (WHERE status = 'done')
		FROM ads_import_intervals`).Scan(&st.Pending, &st.Running, &st.Failed, &st.Incomplete, &st.Done)
	if err != nil {
		return st, fmt.Errorf("ads queue stats: %w", err)
	}
	return st, nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "SQLSTATE 23505") || strings.Contains(msg, "duplicate key value")
}

// ResetRunning возвращает в очередь интервалы, оставшиеся в статусе running
// после остановки/перезагрузки процесса. Воркер ADS один (архитектура
// Market Service), поэтому это безопасно; запись данных идемпотентна.
// Без этого lease удерживал бы интервалы до 15 минут после рестарта.
func (s *Store) ResetRunning(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE ads_import_intervals
		SET status = 'pending', lease_until = NULL, not_before = now(), updated_at = now()
		WHERE status = 'running'`)
	if err != nil {
		return 0, fmt.Errorf("ads reset running: %w", err)
	}
	return tag.RowsAffected(), nil
}

// BackfillActive сообщает, есть ли незавершённые категории полной выгрузки
// (pending/running). Используется, чтобы не пересобирать аналитику по всей
// исторической базе на каждом шаге длительной выгрузки.
func (s *Store) BackfillActive(ctx context.Context) (bool, error) {
	var active bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM ads_backfill_scans WHERE status IN ('pending', 'running')
		)`).Scan(&active)
	if err != nil {
		return false, fmt.Errorf("ads backfill active: %w", err)
	}
	return active, nil
}

// ADSMonths возвращает месяцы (UTC), за которые есть ADS-версии.
func (s *Store) ADSMonths(ctx context.Context) ([]time.Time, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT date_trunc('month', observed_at) AS m
		FROM ads_versions ORDER BY m DESC LIMIT 120`)
	if err != nil {
		return nil, fmt.Errorf("ads months: %w", err)
	}
	defer rows.Close()
	var out []time.Time
	for rows.Next() {
		var m time.Time
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CountJobsActive — число активных заданий (для метрик/статуса).
func (s *Store) CountJobsActive(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM ads_import_jobs WHERE status IN ('queued','running')`).Scan(&n)
	return n, err
}

// ReleaseInterval возвращает интервал в очередь без расхода попытки (пауза).
func (s *Store) ReleaseInterval(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE ads_import_intervals
		SET status = 'pending', attempts = GREATEST(attempts - 1, 0),
			lease_until = NULL, updated_at = now()
		WHERE id = $1 AND status = 'running'`, id)
	if err != nil {
		return fmt.Errorf("ads interval release: %w", err)
	}
	return nil
}

// PruneRequestLog удаляет обезличенные журналы запросов старше заданного срока.
func (s *Store) PruneRequestLog(ctx context.Context, olderThan time.Duration) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM ads_api_requests WHERE requested_at < now() - make_interval(secs => $1)`,
		olderThan.Seconds())
	if err != nil {
		return fmt.Errorf("ads prune request log: %w", err)
	}
	return nil
}

// WakeIntervals снимает backoff ожидающих интервалов (после ручного запуска).
func (s *Store) WakeIntervals(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE ads_import_intervals
		SET not_before = now(), updated_at = now()
		WHERE status = 'pending' AND not_before > now()`)
	if err != nil {
		return fmt.Errorf("ads wake intervals: %w", err)
	}
	return nil
}
