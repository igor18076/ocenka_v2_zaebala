package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/evt"
	"ocenka/libs/go/httpx"
)

const jobColumns = `id, tenant_id, project_id, type, status, progress, input_revision,
	result_ref, error_code, error_detail, attempts, correlation_id, created_by,
	created_at, updated_at, finished_at`

func scanJob(row pgx.Row) (*Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.TenantID, &j.ProjectID, &j.Type, &j.Status, &j.Progress,
		&j.InputRevision, &j.ResultRef, &j.ErrorCode, &j.ErrorDetail, &j.Attempts,
		&j.CorrelationID, &j.CreatedBy, &j.CreatedAt, &j.UpdatedAt, &j.FinishedAt)
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// NewJob — параметры создания задания.
type NewJob struct {
	ProjectID      *uuid.UUID
	Type           string
	InputRevision  int
	RequestType    string
	RequestPayload any
	CorrelationID  uuid.UUID
}

// insertJob создаёт задание и событие журнала в текущей транзакции.
func insertJob(ctx context.Context, tx pgx.Tx, p Principal, in NewJob) (*Job, error) {
	var corr any
	if in.CorrelationID != uuid.Nil {
		corr = in.CorrelationID
	}
	j, err := scanJob(tx.QueryRow(ctx, `
		INSERT INTO jobs (tenant_id, project_id, type, status, progress, input_revision,
			correlation_id, request_type, request_payload, created_by)
		VALUES ($1, $2, $3, 'queued', 0, $4, $5, $6, $7, $8)
		RETURNING `+jobColumns,
		p.TenantID, in.ProjectID, in.Type, in.InputRevision, corr, in.RequestType,
		mustJSON(in.RequestPayload), p.ActorID))
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO job_events (tenant_id, job_id, status, message, progress)
		VALUES ($1, $2, 'queued', 'Задание поставлено в очередь', 0)`,
		p.TenantID, j.ID); err != nil {
		return nil, err
	}
	return j, nil
}

// GetJob возвращает задание; чужое/несуществующее — 404 + аудит попытки.
func (s *Store) GetJob(ctx context.Context, p Principal, jobID uuid.UUID, meta RequestMeta) (*Job, error) {
	var result *Job
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		job, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobColumns+`
			FROM jobs WHERE id = $1 AND tenant_id = $2`, jobID, p.TenantID))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
					ActorID: &p.ActorID, Action: "job.not_found", TargetType: "job",
					TargetID: jobID.String(), Result: "denied",
					RequestID: meta.RequestID, IP: meta.IP,
					Metadata: map[string]any{"reason": "not_found_or_foreign"},
				})
				apiErr = httpx.NotFound("job_not_found", "Задание не найдено")
				return nil
			}
			return err
		}
		result = job
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, apiErr
}

// ListJobs возвращает страницу заданий (опционально по проекту).
func (s *Store) ListJobs(ctx context.Context, p Principal, projectID *uuid.UUID, limit int, cursor string) (*Page[Job], error) {
	if limit <= 0 {
		limit = 25
	}
	out := Page[Job]{Items: []Job{}}
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		args := []any{p.TenantID, limit + 1}
		where := []string{"tenant_id = $1"}
		if projectID != nil {
			args = append(args, *projectID)
			where = append(where, fmt.Sprintf("project_id = $%d", len(args)))
		}
		if cursor != "" {
			ts, id, err := decodeCursor(cursor)
			if err != nil {
				return err
			}
			args = append(args, ts, id)
			where = append(where, fmt.Sprintf("(created_at, id) < ($%d, $%d)", len(args)-1, len(args)))
		}
		rows, err := tx.Query(ctx, `SELECT `+jobColumns+` FROM jobs WHERE `+
			strings.Join(where, " AND ")+` ORDER BY created_at DESC, id DESC LIMIT $2`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			job, err := scanJob(rows)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, *job)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out.Items) > limit {
			last := out.Items[limit-1]
			out.NextCursor = encodeCursor(last.CreatedAt, last.ID)
			out.Items = out.Items[:limit]
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// RetryJob повторно публикует команду задания (только failed/cancelled).
func (s *Store) RetryJob(ctx context.Context, p Principal, jobID uuid.UUID, meta RequestMeta) (*Job, error) {
	var result *Job
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		job, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobColumns+`
			FROM jobs WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, jobID, p.TenantID))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
					ActorID: &p.ActorID, Action: "job.retry.not_found", TargetType: "job",
					TargetID: jobID.String(), Result: "denied",
					RequestID: meta.RequestID, IP: meta.IP,
				})
				apiErr = httpx.NotFound("job_not_found", "Задание не найдено")
				return nil
			}
			return err
		}
		if job.Status != "failed" && job.Status != "cancelled" {
			return httpx.Conflict("job_not_retryable",
				"Повторить можно только завершившееся с ошибкой или отменённое задание")
		}
		var payload []byte
		var requestType string
		if err := tx.QueryRow(ctx, `
			SELECT coalesce(request_type, ''), coalesce(request_payload, '{}'::jsonb)
			FROM jobs WHERE id = $1 AND tenant_id = $2`, jobID, p.TenantID).
			Scan(&requestType, &payload); err != nil {
			return err
		}
		if requestType == "" {
			return httpx.Conflict("job_not_retryable", "У задания нет сохранённой команды для повтора")
		}
		env, err := evt.New(requestType, rawPayload(payload),
			evt.WithTenant(p.TenantID), evt.WithActor(p.ActorID), evt.WithJob(job.ID),
			evt.WithCorrelation(meta.CorrelationID, uuid.Nil, ""))
		if err != nil {
			return err
		}
		if job.ProjectID != nil {
			var revision int
			_ = tx.QueryRow(ctx, `SELECT revision FROM projects WHERE id = $1 AND tenant_id = $2`,
				*job.ProjectID, p.TenantID).Scan(&revision)
			if revision > 0 {
				env.ProjectID = job.ProjectID.String()
				env.ProjectRevision = int64(revision)
			}
		}
		if err := EmitCommand(ctx, tx, env); err != nil {
			return err
		}
		updated, err := scanJob(tx.QueryRow(ctx, `
			UPDATE jobs SET status = 'queued', progress = 0, error_code = NULL, error_detail = NULL,
				attempts = attempts + 1, finished_at = NULL
			WHERE id = $1 AND tenant_id = $2 RETURNING `+jobColumns,
			job.ID, p.TenantID))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO job_events (tenant_id, job_id, status, message, progress)
			VALUES ($1, $2, 'queued', 'Повтор задания по запросу пользователя', 0)`,
			p.TenantID, job.ID); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: job.ProjectID, Action: "job.retried",
			TargetType: "job", TargetID: job.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{"attempts": updated.Attempts, "type": job.Type},
		}); err != nil {
			return err
		}
		result = updated
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, apiErr
}

// CancelJob отменяет задание, не удаляя историю.
func (s *Store) CancelJob(ctx context.Context, p Principal, jobID uuid.UUID, meta RequestMeta) (*Job, error) {
	var result *Job
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		job, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobColumns+`
			FROM jobs WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, jobID, p.TenantID))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
					ActorID: &p.ActorID, Action: "job.cancel.not_found", TargetType: "job",
					TargetID: jobID.String(), Result: "denied",
					RequestID: meta.RequestID, IP: meta.IP,
				})
				apiErr = httpx.NotFound("job_not_found", "Задание не найдено")
				return nil
			}
			return err
		}
		switch job.Status {
		case "queued":
			job, err = scanJob(tx.QueryRow(ctx, `
				UPDATE jobs SET status = 'cancelled', finished_at = now()
				WHERE id = $1 AND tenant_id = $2 RETURNING `+jobColumns, job.ID, p.TenantID))
		case "running", "cancel_requested":
			job, err = scanJob(tx.QueryRow(ctx, `
				UPDATE jobs SET status = 'cancel_requested'
				WHERE id = $1 AND tenant_id = $2 RETURNING `+jobColumns, job.ID, p.TenantID))
		default:
			return httpx.Conflict("job_not_cancellable",
				"Задание уже завершено и не может быть отменено")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO job_events (tenant_id, job_id, status, message, progress)
			VALUES ($1, $2, $3, 'Отмена запрошена пользователем', $4)`,
			p.TenantID, job.ID, job.Status, job.Progress); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: job.ProjectID, Action: "job.cancel_requested",
			TargetType: "job", TargetID: job.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{"status": job.Status},
		}); err != nil {
			return err
		}
		result = job
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, apiErr
}

// rawPayload превращает jsonb в объект для конверта (payload должен быть объектом).
func rawPayload(raw []byte) any {
	var payload map[string]any
	if len(raw) == 0 {
		return map[string]any{}
	}
	decodeJSON(raw, &payload)
	if payload == nil {
		return map[string]any{}
	}
	return payload
}

// finishJob завершает задание в tenant-транзакции потребителя.
func finishJob(ctx context.Context, tx pgx.Tx, tenantID, jobID uuid.UUID, status string,
	errorCode, errorDetail string, progress int, resultRef string) error {

	var code, detail, ref any
	if errorCode != "" {
		code = errorCode
	}
	if errorDetail != "" {
		detail = truncateStr(errorDetail, 2000)
	}
	if resultRef != "" {
		ref = resultRef
	}
	var finishedAt any
	if status == "succeeded" || status == "failed" || status == "cancelled" {
		finishedAt = time.Now().UTC()
	}
	tag, err := tx.Exec(ctx, `
		UPDATE jobs SET status = $3, error_code = $4, error_detail = $5, progress = $6,
			result_ref = COALESCE($7, result_ref), finished_at = $8
		WHERE id = $1 AND tenant_id = $2`, jobID, tenantID, status, code, detail, progress, ref, finishedAt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("job %s not found for tenant %s", jobID, tenantID)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO job_events (tenant_id, job_id, status, message, progress)
		VALUES ($1, $2, $3, coalesce($4, ''), $5)`,
		tenantID, jobID, status, errorDetail, progress); err != nil {
		return err
	}
	return nil
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// UpdateJobProgress меняет прогресс задания (job.progress.v1).
func (s *Store) UpdateJobProgress(ctx context.Context, tenantID, jobID uuid.UUID, percent int, message string) error {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	return s.InTenant(ctx, Principal{TenantID: tenantID}, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE jobs SET progress = $3 WHERE id = $1 AND tenant_id = $2`,
			jobID, tenantID, percent)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO job_events (tenant_id, job_id, status, message, progress)
			VALUES ($1, $2, 'running', coalesce($3, ''), $4)`, tenantID, jobID, message, percent)
		return err
	})
}
