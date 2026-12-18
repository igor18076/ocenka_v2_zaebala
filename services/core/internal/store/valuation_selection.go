package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
)

// ------------------------------------------------------ массовые операции

// ComparableBulkInput — тело POST /projects/{id}/comparables/bulk.
type ComparableBulkInput struct {
	Action           string      `json:"action"`
	IDs              []uuid.UUID `json:"ids"`
	ExpectedRevision *int        `json:"expected_revision,omitempty"`
	Reason           string      `json:"reason,omitempty"`
}

// ComparableBulkResult — результат массовой операции.
type ComparableBulkResult struct {
	Action        string                    `json:"action"`
	Updated       int                       `json:"updated"`
	Skipped       int                       `json:"skipped"`
	Revision      int                       `json:"revision"`
	ProjectStatus string                    `json:"project_status"`
	Counts        ReadinessComparableCounts `json:"counts"`
	Items         []Comparable              `json:"items"`
}

var bulkActions = map[string]bool{
	"approve": true, "reject": true, "select": true,
	"unapprove": true, "exclude": true, "restore": true, "not_used": true,
}

// BulkDecideComparables выполняет массовое действие над аналогами проекта в
// одной транзакции: одна проверка ревизии, один bump ревизии. Все id обязаны
// принадлежать проекту/тенанту (иначе 422); частичных изменений нет.
func (s *Store) BulkDecideComparables(ctx context.Context, p Principal, projectID uuid.UUID,
	in ComparableBulkInput, meta RequestMeta) (*ComparableBulkResult, error) {

	action := strings.ToLower(strings.TrimSpace(in.Action))
	if !bulkActions[action] {
		return nil, httpx.Unprocessable("invalid_bulk_action",
			"Неизвестное массовое действие: "+in.Action,
			[]httpx.FieldError{{Field: "action", Code: "invalid_value",
				Message: "Допустимо: approve, reject, select, unapprove, exclude, restore, not_used"}})
	}
	if len(in.IDs) == 0 {
		return nil, httpx.Unprocessable("empty_selection", "Не выбрано ни одного аналога",
			[]httpx.FieldError{{Field: "ids", Code: "required", Message: "Выберите хотя бы один аналог"}})
	}
	if len(in.IDs) > 500 {
		return nil, httpx.Unprocessable("selection_too_large", "За одну операцию можно обработать не более 500 аналогов",
			[]httpx.FieldError{{Field: "ids", Code: "too_many", Message: "Максимум 500 идентификаторов"}})
	}
	// dedupe ids
	ids := make([]uuid.UUID, 0, len(in.IDs))
	seen := map[uuid.UUID]bool{}
	for _, id := range in.IDs {
		if id == uuid.Nil {
			return nil, httpx.Unprocessable("invalid_id", "Некорректный идентификатор аналога", nil)
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	var result *ComparableBulkResult
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		if in.ExpectedRevision != nil && *in.ExpectedRevision != project.Revision {
			apiErr = revisionConflict(*in.ExpectedRevision, project.Revision)
			return nil
		}
		if project.Status == domain.StatusArchived {
			apiErr = httpx.Conflict("project_archived", "Проект в архиве: изменения запрещены")
			return nil
		}
		// Все id должны существовать в проекте (tenant isolation на уровне WHERE).
		var found int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM comparable_snapshots
			WHERE tenant_id = $1 AND project_id = $2 AND id = ANY($3::uuid[])`,
			p.TenantID, project.ID, ids).Scan(&found); err != nil {
			return err
		}
		if found != len(ids) {
			apiErr = httpx.Unprocessable("comparable_not_found",
				"Часть выбранных аналогов не найдена в проекте — обновите список и повторите",
				[]httpx.FieldError{{Field: "ids", Code: "not_found",
					Message: fmt.Sprintf("Найдено %d из %d аналогов", found, len(ids))}})
			return nil
		}

		reason := strings.TrimSpace(in.Reason)
		if len([]rune(reason)) > 2000 {
			apiErr = httpx.Unprocessable("reason_too_long", "Причина не должна превышать 2000 символов",
				[]httpx.FieldError{{Field: "reason", Code: "too_long", Message: "Максимум 2000 символов"}})
			return nil
		}
		updated := 0
		skipped := 0
		items := make([]Comparable, 0, len(ids))
		for _, id := range ids {
			cur, err := scanComparable(tx.QueryRow(ctx, `SELECT `+comparableColumns+`
				FROM comparable_snapshots WHERE id = $1 AND tenant_id = $2 AND project_id = $3 FOR UPDATE`,
				id, p.TenantID, project.ID))
			if err != nil {
				return err
			}
			target, allowed := bulkTargetStatus(action, cur.Status)
			if !allowed {
				skipped++
				continue
			}
			if target == cur.Status {
				skipped++
				continue
			}
			var newReason any
			if reason != "" {
				newReason = reason
			}
			var approvedBy, approvedAt any
			if target == "approved" {
				approvedBy = p.ActorID
				approvedAt = time.Now().UTC()
			}
			row := tx.QueryRow(ctx, `
				UPDATE comparable_snapshots SET
					status = $4,
					approved_by = $5,
					approved_at = $6,
					selection_reason = COALESCE($7, selection_reason)
				WHERE id = $1 AND tenant_id = $2 AND project_id = $3
				RETURNING `+comparableColumns,
				id, p.TenantID, project.ID, target, approvedBy, approvedAt, newReason)
			comp, err := scanComparable(row)
			if err != nil {
				if isImmutableViolation(err) {
					return httpx.Conflict("comparable_immutable", "Утверждённый снимок аналога изменять нельзя")
				}
				return err
			}
			items = append(items, *comp)
			updated++
		}
		if updated > 0 {
			if err := bumpRevision(ctx, tx, p, project, "comparable.bulk_"+action); err != nil {
				return err
			}
			if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
				ActorID: &p.ActorID, ProjectID: &project.ID, Action: "comparables.bulk_" + action,
				TargetType: "project", TargetID: project.ID.String(), RequestID: meta.RequestID, IP: meta.IP,
				Metadata: map[string]any{
					"action": action, "updated": updated, "skipped": skipped,
					"ids": len(ids), "reason": reason, "revision": project.Revision,
				},
			}); err != nil {
				return err
			}
		}
		counts, err := readinessComparableCounts(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			return err
		}
		code, _ := resolveMethod(project, "", 0)
		required, min, _ := comparablesRequirement(code, project.MethodParameters)
		counts.Required, counts.Min = boolInt(required), min
		// Как и раньше: если при одобрении рассмотрены все кандидаты и
		// требование методики выполнено — переходим к этапу расчёта.
		if updated > 0 && project.Status == domain.StatusComparableReview {
			if counts.Proposed == 0 && (!required || counts.Approved >= min) {
				if err := s.advanceToCalculatingLocked(ctx, tx, p, project, "project.comparables_reviewed", meta); err != nil {
					return err
				}
			}
		}
		result = &ComparableBulkResult{
			Action: action, Updated: updated, Skipped: skipped,
			Revision: project.Revision, ProjectStatus: string(project.Status),
			Counts: counts, Items: items,
		}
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

// bulkTargetStatus вычисляет целевой статус и допустимость перехода для
// массового действия. Снимок утверждённого аналога при этом не меняется.
func bulkTargetStatus(action, current string) (string, bool) {
	switch action {
	case "approve":
		return "approved", true
	case "reject":
		return "rejected", true
	case "select":
		return "selected", true
	case "unapprove":
		if current == "approved" {
			return "selected", true
		}
		return "", false
	case "exclude":
		if current == "rejected" {
			return "", false
		}
		return "excluded", true
	case "restore":
		if current == "excluded" || current == "rejected" || current == "not_used" {
			return "proposed", true
		}
		return "", false
	case "not_used":
		if current == "proposed" || current == "selected" {
			return "not_used", true
		}
		return "", false
	}
	return "", false
}

// FinishSelectionInput — тело POST /projects/{id}/comparables/finish.
type FinishSelectionInput struct {
	ExpectedRevision *int           `json:"expected_revision,omitempty"`
	MethodCode       string         `json:"method_code,omitempty"`
	MethodVersion    int            `json:"method_version,omitempty"`
	Parameters       map[string]any `json:"parameters,omitempty"`
}

// FinishSelectionResult — результат завершения подбора.
type FinishSelectionResult struct {
	Finished            bool                      `json:"finished"`
	MarkedNotUsed       int                       `json:"marked_not_used"`
	Counts              ReadinessComparableCounts `json:"counts"`
	MethodCode          string                    `json:"method_code"`
	MethodVersion       int                       `json:"method_version"`
	MovedTo             string                    `json:"moved_to,omitempty"`
	Revision            int                       `json:"revision"`
	ProjectStatus       string                    `json:"project_status"`
	ReadyForCalculation bool                      `json:"ready_for_calculation"`
	Message             string                    `json:"message"`
}

// FinishComparableSelection закрывает подбор аналогов: нерассмотренные
// кандидаты (proposed/selected) получают статус not_used и остаются в истории;
// утверждённые сохраняются и используются в расчёте. Требование по количеству
// аналогов берётся из конфигурации выбранной методики (comparative min=1;
// cost/income — 0; combined — только при applied.comp=true).
func (s *Store) FinishComparableSelection(ctx context.Context, p Principal, projectID uuid.UUID,
	in FinishSelectionInput, meta RequestMeta) (*FinishSelectionResult, error) {

	var result *FinishSelectionResult
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		if in.ExpectedRevision != nil && *in.ExpectedRevision != project.Revision {
			apiErr = revisionConflict(*in.ExpectedRevision, project.Revision)
			return nil
		}
		if project.Status == domain.StatusArchived {
			apiErr = httpx.Conflict("project_archived", "Проект в архиве: изменения запрещены")
			return nil
		}
		code, ver := resolveMethod(project, in.MethodCode, in.MethodVersion)
		if _, ok := MethodRequirementsFor(code); !ok {
			apiErr = httpx.Unprocessable("method_not_found", "Методика "+code+" не найдена в каталоге", nil)
			return nil
		}
		params := project.MethodParameters
		if in.Parameters != nil {
			params = mergeMethodParameters(params, in.Parameters)
		}
		required, min, rule := comparablesRequirement(code, params)
		counts, err := readinessComparableCounts(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			return err
		}
		counts.Required, counts.Min = boolInt(required), min
		if required && counts.Approved < min {
			apiErr = httpx.Conflict("insufficient_comparables",
				fmt.Sprintf("Нельзя завершить подбор: утверждено аналогов %d, требуется ≥%d. %s", counts.Approved, min, rule),
				// detail/action: UI получит readiness и покажет, что делать
			)
			return nil
		}
		ev, err := readinessEvidenceCounts(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			return err
		}
		marked := counts.Proposed + counts.Selected
		if _, err := tx.Exec(ctx, `
			UPDATE comparable_snapshots SET status = 'not_used'
			WHERE tenant_id = $1 AND project_id = $2 AND status IN ('proposed', 'selected')`,
			p.TenantID, project.ID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `UPDATE projects SET selection_closed_at = now() WHERE id = $1 AND tenant_id = $2`,
			project.ID, p.TenantID); err != nil {
			return err
		}
		now := time.Now().UTC()
		project.SelectionClosedAt = &now
		if in.MethodCode != "" || in.Parameters != nil {
			if _, err := tx.Exec(ctx, `UPDATE projects SET selected_method_code = $3,
				selected_method_version = $4, method_parameters = $5::jsonb WHERE id = $1 AND tenant_id = $2`,
				project.ID, p.TenantID, code, ver, mustJSON(params)); err != nil {
				return err
			}
			project.SelectedMethodCode, project.SelectedMethodVersion, project.MethodParameters = code, ver, params
		}
		changed := true
		if marked == 0 && in.MethodCode == "" && in.Parameters == nil {
			changed = false
		}
		if changed {
			if err := bumpRevision(ctx, tx, p, project, "comparables.selection_finished"); err != nil {
				return err
			}
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "comparables.selection_finished",
			TargetType: "project", TargetID: project.ID.String(), RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{
				"method_code": code, "method_version": ver, "marked_not_used": marked,
				"approved": counts.Approved, "required": required, "min": min,
				"revision": project.Revision,
			},
		}); err != nil {
			return err
		}
		// Переводим проект в CALCULATING, только если нет нерассмотренных фактов
		// и этап pre-calculation; иначе оставляем статус и объясняем.
		movedTo := ""
		if allowedPreCalculationStatus(project.Status) && project.Status != domain.StatusCalculationReview && project.Status != domain.StatusDrafting {
			if ev.Pending == 0 {
				before := project.Status
				if err := s.advanceToCalculatingLocked(ctx, tx, p, project, "project.selection_finished", meta); err != nil {
					return err
				}
				if project.Status != before {
					movedTo = string(project.Status)
				}
			}
		}
		counts, err = readinessComparableCounts(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			return err
		}
		readyForCalc := ev.Pending == 0 && (counts.Approved >= min || !required)
		msg := fmt.Sprintf("Подбор завершён: утверждено %d, не использовано %d. Нерассмотренные кандидаты сохранены в истории.", counts.Approved, marked)
		if ev.Pending > 0 {
			msg += fmt.Sprintf(" Осталось нерассмотренных фактов: %d — расчёт станет доступен после их утверждения/отклонения.", ev.Pending)
		} else if counts.Approved < min {
			msg += " Утверждённых аналогов недостаточно для выбранной методики."
		}
		result = &FinishSelectionResult{
			Finished: true, MarkedNotUsed: marked, Counts: counts,
			MethodCode: code, MethodVersion: ver, MovedTo: movedTo,
			Revision: project.Revision, ProjectStatus: string(project.Status),
			ReadyForCalculation: readyForCalc, Message: msg,
		}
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
