package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/evt"
	"ocenka/libs/go/httpx"
	"time"

	"ocenka/services/core/internal/domain"
)

func unmarshalStringArray(raw []byte, dst *[]string) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

// ---------------------------------------------------------------- проверка

const validationColumns = `id, tenant_id, project_id, revision, draft_id, calculation_id,
	status, protocol, rules_version, job_id, created_at`

func scanValidation(row pgx.Row) (*Validation, error) {
	var v Validation
	var protocol []byte
	err := row.Scan(&v.ID, &v.TenantID, &v.ProjectID, &v.Revision, &v.DraftID, &v.CalculationID,
		&v.Status, &protocol, &v.RulesVersion, &v.JobID, &v.CreatedAt)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Findings []Finding `json:"findings"`
	}
	decodeJSON(protocol, &doc)
	v.Findings = doc.Findings
	if v.Findings == nil {
		v.Findings = []Finding{}
	}
	return &v, nil
}

// RequestValidation запускает проверку черновика и расчёта.
func (s *Store) RequestValidation(ctx context.Context, p Principal, projectID uuid.UUID,
	draftID *uuid.UUID, meta RequestMeta) (*Job, *Validation, error) {

	var job *Job
	var validation *Validation
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "validation.request", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		if project.Status != domain.StatusDrafting && project.Status != domain.StatusValidating {
			return httpx.Conflict("invalid_project_status",
				fmt.Sprintf("Проверка возможна на этапе DRAFTING/VALIDATING (текущий %s)", project.Status))
		}
		draft, err := selectDraft(ctx, tx, p.TenantID, project.ID, project.Revision, draftID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.Conflict("draft_required",
					"Нет черновика текста для проверки: сформируйте или сохраните черновик")
			}
			return err
		}
		calc, err := approvedCalculation(ctx, tx, p.TenantID, project.ID, project.Revision)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.Conflict("calculation_not_approved",
					"Нет утверждённого расчёта текущей ревизии: проверка невозможна")
			}
			return err
		}
		validation, err = scanValidation(tx.QueryRow(ctx, `
			INSERT INTO validations (tenant_id, project_id, revision, draft_id, calculation_id,
				status, protocol, created_by)
			VALUES ($1, $2, $3, $4, $5, 'pending', '{"findings":[]}'::jsonb, $6)
			RETURNING `+validationColumns,
			p.TenantID, project.ID, project.Revision, draft.ID, calc.ID, p.ActorID))
		if err != nil {
			return err
		}
		_, evidenceIDs, err := approvedFacts(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			return err
		}
		draftPayload := map[string]any{
			"id": draft.ID, "revision": draft.Revision, "generator": draft.Generator,
			"edit_reason": draft.EditReason, "sections": draft.Sections,
		}
		calcPayload := map[string]any{
			"id": calc.ID, "input_hash": calc.InputHash, "method_code": calc.MethodCode,
			"method_version": calc.MethodVersion, "result": calc.Result,
		}
		// Валидатор сверяет числа черновика (calc_key) с расчётом; раздел
		// «Аналоги» ссылается на comparables.*, поэтому передаём те же
		// утверждённые аналоги, что и при генерации черновика.
		approvedComps, err := approvedComparablesForDraft(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			return err
		}
		if len(approvedComps) > 0 {
			calcPayload["comparables"] = approvedComps
		}
		payload := validationRequestedPayload(validation.ID, draftPayload, calcPayload,
			evidenceIDs, draft.TemplateCode)
		j, err := insertJob(ctx, tx, p, NewJob{
			ProjectID:      &project.ID,
			Type:           "validation",
			InputRevision:  project.Revision,
			RequestType:    "validation.requested.v1",
			RequestPayload: payload,
			CorrelationID:  meta.CorrelationID,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE validations SET job_id = $3 WHERE id = $1 AND tenant_id = $2`,
			validation.ID, p.TenantID, j.ID); err != nil {
			return err
		}
		env, err := evt.New("validation.requested.v1", payload,
			evt.WithTenant(p.TenantID), evt.WithActor(p.ActorID),
			evt.WithProject(project.ID, int64(project.Revision)), evt.WithJob(j.ID),
			evt.WithCorrelation(meta.CorrelationID, uuid.Nil, ""))
		if err != nil {
			return err
		}
		if err := EmitCommand(ctx, tx, env); err != nil {
			return err
		}
		if err := s.transitionLocked(ctx, tx, p, project, domain.StatusValidating,
			"project.validation_started", meta, false); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "validation.requested",
			TargetType: "validation", TargetID: validation.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{
				"revision": project.Revision, "draft_id": draft.ID.String(),
				"calculation_id": calc.ID.String(), "job_id": j.ID.String(),
			},
		}); err != nil {
			return err
		}
		job = j
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if apiErr != nil {
		return nil, nil, apiErr
	}
	return job, validation, nil
}

// selectDraft выбирает черновик по id или последний черновик ревизии.
func selectDraft(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID, revision int,
	draftID *uuid.UUID) (*Draft, error) {

	if draftID != nil {
		return scanDraft(tx.QueryRow(ctx, `SELECT `+draftColumns+`
			FROM drafts WHERE id = $1 AND tenant_id = $2 AND project_id = $3`,
			*draftID, tenantID, projectID))
	}
	return scanDraft(tx.QueryRow(ctx, `SELECT `+draftColumns+`
		FROM drafts WHERE tenant_id = $1 AND project_id = $2 AND revision = $3
		ORDER BY created_at DESC, id DESC LIMIT 1`, tenantID, projectID, revision))
}

// ListValidations возвращает протоколы проверки проекта.
func (s *Store) ListValidations(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) ([]Validation, error) {
	out := []Validation{}
	err := s.WithProject(ctx, p, projectID, "validation.list", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			rows, err := tx.Query(ctx, `SELECT `+validationColumns+`
				FROM validations WHERE tenant_id = $1 AND project_id = $2
				ORDER BY created_at DESC, id DESC`, p.TenantID, project.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				v, err := scanValidation(rows)
				if err != nil {
					return err
				}
				out = append(out, *v)
			}
			return rows.Err()
		})
	return out, err
}

// -------------------------------------------------------------------- review

const reviewColumns = `id, project_id, revision, subject_type, subject_id, decision,
	comment, reviewer_id, created_at`

func scanReview(row pgx.Row) (*Review, error) {
	var r Review
	err := row.Scan(&r.ID, &r.ProjectID, &r.Revision, &r.SubjectType, &r.SubjectID,
		&r.Decision, &r.Comment, &r.ReviewerID, &r.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// CreateReview фиксирует экспертное решение и, для текста, переводит этап.
func (s *Store) CreateReview(ctx context.Context, p Principal, projectID uuid.UUID,
	subjectType string, subjectID uuid.UUID, decision, comment string, meta RequestMeta) (*Review, error) {

	var result *Review
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "review.created", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		exists, err := subjectExists(ctx, tx, p.TenantID, project.ID, subjectType, subjectID)
		if err != nil {
			return err
		}
		if !exists {
			_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
				ActorID: &p.ActorID, ProjectID: &project.ID, Action: "review.subject.not_found",
				TargetType: subjectType, TargetID: subjectID.String(), Result: "denied",
				RequestID: meta.RequestID, IP: meta.IP,
			})
			return httpx.NotFound("subject_not_found", "Объект экспертизы не найден в проекте")
		}
		review, err := scanReview(tx.QueryRow(ctx, `
			INSERT INTO reviews (tenant_id, project_id, revision, subject_type, subject_id,
				decision, comment, reviewer_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING `+reviewColumns,
			p.TenantID, project.ID, project.Revision, subjectType, subjectID, decision,
			comment, p.ActorID))
		if err != nil {
			return err
		}
		if subjectType == "draft" {
			if decision == "approved" {
				if err := requireValidationPassed(ctx, tx, p.TenantID, project.ID, subjectID); err != nil {
					return err
				}
				if err := s.transitionLocked(ctx, tx, p, project, domain.StatusReportReview,
					"project.text_approved", meta, false); err != nil {
					return err
				}
			} else {
				if err := s.transitionLocked(ctx, tx, p, project, domain.StatusDrafting,
					"project.text_rejected", meta, false); err != nil {
					return err
				}
			}
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "review." + decision,
			TargetType: subjectType, TargetID: subjectID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{"comment": comment, "revision": project.Revision},
		}); err != nil {
			return err
		}
		result = review
		return nil
	})
	if err != nil {
		return nil, err
	}
	if apiErr != nil {
		return nil, apiErr
	}
	return result, nil
}

// ListReviews возвращает экспертные решения проекта.
func (s *Store) ListReviews(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) ([]Review, error) {
	out := []Review{}
	err := s.WithProject(ctx, p, projectID, "review.list", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			rows, err := tx.Query(ctx, `SELECT `+reviewColumns+`
				FROM reviews WHERE tenant_id = $1 AND project_id = $2
				ORDER BY created_at DESC, id DESC`, p.TenantID, project.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				r, err := scanReview(rows)
				if err != nil {
					return err
				}
				out = append(out, *r)
			}
			return rows.Err()
		})
	return out, err
}

func subjectExists(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID,
	subjectType string, subjectID uuid.UUID) (bool, error) {

	var table string
	switch subjectType {
	case "evidence":
		table = "evidence"
	case "comparable":
		table = "comparable_snapshots"
	case "calculation":
		table = "calculations"
	case "draft":
		table = "drafts"
	case "report":
		table = "reports"
	default:
		return false, httpx.Unprocessable("invalid_subject_type", "Недопустимый тип объекта экспертизы",
			[]httpx.FieldError{{Field: "subject_type", Code: "invalid_value",
				Message: "Тип: evidence, comparable, calculation, draft или report"}})
	}
	var exists bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+`
		WHERE id = $1 AND tenant_id = $2 AND project_id = $3)`,
		subjectID, tenantID, projectID).Scan(&exists)
	return exists, err
}

// requireValidationPassed требует успешной проверки именно этого текста.
func requireValidationPassed(ctx context.Context, tx pgx.Tx, tenantID, projectID, draftID uuid.UUID) error {
	var status string
	err := tx.QueryRow(ctx, `
		SELECT status FROM validations
		WHERE tenant_id = $1 AND project_id = $2 AND draft_id = $3
		ORDER BY created_at DESC, id DESC LIMIT 1`, tenantID, projectID, draftID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.Conflict("validation_required",
			"Текст не проходил проверку: сначала запустите проверку и устраните ошибки")
	}
	if err != nil {
		return err
	}
	if status != "passed" && status != "warnings" {
		return httpx.Conflict("validation_failed",
			"Проверка текста не пройдена: исправьте ошибки и запустите проверку повторно")
	}
	return nil
}

// --------------------------------------------------------------- финализация

// FinalizeInput — решение по финализации ревизии.
type FinalizeInput struct {
	Decision             string
	Comment              string
	AcknowledgedFindings []string
}

// Finalize утверждает или отклоняет ревизию проекта. Утверждение требует
// успешной проверки именно этого текста/расчёта и создаёт финальный отчёт.
func (s *Store) Finalize(ctx context.Context, p Principal, projectID uuid.UUID,
	in FinalizeInput, meta RequestMeta) (*Job, *Report, *Review, error) {

	var job *Job
	var report *Report
	var review *Review
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "project.finalize", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		if project.Status != domain.StatusReportReview {
			return httpx.Conflict("invalid_project_status",
				fmt.Sprintf("Финализация возможна на этапе REPORT_REVIEW (текущий %s)", project.Status))
		}
		calc, err := approvedCalculation(ctx, tx, p.TenantID, project.ID, project.Revision)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.Conflict("calculation_not_approved",
					"Нет утверждённого расчёта текущей ревизии")
			}
			return err
		}
		draft, err := selectDraft(ctx, tx, p.TenantID, project.ID, project.Revision, nil)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.Conflict("draft_required", "Нет черновика текста текущей ревизии")
			}
			return err
		}
		validation, err := latestValidation(ctx, tx, p.TenantID, project.ID, draft.ID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.Conflict("validation_required", "Текст не проходил проверку")
			}
			return err
		}
		if validation.Status == "failed" || validation.Status == "pending" {
			return httpx.Conflict("validation_failed",
				"Проверка ревизии не пройдена: финализация заблокирована")
		}
		if validation.Status == "warnings" {
			warningCodes := map[string]struct{}{}
			for _, f := range validation.Findings {
				if f.Severity == "warning" {
					warningCodes[f.Code] = struct{}{}
				}
			}
			ack := map[string]struct{}{}
			for _, code := range in.AcknowledgedFindings {
				ack[code] = struct{}{}
			}
			var missing []httpx.FieldError
			for code := range warningCodes {
				if _, ok := ack[code]; !ok {
					missing = append(missing, httpx.FieldError{
						Field: "acknowledged_findings", Code: "warning_not_acknowledged",
						Message: "Предупреждение требует явного решения: " + code,
					})
				}
			}
			if len(missing) > 0 {
				return httpx.Unprocessable("warnings_require_decision",
					"Предупреждения проверки требуют явного подтверждения", missing)
			}
		}

		review, err = scanReview(tx.QueryRow(ctx, `
			INSERT INTO reviews (tenant_id, project_id, revision, subject_type, subject_id,
				decision, comment, reviewer_id)
			VALUES ($1, $2, $3, 'report', $4, $5, $6, $7)
			RETURNING `+reviewColumns,
			p.TenantID, project.ID, project.Revision, project.ID, in.Decision,
			in.Comment, p.ActorID))
		if err != nil {
			return err
		}

		if in.Decision == "rejected" {
			if err := s.transitionLocked(ctx, tx, p, project, domain.StatusDrafting,
				"project.revision_rejected", meta, false); err != nil {
				return err
			}
			if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
				ActorID: &p.ActorID, ProjectID: &project.ID, Action: "project.finalize_rejected",
				TargetType: "revision", TargetID: fmt.Sprintf("%d", project.Revision),
				RequestID: meta.RequestID, IP: meta.IP,
				Metadata: map[string]any{"comment": in.Comment},
			}); err != nil {
				return err
			}
			return nil
		}

		if err := s.transitionLocked(ctx, tx, p, project, domain.StatusFinalizing,
			"project.finalizing", meta, false); err != nil {
			return err
		}
		// Утверждение ревизии утверждает и текст: report требует
		// draft.status=approved для artifact_stage=final.
		if draft != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE drafts SET status = 'approved', updated_at = now()
				WHERE id = $1 AND tenant_id = $2`, draft.ID, p.TenantID); err != nil {
				return err
			}
			draft.Status = "approved"
		}
		snapshot, err := buildReportSnapshot(ctx, tx, p.TenantID, project, calc, draft, validation)
		if err != nil {
			return err
		}
		inputHash, err := domain.InputHash(snapshot)
		if err != nil {
			return err
		}
		formats := []string{"docx", "pdf", "xlsx"}
		report, err = scanReport(tx.QueryRow(ctx, `
			INSERT INTO reports (tenant_id, project_id, revision, status, stage,
				template_code, input_hash, snapshot, created_by)
			VALUES ($1, $2, $3, 'queued', 'final', $4, $5, $6, $7)
			RETURNING `+reportColumns,
			p.TenantID, project.ID, project.Revision, draft.TemplateCode, inputHash,
			mustJSON(snapshot), p.ActorID))
		if err != nil {
			return err
		}
		// Финализация: report требует подтверждение утверждённой ревизии
		// (approved_revision, validation_id, approved_by, approved_at).
		if validation != nil {
			snapshot["finalization"] = map[string]any{
				"approved_revision": project.Revision,
				"validation_id":     validation.ID,
				"approved_by":       p.ActorID,
				"approved_at":       time.Now().UTC().Format(time.RFC3339),
			}
		}
		payload := reportRequestedPayload(report.ID, project.ID, project.Revision, draft.TemplateCode, formats, "final", snapshot)
		j, err := insertJob(ctx, tx, p, NewJob{
			ProjectID:      &project.ID,
			Type:           "report.final",
			InputRevision:  project.Revision,
			RequestType:    "report.requested.v1",
			RequestPayload: payload,
			CorrelationID:  meta.CorrelationID,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE reports SET job_id = $3 WHERE id = $1 AND tenant_id = $2`,
			report.ID, p.TenantID, j.ID); err != nil {
			return err
		}
		env, err := evt.New("report.requested.v1", payload,
			evt.WithTenant(p.TenantID), evt.WithActor(p.ActorID),
			evt.WithProject(project.ID, int64(project.Revision)), evt.WithJob(j.ID),
			evt.WithCorrelation(meta.CorrelationID, uuid.Nil, ""))
		if err != nil {
			return err
		}
		if err := EmitCommand(ctx, tx, env); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "project.finalize_approved",
			TargetType: "report", TargetID: report.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{
				"revision": project.Revision, "input_hash": inputHash,
				"job_id": j.ID.String(), "comment": in.Comment,
			},
		}); err != nil {
			return err
		}
		job = j
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	if apiErr != nil {
		return nil, nil, nil, apiErr
	}
	return job, report, review, nil
}

// latestValidation возвращает последнюю проверку черновика.
func latestValidation(ctx context.Context, tx pgx.Tx, tenantID, projectID, draftID uuid.UUID) (*Validation, error) {
	return scanValidation(tx.QueryRow(ctx, `SELECT `+validationColumns+`
		FROM validations WHERE tenant_id = $1 AND project_id = $2 AND draft_id = $3
		ORDER BY created_at DESC, id DESC LIMIT 1`, tenantID, projectID, draftID))
}

// buildReportSnapshot фиксирует полный снимок ревизии для report service.
//
// Report Service принимает строгую схему report snapshot v1 (extra="forbid"),
// поэтому core транслирует свой внутренний снимок в этот контракт: один asset,
// расчёт с calculation_id, черновик с draft_id/status, протокол с validation_id,
// источники и метаданные отчёта. Внутренние поля (документы, факты, служебные
// отметки времени) в report не передаются.
func buildReportSnapshot(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, project *Project,
	calc *Calculation, draft *Draft, validation *Validation) (map[string]any, error) {

	internal, err := buildRevisionSnapshot(ctx, tx, tenantID, project.ID)
	if err != nil {
		return nil, err
	}

	out := map[string]any{"schema_version": 1}

	// project
	if p, ok := internal["project"].(map[string]any); ok {
		out["project"] = p
	}
	// assignment
	if a, ok := internal["assignment"].(map[string]any); ok {
		out["assignment"] = a
	}
	// asset: в report — один объект
	if a, ok := internal["asset"].(map[string]any); ok {
		out["asset"] = a
	} else if assets, ok := internal["assets"].([]any); ok && len(assets) > 0 {
		out["asset"] = assets[0]
	}

	// comparables: плоская схема (цена/площадь/адрес из снимка наблюдения)
	comps := []any{}
	if raw, ok := internal["comparables"].([]any); ok {
		for _, item := range raw {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			// В отчёт попадают только утверждённые аналоги; отклонённые и
			// предложенные остаются в истории проекта, но не в отчёте.
			if st, ok := m["status"]; ok && fmt.Sprint(st) != "approved" {
				continue
			}
			snap, _ := m["snapshot"].(map[string]any)
			row := map[string]any{}
			if v, ok := m["observation_id"]; ok && v != nil && fmt.Sprint(v) != "" {
				row["observation_id"] = v
			}
			if v, ok := m["source"]; ok && v != nil && fmt.Sprint(v) != "" {
				row["source"] = v
			}
			sourceURL := m["source_url"]
			if (sourceURL == nil || fmt.Sprint(sourceURL) == "") && snap != nil {
				sourceURL = snap["source_url"]
			}
			if sourceURL != nil && fmt.Sprint(sourceURL) != "" {
				row["source_url"] = sourceURL
			}
			observedAt := m["observed_at"]
			if (observedAt == nil || fmt.Sprint(observedAt) == "") && snap != nil {
				observedAt = snap["observed_at"]
			}
			if observedAt != nil && fmt.Sprint(observedAt) != "" {
				row["observed_at"] = observedAt
			}
			if v, ok := m["rank"]; ok && v != nil && fmt.Sprint(v) != "0" {
				row["rank"] = v
			}
			if snap != nil {
				for _, key := range []string{"price", "currency", "area_m2", "price_per_m2", "address", "property_type", "price_kind"} {
					if v, ok := snap[key]; ok && v != nil {
						row[key] = v
					}
				}
			}
			if v, ok := m["selection_reason"]; ok && v != nil && fmt.Sprint(v) != "" {
				row["selection_reason"] = v
			}
			comps = append(comps, row)
		}
	}
	out["comparables"] = comps

	// calculation: результат расчёта + идентификаторы
	result := calc.Result
	calculation := map[string]any{
		"calculation_id": calc.ID, "method_code": calc.MethodCode,
		"method_version": calc.MethodVersion, "input_hash": calc.InputHash,
		"status": "computed",
	}
	for _, key := range []string{"value", "currency", "approaches", "steps", "warnings"} {
		if v, ok := result[key]; ok && v != nil {
			calculation[key] = v
		}
	}
	// Входные параметры нужны в отчёте: таблица аренды (legacy REP-06) строится
	// из income.* (площадь, ставка, недозагрузка, ОР, ставка капитализации).
	if len(calc.RequestInput) > 0 {
		calculation["inputs"] = calc.RequestInput
	}
	out["calculation"] = calculation

	// draft
	if draft != nil {
		sections := []any{}
		for _, sec := range draft.Sections {
			ids := sec.EvidenceIDs
			if ids == nil {
				ids = []string{}
			}
			sections = append(sections, map[string]any{
				"code": sec.Code, "title": sec.Title, "body": sec.Body, "evidence_ids": ids,
			})
		}
		out["draft"] = map[string]any{
			"draft_id": draft.ID, "revision": draft.Revision, "status": draft.Status,
			"generator": draft.Generator, "sections": sections,
		}
	}
	// validation
	if validation != nil {
		out["validation"] = map[string]any{
			"validation_id": validation.ID, "status": validation.Status,
			"findings": validation.Findings,
		}
	}
	// appraiser: ФИО и реквизиты СРО из профиля исполнителя (CORE-15).
	// Если профиль не заполнен, блок не добавляется — отчёт не выдумывает
	// подписанта.
	// Исполнитель — ответственный проекта, иначе его автор: финализатор может
	// быть рецензентом, и его профиль к отчёту отношения не имеет.
	executorID := project.CreatedBy
	if project.AssigneeID != nil {
		executorID = *project.AssigneeID
	}
	var (
		fullName, sroRegistry, sroNumber, email, phone string
	)
	err = tx.QueryRow(ctx, `
		SELECT full_name, sro_registry, sro_number, email, phone
		FROM user_profiles WHERE tenant_id = $1 AND user_id = $2`, tenantID, executorID).
		Scan(&fullName, &sroRegistry, &sroNumber, &email, &phone)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if fullName != "" || sroRegistry != "" || sroNumber != "" || email != "" {
		out["appraiser"] = map[string]any{
			"full_name": fullName, "sro_registry": sroRegistry,
			"sro_number": sroNumber, "email": email, "phone": phone,
		}
	}
	// template
	if draft != nil {
		out["template"] = map[string]any{"code": draft.TemplateCode}
	}
	// sources: источники утверждённых аналогов
	sources := []any{}
	for _, item := range comps {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		src := map[string]any{"kind": "market", "title": "Рыночное наблюдение"}
		if v, ok := m["source"]; ok && v != nil && fmt.Sprint(v) != "" {
			src["title"] = fmt.Sprint(v)
		}
		if v, ok := m["source_url"]; ok && v != nil && fmt.Sprint(v) != "" {
			src["url"] = v
		}
		if v, ok := m["observation_id"]; ok && v != nil && fmt.Sprint(v) != "" {
			src["identifier"] = fmt.Sprint(v)
		}
		sources = append(sources, src)
	}
	out["sources"] = sources
	out["report"] = map[string]any{
		"version": "1.0", "prepared_at": time.Now().UTC().Format(time.RFC3339),
	}
	return out, nil
}

// -------------------------------------------------------------------- отчёты

const reportColumns = `id, tenant_id, project_id, revision, status, stage, template_code,
	template_version, input_hash, job_id, snapshot, warnings, created_at, finished_at`

func scanReport(row pgx.Row) (*Report, error) {
	var r Report
	err := row.Scan(&r.ID, &r.TenantID, &r.ProjectID, &r.Revision, &r.Status, &r.Stage,
		&r.TemplateCode, &r.TemplateVersion, &r.InputHash, &r.JobID, &r.Snapshot,
		&r.Warnings, &r.CreatedAt, &r.FinishedAt)
	if err != nil {
		return nil, err
	}
	r.Artifacts = []ReportArtifact{}
	if r.Warnings == nil {
		r.Warnings = []string{}
	}
	return &r, nil
}

// RequestReport запускает формирование отчёта (draft) с фиксированным снимком.
func (s *Store) RequestReport(ctx context.Context, p Principal, projectID uuid.UUID,
	formats []string, stage string, meta RequestMeta) (*Job, *Report, error) {

	var job *Job
	var report *Report
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "report.request", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		if project.Status == domain.StatusArchived {
			return httpx.Conflict("project_archived", "Проект в архиве: формирование отчёта запрещено")
		}
		if stage == "" {
			stage = "draft"
		}
		if stage == "final" && project.Status != domain.StatusFinalizing {
			return httpx.Conflict("final_report_requires_finalize",
				"Финальный отчёт создаётся только после утверждения ревизии (reviews/finalize)")
		}
		if stage == "draft" {
			switch project.Status {
			case domain.StatusDrafting, domain.StatusValidating, domain.StatusReportReview,
				domain.StatusFinalizing, domain.StatusFinalized:
			default:
				return httpx.Conflict("invalid_project_status",
					fmt.Sprintf("Черновой отчёт формируется после подготовки текста (текущий %s)", project.Status))
			}
		}
		if len(formats) == 0 {
			formats = []string{"docx", "pdf", "xlsx"}
		}
		calc, err := approvedCalculation(ctx, tx, p.TenantID, project.ID, project.Revision)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		draft, err := selectDraft(ctx, tx, p.TenantID, project.ID, project.Revision, nil)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var validation *Validation
		if draft != nil {
			validation, _ = latestValidation(ctx, tx, p.TenantID, project.ID, draft.ID)
		}
		if calc == nil {
			return httpx.Conflict("calculation_not_approved",
				"Нет утверждённого расчёта текущей ревизии")
		}
		snapshot, err := buildReportSnapshot(ctx, tx, p.TenantID, project, calc, draft, validation)
		if err != nil {
			return err
		}
		inputHash, err := domain.InputHash(snapshot)
		if err != nil {
			return err
		}
		templateCode := ""
		if draft != nil {
			templateCode = draft.TemplateCode
		}
		report, err = scanReport(tx.QueryRow(ctx, `
			INSERT INTO reports (tenant_id, project_id, revision, status, stage,
				template_code, input_hash, created_by)
			VALUES ($1, $2, $3, 'queued', $4, $5, $6, $7)
			RETURNING `+reportColumns,
			p.TenantID, project.ID, project.Revision, stage, templateCode, inputHash, p.ActorID))
		if err != nil {
			return err
		}
		payload := reportRequestedPayload(report.ID, project.ID, project.Revision, templateCode, formats, stage, snapshot)
		j, err := insertJob(ctx, tx, p, NewJob{
			ProjectID:      &project.ID,
			Type:           "report." + stage,
			InputRevision:  project.Revision,
			RequestType:    "report.requested.v1",
			RequestPayload: payload,
			CorrelationID:  meta.CorrelationID,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE reports SET job_id = $3 WHERE id = $1 AND tenant_id = $2`,
			report.ID, p.TenantID, j.ID); err != nil {
			return err
		}
		env, err := evt.New("report.requested.v1", payload,
			evt.WithTenant(p.TenantID), evt.WithActor(p.ActorID),
			evt.WithProject(project.ID, int64(project.Revision)), evt.WithJob(j.ID),
			evt.WithCorrelation(meta.CorrelationID, uuid.Nil, ""))
		if err != nil {
			return err
		}
		if err := EmitCommand(ctx, tx, env); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "report.requested",
			TargetType: "report", TargetID: report.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{
				"stage": stage, "formats": formats, "revision": project.Revision,
				"input_hash": inputHash, "job_id": j.ID.String(),
			},
		}); err != nil {
			return err
		}
		job = j
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if apiErr != nil {
		return nil, nil, apiErr
	}
	return job, report, nil
}

// ListReports возвращает версии отчётов проекта вместе с артефактами.
func (s *Store) ListReports(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) ([]Report, error) {
	out := []Report{}
	err := s.WithProject(ctx, p, projectID, "report.list", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			rows, err := tx.Query(ctx, `SELECT `+reportColumns+`
				FROM reports WHERE tenant_id = $1 AND project_id = $2
				ORDER BY created_at DESC, id DESC`, p.TenantID, project.ID)
			if err != nil {
				return err
			}
			reports := []Report{}
			for rows.Next() {
				r, err := scanReport(rows)
				if err != nil {
					rows.Close()
					return err
				}
				reports = append(reports, *r)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for i := range reports {
				artifacts, err := artifactsFor(ctx, tx, p.TenantID, reports[i].ID)
				if err != nil {
					return err
				}
				reports[i].Artifacts = artifacts
			}
			out = reports
			return nil
		})
	return out, err
}

// Artifact возвращает метаданные артефакта отчёта для авторизованной выдачи.
func (s *Store) Artifact(ctx context.Context, p Principal, projectID, reportID uuid.UUID,
	format string, meta RequestMeta) (*ReportArtifact, error) {

	var result *ReportArtifact
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := readProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "report.artifact", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		var a ReportArtifact
		err = tx.QueryRow(ctx, `
			SELECT a.format, a.sha256, a.size_bytes, a.mime, a.s3_bucket, a.s3_key, a.stage, a.created_at
			FROM report_artifacts a
			WHERE a.tenant_id = $1 AND a.project_id = $2 AND a.report_id = $3 AND a.format = $4`,
			p.TenantID, project.ID, reportID, format).
			Scan(&a.Format, &a.Sha256, &a.SizeBytes, &a.Mime, &a.S3Bucket, &a.S3Key, &a.Stage, &a.CreatedAt)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
					ActorID: &p.ActorID, ProjectID: &project.ID, Action: "report.artifact.not_found",
					TargetType: "report", TargetID: reportID.String(), Result: "denied",
					RequestID: meta.RequestID, IP: meta.IP,
					Metadata: map[string]any{"format": format},
				})
				apiErr = httpx.NotFound("artifact_not_found", "Артефакт отчёта не найден")
				return nil
			}
			return err
		}
		_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "report.artifact.downloaded",
			TargetType: "report", TargetID: reportID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{"format": format, "sha256": a.Sha256},
		})
		result = &a
		return nil
	})
	if err != nil {
		return nil, err
	}
	if apiErr != nil {
		return nil, apiErr
	}
	return result, nil
}

func artifactsFor(ctx context.Context, tx pgx.Tx, tenantID, reportID uuid.UUID) ([]ReportArtifact, error) {
	rows, err := tx.Query(ctx, `
		SELECT format, sha256, size_bytes, mime, s3_bucket, s3_key, stage, created_at
		FROM report_artifacts WHERE tenant_id = $1 AND report_id = $2 ORDER BY format`,
		tenantID, reportID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReportArtifact{}
	for rows.Next() {
		var a ReportArtifact
		if err := rows.Scan(&a.Format, &a.Sha256, &a.SizeBytes, &a.Mime, &a.S3Bucket,
			&a.S3Key, &a.Stage, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
