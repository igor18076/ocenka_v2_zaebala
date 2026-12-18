package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/valuation/internal/methodology"
	"ocenka/services/valuation/internal/numeric"
	"ocenka/services/valuation/internal/store"
)

// handleMethods возвращает каталог методик с версиями и спецификациями.
func (s *Server) handleMethods(w http.ResponseWriter, r *http.Request) {
	records, err := s.store.Methods(r.Context())
	if err != nil {
		s.writeFault(w, r, err)
		return
	}
	resp := methodsResponse{Items: make([]methodDTO, 0, len(records))}
	for _, rec := range records {
		resp.Items = append(resp.Items, toMethodDTO(rec))
	}
	httpx.JSON(w, http.StatusOK, resp)
}

// handleMethod возвращает одну методику по коду.
func (s *Server) handleMethod(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if strings.TrimSpace(code) == "" {
		httpx.WriteError(w, r, httpx.BadRequest("method_code_required", "method code is required"))
		return
	}
	rec, err := s.store.Method(r.Context(), code)
	if err != nil {
		s.writeFault(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toMethodDTO(rec))
}

// handleNCSTables возвращает метаданные всех таблиц НЦС.
func (s *Server) handleNCSTables(w http.ResponseWriter, r *http.Request) {
	metas := s.engine.Tables().Meta()
	items := make([]ncsTableMetaDTO, 0, len(metas))
	for _, m := range metas {
		items = append(items, ncsTableMetaDTO{
			Key: m.Key, ID: m.ID, Title: m.Title, ShortTitle: m.ShortTitle,
			TargetField: m.TargetField, Source: m.Source, Columns: m.Columns,
			RowCount: m.RowCount, ValueColumn: m.ValueColumn,
			ValueMultiplier: m.ValueMultiplier, RateCodeColumn: m.RateCodeColumn,
			PowerColumn: m.PowerColumn, RowKeyColumn: m.RowKeyColumn,
			HasExplicitValue: m.HasExplicitValue,
		})
	}
	httpx.JSON(w, http.StatusOK, ncsTablesResponse{Items: items})
}

// handleNCSTable возвращает таблицу НЦС целиком.
func (s *Server) handleNCSTable(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("tableID")
	tables := s.engine.Tables()
	table, ok := tables.ByKey(key)
	if !ok {
		httpx.WriteError(w, r, httpx.NotFound("ncs_table_not_found", "таблица НЦС не найдена: "+key))
		return
	}
	var meta ncsTableMetaDTO
	for _, m := range tables.Meta() {
		if m.Key == key {
			meta = ncsTableMetaDTO{
				Key: m.Key, ID: m.ID, Title: m.Title, ShortTitle: m.ShortTitle,
				TargetField: m.TargetField, Source: m.Source, Columns: m.Columns,
				RowCount: m.RowCount, ValueColumn: m.ValueColumn,
				ValueMultiplier: m.ValueMultiplier, RateCodeColumn: m.RateCodeColumn,
				PowerColumn: m.PowerColumn, RowKeyColumn: m.RowKeyColumn,
				HasExplicitValue: m.HasExplicitValue,
			}
			break
		}
	}
	httpx.JSON(w, http.StatusOK, ncsTableDTO{ncsTableMetaDTO: meta, Rows: table.Rows})
}

// handleValidate — проверка готовности входа к расчёту без сохранения.
// Повторяет резолвинг версии и валидацию POST /internal/v1/calculations, но не
// обращается к store: расчёт, снимок входа, шаги и события не создаются.
// 200 — вход валиден (warnings из расчёта); 404/422 — *Fault с field_errors.
func (s *Server) handleValidate(w http.ResponseWriter, r *http.Request) {
	var body validateRequestBody
	if err := httpx.Decode(r, s.maxBody, &body); err != nil {
		s.writeFault(w, r, err)
		return
	}
	if strings.TrimSpace(body.MethodCode) == "" {
		httpx.WriteError(w, r, httpx.Unprocessable("invalid_input", "method_code обязателен",
			[]httpx.FieldError{{Field: "method_code", Code: "required", Message: "обязательное поле отсутствует"}}))
		return
	}

	def, warnings, err := s.engine.Validate(body.MethodCode, body.MethodVersion, body.Input)
	if err != nil {
		s.writeFault(w, r, err)
		return
	}
	if warnings == nil {
		warnings = []string{}
	}
	httpx.JSON(w, http.StatusOK, validateResponse{
		Valid:         true,
		MethodCode:    def.Code,
		MethodVersion: def.Version,
		Warnings:      warnings,
	})
}

// handleCreateCalculation — синхронный расчёт по снимку входа.
// Идемпотентность: одинаковые (tenant, method_code, method_version, input_hash)
// возвращают уже сохранённый расчёт (200 + X-Idempotent-Replay), новый — 201.
func (s *Server) handleCreateCalculation(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.PrincipalFrom(r.Context())

	var body calculationRequestBody
	if err := httpx.Decode(r, s.maxBody, &body); err != nil {
		s.writeFault(w, r, err)
		return
	}
	if strings.TrimSpace(body.MethodCode) == "" {
		httpx.WriteError(w, r, httpx.Unprocessable("invalid_input", "method_code обязателен",
			[]httpx.FieldError{{Field: "method_code", Code: "required", Message: "обязательное поле отсутствует"}}))
		return
	}

	def, fault := s.engine.ResolveVersion(body.MethodCode, body.MethodVersion)
	if fault != nil {
		s.writeFault(w, r, fault)
		return
	}

	inputHash, err := methodology.InputHash(body.Input)
	if err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("invalid_input", "не удалось канонизировать вход: "+err.Error(), nil))
		return
	}

	var projectID *uuid.UUID
	if strings.TrimSpace(body.ProjectID) != "" {
		id, err := uuid.Parse(body.ProjectID)
		if err != nil {
			httpx.WriteError(w, r, httpx.Unprocessable("invalid_input", "project_id должен быть UUID",
				[]httpx.FieldError{{Field: "project_id", Code: "invalid_uuid", Message: "ожидается UUID"}}))
			return
		}
		projectID = &id
	}

	started := time.Now()
	outcome, computeErr := s.engine.Compute(def.Code, def.Version, body.Input)
	duration := time.Since(started)
	calculationDuration.WithLabelValues(def.Code).Observe(duration.Seconds())

	if computeErr != nil {
		calculationsTotal.WithLabelValues(def.Code, store.StatusFailed).Inc()
		s.writeFault(w, r, computeErr)
		return
	}

	rec, created, err := s.store.Save(r.Context(), store.SaveRequest{
		TenantID:      p.TenantID,
		ProjectID:     projectID,
		MethodCode:    def.Code,
		MethodVersion: def.Version,
		InputHash:     inputHash,
		Input:         body.Input,
		Status:        store.StatusComputed,
		Outcome:       outcome,
		DurationMS:    int(duration.Milliseconds()),
	})
	if err != nil {
		calculationsTotal.WithLabelValues(def.Code, "error").Inc()
		s.writeFault(w, r, err)
		return
	}
	calculationsTotal.WithLabelValues(def.Code, rec.Status).Inc()
	if !created {
		w.Header().Set("X-Idempotent-Replay", "true")
		httpx.JSON(w, http.StatusOK, toCalculationDTO(rec))
		return
	}
	httpx.JSON(w, http.StatusCreated, toCalculationDTO(rec))
}

// handleGetCalculation возвращает сохранённый расчёт с шагами.
func (s *Server) handleGetCalculation(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.PrincipalFrom(r.Context())
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_calculation_id", "calculation id must be a UUID"))
		return
	}
	rec, err := s.store.Calculation(r.Context(), p.TenantID, id)
	if err != nil {
		s.writeFault(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toCalculationDTO(rec))
}

// handleVerify пересчитывает сохранённый расчёт и сверяет результат.
func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.PrincipalFrom(r.Context())

	var body verifyRequestBody
	if err := httpx.Decode(r, s.maxBody, &body); err != nil {
		s.writeFault(w, r, err)
		return
	}
	id, err := uuid.Parse(body.CalculationID)
	if err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("invalid_input", "calculation_id должен быть UUID",
			[]httpx.FieldError{{Field: "calculation_id", Code: "invalid_uuid", Message: "ожидается UUID"}}))
		return
	}

	rec, err := s.store.Calculation(r.Context(), p.TenantID, id)
	if err != nil {
		s.writeFault(w, r, err)
		return
	}
	if rec.Input == nil {
		s.writeFault(w, r, &methodology.Fault{
			Kind:   methodology.KindUnsupported,
			Code:   "snapshot_missing",
			Detail: "у расчёта нет сохранённого снимка входа: сверка невозможна",
		})
		return
	}

	resp := verifyResponse{
		CalculationID: rec.ID.String(),
		MethodCode:    rec.MethodCode,
		MethodVersion: rec.MethodVersion,
		InputHash:     rec.InputHash,
		StoredStatus:  rec.Status,
		Differences:   []differenceDTO{},
	}
	if rec.ErrorCode != nil {
		code := *rec.ErrorCode
		resp.ErrorCode = &code
	}

	recomputed, err := s.engine.Compute(rec.MethodCode, rec.MethodVersion, *rec.Input)
	if err != nil {
		var fault *methodology.Fault
		code := "internal_error"
		if errors.As(err, &fault) {
			code = fault.Code
			failedTotal.WithLabelValues(code).Inc()
		}
		resp.RecomputedStatus = store.StatusFailed
		resp.RecomputedErrorCode = &code
		if rec.Status == store.StatusFailed && rec.ErrorCode != nil && *rec.ErrorCode == code {
			resp.Match = true
		} else {
			resp.Differences = append(resp.Differences, differenceDTO{
				Field: "status", Stored: rec.Status, Recomputed: store.StatusFailed + " (" + code + ")",
			})
		}
	} else {
		resp.RecomputedStatus = store.StatusComputed
		if rec.Status == store.StatusFailed {
			resp.Differences = append(resp.Differences, differenceDTO{
				Field: "status", Stored: store.StatusFailed, Recomputed: store.StatusComputed,
			})
		} else {
			match, diffs := compareCalculation(rec, recomputed)
			resp.Match, resp.Differences = match, diffs
			if rec.Result != nil {
				value := rec.Result.Value.String()
				storedHash := rec.Result.ResultHash
				resp.StoredValue = &value
				resp.StoredResultHash = &storedHash
			}
			value := recomputed.Result.Value.String()
			recomputedHash := recomputed.Result.ResultHash
			resp.RecomputedValue = &value
			resp.RecomputedResultHash = &recomputedHash
		}
	}

	if resp.Match {
		verificationsTotal.WithLabelValues("match").Inc()
	} else {
		verificationsTotal.WithLabelValues("mismatch").Inc()
	}
	httpx.JSON(w, http.StatusOK, resp)
}

// compareCalculation сверяет сохранённый результат с пересчитанным.
func compareCalculation(rec store.CalculationRecord, recomputed *methodology.Outcome) (bool, []differenceDTO) {
	diffs := []differenceDTO{}

	stored := rec.Result
	if stored == nil {
		return false, append(diffs, differenceDTO{Field: "result", Stored: "null", Recomputed: "object"})
	}

	storedHash := stored.ResultHash
	recomputedHash := recomputed.Result.ResultHash
	if storedHash != recomputedHash {
		diffs = append(diffs, differenceDTO{
			Field: "result_hash", Stored: storedHash, Recomputed: recomputedHash,
		})
	}
	if stored.Value.String() != recomputed.Result.Value.String() {
		diffs = append(diffs, differenceDTO{
			Field: "value", Stored: stored.Value.String(), Recomputed: recomputed.Result.Value.String(),
		})
	}
	if decPtrString(stored.ValuePerM2) != decPtrString(recomputed.Result.ValuePerM2) {
		diffs = append(diffs, differenceDTO{
			Field: "value_per_m2", Stored: decPtrString(stored.ValuePerM2), Recomputed: decPtrString(recomputed.Result.ValuePerM2),
		})
	}
	if decPtrString(stored.WeightSum) != decPtrString(recomputed.Result.WeightSum) {
		diffs = append(diffs, differenceDTO{
			Field: "weight_sum", Stored: decPtrString(stored.WeightSum), Recomputed: decPtrString(recomputed.Result.WeightSum),
		})
	}

	storedComponents := map[string]string{}
	for _, c := range stored.Components {
		storedComponents[c.Key] = decPtrString(c.Value)
	}
	for _, c := range recomputed.Result.Components {
		if storedComponents[c.Key] != decPtrString(c.Value) {
			diffs = append(diffs, differenceDTO{
				Field:      "components." + c.Key,
				Stored:     storedComponents[c.Key],
				Recomputed: decPtrString(c.Value),
			})
		}
	}

	if len(rec.Steps) != len(recomputed.Steps) {
		diffs = append(diffs, differenceDTO{
			Field: "steps.count", Stored: fmt.Sprint(len(rec.Steps)), Recomputed: fmt.Sprint(len(recomputed.Steps)),
		})
	}
	for i, st := range recomputed.Steps {
		if i >= len(rec.Steps) {
			break
		}
		storedStep := rec.Steps[i]
		if storedStep.Code != st.Code || stepOutput(storedStep) != stepOutputValue(st) {
			diffs = append(diffs, differenceDTO{
				Field:      fmt.Sprintf("steps.%d", st.StepNo),
				Stored:     storedStep.Code + "=" + stepOutput(storedStep),
				Recomputed: st.Code + "=" + stepOutputValue(st),
			})
		}
	}

	return len(diffs) == 0, diffs
}

func stepOutput(st store.StepRecord) string {
	if st.Output == nil {
		return ""
	}
	return st.Output.String()
}

func stepOutputValue(st methodology.Step) string {
	if st.Output == nil {
		return ""
	}
	return st.Output.String()
}

func decPtrString(v *numeric.Dec) string {
	if v == nil {
		return ""
	}
	return v.String()
}

func toMethodDTO(rec store.MethodRecord) methodDTO {
	dto := methodDTO{
		Code: rec.Code, Name: rec.Name, Domain: rec.Domain,
		Approach: rec.Approach, Status: rec.Status,
		Versions: make([]methodVersionDTO, 0, len(rec.Versions)),
	}
	for _, v := range rec.Versions {
		if v.Version > dto.ActiveVersion {
			dto.ActiveVersion = v.Version
		}
		dto.Versions = append(dto.Versions, methodVersionDTO{
			Version: v.Version, Checksum: v.Checksum, SourceNote: v.SourceNote,
			EffectiveFrom: v.EffectiveFrom.UTC(), Spec: v.Spec,
		})
	}
	return dto
}
