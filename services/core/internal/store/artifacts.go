package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/evt"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
)

// CalculationRequest — тело POST /projects/{id}/calculations.
type CalculationRequest struct {
	MethodCode       string         `json:"method_code,omitempty"`
	MethodVersion    int            `json:"method_version,omitempty"`
	ExpectedRevision *int           `json:"expected_revision,omitempty"`
	Overrides        map[string]any `json:"overrides,omitempty"`
}

const calculationColumns = `id, tenant_id, project_id, revision, calculation_id, method_code,
	method_version, input_hash, request_input, result, warnings, status, error_code, job_id,
	created_at, approved_by, approved_at`

func scanCalculation(row pgx.Row) (*Calculation, error) {
	var c Calculation
	var requestInput, result, warnings []byte
	err := row.Scan(&c.ID, &c.TenantID, &c.ProjectID, &c.Revision, &c.CalculationID,
		&c.MethodCode, &c.MethodVersion, &c.InputHash, &requestInput, &result, &warnings,
		&c.Status, &c.ErrorCode, &c.JobID, &c.CreatedAt, &c.ApprovedBy, &c.ApprovedAt)
	if err != nil {
		return nil, err
	}
	decodeJSON(requestInput, &c.RequestInput)
	decodeJSON(result, &c.Result)
	if err := unmarshalStringArray(warnings, &c.Warnings); err != nil {
		return nil, err
	}
	return &c, nil
}

// RequestCalculation создаёт неизменяемый вход расчёта, задание и команду valuation.
func (s *Store) RequestCalculation(ctx context.Context, p Principal, projectID uuid.UUID,
	in CalculationRequest, meta RequestMeta) (*Job, *Calculation, error) {

	var job *Job
	var calc *Calculation
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "calculation.request", meta)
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
			return httpx.Conflict("project_archived", "Проект в архиве: расчёт запрещён")
		}
		// Методика и её параметры: явные из запроса → сохранённые в проекте →
		// comparative v1 (обратная совместимость). Требования к аналогам и
		// входным данным зависят от методики (см. valuation_methods.go).
		methodCode, methodVersion := resolveMethod(project, in.MethodCode, in.MethodVersion)
		req, known := MethodRequirementsFor(methodCode)
		if !known {
			return httpx.Unprocessable("method_not_found", "Методика "+methodCode+" не найдена в каталоге",
				[]httpx.FieldError{{Field: "method_code", Code: "method_not_found", Message: "Выберите методику из каталога"}})
		}
		if methodVersion != 1 {
			return httpx.Unprocessable("unsupported_method_version",
				fmt.Sprintf("Методика %s поддерживает версию 1, запрошена %d", methodCode, methodVersion),
				[]httpx.FieldError{{Field: "method_version", Code: "unsupported_method_version", Message: "Доступна версия 1"}})
		}
		params := mergeMethodParameters(project.MethodParameters, in.Overrides)
		// 1) карточка объекта и (если требует методика) площадь объекта.
		//    Нерассмотренные факты не входят во вход расчёта и не блокируют
		//    его (они важны для отчёта; readiness показывает предупреждение).
		asset, err := primaryAsset(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.Conflict("asset_required", "Заполните карточку объекта перед расчётом")
			}
			return err
		}
		if req.RequiresSubjectArea {
			areaOK := false
			if asset.AreaM2 != nil {
				if a, ok := floatFromAny(*asset.AreaM2); ok && a > 0 {
					areaOK = true
				}
			}
			if !areaOK {
				return httpx.Unprocessable("asset_incomplete",
					"Для выбранной методики нужна корректная площадь объекта оценки (area_m2 > 0)",
					[]httpx.FieldError{{Field: "area_m2", Code: "required", Message: "Укажите площадь объекта оценки"}})
			}
		}
		// 3) обязательные параметры методики (cost.* / income.* / weights/applied).
		if missing := missingMethodParams(methodCode, params); len(missing) > 0 {
			fields := make([]httpx.FieldError, 0, len(missing))
			labels := make([]string, 0, len(missing))
			for _, path := range missing {
				labels = append(labels, ParamLabel(path))
				fields = append(fields, httpx.FieldError{Field: path, Code: "required", Message: ParamLabel(path) + " — обязательный параметр"})
			}
			return httpx.Unprocessable("method_input_required",
				"Не заполнены параметры методики: "+strings.Join(labels, ", "), fields)
		}
		// 4) достаточность и качество аналогов — только если методика их требует.
		cmpRequired, minCmp, cmpRule := comparablesRequirement(methodCode, params)
		if cmpRequired {
			cmp, err := readinessComparableCounts(ctx, tx, p.TenantID, project.ID)
			if err != nil {
				return err
			}
			if cmp.Approved < minCmp {
				code := "comparables_not_approved"
				if cmp.Approved > 0 {
					code = "insufficient_comparables"
				}
				return httpx.Conflict(code,
					fmt.Sprintf("Недостаточно утверждённых аналогов: %d, требуется ≥%d. %s", cmp.Approved, minCmp, cmpRule))
			}
			rows, err := tx.Query(ctx, `SELECT snapshot FROM comparable_snapshots
				WHERE tenant_id = $1 AND project_id = $2 AND status = 'approved'`, p.TenantID, project.ID)
			if err != nil {
				return err
			}
			invalid := 0
			for rows.Next() {
				var raw []byte
				if err := rows.Scan(&raw); err != nil {
					rows.Close()
					return err
				}
				var snap map[string]any
				decodeJSON(raw, &snap)
				if _, _, ok := comparableSnapshotValid(snap); !ok {
					invalid++
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			if invalid > 0 {
				return httpx.Unprocessable("comparable_data_invalid",
					fmt.Sprintf("У %d утверждённых аналогов отсутствует корректная цена или площадь — исправьте выборку", invalid),
					[]httpx.FieldError{{Field: "comparable_rows[]", Code: "invalid_comparable",
						Message: "У утверждённых аналогов должны быть цена > 0 и площадь > 0"}})
			}
		}
		// 5) этап проекта: разрешаем расчёт из любого pre-calculation статуса,
		//    автоматически проходя разрешённые переходы диаграммы. Это не
		//    обходит проверки: readiness уже выполнен выше.
		switch project.Status {
		case domain.StatusCalculating:
		case domain.StatusCalculationReview:
			if err := s.transitionLocked(ctx, tx, p, project, domain.StatusCalculating,
				"project.calculation_rerun", meta, false); err != nil {
				return err
			}
		case domain.StatusDrafting:
			if err := s.transitionLocked(ctx, tx, p, project, domain.StatusCalculationReview,
				"project.calculation_return", meta, false); err != nil {
				return err
			}
			if err := s.transitionLocked(ctx, tx, p, project, domain.StatusCalculating,
				"project.calculation_rerun", meta, false); err != nil {
				return err
			}
		case domain.StatusDraft, domain.StatusEvidenceReview, domain.StatusComparableReview:
			if err := s.advanceToCalculatingLocked(ctx, tx, p, project, "project.calculation_started", meta); err != nil {
				return err
			}
		default:
			return httpx.Conflict("invalid_project_status",
				fmt.Sprintf("Расчёт пока недоступен (статус %s): завершите текущий этап проверки и повторите", project.Status))
		}
		in.MethodCode, in.MethodVersion, in.Overrides = methodCode, methodVersion, params
		input, err := buildCalculationInput(ctx, tx, p.TenantID, project, methodCode, methodVersion, params)
		if err != nil {
			return err
		}
		inputHash, err := domain.InputHash(input)
		if err != nil {
			return err
		}
		// Фиксируем выбранную методику/параметры в проекте (без bump ревизии:
		// они уже вошли в неизменяемый снимок расчёта и не меняют данные).
		if _, err := tx.Exec(ctx, `UPDATE projects SET selected_method_code = $3,
			selected_method_version = $4, method_parameters = $5::jsonb
			WHERE id = $1 AND tenant_id = $2`, project.ID, p.TenantID, methodCode, methodVersion, mustJSON(params)); err != nil {
			return err
		}
		project.SelectedMethodCode, project.SelectedMethodVersion, project.MethodParameters = methodCode, methodVersion, params
		calc, err = scanCalculation(tx.QueryRow(ctx, `
			INSERT INTO calculations (tenant_id, project_id, revision, method_code, method_version,
				input_hash, request_input, status, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8)
			RETURNING `+calculationColumns,
			p.TenantID, project.ID, project.Revision, methodCode, in.MethodVersion,
			inputHash, mustJSON(input), p.ActorID))
		if err != nil {
			return err
		}
		payload := valuationRequestedPayload(calc.ID, methodCode, in.MethodVersion, valuationInput(input))
		j, err := insertJob(ctx, tx, p, NewJob{
			ProjectID:      &project.ID,
			Type:           "valuation",
			InputRevision:  project.Revision,
			RequestType:    "valuation.requested.v1",
			RequestPayload: payload,
			CorrelationID:  meta.CorrelationID,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE calculations SET job_id = $3 WHERE id = $1 AND tenant_id = $2`,
			calc.ID, p.TenantID, j.ID); err != nil {
			return err
		}
		calc.JobID = &j.ID
		env, err := evt.New("valuation.requested.v1", payload,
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
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "calculation.requested",
			TargetType: "calculation", TargetID: calc.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{
				"method_code": methodCode, "method_version": in.MethodVersion,
				"input_hash": inputHash, "revision": project.Revision, "job_id": j.ID.String(),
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
	return job, calc, nil
}

// approvedComparablesForDraft возвращает утверждённые аналоги в плоском виде,
// пригодном для детерминированного генератора черновика (ожидает поля
// address/price/area_m2/price_per_m2/observed_at на верхнем уровне элемента).
func approvedComparablesForDraft(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID) ([]any, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, coalesce(observation_id, ''), source, coalesce(source_url, ''),
		       coalesce(to_char(observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		       selection_reason, snapshot, coalesce(rank, 0)
		FROM comparable_snapshots
		WHERE tenant_id = $1 AND project_id = $2 AND status = 'approved'
		ORDER BY coalesce(rank, 1000000), created_at`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []any{}
	for rows.Next() {
		var id uuid.UUID
		var observationID, source, sourceURL, observedAt, reason string
		var snap []byte
		var rank int
		if err := rows.Scan(&id, &observationID, &source, &sourceURL, &observedAt, &reason, &snap, &rank); err != nil {
			return nil, err
		}
		var snapshotObj map[string]any
		decodeJSON(snap, &snapshotObj)
		item := map[string]any{
			"id": id, "observation_id": observationID, "source": source,
			"selection_reason": reason,
		}
		if sourceURL != "" {
			item["source_url"] = sourceURL
		}
		if observedAt != "" {
			item["observed_at"] = observedAt
		}
		if rank > 0 {
			item["rank"] = rank
		}
		for _, key := range []string{"address", "price", "currency", "price_kind", "deal_type",
			"area_m2", "price_per_m2", "property_type"} {
			if v, ok := snapshotObj[key]; ok && v != nil {
				if _, exists := item[key]; !exists {
					item[key] = v
				}
			}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// buildCalculationInput собирает полный неизменяемый вход расчёта.
func buildCalculationInput(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, project *Project,
	methodCode string, methodVersion int, overrides map[string]any) (map[string]any, error) {

	asset, err := primaryAsset(ctx, tx, tenantID, project.ID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.Conflict("asset_required", "Заполните карточку объекта перед расчётом")
		}
		return nil, err
	}
	valuationDate, err := valuationDateFor(ctx, tx, tenantID, project.ID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	input := map[string]any{
		"project": map[string]any{
			"id": project.ID, "code": project.Code, "title": project.Title,
			"revision": project.Revision,
		},
		"asset":          assetForInput(asset),
		"valuation_date": nil,
		"method":         map[string]any{"code": methodCode, "version": methodVersion},
		"parameters":     orEmptyMap(overrides),
	}
	if valuationDate != nil {
		input["valuation_date"] = *valuationDate
	}
	var purpose, valueType, customer, restrictions, basis string
	err = tx.QueryRow(ctx, `
		SELECT purpose, value_type, customer, restrictions, basis FROM assignments
		WHERE tenant_id = $1 AND project_id = $2`, tenantID, project.ID).
		Scan(&purpose, &valueType, &customer, &restrictions, &basis)
	if err == nil {
		input["assignment"] = map[string]any{
			"purpose": purpose, "value_type": valueType, "valuation_date": valuationDate,
			"customer": customer, "restrictions": restrictions, "basis": basis,
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	rows, err := tx.Query(ctx, `
		SELECT id, coalesce(observation_id, ''), source, coalesce(source_url, ''),
		       to_char(observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), selection_reason, snapshot, rank
		FROM comparable_snapshots
		WHERE tenant_id = $1 AND project_id = $2 AND status = 'approved'
		ORDER BY coalesce(rank, 1000000), created_at`, tenantID, project.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	comparables := []any{}
	for rows.Next() {
		var id uuid.UUID
		var observationID, source, sourceURL, observedAt, reason string
		var snapshot []byte
		var rank *int
		if err := rows.Scan(&id, &observationID, &source, &sourceURL, &observedAt, &reason, &snapshot, &rank); err != nil {
			return nil, err
		}
		var snapshotObj map[string]any
		decodeJSON(snapshot, &snapshotObj)
		item := map[string]any{
			"id": id, "observation_id": observationID, "source": source,
			"selection_reason": reason, "snapshot": snapshotObj,
		}
		if sourceURL != "" {
			item["source_url"] = sourceURL
		}
		if observedAt != "" {
			item["observed_at"] = observedAt
		}
		if rank != nil {
			item["rank"] = *rank
		}
		// Корректировки передаются в составе снимка аналога: core их не
		// вычисляет и не изменяет (владелец методики — valuation).
		if adj, ok := snapshotObj["adjustments"]; ok {
			item["adjustments"] = adj
		}
		comparables = append(comparables, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	input["comparables"] = comparables
	return input, nil
}

func assetForInput(asset *Asset) map[string]any {
	out := map[string]any{
		"id": asset.ID, "kind": asset.Kind, "address": asset.Address,
		"region": asset.Region, "city": asset.City, "cadastral_no": asset.CadastralNo,
		"floors": asset.Floors, "year_built": asset.YearBuilt,
		"walls": asset.Walls, "condition": asset.Condition,
		"attributes": orEmptyMap(asset.Attributes),
	}
	if asset.AreaM2 != nil {
		out["area_m2"] = *asset.AreaM2
	}
	if asset.Lat != nil {
		out["lat"] = *asset.Lat
	}
	if asset.Lon != nil {
		out["lon"] = *asset.Lon
	}
	return out
}

// ListCalculations возвращает историю расчётов проекта.
func (s *Store) ListCalculations(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) ([]Calculation, error) {
	out := []Calculation{}
	err := s.WithProject(ctx, p, projectID, "calculation.list", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			rows, err := tx.Query(ctx, `SELECT `+calculationColumns+`
				FROM calculations WHERE tenant_id = $1 AND project_id = $2
				ORDER BY created_at DESC, id DESC`, p.TenantID, project.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				c, err := scanCalculation(rows)
				if err != nil {
					return err
				}
				c.IsStale = c.Revision != project.Revision
				c.ProjectRevision = project.Revision
				out = append(out, *c)
			}
			return rows.Err()
		})
	return out, err
}

// ApproveCalculation утверждает расчёт ревизии: требует утверждённых фактов и
// аналогов этой же ревизии; старые версии не перезаписываются.
func (s *Store) ApproveCalculation(ctx context.Context, p Principal, projectID, calculationID uuid.UUID,
	comment string, meta RequestMeta) (*Calculation, error) {

	var result *Calculation
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "calculation.approve", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		calc, err := scanCalculation(tx.QueryRow(ctx, `SELECT `+calculationColumns+`
			FROM calculations WHERE id = $1 AND tenant_id = $2 AND project_id = $3 FOR UPDATE`,
			calculationID, p.TenantID, project.ID))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
					ActorID: &p.ActorID, ProjectID: &project.ID, Action: "calculation.not_found",
					TargetType: "calculation", TargetID: calculationID.String(), Result: "denied",
					RequestID: meta.RequestID, IP: meta.IP,
				})
				apiErr = httpx.NotFound("calculation_not_found", "Расчёт не найден")
				return nil
			}
			return err
		}
		if calc.Revision != project.Revision {
			return httpx.Conflict("stale_calculation",
				fmt.Sprintf("Расчёт сделан для ревизии %d, текущая ревизия %d: требуется новый расчёт",
					calc.Revision, project.Revision))
		}
		if calc.Status == "superseded" || calc.Status == "failed" {
			return httpx.Conflict("calculation_not_approvable",
				"Расчёт устарел или завершился ошибкой и не может быть утверждён")
		}
		if calc.Status == "pending" {
			return httpx.Conflict("calculation_not_ready", "Расчёт ещё не завершён")
		}
		// Требования к фактам/аналогам зависят от методики расчёта:
		// cost/income не требуют аналогов; combined — только при applied.comp.
		if err := requireApprovedEvidenceAndComparablesForMethod(ctx, tx, p.TenantID, project.ID,
			calc.MethodCode, methodParamsFromRequestInput(calc.RequestInput)); err != nil {
			return err
		}
		if project.Status != domain.StatusCalculationReview && project.Status != domain.StatusDrafting {
			return httpx.Conflict("invalid_project_status",
				fmt.Sprintf("Утверждение расчёта возможно на этапе CALCULATION_REVIEW (текущий %s)", project.Status))
		}
		updated, err := scanCalculation(tx.QueryRow(ctx, `
			UPDATE calculations SET status = 'approved', approved_by = $3, approved_at = now()
			WHERE id = $1 AND tenant_id = $2 RETURNING `+calculationColumns,
			calc.ID, p.TenantID, p.ActorID))
		if err != nil {
			if isImmutableViolation(err) {
				return httpx.Conflict("calculation_immutable", "Утверждённый расчёт изменять нельзя")
			}
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO reviews (tenant_id, project_id, revision, subject_type, subject_id,
				decision, comment, reviewer_id)
			VALUES ($1, $2, $3, 'calculation', $4, 'approved', $5, $6)`,
			p.TenantID, project.ID, project.Revision, calc.ID, comment, p.ActorID); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "calculation.approved",
			TargetType: "calculation", TargetID: calc.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{
				"input_hash": calc.InputHash, "revision": calc.Revision, "comment": comment,
			},
		}); err != nil {
			return err
		}
		if err := s.transitionLocked(ctx, tx, p, project, domain.StatusDrafting,
			"project.calculation_approved", meta, false); err != nil {
			return err
		}
		result = updated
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

// ------------------------------------------------------------------ черновики

const draftColumns = `id, tenant_id, project_id, revision, status, sections, evidence_refs,
	generator, model_version, template_code, edit_reason, job_id, created_at, updated_at`

func scanDraft(row pgx.Row) (*Draft, error) {
	var d Draft
	var sections []byte
	err := row.Scan(&d.ID, &d.TenantID, &d.ProjectID, &d.Revision, &d.Status, &sections,
		&d.EvidenceRefs, &d.Generator, &d.ModelVersion, &d.TemplateCode, &d.EditReason,
		&d.JobID, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, err
	}
	decodeJSON(sections, &d.Sections)
	if d.Sections == nil {
		d.Sections = []domain.DraftSectionInput{}
	}
	return &d, nil
}

// RequestDraft создаёт черновик и команду генерации через intelligence.
func (s *Store) RequestDraft(ctx context.Context, p Principal, projectID uuid.UUID,
	templateCode string, allowLLM bool, meta RequestMeta) (*Job, *Draft, error) {

	var job *Job
	var draft *Draft
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "draft.request", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		if project.Status == domain.StatusArchived {
			return httpx.Conflict("project_archived", "Проект в архиве: генерация запрещена")
		}
		switch project.Status {
		case domain.StatusDrafting:
		case domain.StatusValidating, domain.StatusReportReview:
			if err := s.transitionLocked(ctx, tx, p, project, domain.StatusDrafting,
				"project.draft_regenerated", meta, false); err != nil {
				return err
			}
		default:
			return httpx.Conflict("invalid_project_status",
				fmt.Sprintf("Черновик формируется после утверждения расчёта (текущий статус %s)", project.Status))
		}
		calc, err := approvedCalculation(ctx, tx, p.TenantID, project.ID, project.Revision)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.Conflict("calculation_not_approved",
					"Нет утверждённого расчёта текущей ревизии: черновик нельзя сформировать")
			}
			return err
		}
		if templateCode == "" {
			templateCode = "default"
		}
		draft, err = scanDraft(tx.QueryRow(ctx, `
			INSERT INTO drafts (tenant_id, project_id, revision, status, generator, template_code, created_by)
			VALUES ($1, $2, $3, 'draft', 'deterministic', $4, $5)
			RETURNING `+draftColumns,
			p.TenantID, project.ID, project.Revision, templateCode, p.ActorID))
		if err != nil {
			return err
		}
		facts, evidenceIDs, err := approvedFacts(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			return err
		}
		calcPayload := map[string]any{
			"id": calc.ID, "input_hash": calc.InputHash, "method_code": calc.MethodCode,
			"method_version": calc.MethodVersion, "result": calc.Result,
		}
		// Утверждённые аналоги нужны разделу «Аналоги» и обоснованию в
		// черновике; intelligence берёт их из calculation.comparables.
		approvedComps, err := approvedComparablesForDraft(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			return err
		}
		if len(approvedComps) > 0 {
			calcPayload["comparables"] = approvedComps
		}
		payload := generationRequestedPayload(draft.ID, templateCode, facts, calcPayload,
			map[string]any{"revision": project.Revision, "evidence_ids": evidenceIDs}, allowLLM)
		j, err := insertJob(ctx, tx, p, NewJob{
			ProjectID:      &project.ID,
			Type:           "draft.generate",
			InputRevision:  project.Revision,
			RequestType:    "generation.requested.v1",
			RequestPayload: payload,
			CorrelationID:  meta.CorrelationID,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE drafts SET job_id = $3 WHERE id = $1 AND tenant_id = $2`,
			draft.ID, p.TenantID, j.ID); err != nil {
			return err
		}
		env, err := evt.New("generation.requested.v1", payload,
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
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "draft.requested",
			TargetType: "draft", TargetID: draft.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{
				"template_code": templateCode, "allow_llm": allowLLM,
				"revision": project.Revision, "job_id": j.ID.String(),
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
	return job, draft, nil
}

// ListDrafts возвращает черновики проекта.
func (s *Store) ListDrafts(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) ([]Draft, error) {
	out := []Draft{}
	err := s.WithProject(ctx, p, projectID, "draft.list", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			rows, err := tx.Query(ctx, `SELECT `+draftColumns+`
				FROM drafts WHERE tenant_id = $1 AND project_id = $2
				ORDER BY created_at DESC, id DESC`, p.TenantID, project.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				d, err := scanDraft(rows)
				if err != nil {
					return err
				}
				out = append(out, *d)
			}
			return rows.Err()
		})
	return out, err
}

// UpdateDraft сохраняет ручную правку разделов; неизвестные evidence_id
// отклоняются, причина правки обязательна.
func (s *Store) UpdateDraft(ctx context.Context, p Principal, projectID, draftID uuid.UUID,
	sections []domain.DraftSectionInput, reason string, expectedRevision *int, meta RequestMeta) (*Draft, error) {

	var result *Draft
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "draft.updated", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		if expectedRevision != nil && *expectedRevision != project.Revision {
			apiErr = revisionConflict(*expectedRevision, project.Revision)
			return nil
		}
		if project.Status == domain.StatusArchived {
			return httpx.Conflict("project_archived", "Проект в архиве: изменения запрещены")
		}
		draft, err := scanDraft(tx.QueryRow(ctx, `SELECT `+draftColumns+`
			FROM drafts WHERE id = $1 AND tenant_id = $2 AND project_id = $3 FOR UPDATE`,
			draftID, p.TenantID, project.ID))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
					ActorID: &p.ActorID, ProjectID: &project.ID, Action: "draft.not_found",
					TargetType: "draft", TargetID: draftID.String(), Result: "denied",
					RequestID: meta.RequestID, IP: meta.IP,
				})
				apiErr = httpx.NotFound("draft_not_found", "Черновик не найден")
				return nil
			}
			return err
		}
		if strings.TrimSpace(reason) == "" {
			return httpx.Unprocessable("reason_required", "Ручная правка требует причины",
				[]httpx.FieldError{{Field: "reason", Code: "required",
					Message: "Укажите причину ручной правки текста"}})
		}
		// Неизвестные evidence_id отклоняются.
		allIDs := map[string]struct{}{}
		for _, s := range sections {
			for _, id := range s.EvidenceIDs {
				allIDs[id] = struct{}{}
			}
		}
		ids := make([]uuid.UUID, 0, len(allIDs))
		var fieldErrors []httpx.FieldError
		for _, raw := range sortedKeys(allIDs) {
			id, err := uuid.Parse(raw)
			if err != nil {
				fieldErrors = append(fieldErrors, httpx.FieldError{
					Field: "sections.evidence_ids", Code: "invalid_uuid",
					Message: "Ссылка на факт должна быть UUID: " + raw,
				})
				continue
			}
			ids = append(ids, id)
		}
		if len(fieldErrors) > 0 {
			return httpx.Unprocessable("invalid_evidence_refs", "Некорректные ссылки на факты", fieldErrors)
		}
		if len(ids) > 0 {
			var found int
			if err := tx.QueryRow(ctx, `
				SELECT count(*) FROM evidence
				WHERE tenant_id = $1 AND project_id = $2 AND id = ANY($3::uuid[])`,
				p.TenantID, project.ID, ids).Scan(&found); err != nil {
				return err
			}
			if found != len(ids) {
				return httpx.Unprocessable("unknown_evidence_refs",
					"Черновик ссылается на несуществующие или чужие факты",
					[]httpx.FieldError{{Field: "sections.evidence_ids", Code: "unknown",
						Message: fmt.Sprintf("Найдено %d из %d указанных фактов", found, len(ids))}})
			}
		}
		updated, err := scanDraft(tx.QueryRow(ctx, `
			UPDATE drafts SET sections = $3, evidence_refs = $4, edit_reason = $5
			WHERE id = $1 AND tenant_id = $2 RETURNING `+draftColumns,
			draft.ID, p.TenantID, mustJSON(sections), ids, reason))
		if err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "draft.edited",
			TargetType: "draft", TargetID: draft.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{
				"reason": reason, "sections": len(sections),
				"evidence_refs": len(ids), "revision": project.Revision,
			},
		}); err != nil {
			return err
		}
		result = updated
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

// approvedCalculation возвращает утверждённый расчёт ревизии.
func approvedCalculation(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID, revision int) (*Calculation, error) {
	return scanCalculation(tx.QueryRow(ctx, `SELECT `+calculationColumns+`
		FROM calculations
		WHERE tenant_id = $1 AND project_id = $2 AND revision = $3 AND status = 'approved'
		ORDER BY approved_at DESC LIMIT 1`, tenantID, projectID, revision))
}

// approvedFacts возвращает подтверждённые факты и их идентификаторы.
func approvedFacts(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID) ([]map[string]any, []string, error) {
	rows, err := tx.Query(ctx, `SELECT `+evidenceColumns+`
		FROM evidence WHERE tenant_id = $1 AND project_id = $2 AND review_status = 'approved'
		ORDER BY field_key, created_at`, tenantID, projectID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	facts := []map[string]any{}
	ids := []string{}
	for rows.Next() {
		e, err := scanEvidence(rows)
		if err != nil {
			return nil, nil, err
		}
		fact := map[string]any{
			"evidence_id": e.ID.String(), "field_key": e.FieldKey, "label": e.Label,
			"value_type": e.ValueType, "unit": e.Unit, "currency": e.Currency,
			"source_type": e.SourceType,
			// Генератор intelligence принимает только утверждённые факты;
			// статус передаётся явно (выборка уже отфильтрована по approved).
			"review_status": "approved",
		}
		switch e.ValueType {
		case "string", "enum":
			if e.ValueText != nil {
				fact["value_text"] = *e.ValueText
			}
		case "number", "money":
			if e.ValueNum != nil {
				fact["value_num"] = *e.ValueNum
			}
		case "date":
			if e.ValueDate != nil {
				fact["value_date"] = *e.ValueDate
			}
		case "bool":
			if e.ValueBool != nil {
				fact["value_bool"] = *e.ValueBool
			}
		}
		facts = append(facts, fact)
		ids = append(ids, e.ID.String())
	}
	return facts, ids, rows.Err()
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// valuationInput переводит полный снимок core в контракт Valuation Service
// (плоская схема: subject_area_m2, comparable_rows, weights/applied/...).
// Полный снимок остаётся в core (request_input) и в отчёте; valuation получает
// только те поля, которые описаны его методикой.
func valuationInput(snapshot map[string]any) map[string]any {
	out := map[string]any{"currency": "RUB"}
	if asset, ok := snapshot["asset"].(map[string]any); ok {
		if v, ok := asset["area_m2"]; ok && v != nil {
			out["subject_area_m2"] = v
		}
	}
	if v, ok := snapshot["valuation_date"]; ok && v != nil {
		if s, ok := v.(string); ok && s != "" {
			out["valuation_date"] = s
		}
	}
	// Переопределения пользователя (веса, подходы, параметры доходного/
	// затратного) передаются как есть: их проверяет valuation.
	if params, ok := snapshot["parameters"].(map[string]any); ok {
		for k, v := range params {
			switch k {
			case "weights", "applied", "income", "cost", "ncs":
				out[k] = v
			}
		}
	}
	rows := []any{}
	if comps, ok := snapshot["comparables"].([]any); ok {
		for _, c := range comps {
			m, ok := c.(map[string]any)
			if !ok {
				continue
			}
			row := map[string]any{"weight": "1"}
			if v, ok := m["id"]; ok {
				row["id"] = fmt.Sprint(v)
			}
			if v, ok := m["source"]; ok {
				row["source"] = v
			}
			if snap, ok := m["snapshot"].(map[string]any); ok {
				if v, ok := snap["weight"]; ok && v != nil && fmt.Sprint(v) != "" {
					row["weight"] = fmt.Sprint(v)
				}
				if v, ok := snap["price"]; ok && v != nil {
					row["price"] = v
				}
				if v, ok := snap["area_m2"]; ok && v != nil {
					row["area_m2"] = v
				}
				if v, ok := snap["address"]; ok && v != nil {
					row["name"] = v
				}
			}
			if adj, ok := m["adjustments"].(map[string]any); ok {
				if v, ok := adj["torg_pct"]; ok {
					row["adj_torg_pct"] = v
				}
				if v, ok := adj["loc_pct"]; ok {
					row["adj_loc_pct"] = v
				}
				if v, ok := adj["rep_pct"]; ok {
					row["adj_rep_pct"] = v
				}
				if v, ok := adj["flr_pct"]; ok {
					row["adj_flr_pct"] = v
				}
				// Допускаем короткие коды из контракта (torg/loc/rep/flr).
				for short, dest := range map[string]string{
					"torg": "adj_torg_pct", "loc": "adj_loc_pct",
					"rep": "adj_rep_pct", "flr": "adj_flr_pct",
				} {
					if v, ok := adj[short]; ok {
						row[dest] = v
					}
				}
			} else if arr, ok := m["adjustments"].([]any); ok {
				// Контрактный формат: [{code:"torg", percent:"-4.0"}, ...].
				for _, rawAdj := range arr {
					am, ok := rawAdj.(map[string]any)
					if !ok {
						continue
					}
					code := strings.ToLower(strings.TrimSpace(fmt.Sprint(am["code"])))
					var dest string
					switch code {
					case "torg", "adj_torg_pct":
						dest = "adj_torg_pct"
					case "loc", "adj_loc_pct":
						dest = "adj_loc_pct"
					case "rep", "adj_rep_pct":
						dest = "adj_rep_pct"
					case "flr", "adj_flr_pct":
						dest = "adj_flr_pct"
					default:
						continue
					}
					if v, ok := am["percent"]; ok {
						row[dest] = v
					} else if v, ok := am["value"]; ok {
						row[dest] = v
					}
				}
			}
			rows = append(rows, row)
		}
	}
	if len(rows) > 0 {
		out["comparable_rows"] = rows
	}
	return out
}
