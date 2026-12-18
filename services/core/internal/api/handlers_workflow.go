package api

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/store"
)

// ---------------------------------------------------- методика и готовность

func (s *Server) handleSetProjectMethod(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in store.MethodSelectionInput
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
	project, err := s.store.SetProjectMethod(r.Context(), p, projectID, in, meta)
	if err != nil {
		s.failRevisionAware(w, r, err, rev != nil)
		return
	}
	respond(w, http.StatusOK, project)
}

func (s *Server) handleProjectReadiness(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in store.ReadinessRequest
	if r.ContentLength != 0 {
		if err := decodeBody(r, &in); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	preview, err := s.store.PreviewCalculation(r.Context(), p, projectID, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.applyValuationValidation(r, p, preview)
	respond(w, http.StatusOK, preview.Readiness)
}

// applyValuationValidation вызывает valuation validate для подготовленного
// входа и накладывает результат на readiness. Ошибки самого сервиса не
// маскируются под «готов»: ready снимается с понятным предупреждением.
func (s *Server) applyValuationValidation(r *http.Request, p authz.Principal, preview *store.CalculationPreview) {
	if preview == nil || !preview.HasInput || preview.Input == nil || preview.ValuationInput == nil {
		return
	}
	body := map[string]any{
		"method_code":    preview.MethodCode,
		"method_version": preview.MethodVersion,
		"input":          preview.ValuationInput,
	}
	resp, err := s.valuation.ValuationValidate(r.Context(), p, body)
	valid := false
	warnings := []string{}
	if err == nil {
		valid = true
		if raw, ok := resp["warnings"].([]any); ok {
			for _, w := range raw {
				if str, ok := w.(string); ok {
					warnings = append(warnings, str)
				}
			}
		}
	}
	store.ApplyValuationValidation(&preview.Readiness, valid, warnings, err)
	if err != nil {
		var he *httpx.Error
		if errors.As(err, &he) && he.Status >= 500 {
			// Сервис проверки недоступен — не выдаём ложную готовность.
			preview.Readiness.Ready = false
			if preview.Readiness.ValidationError == "" {
				preview.Readiness.ValidationError = "Сервис проверки расчётов временно недоступен"
			}
			preview.Readiness.Warnings = append(preview.Readiness.Warnings,
				"Сервис valuation недоступен: проверка входных данных не выполнена. Повторите позже.")
			preview.Readiness.Summary = "Расчёт недоступен: сервис проверки входных данных временно недоступен."
		}
	}
}

func (s *Server) handleBulkComparables(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in store.ComparableBulkInput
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
	if in.ExpectedRevision == nil {
		s.fail(w, r, httpx.Unprocessable("expected_revision_required",
			"Укажите expected_revision для защиты от конкурентных изменений",
			[]httpx.FieldError{{Field: "expected_revision", Code: "required", Message: "Укажите ожидаемую ревизию проекта"}}))
		return
	}
	res, err := s.store.BulkDecideComparables(r.Context(), p, projectID, in, meta)
	if err != nil {
		s.failRevisionAware(w, r, err, rev != nil)
		return
	}
	respond(w, http.StatusOK, res)
}

func (s *Server) handleFinishComparables(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in store.FinishSelectionInput
	if r.ContentLength != 0 {
		if err := decodeBody(r, &in); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	rev, err := ifMatchRevision(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rev != nil {
		in.ExpectedRevision = rev
	}
	res, err := s.store.FinishComparableSelection(r.Context(), p, projectID, in, meta)
	if err != nil {
		s.failRevisionAware(w, r, err, rev != nil)
		return
	}
	respond(w, http.StatusOK, res)
}

// ---------------------------------------------------- каталог методик

// handleKnowledgeMethods проксирует методы valuation и добавляет к каждому
// workflow-требования (зависимость от аналогов, минимальное количество, inputs,
// ограничения применимости). Формула/спека методики остаётся в valuation.
func (s *Server) handleKnowledgeMethods(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	var upstream map[string]any
	if err := s.valuation.GetJSON(r.Context(), p, "/internal/v1/methods", r.URL.Query(), &upstream); err != nil {
		s.fail(w, r, err)
		return
	}
	items, _ := upstream["items"].([]any)
	enriched := make([]any, 0, len(items))
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if code, ok := item["code"].(string); ok {
			if req, known := store.MethodRequirementsFor(code); known {
				item["requirements"] = req
				item["requirements_version"] = store.RequirementsVersion
			}
		}
		enriched = append(enriched, item)
	}
	out := map[string]any{
		"items":                enriched,
		"requirements_version": store.RequirementsVersion,
		"default_method_code":  store.MethodComparative,
	}
	respond(w, http.StatusOK, out)
}

var _ = uuid.Nil
