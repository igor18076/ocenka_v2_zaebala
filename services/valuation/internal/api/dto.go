package api

import (
	"encoding/json"
	"time"

	"ocenka/services/valuation/internal/methodology"
	"ocenka/services/valuation/internal/store"
)

// calculationRequestBody — тело POST /internal/v1/calculations.
type calculationRequestBody struct {
	MethodCode    string            `json:"method_code"`
	MethodVersion int               `json:"method_version,omitempty"`
	ProjectID     string            `json:"project_id,omitempty"`
	Input         methodology.Input `json:"input"`
}

// validateRequestBody — тело POST /internal/v1/validate. Отличается от
// calculationRequestBody отсутствием project_id: проверка не привязана к
// проекту и ничего не сохраняет.
type validateRequestBody struct {
	MethodCode    string            `json:"method_code"`
	MethodVersion int               `json:"method_version,omitempty"`
	Input         methodology.Input `json:"input"`
}

// validateResponse — результат проверки готовности входа к расчёту.
// valid=true означает, что тот же снимок прошёл бы POST /internal/v1/calculations;
// warnings — предупреждения расчёта (например, об исключённых подходах).
type validateResponse struct {
	Valid         bool     `json:"valid"`
	MethodCode    string   `json:"method_code"`
	MethodVersion int      `json:"method_version"`
	Warnings      []string `json:"warnings"`
}

// stepDTO — шаг расчёта в ответе.
type stepDTO struct {
	StepNo  int               `json:"step_no"`
	Code    string            `json:"code"`
	Label   string            `json:"label"`
	Formula string            `json:"formula"`
	Inputs  map[string]string `json:"inputs,omitempty"`
	Output  *string           `json:"output,omitempty"`
	Unit    string            `json:"unit"`
	Note    string            `json:"note,omitempty"`
}

// calculationDTO — расчёт в ответе API.
type calculationDTO struct {
	ID            string              `json:"id"`
	ProjectID     *string             `json:"project_id,omitempty"`
	MethodCode    string              `json:"method_code"`
	MethodVersion int                 `json:"method_version"`
	InputHash     string              `json:"input_hash"`
	Status        string              `json:"status"`
	Currency      string              `json:"currency"`
	Value         *string             `json:"value,omitempty"`
	ResultHash    *string             `json:"result_hash,omitempty"`
	Result        *methodology.Result `json:"result,omitempty"`
	Warnings      []string            `json:"warnings"`
	ErrorCode     *string             `json:"error_code,omitempty"`
	DurationMS    int                 `json:"duration_ms"`
	CreatedAt     time.Time           `json:"created_at"`
	Steps         []stepDTO           `json:"steps"`
}

// methodVersionDTO — версия методики.
type methodVersionDTO struct {
	Version       int             `json:"version"`
	Checksum      string          `json:"checksum"`
	SourceNote    string          `json:"source_note"`
	EffectiveFrom time.Time       `json:"effective_from"`
	Spec          json.RawMessage `json:"spec"`
}

// methodDTO — методика каталога.
type methodDTO struct {
	Code          string             `json:"code"`
	Name          string             `json:"name"`
	Domain        string             `json:"domain"`
	Approach      string             `json:"approach"`
	Status        string             `json:"status"`
	ActiveVersion int                `json:"active_version"`
	Versions      []methodVersionDTO `json:"versions"`
}

// methodsResponse — список методик.
type methodsResponse struct {
	Items []methodDTO `json:"items"`
}

// ncsTablesResponse — список таблиц НЦС (метаданные).
type ncsTablesResponse struct {
	Items []ncsTableMetaDTO `json:"items"`
}

// ncsTableMetaDTO — метаданные таблицы НЦС.
type ncsTableMetaDTO struct {
	Key              string   `json:"key"`
	ID               string   `json:"id,omitempty"`
	Title            string   `json:"title"`
	ShortTitle       string   `json:"short_title,omitempty"`
	TargetField      string   `json:"target_field"`
	Source           string   `json:"source,omitempty"`
	Columns          []string `json:"columns"`
	RowCount         int      `json:"row_count"`
	ValueColumn      int      `json:"value_column"`
	ValueMultiplier  string   `json:"value_multiplier"`
	RateCodeColumn   *int     `json:"rate_code_column,omitempty"`
	PowerColumn      *int     `json:"power_column,omitempty"`
	RowKeyColumn     int      `json:"row_key_column"`
	HasExplicitValue bool     `json:"has_explicit_value_column"`
}

// ncsTableDTO — таблица НЦС целиком.
type ncsTableDTO struct {
	ncsTableMetaDTO
	Rows [][]string `json:"rows"`
}

// verifyRequestBody — тело POST /internal/v1/calculations/verify.
type verifyRequestBody struct {
	CalculationID string `json:"calculation_id"`
}

// differenceDTO — расхождение при сверке.
type differenceDTO struct {
	Field      string `json:"field"`
	Stored     string `json:"stored"`
	Recomputed string `json:"recomputed"`
}

// verifyResponse — результат сверки.
type verifyResponse struct {
	CalculationID        string          `json:"calculation_id"`
	Match                bool            `json:"match"`
	MethodCode           string          `json:"method_code"`
	MethodVersion        int             `json:"method_version"`
	InputHash            string          `json:"input_hash"`
	StoredStatus         string          `json:"stored_status"`
	RecomputedStatus     string          `json:"recomputed_status"`
	StoredResultHash     *string         `json:"stored_result_hash,omitempty"`
	RecomputedResultHash *string         `json:"recomputed_result_hash,omitempty"`
	StoredValue          *string         `json:"stored_value,omitempty"`
	RecomputedValue      *string         `json:"recomputed_value,omitempty"`
	ErrorCode            *string         `json:"error_code,omitempty"`
	RecomputedErrorCode  *string         `json:"recomputed_error_code,omitempty"`
	Differences          []differenceDTO `json:"differences"`
}

// toCalculationDTO конвертирует запись хранилища в ответ.
func toCalculationDTO(rec store.CalculationRecord) calculationDTO {
	dto := calculationDTO{
		ID:            rec.ID.String(),
		MethodCode:    rec.MethodCode,
		MethodVersion: rec.MethodVersion,
		InputHash:     rec.InputHash,
		Status:        rec.Status,
		Currency:      methodology.CurrencyRUB,
		Warnings:      rec.Warnings,
		ErrorCode:     rec.ErrorCode,
		DurationMS:    rec.DurationMS,
		CreatedAt:     rec.CreatedAt.UTC(),
		Steps:         []stepDTO{},
	}
	if dto.Warnings == nil {
		dto.Warnings = []string{}
	}
	if rec.ProjectID != nil {
		pid := rec.ProjectID.String()
		dto.ProjectID = &pid
	}
	if rec.Result != nil {
		value := rec.Result.Value.String()
		dto.Value = &value
		dto.Currency = rec.Result.Currency
		hash := rec.Result.ResultHash
		dto.ResultHash = &hash
		dto.Result = rec.Result
	}
	for _, st := range rec.Steps {
		d := stepDTO{
			StepNo:  st.StepNo,
			Code:    st.Code,
			Label:   st.Label,
			Formula: st.Formula,
			Inputs:  st.Inputs,
			Unit:    st.Unit,
			Note:    st.Note,
		}
		if st.Output != nil {
			out := st.Output.String()
			d.Output = &out
		}
		dto.Steps = append(dto.Steps, d)
	}
	return dto
}
