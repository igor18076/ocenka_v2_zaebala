package store

import (
	"testing"

	"github.com/google/uuid"
)

// allowedKeys — ключи payload-ов строго по contracts/events/messages.v1.schema.json
// (additionalProperties: false). Тест защищает от случайного расширения контракта.
var allowedKeys = map[string]map[string]bool{
	"document.extract.requested.v1": {
		"document_id": true, "s3_bucket": true, "s3_key": true, "mime": true,
		"sha256": true, "extract_schema": true,
	},
	"comparables.search.requested.v1": {
		"search_id": true, "asset": true, "filters": true, "allow_future_observations": true,
	},
	"valuation.requested.v1": {
		"calculation_request_id": true, "method_code": true, "method_version": true, "input": true,
	},
	"generation.requested.v1": {
		"draft_request_id": true, "template_code": true, "facts": true,
		"calculation": true, "context": true, "allow_llm": true,
	},
	"validation.requested.v1": {
		"validation_request_id": true, "draft": true, "calculation": true,
		"evidence_ids": true, "template_code": true,
	},
	"report.requested.v1": {
		"report_request_id": true, "project_id": true, "revision": true,
		"template_code": true, "format_list": true,
		"artifact_stage": true, "payload": true,
	},
}

var requiredKeys = map[string][]string{
	"document.extract.requested.v1":   {"document_id", "s3_bucket", "s3_key", "mime", "sha256"},
	"comparables.search.requested.v1": {"search_id", "asset"},
	"valuation.requested.v1":          {"calculation_request_id", "method_code", "input"},
	"generation.requested.v1":         {"draft_request_id", "template_code"},
	"validation.requested.v1":         {"validation_request_id", "draft", "calculation"},
	"report.requested.v1":             {"report_request_id", "project_id", "revision", "format_list"},
}

func checkPayload(t *testing.T, eventType string, payload map[string]any) {
	t.Helper()
	allowed, ok := allowedKeys[eventType]
	if !ok {
		t.Fatalf("неизвестный тип события %s", eventType)
	}
	for key := range payload {
		if !allowed[key] {
			t.Fatalf("%s: поле %q отсутствует в messages.v1.schema.json", eventType, key)
		}
	}
	for _, key := range requiredKeys[eventType] {
		if _, ok := payload[key]; !ok {
			t.Fatalf("%s: отсутствует обязательное поле %q", eventType, key)
		}
	}
}

func TestDocumentExtractPayload(t *testing.T) {
	doc := &Document{
		ID: uuid.New(), S3Bucket: "ocenka-core", S3Key: "tenant/project/id/file.pdf",
		Mime: "application/pdf", Sha256: "a" + string(make([]byte, 63)),
	}
	payload := documentExtractPayload(doc)
	checkPayload(t, "document.extract.requested.v1", payload)
	if payload["document_id"] != doc.ID.String() {
		t.Fatal("document_id должен быть строкой UUID")
	}
}

func TestComparablesSearchPayload(t *testing.T) {
	searchID := uuid.New()
	asset := &Asset{Kind: "apartment", AreaM2: strPtrValue("74.5"), Region: "Москва", City: "Москва",
		Floors: intPtrValue(12), YearBuilt: intPtrValue(2008), Walls: "brick", Condition: "good",
		Attributes: map[string]any{"rooms": float64(2), "floor": "7"}}
	date := "2026-01-01"
	radius := 1500
	limit := 50
	payload := comparablesSearchPayload(searchID, asset, &date,
		map[string]any{"price_min": "1000", "unknown_filter": "x"}, &radius, &limit)
	checkPayload(t, "comparables.search.requested.v1", payload)

	filters, ok := payload["filters"].(map[string]any)
	if !ok {
		t.Fatal("filters должен быть объектом")
	}
	if _, exists := filters["unknown_filter"]; exists {
		t.Fatal("неизвестный фильтр не должен попадать в команду market")
	}
	if filters["radius_m"] != 1500 || filters["limit"] != 50 {
		t.Fatalf("radius_m/limit не переданы: %v", filters)
	}
	assetPayload, ok := payload["asset"].(map[string]any)
	if !ok {
		t.Fatal("asset должен быть объектом")
	}
	if assetPayload["area_m2"] != "74.5" || assetPayload["kind"] != "apartment" {
		t.Fatalf("asset заполнен неверно: %v", assetPayload)
	}
	if assetPayload["rooms"] != 2 || assetPayload["floor"] != 7 || assetPayload["floors_total"] != 12 {
		t.Fatalf("характеристики объекта не переданы: %v", assetPayload)
	}
	if assetPayload["year_built"] != 2008 || assetPayload["wall_material"] != "brick" || assetPayload["condition"] != "good" {
		t.Fatalf("год/стены/состояние не переданы: %v", assetPayload)
	}
	if payload["allow_future_observations"] != false {
		t.Fatal("allow_future_observations по умолчанию false")
	}
}

func TestValuationRequestedPayload(t *testing.T) {
	id := uuid.New()
	input := map[string]any{"project": map[string]any{"id": id}, "comparables": []any{}}
	payload := valuationRequestedPayload(id, "comparative_market", 2, input)
	checkPayload(t, "valuation.requested.v1", payload)
	if payload["method_version"] != 2 {
		t.Fatalf("method_version должен быть числом: %v", payload["method_version"])
	}
}

func TestGenerationRequestedPayload(t *testing.T) {
	id := uuid.New()
	payload := generationRequestedPayload(id, "default",
		[]map[string]any{{"field_key": "object.area"}},
		map[string]any{"id": uuid.New()}, map[string]any{"revision": 3}, false)
	checkPayload(t, "generation.requested.v1", payload)
	if payload["allow_llm"] != false {
		t.Fatal("allow_llm должен быть false без явного согласия")
	}
}

func TestValidationRequestedPayload(t *testing.T) {
	id := uuid.New()
	payload := validationRequestedPayload(id, map[string]any{"sections": []any{}},
		map[string]any{"result": map[string]any{}}, []string{uuid.NewString()}, "default")
	checkPayload(t, "validation.requested.v1", payload)
}

func TestReportRequestedPayload(t *testing.T) {
	id := uuid.New()
	payload := reportRequestedPayload(id, id, 1, "default", []string{"docx", "pdf"}, "final",
		map[string]any{"project": map[string]any{}})
	checkPayload(t, "report.requested.v1", payload)
	formats, ok := payload["format_list"].([]string)
	if !ok || len(formats) != 2 {
		t.Fatalf("format_list должен быть непустым массивом: %v", payload["format_list"])
	}
}

func strPtrValue(s string) *string { return &s }

func intPtrValue(v int) *int { return &v }
