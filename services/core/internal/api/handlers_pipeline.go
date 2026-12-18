package api

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
	"ocenka/services/core/internal/store"
)

// ------------------------------------------------------------- аналоги

func (s *Server) handleListComparables(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.store.ListComparables(r.Context(), p, projectID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleSearchComparables(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		AsOf    string         `json:"as_of,omitempty"`
		RadiusM *int           `json:"radius_m,omitempty"`
		Limit   *int           `json:"limit,omitempty"`
		Filters map[string]any `json:"filters,omitempty"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	if body.RadiusM != nil && (*body.RadiusM < 0 || *body.RadiusM > 100000) {
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Некорректный радиус",
			[]httpx.FieldError{{Field: "radius_m", Code: "out_of_range",
				Message: "Радиус поиска: 0…100000 метров"}}))
		return
	}
	if body.Limit != nil && (*body.Limit < 1 || *body.Limit > 200) {
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Некорректный лимит",
			[]httpx.FieldError{{Field: "limit", Code: "out_of_range",
				Message: "Количество кандидатов: 1…200"}}))
		return
	}
	var asOf *string
	if body.AsOf != "" {
		asOf = &body.AsOf
	}
	job, err := s.store.SearchComparables(r.Context(), p, projectID, body.Filters,
		body.RadiusM, body.Limit, asOf, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusAccepted, map[string]any{"job_id": job.ID, "status": job.Status})
}

func (s *Server) handleCreateComparable(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in domain.ComparableCreateInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rev, err := ifMatchRevision(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rev != nil {
		in.ExpectedRevision = rev
	}
	if err := in.Validate(); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	comp, err := s.store.CreateComparable(r.Context(), p, projectID, in, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusCreated, comp)
}

func (s *Server) handleDecideComparable(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	comparableID, err := pathUUID(r, "comparable_id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in domain.ComparableDecisionInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rev, err := ifMatchRevision(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rev != nil {
		in.ExpectedRevision = rev
	}
	if err := in.Validate(); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	comp, err := s.store.DecideComparable(r.Context(), p, projectID, comparableID, in, meta)
	if err != nil {
		s.failRevisionAware(w, r, err, rev != nil)
		return
	}
	respond(w, http.StatusOK, comp)
}

// ------------------------------------------------------------- расчёты

func (s *Server) handleListCalculations(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.store.ListCalculations(r.Context(), p, projectID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRequestCalculation(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in store.CalculationRequest
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rev, err := ifMatchRevision(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rev != nil {
		in.ExpectedRevision = rev
	}
	if in.MethodVersion < 0 {
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Некорректная версия методики",
			[]httpx.FieldError{{Field: "method_version", Code: "out_of_range",
				Message: "Версия методики должна быть положительной"}}))
		return
	}
	// Серверная проверка готовности до создания задания: нельзя обойти
	// ограничения UI прямым запросом. readiness зависит от методики.
	preview, err := s.store.PreviewCalculation(r.Context(), p, projectID, store.ReadinessRequest{
		MethodCode: in.MethodCode, MethodVersion: in.MethodVersion, Parameters: in.Overrides,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.applyValuationValidation(r, p, preview)
	if !preview.Readiness.Ready {
		fields := make([]httpx.FieldError, 0)
		for _, m := range preview.Readiness.MissingCharacteristics {
			fields = append(fields, httpx.FieldError{Field: "readiness", Code: "missing", Message: m})
		}
		detail := preview.Readiness.Summary
		if preview.Readiness.ValidationPerformed && len(preview.Readiness.DataErrors) > 0 {
			s.fail(w, r, httpx.NewWithFields(http.StatusUnprocessableEntity, "calculation_invalid_input",
				detail+" "+strings.Join(preview.Readiness.DataErrors, "; "), fields))
			return
		}
		s.fail(w, r, httpx.NewWithFields(http.StatusConflict, "calculation_not_ready", detail, fields))
		return
	}
	in.MethodCode = preview.MethodCode
	in.MethodVersion = preview.MethodVersion
	in.Overrides = preview.Parameters
	job, calc, err := s.store.RequestCalculation(r.Context(), p, projectID, in, meta)
	if err != nil {
		s.failRevisionAware(w, r, err, rev != nil)
		return
	}
	respond(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID, "status": job.Status, "calculation_id": calc.ID,
	})
}

func (s *Server) handleApproveCalculation(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	calculationID, err := pathUUID(r, "calculation_id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in domain.ReviewDecisionInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := in.Validate(); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	calc, err := s.store.ApproveCalculation(r.Context(), p, projectID, calculationID, in.Comment, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, calc)
}

// ----------------------------------------------------------- черновики

func (s *Server) handleListDrafts(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.store.ListDrafts(r.Context(), p, projectID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRequestDraft(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		TemplateCode string `json:"template_code,omitempty"`
		AllowLLM     bool   `json:"allow_llm,omitempty"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	job, draft, err := s.store.RequestDraft(r.Context(), p, projectID, body.TemplateCode, body.AllowLLM, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID, "status": job.Status, "draft_id": draft.ID,
	})
}

func (s *Server) handleUpdateDraft(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	draftID, err := pathUUID(r, "draft_id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		Sections         []domain.DraftSectionInput `json:"sections"`
		Reason           string                     `json:"reason,omitempty"`
		ExpectedRevision *int                       `json:"expected_revision,omitempty"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	rev, err := ifMatchRevision(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rev != nil {
		body.ExpectedRevision = rev
	}
	if err := domain.ValidateSections(body.Sections); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	draft, err := s.store.UpdateDraft(r.Context(), p, projectID, draftID, body.Sections,
		body.Reason, body.ExpectedRevision, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, draft)
}

// ------------------------------------------------------------- проверки

func (s *Server) handleListValidations(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.store.ListValidations(r.Context(), p, projectID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRequestValidation(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		DraftID string `json:"draft_id,omitempty"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	var draftID *uuid.UUID
	if body.DraftID != "" {
		id, err := uuid.Parse(body.DraftID)
		if err != nil {
			s.fail(w, r, httpx.Unprocessable("invalid_field", "Некорректный черновик",
				[]httpx.FieldError{{Field: "draft_id", Code: "invalid_uuid", Message: "draft_id должен быть UUID"}}))
			return
		}
		draftID = &id
	}
	job, validation, err := s.store.RequestValidation(r.Context(), p, projectID, draftID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID, "status": job.Status, "validation_id": validation.ID,
	})
}

// --------------------------------------------------------------- review

func (s *Server) handleListReviews(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.store.ListReviews(r.Context(), p, projectID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

// handleCreateReview фиксирует экспертное решение по объекту проекта.
func (s *Server) handleCreateReview(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		SubjectType string `json:"subject_type"`
		SubjectID   string `json:"subject_id"`
		Decision    string `json:"decision"`
		Comment     string `json:"comment,omitempty"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	requiredPerm := ""
	switch body.SubjectType {
	case "evidence":
		requiredPerm = domain.PermEvidenceApprove
	case "comparable":
		requiredPerm = domain.PermComparableApprove
	case "calculation":
		requiredPerm = domain.PermCalculationApprove
	case "draft", "report":
		requiredPerm = domain.PermReportFinalize
	default:
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Некорректный тип объекта",
			[]httpx.FieldError{{Field: "subject_type", Code: "invalid_value",
				Message: "Тип: evidence, comparable, calculation, draft или report"}}))
		return
	}
	if !p.Has(requiredPerm) {
		s.auditDenied(r.Context(), p, meta, "permission_denied", requiredPerm)
		s.fail(w, r, httpx.Forbidden("permission_denied", "Недостаточно прав: "+requiredPerm))
		return
	}
	subjectID, err := uuid.Parse(body.SubjectID)
	if err != nil {
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Некорректный объект экспертизы",
			[]httpx.FieldError{{Field: "subject_id", Code: "invalid_uuid", Message: "subject_id должен быть UUID"}}))
		return
	}
	if body.Decision != "approved" && body.Decision != "rejected" {
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Некорректное решение",
			[]httpx.FieldError{{Field: "decision", Code: "invalid_value",
				Message: "Решение должно быть approved или rejected"}}))
		return
	}
	if len([]rune(body.Comment)) > 2000 {
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Слишком длинный комментарий",
			[]httpx.FieldError{{Field: "comment", Code: "too_long",
				Message: "Комментарий не должен превышать 2000 символов"}}))
		return
	}
	review, err := s.store.CreateReview(r.Context(), p, projectID, body.SubjectType,
		subjectID, body.Decision, body.Comment, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusCreated, review)
}

// handleFinalize утверждает или отклоняет ревизию проекта.
func (s *Server) handleFinalize(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		ExpectedRevision     *int     `json:"expected_revision,omitempty"`
		Comment              string   `json:"comment,omitempty"`
		Decision             string   `json:"decision,omitempty"`
		AcknowledgedFindings []string `json:"acknowledged_findings,omitempty"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	if body.ExpectedRevision == nil || *body.ExpectedRevision < 1 {
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Укажите ревизию",
			[]httpx.FieldError{{Field: "expected_revision", Code: "required",
				Message: "Укажите expected_revision для защиты от потери правок"}}))
		return
	}
	decision := body.Decision
	if decision == "" {
		decision = "approved"
	}
	if decision != "approved" && decision != "rejected" {
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Некорректное решение",
			[]httpx.FieldError{{Field: "decision", Code: "invalid_value",
				Message: "Решение должно быть approved или rejected"}}))
		return
	}
	job, report, review, err := s.store.Finalize(r.Context(), p, projectID, store.FinalizeInput{
		Decision: decision, Comment: body.Comment,
		AcknowledgedFindings: body.AcknowledgedFindings,
	}, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if decision == "rejected" {
		respond(w, http.StatusOK, review)
		return
	}
	respond(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID, "status": job.Status, "report_id": report.ID,
	})
}

// -------------------------------------------------------------- отчёты

func (s *Server) handleListReports(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.store.ListReports(r.Context(), p, projectID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRequestReport(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		Formats []string `json:"formats,omitempty"`
		Stage   string   `json:"stage,omitempty"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	for _, format := range body.Formats {
		if format != "docx" && format != "pdf" && format != "xlsx" {
			s.fail(w, r, httpx.Unprocessable("invalid_field", "Недопустимый формат",
				[]httpx.FieldError{{Field: "formats", Code: "invalid_value",
					Message: "Форматы: docx, pdf, xlsx"}}))
			return
		}
	}
	if body.Stage != "" && body.Stage != "draft" && body.Stage != "final" {
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Недопустимый этап отчёта",
			[]httpx.FieldError{{Field: "stage", Code: "invalid_value",
				Message: "Этап: draft или final"}}))
		return
	}
	job, report, err := s.store.RequestReport(r.Context(), p, projectID, body.Formats, body.Stage, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID, "status": job.Status, "report_id": report.ID,
	})
}

// handleReportArtifact отдаёт файл отчёта только после проверки прав:
// метаданные из core, содержимое — потоком из report internal API.
func (s *Server) handleReportArtifact(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	reportID, err := pathUUID(r, "report_id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	format := r.PathValue("format")
	if format != "docx" && format != "pdf" && format != "xlsx" {
		s.fail(w, r, httpx.BadRequest("invalid_format", "Формат артефакта: docx, pdf или xlsx"))
		return
	}
	artifact, err := s.store.Artifact(r.Context(), p, projectID, reportID, format, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	upstreamPath := fmt.Sprintf("/internal/v1/reports/%s/artifacts/%s", url.PathEscape(reportID.String()), format)
	resp, err := s.report.Forward(r.Context(), p, http.MethodGet, upstreamPath, nil, nil, "", nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		s.fail(w, r, httpx.New(http.StatusBadGateway, "report_artifact_unavailable",
			"Сервис отчётов не отдал артефакт"))
		return
	}
	mime := artifact.Mime
	if mime == "" {
		mime = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=%q", "report-"+reportID.String()+"."+format))
	w.Header().Set("ETag", `"`+artifact.Sha256+`"`)
	if artifact.SizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(artifact.SizeBytes, 10))
	}
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, io.LimitReader(resp.Body, 256<<20)); err != nil {
		s.log.Warn("artifact stream failed", "error", err)
	}
}
