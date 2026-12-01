package domain

import (
	"strings"
	"testing"
)

func fieldCodes(err error) map[string]string {
	out := map[string]string{}
	fe, ok := err.(*FieldErrors)
	if !ok {
		return out
	}
	for _, item := range fe.Items {
		out[item.Field] = item.Code
	}
	return out
}

func TestProjectCreateValidation(t *testing.T) {
	if err := (ProjectCreateInput{Title: "  "}).Validate(); err == nil {
		t.Fatal("пустое название должно отклоняться")
	}
	codes := fieldCodes((ProjectCreateInput{Title: ""}).Validate())
	if codes["title"] != "required" {
		t.Fatalf("ожидалась ошибка title/required, получено %v", codes)
	}
	if msg := (ProjectCreateInput{Title: ""}).Validate().(*FieldErrors).Items[0].Message; !strings.Contains(msg, "название") {
		t.Fatalf("сообщение должно быть на русском: %q", msg)
	}
	if err := (ProjectCreateInput{Title: "Оценка дома", Code: "PRJ-1"}).Validate(); err != nil {
		t.Fatalf("корректный проект отклонён: %v", err)
	}
	if err := (ProjectCreateInput{Title: "Оценка", Code: "плохой код"}).Validate(); err == nil {
		t.Fatal("код проекта с пробелом должен отклоняться")
	}
}

func TestProjectPatchRequiresRevision(t *testing.T) {
	if err := (ProjectPatchInput{}).Validate(); err == nil {
		t.Fatal("ожидалась ошибка отсутствия expected_revision")
	}
	title := "Новое"
	rev := 2
	if err := (ProjectPatchInput{Title: &title, ExpectedRevision: &rev}).Validate(); err != nil {
		t.Fatalf("корректный патч отклонён: %v", err)
	}
}

func TestAssetValidationBounds(t *testing.T) {
	bad := []AssetInput{
		{Kind: "house"},
		{Kind: "apartment", AreaM2: strPtr("0")},
		{Kind: "apartment", AreaM2: strPtr("-5")},
		{Kind: "apartment", AreaM2: strPtr("abc")},
		{Kind: "apartment", Floors: intPtr(500)},
		{Kind: "apartment", YearBuilt: intPtr(1500)},
		{Kind: "apartment", Lat: floatPtr(95)},
		{Kind: "apartment", Lon: floatPtr(-200)},
		{Kind: "apartment", CadastralNo: strPtr("плохой номер!")},
	}
	for i, in := range bad {
		if err := (&in).Validate(true); err == nil {
			t.Fatalf("случай %d не отклонён: %+v", i, in)
		}
	}
	good := AssetInput{
		Kind: "residential_house", AreaM2: strPtr("214.60"), Floors: intPtr(2),
		YearBuilt: intPtr(1998), Lat: floatPtr(55.75), Lon: floatPtr(37.61),
		CadastralNo: strPtr("50:20:0010203:1245"),
	}
	if err := (&good).Validate(true); err != nil {
		t.Fatalf("корректный объект отклонён: %v", err)
	}
	// Значения на границах диапазонов допустимы.
	edge := AssetInput{Kind: "land", AreaM2: strPtr("0.01"), Floors: intPtr(0),
		YearBuilt: intPtr(1800), Lat: floatPtr(-90), Lon: floatPtr(180)}
	if err := (&edge).Validate(true); err != nil {
		t.Fatalf("граничные значения отклонены: %v", err)
	}
}

func TestAssignmentValidation(t *testing.T) {
	if err := (&AssignmentInput{}).Validate(); err == nil {
		t.Fatal("пустое задание должно отклоняться")
	}
	codes := fieldCodes((&AssignmentInput{}).Validate())
	for _, field := range []string{"purpose", "value_type", "valuation_date"} {
		if codes[field] != "required" {
			t.Fatalf("ожидалась ошибка %s/required, получено %v", field, codes)
		}
	}
	bad := AssignmentInput{Purpose: "цель", ValueType: "рыночная", ValuationDate: strPtr("25.11.2026")}
	if err := (&bad).Validate(); err == nil {
		t.Fatal("неверный формат даты должен отклоняться")
	}
	good := AssignmentInput{Purpose: "Определение рыночной стоимости", ValueType: "рыночная",
		ValuationDate: strPtr("2026-01-01")}
	if err := (&good).Validate(); err != nil {
		t.Fatalf("корректное задание отклонено: %v", err)
	}
}

func TestEvidenceValidation(t *testing.T) {
	money := EvidenceInput{FieldKey: "object.area", ValueType: "money", ValueNum: strPtr("1000"),
		Currency: "RUB", SourceType: "manual"}
	if err := (&money).Validate(); err != nil {
		t.Fatalf("денежный факт отклонён: %v", err)
	}
	noCurrency := money
	noCurrency.Currency = ""
	if codes := fieldCodes((&noCurrency).Validate()); codes["currency"] != "required" {
		t.Fatalf("денежный факт без валюты должен отклоняться, получено %v", codes)
	}
	text := EvidenceInput{FieldKey: "object.walls", ValueType: "string", ValueText: strPtr("кирпич")}
	if err := (&text).Validate(); err != nil {
		t.Fatalf("текстовый факт отклонён: %v", err)
	}
	noValue := EvidenceInput{FieldKey: "object.walls", ValueType: "string"}
	if codes := fieldCodes((&noValue).Validate()); codes["value_text"] != "required" {
		t.Fatalf("ожидалась ошибка value_text, получено %v", codes)
	}
	if codes := fieldCodes((&EvidenceInput{FieldKey: "Bad Key", ValueType: "string", ValueText: strPtr("x")}).Validate()); codes["field_key"] != "invalid_format" {
		t.Fatalf("некорректный field_key должен отклоняться, получено %v", codes)
	}
	docFact := EvidenceInput{FieldKey: "object.area", ValueType: "number", ValueNum: strPtr("200"),
		SourceType: "document", SourceDocumentID: strPtr("11111111-1111-1111-1111-111111111111")}
	if codes := fieldCodes((&docFact).Validate()); codes["source_page"] != "required" {
		t.Fatalf("факт из документа без страницы должен отклоняться, получено %v", codes)
	}
	if codes := fieldCodes((&EvidenceInput{FieldKey: "object.area", ValueType: "number",
		ValueNum: strPtr("1"), Confidence: floatPtr(2)}).Validate()); codes["confidence"] != "out_of_range" {
		t.Fatalf("confidence > 1 должен отклоняться, получено %v", codes)
	}
}

func TestDraftSectionsValidation(t *testing.T) {
	if err := ValidateSections(nil); err == nil {
		t.Fatal("пустой черновик должен отклоняться")
	}
	sections := []DraftSectionInput{
		{Code: "object", Title: "Объект", Body: "Текст", EvidenceIDs: []string{"11111111-1111-1111-1111-111111111111"}},
	}
	if err := ValidateSections(sections); err != nil {
		t.Fatalf("корректный черновик отклонён: %v", err)
	}
	dup := []DraftSectionInput{
		{Code: "object", Title: "А", Body: "Б"},
		{Code: "object", Title: "В", Body: "Г"},
	}
	if codes := fieldCodes(ValidateSections(dup)); codes["sections[1].code"] != "duplicate" {
		t.Fatalf("дубликат кода раздела не отклонён: %v", codes)
	}
	badID := []DraftSectionInput{{Code: "object", Title: "А", Body: "Б", EvidenceIDs: []string{"not-uuid"}}}
	if codes := fieldCodes(ValidateSections(badID)); codes["sections[0].evidence_ids[0]"] != "invalid_uuid" {
		t.Fatalf("некорректный evidence_id не отклонён: %v", codes)
	}
}

func TestComparableAndReviewValidation(t *testing.T) {
	if err := (ComparableCreateInput{}).Validate(); err == nil {
		t.Fatal("аналог без снимка должен отклоняться")
	}
	if err := (ComparableCreateInput{Snapshot: map[string]any{"price": "1000"}}).Validate(); err != nil {
		t.Fatalf("корректный аналог отклонён: %v", err)
	}
	rev := 1
	if err := (ComparableDecisionInput{Status: "maybe", ExpectedRevision: &rev}).Validate(); err == nil {
		t.Fatal("недопустимый статус аналога должен отклоняться")
	}
	if err := (ReviewDecisionInput{Comment: strings.Repeat("я", 2001)}).Validate(); err == nil {
		t.Fatal("слишком длинный комментарий должен отклоняться")
	}
}

func strPtr(s string) *string     { return &s }
func intPtr(n int) *int           { return &n }
func floatPtr(f float64) *float64 { return &f }
