package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/evt"
	"ocenka/libs/go/httpx"
	"ocenka/libs/go/outbox"
	"ocenka/services/core/internal/domain"
)

// calculationFetcher позволяет получить детальный результат расчёта из
// valuation по calculation_id (событие содержит только итог и предупреждения).
type calculationFetcher func(ctx context.Context, tenantID uuid.UUID, calculationID string) (map[string]any, error)

// SetCalculationFetcher задаёт загрузчик детального результата расчёта.
func (s *Store) SetCalculationFetcher(fn calculationFetcher) { s.fetchCalculation = fn }

// resultState — состояние применения результата.
type resultState struct {
	TenantID uuid.UUID
	ActorID  uuid.UUID
	Job      *Job
	Project  *Project
}

// applyResult открывает tenant-транзакцию, дедуплицирует сообщение по
// message_id и применяет результат. Устаревший результат (ревизия ниже
// текущей) не применяется: задание помечается failed/stale_revision, пишется
// аудит и уведомление.
func (s *Store) applyResult(ctx context.Context, env evt.Envelope, action string,
	fn func(context.Context, pgx.Tx, *resultState) error) error {

	tenantID, err := uuid.Parse(env.TenantID)
	if err != nil {
		return fmt.Errorf("event %s: invalid tenant_id %q: %w", env.Type, env.TenantID, err)
	}
	var actorID uuid.UUID
	if env.ActorID != "" {
		actorID, _ = uuid.Parse(env.ActorID)
	}
	return s.InTenant(ctx, Principal{TenantID: tenantID, ActorID: actorID}, func(ctx context.Context, tx pgx.Tx) error {
		seen, err := outbox.Seen(ctx, tx, InboxTable, env.MessageID, InboxConsumer)
		if err != nil {
			return err
		}
		if seen {
			return nil // дубликат сообщения: уже применено
		}
		state := &resultState{TenantID: tenantID, ActorID: actorID}
		if env.JobID != "" {
			jobID, err := uuid.Parse(env.JobID)
			if err != nil {
				return fmt.Errorf("event %s: invalid job_id: %w", env.Type, err)
			}
			job, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobColumns+`
				FROM jobs WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, jobID, tenantID))
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			state.Job = job
			if job != nil {
				// Результат отменённой задачи игнорируется, история не удаляется.
				if job.Status == "cancelled" || job.Status == "cancel_requested" {
					_ = InsertAudit(ctx, tx, tenantID, AuditInput{
						ActorID: &actorID, ProjectID: job.ProjectID, Action: action + ".ignored_cancelled",
						TargetType: "job", TargetID: job.ID.String(), Result: "ignored",
						Metadata: map[string]any{"job_status": job.Status},
					})
					return nil
				}
				if job.ProjectID != nil {
					project, err := scanProject(tx.QueryRow(ctx, `SELECT `+projectColumns+`
						FROM projects WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
						*job.ProjectID, tenantID))
					if err != nil && !errors.Is(err, pgx.ErrNoRows) {
						return err
					}
					state.Project = project
					if project != nil && job.InputRevision < project.Revision {
						if err := finishJob(ctx, tx, tenantID, job.ID, "failed", "stale_revision",
							"Результат относится к ревизии "+fmt.Sprint(job.InputRevision)+
								", текущая ревизия "+fmt.Sprint(project.Revision), job.Progress, ""); err != nil {
							return err
						}
						_ = InsertAudit(ctx, tx, tenantID, AuditInput{
							ActorID: &actorID, ProjectID: &project.ID, Action: action + ".stale_revision",
							TargetType: "job", TargetID: job.ID.String(), Result: "rejected",
							Metadata: map[string]any{
								"job_revision": job.InputRevision, "project_revision": project.Revision,
							},
						})
						_ = Notify(ctx, tx, tenantID, job.CreatedBy, "job_stale",
							"Результат задания не применён",
							"Данные проекта изменились: результат относится к устаревшей ревизии",
							&project.ID, &job.ID)
						return nil
					}
				}
			}
		}
		return fn(ctx, tx, state)
	})
}

// --------------------------------------------------- document.extracted.v1

type documentExtractedPayload struct {
	DocumentID string `json:"document_id"`
	Status     string `json:"status"`
	Pages      int    `json:"pages"`
	Engine     string `json:"engine"`
	TextKey    string `json:"text_key"`
	Sha256     string `json:"sha256"`
	Facts      []struct {
		FieldKey       string   `json:"field_key"`
		ValueType      string   `json:"value_type"`
		ValueText      *string  `json:"value_text"`
		ValueNum       *string  `json:"value_num"`
		ValueDate      *string  `json:"value_date"`
		ValueBool      *bool    `json:"value_bool"`
		Unit           string   `json:"unit"`
		Currency       string   `json:"currency"`
		Confidence     *float64 `json:"confidence"`
		SourcePage     *int     `json:"source_page"`
		SourceFragment *string  `json:"source_fragment"`
	} `json:"facts"`
	Warnings []string `json:"warnings"`
}

// ApplyDocumentExtracted применяет результат извлечения документа.
func (s *Store) ApplyDocumentExtracted(ctx context.Context, env evt.Envelope) error {
	var payload documentExtractedPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("decode %s: %w", env.Type, err)
	}
	return s.applyResult(ctx, env, "document.extracted", func(ctx context.Context, tx pgx.Tx, st *resultState) error {
		if st.Job == nil || st.Project == nil {
			return fmt.Errorf("document.extracted: job or project is missing")
		}
		documentID, err := uuid.Parse(payload.DocumentID)
		if err != nil {
			return fmt.Errorf("document.extracted: invalid document_id: %w", err)
		}
		doc, err := getDocumentLocked(ctx, tx, st.TenantID, st.Project.ID, documentID)
		if err != nil {
			return fmt.Errorf("document.extracted: document %s: %w", documentID, err)
		}
		if payload.Status == "failed" {
			if _, err := tx.Exec(ctx, `
				INSERT INTO document_extractions (tenant_id, document_id, job_id, status, engine,
					text_key, pages, warnings)
				VALUES ($1, $2, $3, 'failed', $4, '', 0, $5)`,
				st.TenantID, doc.ID, st.Job.ID, payload.Engine, mustJSON(payload.Warnings)); err != nil {
				return err
			}
			if err := finishJob(ctx, tx, st.TenantID, st.Job.ID, "failed", "extraction_failed",
				"Извлечение документа не удалось", 100, ""); err != nil {
				return err
			}
			_ = InsertAudit(ctx, tx, st.TenantID, AuditInput{
				ActorID: &st.ActorID, ProjectID: &st.Project.ID, Action: "document.extracted.failed",
				TargetType: "document", TargetID: doc.ID.String(), Result: "failed",
				Metadata: map[string]any{"warnings": payload.Warnings},
			})
			_ = Notify(ctx, tx, st.TenantID, st.Job.CreatedBy, "job_failed",
				"Извлечение документа не удалось", strings.Join(payload.Warnings, "; "),
				&st.Project.ID, &st.Job.ID)
			return nil
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO document_extractions (tenant_id, document_id, job_id, status, engine,
				text_key, pages, warnings)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			st.TenantID, doc.ID, st.Job.ID, payload.Status, payload.Engine,
			payload.TextKey, payload.Pages, mustJSON(payload.Warnings)); err != nil {
			return err
		}
		created := 0
		conflicts := 0
		for _, fact := range payload.Facts {
			label := fact.FieldKey
			in := domain.EvidenceInput{
				FieldKey: fact.FieldKey, Label: label, ValueType: fact.ValueType,
				ValueText: fact.ValueText, ValueNum: fact.ValueNum, ValueDate: fact.ValueDate,
				ValueBool: fact.ValueBool, Unit: fact.Unit, Currency: fact.Currency,
				SourceType: "document", SourcePage: fact.SourcePage,
				SourceFragment: fact.SourceFragment, Confidence: fact.Confidence,
			}
			docID := doc.ID.String()
			in.SourceDocumentID = &docID
			evidence, conflicting, err := insertEvidenceCore(ctx, tx, st.TenantID, st.Project.ID,
				st.Job.CreatedBy, in, "document")
			if err != nil {
				return err
			}
			created++
			if len(conflicting) > 0 {
				conflicts++
				if err := InsertAudit(ctx, tx, st.TenantID, AuditInput{
					ActorID: &st.ActorID, ProjectID: &st.Project.ID, Action: "evidence.conflict_detected",
					TargetType: "evidence", TargetID: evidence.ID.String(), Result: "denied",
					Metadata: map[string]any{"field_key": evidence.FieldKey, "evidence_ids": idsToStrings(conflicting)},
				}); err != nil {
					return err
				}
			}
		}
		if created > 0 {
			if err := bumpRevisionEvent(ctx, tx, st.TenantID, st.ActorID, st.Project, "document.extracted"); err != nil {
				return err
			}
		}
		if err := finishJob(ctx, tx, st.TenantID, st.Job.ID, "succeeded", "", "", 100, doc.ID.String()); err != nil {
			return err
		}
		_ = InsertAudit(ctx, tx, st.TenantID, AuditInput{
			ActorID: &st.ActorID, ProjectID: &st.Project.ID, Action: "document.extracted",
			TargetType: "document", TargetID: doc.ID.String(),
			Metadata: map[string]any{
				"facts_created": created, "conflicts": conflicts,
				"pages": payload.Pages, "engine": payload.Engine,
			},
		})
		body := fmt.Sprintf("Извлечено фактов: %d, конфликтов: %d. Требуется подтверждение эксперта",
			created, conflicts)
		_ = Notify(ctx, tx, st.TenantID, st.Job.CreatedBy, "document_extracted",
			"Документ обработан", body, &st.Project.ID, &st.Job.ID)
		if st.Project.Status == domain.StatusDraft {
			_ = autoTransitionEvent(ctx, tx, s, st, domain.StatusDraft,
				domain.StatusEvidenceReview, "project.evidence_started")
		}
		return nil
	})
}

// autoTransitionEvent — переход в контексте результата события.
func autoTransitionEvent(ctx context.Context, tx pgx.Tx, s *Store, st *resultState,
	from, to domain.Status, action string) error {
	if st.Project.Status != from {
		return nil
	}
	err := s.transitionLocked(ctx, tx, Principal{TenantID: st.TenantID, ActorID: st.ActorID},
		st.Project, to, action, RequestMeta{}, false)
	if err != nil {
		var he *httpx.Error
		if errors.As(err, &he) && he.Status == 409 {
			return nil // конкурентное изменение статуса: не ошибка применения
		}
	}
	return err
}

// ------------------------------------------------------ market.imported.v1

type marketImportedPayload struct {
	BatchID       string `json:"batch_id"`
	Status        string `json:"status"`
	RowsRead      int64  `json:"rows_read"`
	RowsAccepted  int64  `json:"rows_accepted"`
	RowsRejected  int64  `json:"rows_rejected"`
	RowsDuplicate int64  `json:"rows_duplicate"`
	WatermarkAt   string `json:"watermark_at"`
	ManifestKey   string `json:"manifest_key"`
}

// ApplyMarketImported обновляет задание импорта и уведомляет инициатора.
func (s *Store) ApplyMarketImported(ctx context.Context, env evt.Envelope) error {
	var payload marketImportedPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("decode %s: %w", env.Type, err)
	}
	return s.applyResult(ctx, env, "market.imported", func(ctx context.Context, tx pgx.Tx, st *resultState) error {
		if st.Job == nil {
			return nil // импорт запускался напрямую через market, задания core нет
		}
		status := "succeeded"
		code := ""
		detail := ""
		if payload.Status == "failed" {
			status = "failed"
			code = "market_import_failed"
			detail = "Импорт рынка завершился ошибкой"
		}
		resultRef := payload.ManifestKey
		if resultRef == "" {
			resultRef = payload.BatchID
		}
		if err := finishJob(ctx, tx, st.TenantID, st.Job.ID, status, code, detail, 100, resultRef); err != nil {
			return err
		}
		_ = InsertAudit(ctx, tx, st.TenantID, AuditInput{
			ActorID: &st.ActorID, ProjectID: st.Job.ProjectID, Action: "market.imported",
			TargetType: "market_batch", TargetID: payload.BatchID, Result: status,
			Metadata: map[string]any{
				"batch_status": payload.Status, "rows_read": payload.RowsRead,
				"rows_accepted": payload.RowsAccepted, "rows_rejected": payload.RowsRejected,
				"rows_duplicate": payload.RowsDuplicate, "watermark_at": payload.WatermarkAt,
			},
		})
		title := "Импорт рынка завершён"
		if status == "failed" {
			title = "Импорт рынка не удался"
		}
		_ = Notify(ctx, tx, st.TenantID, st.Job.CreatedBy, "market_import", title,
			fmt.Sprintf("Принято: %d, отклонено: %d, дублей: %d",
				payload.RowsAccepted, payload.RowsRejected, payload.RowsDuplicate),
			st.Job.ProjectID, &st.Job.ID)
		return nil
	})
}

// ---------------------------------------------------- comparables.found.v1

type comparablesFoundPayload struct {
	SearchID         string           `json:"search_id"`
	WatermarkAt      string           `json:"watermark_at"`
	AlgorithmVersion string           `json:"algorithm_version"`
	Candidates       []map[string]any `json:"candidates"`
}

// ApplyComparablesFound сохраняет найденных кандидатов как proposed.
func (s *Store) ApplyComparablesFound(ctx context.Context, env evt.Envelope) error {
	var payload comparablesFoundPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("decode %s: %w", env.Type, err)
	}
	return s.applyResult(ctx, env, "comparables.found", func(ctx context.Context, tx pgx.Tx, st *resultState) error {
		if st.Job == nil || st.Project == nil {
			return fmt.Errorf("comparables.found: job or project is missing")
		}
		searchID := st.Job.ID
		if payload.SearchID != "" {
			if id, err := uuid.Parse(payload.SearchID); err == nil {
				searchID = id
			}
		}
		rank := 0
		created := 0
		for _, candidate := range payload.Candidates {
			rank++
			observationID := stringField(candidate, "observation_id")
			if observationID == "" {
				continue
			}
			source := stringField(candidate, "source")
			sourceURL := stringField(candidate, "source_url")
			observedAt := parseEventTime(stringField(candidate, "observed_at"))
			var score any
			if raw, ok := candidate["score"]; ok {
				score = raw
			}
			var explanation any
			if raw, ok := candidate["explanation"]; ok {
				explanation = mustJSON(raw)
			}
			var observed any
			if observedAt != nil {
				observed = *observedAt
			}
			var url any
			if sourceURL != "" {
				url = sourceURL
			}
			var rankValue = rank
			var searchRef any = searchID
			tag, err := tx.Exec(ctx, `
				INSERT INTO comparable_snapshots (tenant_id, project_id, status, rank, score,
					score_explanation, observation_id, source, source_url, observed_at, snapshot,
					search_id, created_by)
				VALUES ($1, $2, 'proposed', $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
				ON CONFLICT (project_id, observation_id) WHERE observation_id IS NOT NULL DO NOTHING`,
				st.TenantID, st.Project.ID, rankValue, score, explanation, observationID,
				source, url, observed, mustJSON(candidate), searchRef, st.Job.CreatedBy)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				created++
			}
		}
		if created > 0 {
			if err := bumpRevisionEvent(ctx, tx, st.TenantID, st.ActorID, st.Project, "comparables.found"); err != nil {
				return err
			}
		}
		if err := finishJob(ctx, tx, st.TenantID, st.Job.ID, "succeeded", "", "", 100,
			fmt.Sprint(created)); err != nil {
			return err
		}
		_ = InsertAudit(ctx, tx, st.TenantID, AuditInput{
			ActorID: &st.ActorID, ProjectID: &st.Project.ID, Action: "comparables.found",
			TargetType: "job", TargetID: st.Job.ID.String(),
			Metadata: map[string]any{
				"candidates": len(payload.Candidates), "created": created,
				"algorithm_version": payload.AlgorithmVersion, "watermark_at": payload.WatermarkAt,
			},
		})
		_ = Notify(ctx, tx, st.TenantID, st.Job.CreatedBy, "comparables_found",
			"Поиск аналогов завершён",
			fmt.Sprintf("Найдено кандидатов: %d. Утвердите подходящие аналоги", created),
			&st.Project.ID, &st.Job.ID)
		return nil
	})
}

// ---------------------------------------------------- valuation.completed.v1

type valuationCompletedPayload struct {
	CalculationRequestID string   `json:"calculation_request_id"`
	CalculationID        string   `json:"calculation_id"`
	Status               string   `json:"status"`
	InputHash            string   `json:"input_hash"`
	MethodCode           string   `json:"method_code"`
	MethodVersion        int      `json:"method_version"`
	Value                string   `json:"value"`
	Currency             string   `json:"currency"`
	Warnings             []string `json:"warnings"`
	ErrorCode            string   `json:"error_code"`
}

// ApplyValuationCompleted сохраняет результат расчёта и переводит этап.
func (s *Store) ApplyValuationCompleted(ctx context.Context, env evt.Envelope) error {
	var payload valuationCompletedPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("decode %s: %w", env.Type, err)
	}
	return s.applyResult(ctx, env, "valuation.completed", func(ctx context.Context, tx pgx.Tx, st *resultState) error {
		calculationID, err := uuid.Parse(payload.CalculationRequestID)
		if err != nil {
			return fmt.Errorf("valuation.completed: invalid calculation_request_id: %w", err)
		}
		tenantID := st.TenantID
		var calc *Calculation
		if st.Project != nil {
			calc, err = scanCalculation(tx.QueryRow(ctx, `SELECT `+calculationColumns+`
				FROM calculations WHERE id = $1 AND tenant_id = $2 AND project_id = $3 FOR UPDATE`,
				calculationID, tenantID, st.Project.ID))
		} else {
			calc, err = scanCalculation(tx.QueryRow(ctx, `SELECT `+calculationColumns+`
				FROM calculations WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
				calculationID, tenantID))
		}
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("valuation.completed: calculation %s not found", calculationID)
			}
			return err
		}
		if payload.Status == "failed" {
			code := payload.ErrorCode
			if code == "" {
				code = "valuation_failed"
			}
			if _, err := tx.Exec(ctx, `
				UPDATE calculations SET status = 'failed', error_code = $3 WHERE id = $1 AND tenant_id = $2`,
				calc.ID, tenantID, code); err != nil {
				return err
			}
			if st.Job != nil {
				if err := finishJob(ctx, tx, tenantID, st.Job.ID, "failed", code,
					"Расчёт завершился ошибкой", 100, ""); err != nil {
					return err
				}
				_ = Notify(ctx, tx, tenantID, st.Job.CreatedBy, "calculation_failed",
					"Расчёт не выполнен", code, &calc.ProjectID, &st.Job.ID)
			}
			_ = InsertAudit(ctx, tx, tenantID, AuditInput{
				ActorID: &st.ActorID, ProjectID: &calc.ProjectID, Action: "valuation.failed",
				TargetType: "calculation", TargetID: calc.ID.String(), Result: "failed",
				Metadata: map[string]any{"error_code": code},
			})
			return nil
		}

		result := map[string]any{
			"value": payload.Value, "currency": payload.Currency,
			"warnings": payload.Warnings, "method_code": payload.MethodCode,
			"method_version": payload.MethodVersion, "input_hash": payload.InputHash,
		}
		// Детальные шаги расчёта (approaches/steps) запрашиваются у valuation;
		// при недоступности остаётся итог из события — результат не теряется.
		if s.fetchCalculation != nil && payload.CalculationID != "" {
			if detailed, ferr := s.fetchCalculation(ctx, tenantID, payload.CalculationID); ferr == nil && detailed != nil {
				if v, ok := detailed["result"]; ok {
					if m, ok := v.(map[string]any); ok {
						for k, val := range m {
							result[k] = val
						}
					}
				}
				// Шаги расчёта лежат на верхнем уровне ответа valuation
				// (calculationDTO.steps), а подходы/компоненты — в result.components.
				// Сохраняем их в неизменяемом снимке результата, чтобы UI и отчёт
				// видели формулы/промежуточные значения, а не «шаги отсутствуют».
				if v, ok := detailed["steps"]; ok {
					result["steps"] = v
				}
				if comps, ok := result["components"]; ok {
					result["approaches"] = comps
				}
				if payload.Value == "" {
					if v, ok := detailed["value"].(string); ok {
						result["value"] = v
					}
				}
			}
		}
		var externalID any
		if payload.CalculationID != "" {
			if id, err := uuid.Parse(payload.CalculationID); err == nil {
				externalID = id
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE calculations SET status = 'computed', result = $3, warnings = $4,
				calculation_id = COALESCE($5, calculation_id), error_code = NULL
			WHERE id = $1 AND tenant_id = $2`,
			calc.ID, tenantID, mustJSON(result), mustJSON(payload.Warnings), externalID); err != nil {
			return err
		}
		if st.Job != nil {
			if err := finishJob(ctx, tx, tenantID, st.Job.ID, "succeeded", "", "", 100, calc.ID.String()); err != nil {
				return err
			}
			_ = Notify(ctx, tx, tenantID, st.Job.CreatedBy, "calculation_ready",
				"Расчёт готов", "Проверьте результат и утвердите расчёт", &calc.ProjectID, &st.Job.ID)
		}
		_ = InsertAudit(ctx, tx, tenantID, AuditInput{
			ActorID: &st.ActorID, ProjectID: &calc.ProjectID, Action: "valuation.completed",
			TargetType: "calculation", TargetID: calc.ID.String(),
			Metadata: map[string]any{
				"input_hash": payload.InputHash, "value": payload.Value,
				"currency": payload.Currency, "warnings": payload.Warnings,
			},
		})
		if st.Project != nil {
			if err := autoTransitionEvent(ctx, tx, s, st, domain.StatusCalculating,
				domain.StatusCalculationReview, "project.calculation_completed"); err != nil {
				return err
			}
		}
		return nil
	})
}

// ------------------------------------------------------ draft.generated.v1

type draftGeneratedPayload struct {
	DraftRequestID string                     `json:"draft_request_id"`
	Status         string                     `json:"status"`
	Generator      string                     `json:"generator"`
	ModelVersion   string                     `json:"model_version"`
	Sections       []domain.DraftSectionInput `json:"sections"`
	Warnings       []string                   `json:"warnings"`
}

// ApplyDraftGenerated сохраняет сгенерированные разделы черновика.
func (s *Store) ApplyDraftGenerated(ctx context.Context, env evt.Envelope) error {
	var payload draftGeneratedPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("decode %s: %w", env.Type, err)
	}
	return s.applyResult(ctx, env, "draft.generated", func(ctx context.Context, tx pgx.Tx, st *resultState) error {
		draftID, err := uuid.Parse(payload.DraftRequestID)
		if err != nil {
			return fmt.Errorf("draft.generated: invalid draft_request_id: %w", err)
		}
		draft, err := scanDraft(tx.QueryRow(ctx, `SELECT `+draftColumns+`
			FROM drafts WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, draftID, st.TenantID))
		if err != nil {
			return fmt.Errorf("draft.generated: draft %s: %w", draftID, err)
		}
		if payload.Status == "failed" {
			if st.Job != nil {
				if err := finishJob(ctx, tx, st.TenantID, st.Job.ID, "failed", "generation_failed",
					"Генерация черновика не удалась", 100, ""); err != nil {
					return err
				}
				_ = Notify(ctx, tx, st.TenantID, st.Job.CreatedBy, "job_failed",
					"Генерация черновика не удалась", strings.Join(payload.Warnings, "; "),
					&draft.ProjectID, &st.Job.ID)
			}
			_ = InsertAudit(ctx, tx, st.TenantID, AuditInput{
				ActorID: &st.ActorID, ProjectID: &draft.ProjectID, Action: "draft.failed",
				TargetType: "draft", TargetID: draft.ID.String(), Result: "failed",
			})
			return nil
		}
		generator := payload.Generator
		if generator == "" {
			generator = "deterministic"
		}
		evidenceIDs := []uuid.UUID{}
		for _, section := range payload.Sections {
			for _, raw := range section.EvidenceIDs {
				if id, err := uuid.Parse(raw); err == nil {
					evidenceIDs = append(evidenceIDs, id)
				}
			}
		}
		var modelVersion any
		if payload.ModelVersion != "" {
			modelVersion = payload.ModelVersion
		}
		if _, err := tx.Exec(ctx, `
			UPDATE drafts SET sections = $3, evidence_refs = $4, generator = $5,
				model_version = $6, status = 'draft'
			WHERE id = $1 AND tenant_id = $2`,
			draft.ID, st.TenantID, mustJSON(payload.Sections), evidenceIDs, generator, modelVersion); err != nil {
			return err
		}
		if st.Job != nil {
			if err := finishJob(ctx, tx, st.TenantID, st.Job.ID, "succeeded", "", "", 100, draft.ID.String()); err != nil {
				return err
			}
			_ = Notify(ctx, tx, st.TenantID, st.Job.CreatedBy, "draft_ready",
				"Черновик готов", "Проверьте разделы и ссылки на факты", &draft.ProjectID, &st.Job.ID)
		}
		_ = InsertAudit(ctx, tx, st.TenantID, AuditInput{
			ActorID: &st.ActorID, ProjectID: &draft.ProjectID, Action: "draft.generated",
			TargetType: "draft", TargetID: draft.ID.String(),
			Metadata: map[string]any{
				"generator": generator, "sections": len(payload.Sections),
				"warnings": payload.Warnings,
			},
		})
		return nil
	})
}

// --------------------------------------------------- validation.completed.v1

type validationCompletedPayload struct {
	ValidationRequestID string    `json:"validation_request_id"`
	Status              string    `json:"status"`
	Findings            []Finding `json:"findings"`
	RulesVersion        string    `json:"rules_version"`
}

// ApplyValidationCompleted сохраняет протокол проверки.
func (s *Store) ApplyValidationCompleted(ctx context.Context, env evt.Envelope) error {
	var payload validationCompletedPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("decode %s: %w", env.Type, err)
	}
	return s.applyResult(ctx, env, "validation.completed", func(ctx context.Context, tx pgx.Tx, st *resultState) error {
		validationID, err := uuid.Parse(payload.ValidationRequestID)
		if err != nil {
			return fmt.Errorf("validation.completed: invalid validation_request_id: %w", err)
		}
		validation, err := scanValidation(tx.QueryRow(ctx, `SELECT `+validationColumns+`
			FROM validations WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, validationID, st.TenantID))
		if err != nil {
			return fmt.Errorf("validation.completed: validation %s: %w", validationID, err)
		}
		status := payload.Status
		if status == "" {
			status = "failed"
		}
		protocol := map[string]any{"findings": payload.Findings, "rules_version": payload.RulesVersion}
		if _, err := tx.Exec(ctx, `
			UPDATE validations SET status = $3, protocol = $4, rules_version = $5
			WHERE id = $1 AND tenant_id = $2`,
			validation.ID, st.TenantID, status, mustJSON(protocol), payload.RulesVersion); err != nil {
			return err
		}
		errorsCount, warningsCount := 0, 0
		for _, f := range payload.Findings {
			switch f.Severity {
			case "error":
				errorsCount++
			case "warning":
				warningsCount++
			}
		}
		if st.Job != nil {
			if err := finishJob(ctx, tx, st.TenantID, st.Job.ID, "succeeded", "", "", 100,
				validation.ID.String()); err != nil {
				return err
			}
			title := "Проверка пройдена"
			body := fmt.Sprintf("Ошибок: %d, предупреждений: %d", errorsCount, warningsCount)
			if status == "failed" {
				title = "Проверка выявила ошибки"
			}
			_ = Notify(ctx, tx, st.TenantID, st.Job.CreatedBy, "validation_"+status, title, body,
				&validation.ProjectID, &st.Job.ID)
		}
		_ = InsertAudit(ctx, tx, st.TenantID, AuditInput{
			ActorID: &st.ActorID, ProjectID: &validation.ProjectID, Action: "validation.completed",
			TargetType: "validation", TargetID: validation.ID.String(), Result: status,
			Metadata: map[string]any{
				"errors": errorsCount, "warnings": warningsCount,
				"rules_version": payload.RulesVersion,
			},
		})
		if status == "failed" && st.Project != nil {
			if err := autoTransitionEvent(ctx, tx, s, st, domain.StatusValidating,
				domain.StatusDrafting, "project.validation_failed"); err != nil {
				return err
			}
		}
		// Успешная проверка переводит ревизию на экспертный просмотр:
		// именно REPORT_REVIEW требуется для финализации (см. workflow §7 ТЗ).
		if status == "passed" && st.Project != nil {
			if err := autoTransitionEvent(ctx, tx, s, st, domain.StatusValidating,
				domain.StatusReportReview, "project.validation_passed"); err != nil {
				return err
			}
		}
		return nil
	})
}

// ----------------------------------------------------- report.finalized.v1

type reportArtifactPayload struct {
	Format    string `json:"format"`
	S3Key     string `json:"s3_key"`
	Sha256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
	Mime      string `json:"mime"`
	Stage     string `json:"stage"`
}

type reportFinalizedPayload struct {
	ReportRequestID string                  `json:"report_request_id"`
	Status          string                  `json:"status"`
	Artifacts       []reportArtifactPayload `json:"artifacts"`
	TemplateVersion *int                    `json:"template_version"`
	Warnings        []string                `json:"warnings"`
}

// ApplyReportFinalized сохраняет метаданные отчёта и его артефактов.
func (s *Store) ApplyReportFinalized(ctx context.Context, env evt.Envelope) error {
	var payload reportFinalizedPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("decode %s: %w", env.Type, err)
	}
	return s.applyResult(ctx, env, "report.finalized", func(ctx context.Context, tx pgx.Tx, st *resultState) error {
		reportID, err := uuid.Parse(payload.ReportRequestID)
		if err != nil {
			return fmt.Errorf("report.finalized: invalid report_request_id: %w", err)
		}
		report, err := scanReport(tx.QueryRow(ctx, `SELECT `+reportColumns+`
			FROM reports WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, reportID, st.TenantID))
		if err != nil {
			return fmt.Errorf("report.finalized: report %s: %w", reportID, err)
		}
		status := payload.Status
		if status == "" {
			status = "ready"
		}
		if _, err := tx.Exec(ctx, `
			UPDATE reports SET status = $3, template_version = COALESCE($4, template_version),
				warnings = $5, finished_at = now()
			WHERE id = $1 AND tenant_id = $2`,
			report.ID, st.TenantID, status, payload.TemplateVersion,
			mustJSON(payload.Warnings)); err != nil {
			return err
		}
		for _, artifact := range payload.Artifacts {
			stage := artifact.Stage
			if stage == "" {
				stage = report.Stage
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO report_artifacts (tenant_id, report_id, project_id, revision, format,
					s3_bucket, s3_key, mime, size_bytes, sha256, stage)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
				ON CONFLICT (report_id, format) DO UPDATE SET
					s3_key = EXCLUDED.s3_key, mime = EXCLUDED.mime, size_bytes = EXCLUDED.size_bytes,
					sha256 = EXCLUDED.sha256, stage = EXCLUDED.stage`,
				st.TenantID, report.ID, report.ProjectID, report.Revision, artifact.Format,
				reportServiceBucket(s.Bucket()), artifact.S3Key, artifact.Mime,
				artifact.SizeBytes, artifact.Sha256, stage); err != nil {
				return err
			}
		}
		if st.Job != nil {
			jobStatus := "succeeded"
			code := ""
			if status == "failed" {
				jobStatus = "failed"
				code = "report_failed"
			}
			if err := finishJob(ctx, tx, st.TenantID, st.Job.ID, jobStatus, code,
				strings.Join(payload.Warnings, "; "), 100, report.ID.String()); err != nil {
				return err
			}
			title := "Отчёт сформирован"
			if status == "failed" {
				title = "Формирование отчёта не удалось"
			}
			_ = Notify(ctx, tx, st.TenantID, st.Job.CreatedBy, "report_"+status, title,
				fmt.Sprintf("Артефактов: %d", len(payload.Artifacts)), &report.ProjectID, &st.Job.ID)
		}
		_ = InsertAudit(ctx, tx, st.TenantID, AuditInput{
			ActorID: &st.ActorID, ProjectID: &report.ProjectID, Action: "report.finalized",
			TargetType: "report", TargetID: report.ID.String(), Result: status,
			Metadata: map[string]any{
				"stage": report.Stage, "artifacts": len(payload.Artifacts),
				"warnings": payload.Warnings,
			},
		})
		if status == "ready" && report.Stage == "final" && st.Project != nil {
			if err := autoTransitionEvent(ctx, tx, s, st, domain.StatusFinalizing,
				domain.StatusFinalized, "project.finalized"); err != nil {
				return err
			}
		}
		// Ошибка формирования финального отчёта не должна оставлять проект
		// навсегда в FINALIZING: возвращаем его на экспертный просмотр, чтобы
		// можно было исправить данные и повторить финализацию.
		if status == "failed" && report.Stage == "final" && st.Project != nil {
			if err := autoTransitionEvent(ctx, tx, s, st, domain.StatusFinalizing,
				domain.StatusReportReview, "project.finalize_failed"); err != nil {
				return err
			}
		}
		return nil
	})
}

// ------------------------------------------------------------ job.failed.v1

type jobFailedPayload struct {
	JobID       string `json:"job_id"`
	FailedType  string `json:"failed_type"`
	ErrorCode   string `json:"error_code"`
	ErrorDetail string `json:"error_detail"`
	Retryable   bool   `json:"retryable"`
}

// ApplyJobFailed фиксирует окончательную ошибку задания.
func (s *Store) ApplyJobFailed(ctx context.Context, env evt.Envelope) error {
	var payload jobFailedPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("decode %s: %w", env.Type, err)
	}
	return s.applyResult(ctx, env, "job.failed", func(ctx context.Context, tx pgx.Tx, st *resultState) error {
		if st.Job == nil {
			return nil
		}
		code := payload.ErrorCode
		if code == "" {
			code = "job_failed"
		}
		if err := finishJob(ctx, tx, st.TenantID, st.Job.ID, "failed", code,
			payload.ErrorDetail, st.Job.Progress, ""); err != nil {
			return err
		}
		// Если упало задание формирования отчёта, помечаем отчёт failed и
		// возвращаем проект из FINALIZING в REPORT_REVIEW (иначе он застревает:
		// API финализации требует REPORT_REVIEW, а повторить переход неоткуда).
		if strings.HasPrefix(st.Job.Type, "report.") {
			var stage string
			rerr := tx.QueryRow(ctx, `
				UPDATE reports SET status = 'failed', finished_at = now()
				WHERE tenant_id = $1 AND job_id = $2
				RETURNING stage`, st.TenantID, st.Job.ID).Scan(&stage)
			if rerr == nil && stage == "final" && st.Project != nil {
				if terr := autoTransitionEvent(ctx, tx, s, st, domain.StatusFinalizing,
					domain.StatusReportReview, "project.finalize_failed"); terr != nil {
					return terr
				}
			} else if rerr != nil && !errors.Is(rerr, pgx.ErrNoRows) {
				return rerr
			}
		}
		_ = InsertAudit(ctx, tx, st.TenantID, AuditInput{
			ActorID: &st.ActorID, ProjectID: st.Job.ProjectID, Action: "job.failed",
			TargetType: "job", TargetID: st.Job.ID.String(), Result: "failed",
			Metadata: map[string]any{
				"error_code": code, "failed_type": payload.FailedType,
				"retryable": payload.Retryable,
			},
		})
		_ = Notify(ctx, tx, st.TenantID, st.Job.CreatedBy, "job_failed",
			"Задание завершилось ошибкой", payload.ErrorDetail, st.Job.ProjectID, &st.Job.ID)
		return nil
	})
}

// ---------------------------------------------------------- job.progress.v1

type jobProgressPayload struct {
	JobID   string `json:"job_id"`
	Percent int    `json:"percent"`
	Message string `json:"message"`
}

// ApplyJobProgress обновляет прогресс задания.
func (s *Store) ApplyJobProgress(ctx context.Context, env evt.Envelope) error {
	var payload jobProgressPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("decode %s: %w", env.Type, err)
	}
	tenantID, err := uuid.Parse(env.TenantID)
	if err != nil {
		return fmt.Errorf("job.progress: invalid tenant_id: %w", err)
	}
	jobID := payload.JobID
	if jobID == "" {
		jobID = env.JobID
	}
	if jobID == "" {
		return nil
	}
	id, err := uuid.Parse(jobID)
	if err != nil {
		return fmt.Errorf("job.progress: invalid job_id: %w", err)
	}
	return s.UpdateJobProgress(ctx, tenantID, id, payload.Percent, payload.Message)
}

// ------------------------------------------------------------- helpers

func stringField(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func parseEventTime(raw string) *time.Time {
	if raw == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05Z07:00"} {
		if t, err := time.Parse(layout, raw); err == nil {
			utc := t.UTC()
			return &utc
		}
	}
	return nil
}

// reportServiceBucket возвращает bucket, в котором report хранит артефакты.
// Core не читает файл напрямую, но хранит ссылку для трассировки.
func reportServiceBucket(bucket string) string {
	return bucket
}

// bumpRevisionEvent — повышение ревизии из контекста события.
func bumpRevisionEvent(ctx context.Context, tx pgx.Tx, tenantID, actorID uuid.UUID,
	project *Project, reason string) error {
	return bumpRevision(ctx, tx, Principal{TenantID: tenantID, ActorID: actorID}, project, reason)
}
