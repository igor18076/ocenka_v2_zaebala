package store

import (
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// Функции этого файла собирают payload-ы строго по
// contracts/events/messages.v1.schema.json (дополнительные поля запрещены).
// Они вынесены отдельно, чтобы unit-тест мог проверить набор ключей,
// не поднимая БД.

func documentExtractPayload(d *Document) map[string]any {
	payload := map[string]any{
		"document_id": d.ID.String(),
		"s3_bucket":   d.S3Bucket,
		"s3_key":      d.S3Key,
		"mime":        d.Mime,
		"sha256":      d.Sha256,
	}
	return payload
}

// comparablesSearchPayload собирает команду поиска аналогов.
func comparablesSearchPayload(searchID uuid.UUID, asset *Asset, valuationDate *string,
	filters map[string]any, radiusM, limit *int) map[string]any {

	assetPayload := map[string]any{"kind": asset.Kind}
	if asset.AreaM2 != nil {
		assetPayload["area_m2"] = *asset.AreaM2
	}
	if asset.Region != "" {
		assetPayload["region_code"] = asset.Region
	}
	if asset.City != "" {
		assetPayload["city"] = asset.City
	}
	if asset.Lat != nil {
		assetPayload["lat"] = *asset.Lat
	}
	if asset.Lon != nil {
		assetPayload["lon"] = *asset.Lon
	}
	// Характеристики для ранжирования/подбора аналогов (rooms — в attributes,
	// floor/floors_total — в attributes; поля карточки дублируются).
	if v, ok := attrInt(asset.Attributes, "rooms"); ok {
		assetPayload["rooms"] = v
	}
	if v, ok := attrInt(asset.Attributes, "floor"); ok {
		assetPayload["floor"] = v
	}
	if v, ok := attrInt(asset.Attributes, "floors_total"); ok {
		assetPayload["floors_total"] = v
	} else if asset.Floors != nil {
		assetPayload["floors_total"] = *asset.Floors
	}
	if asset.YearBuilt != nil && *asset.YearBuilt > 0 {
		assetPayload["year_built"] = *asset.YearBuilt
	}
	if strings.TrimSpace(asset.Walls) != "" {
		assetPayload["wall_material"] = strings.TrimSpace(asset.Walls)
	}
	if strings.TrimSpace(asset.Condition) != "" {
		assetPayload["condition"] = strings.TrimSpace(asset.Condition)
	}
	if valuationDate != nil && *valuationDate != "" {
		assetPayload["valuation_date"] = *valuationDate
	}

	filterPayload := map[string]any{}
	for key, value := range filters {
		// allowlist фильтров рынка (§4.3.5 ТЗ): неизвестные ключи не пробрасываем.
		switch key {
		case "price_min", "price_max", "area_min", "area_max", "deal_type", "property_type":
			filterPayload[key] = value
		}
	}
	if radiusM != nil {
		filterPayload["radius_m"] = *radiusM
	}
	if limit != nil {
		filterPayload["limit"] = *limit
	}

	return map[string]any{
		"search_id":                 searchID.String(),
		"asset":                     assetPayload,
		"filters":                   filterPayload,
		"allow_future_observations": false,
	}
}

// attrInt читает целое из attributes объекта (JSONB может дать float64/string).
func attrInt(attrs map[string]any, key string) (int, bool) {
	if attrs == nil {
		return 0, false
	}
	v, ok := attrs[key]
	if !ok || v == nil {
		return 0, false
	}
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	case int64:
		return int(x), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		if err == nil {
			return n, true
		}
	}
	return 0, false
}

// valuationRequestedPayload собирает команду расчёта с неизменяемым входом.
func valuationRequestedPayload(calculationID uuid.UUID, methodCode string, methodVersion int,
	input map[string]any) map[string]any {

	return map[string]any{
		"calculation_request_id": calculationID.String(),
		"method_code":            methodCode,
		"method_version":         methodVersion,
		"input":                  input,
	}
}

// generationRequestedPayload собирает команду генерации черновика.
func generationRequestedPayload(draftID uuid.UUID, templateCode string, facts []map[string]any,
	calculation map[string]any, context map[string]any, allowLLM bool) map[string]any {

	payload := map[string]any{
		"draft_request_id": draftID.String(),
		"template_code":    templateCode,
		"allow_llm":        allowLLM,
	}
	if facts != nil {
		payload["facts"] = facts
	}
	if calculation != nil {
		payload["calculation"] = calculation
	}
	if context != nil {
		payload["context"] = context
	}
	return payload
}

// validationRequestedPayload собирает команду проверки текста и расчёта.
func validationRequestedPayload(validationID uuid.UUID, draft, calculation map[string]any,
	evidenceIDs []string, templateCode string) map[string]any {

	payload := map[string]any{
		"validation_request_id": validationID.String(),
		"draft":                 draft,
		"calculation":           calculation,
	}
	if len(evidenceIDs) > 0 {
		payload["evidence_ids"] = evidenceIDs
	}
	if templateCode != "" {
		payload["template_code"] = templateCode
	}
	return payload
}

// reportRequestedPayload собирает команду формирования отчёта с фиксированным снимком.
func reportRequestedPayload(reportID, projectID uuid.UUID, revision int, templateCode string,
	formats []string, stage string, snapshot map[string]any) map[string]any {

	return map[string]any{
		"report_request_id": reportID.String(),
		// project_id и revision обязательны в контракте report: по ним
		// проверяется совпадение снимка и утверждённой ревизии.
		"project_id":     projectID.String(),
		"revision":       revision,
		"template_code":  templateCode,
		"format_list":    formats,
		"artifact_stage": stage,
		"payload":        snapshot,
	}
}
