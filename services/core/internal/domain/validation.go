package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// FieldError — ошибка валидации конкретного поля (русский текст для UI).
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// FieldErrors — накопитель ошибок валидации.
type FieldErrors struct {
	Items []FieldError
}

// Add добавляет ошибку поля.
func (f *FieldErrors) Add(field, code, message string) {
	f.Items = append(f.Items, FieldError{Field: field, Code: code, Message: message})
}

// Empty сообщает, что ошибок нет.
func (f *FieldErrors) Empty() bool { return len(f.Items) == 0 }

// Err возвращает FieldErrors (реализует error).
func (f *FieldErrors) Err() error {
	if f.Empty() {
		return nil
	}
	return f
}

func (f *FieldErrors) Error() string {
	if f.Empty() {
		return ""
	}
	parts := make([]string, 0, len(f.Items))
	for _, item := range f.Items {
		parts = append(parts, item.Field+": "+item.Message)
	}
	return strings.Join(parts, "; ")
}

var (
	fieldKeyRe    = regexp.MustCompile(`^[a-z][a-z0-9_.]{1,63}$`)
	codeRe        = regexp.MustCompile(`^[A-Za-z0-9._-]{1,40}$`)
	cadastralRe   = regexp.MustCompile(`^[0-9A-Za-z:/\-]{3,50}$`)
	currencyRe    = regexp.MustCompile(`^[A-Z]{3}$`)
	dateLayout    = "2006-01-02"
	sectionCodeRe = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
)

// ProjectCreateInput — тело POST /projects.
type ProjectCreateInput struct {
	Title      string  `json:"title"`
	Code       string  `json:"code,omitempty"`
	AssigneeID *string `json:"assignee_id,omitempty"`
}

// Validate проверяет вход создания проекта.
func (in ProjectCreateInput) Validate() error {
	var fe FieldErrors
	title := strings.TrimSpace(in.Title)
	switch {
	case title == "":
		fe.Add("title", "required", "Укажите название проекта")
	case len([]rune(title)) > 300:
		fe.Add("title", "too_long", "Название проекта не должно превышать 300 символов")
	}
	if in.Code != "" && !codeRe.MatchString(in.Code) {
		fe.Add("code", "invalid_format", "Код проекта: латиница, цифры, точка, дефис или подчёркивание, до 40 символов")
	}
	if in.AssigneeID != nil && *in.AssigneeID != "" {
		if _, err := uuid.Parse(*in.AssigneeID); err != nil {
			fe.Add("assignee_id", "invalid_uuid", "Ответственный должен быть указан корректным UUID")
		}
	}
	return fe.Err()
}

// ProjectPatchInput — тело PATCH /projects/{id}.
type ProjectPatchInput struct {
	Title            *string `json:"title,omitempty"`
	AssigneeID       *string `json:"assignee_id,omitempty"`
	Archived         *bool   `json:"archived,omitempty"`
	ExpectedRevision *int    `json:"expected_revision,omitempty"`
}

// Validate проверяет вход изменения проекта.
func (in ProjectPatchInput) Validate() error {
	var fe FieldErrors
	if in.ExpectedRevision == nil {
		fe.Add("expected_revision", "required", "Укажите expected_revision для защиты от потери правок")
	} else if *in.ExpectedRevision < 1 {
		fe.Add("expected_revision", "invalid", "expected_revision должен быть положительным целым")
	}
	if in.Title == nil && in.AssigneeID == nil && in.Archived == nil {
		fe.Add("body", "empty_patch", "Нет полей для изменения")
	}
	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" {
			fe.Add("title", "required", "Название проекта не может быть пустым")
		} else if len([]rune(title)) > 300 {
			fe.Add("title", "too_long", "Название проекта не должно превышать 300 символов")
		}
	}
	if in.AssigneeID != nil && *in.AssigneeID != "" {
		if _, err := uuid.Parse(*in.AssigneeID); err != nil {
			fe.Add("assignee_id", "invalid_uuid", "Ответственный должен быть указан корректным UUID")
		}
	}
	return fe.Err()
}

// AssetInput — тело POST/PATCH объекта оценки.
type AssetInput struct {
	Kind             string         `json:"kind"`
	Address          *string        `json:"address,omitempty"`
	Region           *string        `json:"region,omitempty"`
	City             *string        `json:"city,omitempty"`
	CadastralNo      *string        `json:"cadastral_no,omitempty"`
	AreaM2           *string        `json:"area_m2,omitempty"`
	Floors           *int           `json:"floors,omitempty"`
	YearBuilt        *int           `json:"year_built,omitempty"`
	Walls            *string        `json:"walls,omitempty"`
	Condition        *string        `json:"condition,omitempty"`
	Lat              *float64       `json:"lat,omitempty"`
	Lon              *float64       `json:"lon,omitempty"`
	Attributes       map[string]any `json:"attributes,omitempty"`
	ExpectedRevision *int           `json:"expected_revision,omitempty"`
}

var assetKinds = map[string]struct{}{
	"residential_house": {}, "apartment": {}, "commercial": {}, "land": {}, "other": {},
}

// Validate проверяет объект оценки: диапазоны характеристик и координат.
func (in *AssetInput) Validate(requireKind bool) error {
	var fe FieldErrors
	if requireKind || in.Kind != "" {
		if _, ok := assetKinds[in.Kind]; !ok {
			fe.Add("kind", "invalid_value", "Тип объекта: residential_house, apartment, commercial, land или other")
		}
	}
	if in.Address != nil && len([]rune(*in.Address)) > 500 {
		fe.Add("address", "too_long", "Адрес не должен превышать 500 символов")
	}
	if in.Region != nil && len([]rune(*in.Region)) > 200 {
		fe.Add("region", "too_long", "Регион не должен превышать 200 символов")
	}
	if in.City != nil && len([]rune(*in.City)) > 200 {
		fe.Add("city", "too_long", "Город не должен превышать 200 символов")
	}
	if in.CadastralNo != nil && *in.CadastralNo != "" && !cadastralRe.MatchString(*in.CadastralNo) {
		fe.Add("cadastral_no", "invalid_format", "Кадастровый номер: цифры, латиница, двоеточие, дефис или слэш, до 50 символов")
	}
	if in.AreaM2 != nil && *in.AreaM2 != "" {
		area, err := decimal.NewFromString(strings.ReplaceAll(*in.AreaM2, ",", "."))
		switch {
		case err != nil:
			fe.Add("area_m2", "invalid_number", "Площадь должна быть числом (например, 214.60)")
		case area.LessThanOrEqual(decimal.Zero):
			fe.Add("area_m2", "out_of_range", "Площадь должна быть больше нуля")
		case area.GreaterThan(decimal.NewFromInt(100_000_000)):
			fe.Add("area_m2", "out_of_range", "Площадь указана нереалистично большой")
		}
	}
	if in.Floors != nil && (*in.Floors < 0 || *in.Floors > 200) {
		fe.Add("floors", "out_of_range", "Количество этажей должно быть от 0 до 200")
	}
	if in.YearBuilt != nil && (*in.YearBuilt < 1800 || *in.YearBuilt > 2100) {
		fe.Add("year_built", "out_of_range", "Год постройки должен быть в диапазоне 1800–2100")
	}
	if in.Lat != nil && (*in.Lat < -90 || *in.Lat > 90) {
		fe.Add("lat", "out_of_range", "Широта должна быть в диапазоне -90…90")
	}
	if in.Lon != nil && (*in.Lon < -180 || *in.Lon > 180) {
		fe.Add("lon", "out_of_range", "Долгота должна быть в диапазоне -180…180")
	}
	if in.Walls != nil && len([]rune(*in.Walls)) > 100 {
		fe.Add("walls", "too_long", "Материал стен не должен превышать 100 символов")
	}
	if in.Condition != nil && len([]rune(*in.Condition)) > 100 {
		fe.Add("condition", "too_long", "Состояние не должно превышать 100 символов")
	}
	return fe.Err()
}

// AssignmentInput — тело PUT /projects/{id}/assignment.
type AssignmentInput struct {
	Purpose          string  `json:"purpose"`
	ValueType        string  `json:"value_type"`
	ValuationDate    *string `json:"valuation_date,omitempty"`
	Customer         *string `json:"customer,omitempty"`
	Restrictions     *string `json:"restrictions,omitempty"`
	Basis            *string `json:"basis,omitempty"`
	ClientID         *string `json:"client_id,omitempty"`
	ExpectedRevision *int    `json:"expected_revision,omitempty"`
}

// Validate проверяет задание на оценку.
func (in *AssignmentInput) Validate() error {
	var fe FieldErrors
	if strings.TrimSpace(in.Purpose) == "" {
		fe.Add("purpose", "required", "Укажите цель оценки")
	} else if len([]rune(in.Purpose)) > 500 {
		fe.Add("purpose", "too_long", "Цель оценки не должна превышать 500 символов")
	}
	if strings.TrimSpace(in.ValueType) == "" {
		fe.Add("value_type", "required", "Укажите вид стоимости")
	} else if len([]rune(in.ValueType)) > 100 {
		fe.Add("value_type", "too_long", "Вид стоимости не должен превышать 100 символов")
	}
	if in.ClientID != nil && strings.TrimSpace(*in.ClientID) != "" {
		if _, err := uuid.Parse(strings.TrimSpace(*in.ClientID)); err != nil {
			fe.Add("client_id", "invalid_uuid", "client_id должен быть UUID")
		}
	}
	if in.ValuationDate == nil || strings.TrimSpace(*in.ValuationDate) == "" {
		fe.Add("valuation_date", "required", "Укажите дату оценки")
	} else {
		d, err := time.Parse(dateLayout, *in.ValuationDate)
		switch {
		case err != nil:
			fe.Add("valuation_date", "invalid_date", "Дата оценки должна быть в формате ГГГГ-ММ-ДД")
		case d.Year() < 1900 || d.Year() > 2100:
			fe.Add("valuation_date", "out_of_range", "Дата оценки должна быть в диапазоне 1900–2100")
		}
	}
	if in.Customer != nil && len([]rune(*in.Customer)) > 500 {
		fe.Add("customer", "too_long", "Заказчик не должен превышать 500 символов")
	}
	if in.Restrictions != nil && len([]rune(*in.Restrictions)) > 2000 {
		fe.Add("restrictions", "too_long", "Ограничения не должны превышать 2000 символов")
	}
	if in.Basis != nil && len([]rune(*in.Basis)) > 2000 {
		fe.Add("basis", "too_long", "Основание не должно превышать 2000 символов")
	}
	return fe.Err()
}

// EvidenceInput — тело POST /projects/{id}/evidence.
type EvidenceInput struct {
	FieldKey            string   `json:"field_key"`
	Label               string   `json:"label,omitempty"`
	ValueType           string   `json:"value_type"`
	ValueText           *string  `json:"value_text,omitempty"`
	ValueNum            *string  `json:"value_num,omitempty"`
	ValueDate           *string  `json:"value_date,omitempty"`
	ValueBool           *bool    `json:"value_bool,omitempty"`
	Unit                string   `json:"unit,omitempty"`
	Currency            string   `json:"currency,omitempty"`
	SourceType          string   `json:"source_type,omitempty"`
	SourceDocumentID    *string  `json:"source_document_id,omitempty"`
	SourcePage          *int     `json:"source_page,omitempty"`
	SourceFragment      *string  `json:"source_fragment,omitempty"`
	SourceObservationID *string  `json:"source_observation_id,omitempty"`
	Confidence          *float64 `json:"confidence,omitempty"`
}

var evidenceValueTypes = map[string]struct{}{
	"string": {}, "number": {}, "money": {}, "date": {}, "bool": {}, "enum": {},
}

var evidenceSourceTypes = map[string]struct{}{
	"document": {}, "manual": {}, "market": {}, "calculation": {},
}

// Validate проверяет факт: типизированное значение, источник, confidence.
func (in *EvidenceInput) Validate() error {
	var fe FieldErrors
	if !fieldKeyRe.MatchString(in.FieldKey) {
		fe.Add("field_key", "invalid_format", "Ключ поля: строчная латиница, цифры, точка или подчёркивание, 2–64 символа")
	}
	if len([]rune(in.Label)) > 200 {
		fe.Add("label", "too_long", "Название поля не должно превышать 200 символов")
	}
	if _, ok := evidenceValueTypes[in.ValueType]; !ok {
		fe.Add("value_type", "invalid_value", "Тип значения: string, number, money, date, bool или enum")
		return fe.Err()
	}
	switch in.ValueType {
	case "string", "enum":
		if in.ValueText == nil || strings.TrimSpace(*in.ValueText) == "" {
			fe.Add("value_text", "required", "Укажите текстовое значение факта")
		}
	case "number", "money":
		if in.ValueNum == nil || strings.TrimSpace(*in.ValueNum) == "" {
			fe.Add("value_num", "required", "Укажите числовое значение факта")
		} else if _, err := decimal.NewFromString(strings.ReplaceAll(*in.ValueNum, ",", ".")); err != nil {
			fe.Add("value_num", "invalid_number", "Числовое значение должно быть числом (например, 1234.56)")
		}
		if in.ValueType == "money" {
			if !currencyRe.MatchString(in.Currency) {
				fe.Add("currency", "required", "Для денежного значения укажите валюту в формате ISO 4217 (например, RUB)")
			}
		}
	case "date":
		if in.ValueDate == nil || strings.TrimSpace(*in.ValueDate) == "" {
			fe.Add("value_date", "required", "Укажите дату факта")
		} else if _, err := time.Parse(dateLayout, *in.ValueDate); err != nil {
			fe.Add("value_date", "invalid_date", "Дата факта должна быть в формате ГГГГ-ММ-ДД")
		}
	case "bool":
		if in.ValueBool == nil {
			fe.Add("value_bool", "required", "Укажите логическое значение факта")
		}
	}
	if len([]rune(in.Unit)) > 30 {
		fe.Add("unit", "too_long", "Единица измерения не должна превышать 30 символов")
	}
	if in.SourceType != "" {
		if _, ok := evidenceSourceTypes[in.SourceType]; !ok {
			fe.Add("source_type", "invalid_value", "Источник: document, manual, market или calculation")
		}
	}
	if in.SourceDocumentID != nil && *in.SourceDocumentID != "" {
		if _, err := uuid.Parse(*in.SourceDocumentID); err != nil {
			fe.Add("source_document_id", "invalid_uuid", "Документ-источник должен быть указан корректным UUID")
		}
		if in.SourceType == "document" && (in.SourcePage == nil || *in.SourcePage < 1) {
			fe.Add("source_page", "required", "Для факта из документа укажите номер страницы")
		}
	}
	if in.SourceFragment != nil && len([]rune(*in.SourceFragment)) > 2000 {
		fe.Add("source_fragment", "too_long", "Фрагмент источника не должен превышать 2000 символов")
	}
	if in.Confidence != nil && (*in.Confidence < 0 || *in.Confidence > 1) {
		fe.Add("confidence", "out_of_range", "Достоверность должна быть в диапазоне 0…1")
	}
	return fe.Err()
}

// DraftSectionInput — раздел черновика.
type DraftSectionInput struct {
	Code        string           `json:"code"`
	Title       string           `json:"title"`
	Body        string           `json:"body"`
	EvidenceIDs []string         `json:"evidence_ids,omitempty"`
	Numbers     []map[string]any `json:"numbers,omitempty"`
}

// ValidateSections проверяет разделы черновика (без проверки существования evidence).
func ValidateSections(sections []DraftSectionInput) error {
	var fe FieldErrors
	if len(sections) == 0 {
		fe.Add("sections", "required", "Черновик должен содержать хотя бы один раздел")
		return fe.Err()
	}
	seen := map[string]struct{}{}
	for i, s := range sections {
		prefix := fmt.Sprintf("sections[%d]", i)
		if !sectionCodeRe.MatchString(s.Code) {
			fe.Add(prefix+".code", "invalid_format", "Код раздела: строчная латиница, цифры, точка, дефис или подчёркивание")
		}
		if _, dup := seen[s.Code]; dup {
			fe.Add(prefix+".code", "duplicate", "Код раздела повторяется")
		}
		seen[s.Code] = struct{}{}
		if strings.TrimSpace(s.Title) == "" {
			fe.Add(prefix+".title", "required", "Укажите заголовок раздела")
		} else if len([]rune(s.Title)) > 200 {
			fe.Add(prefix+".title", "too_long", "Заголовок раздела не должен превышать 200 символов")
		}
		if strings.TrimSpace(s.Body) == "" {
			fe.Add(prefix+".body", "required", "Текст раздела не может быть пустым")
		} else if len([]rune(s.Body)) > 20000 {
			fe.Add(prefix+".body", "too_long", "Текст раздела не должен превышать 20 000 символов")
		}
		for j, id := range s.EvidenceIDs {
			if _, err := uuid.Parse(id); err != nil {
				fe.Add(fmt.Sprintf("%s.evidence_ids[%d]", prefix, j), "invalid_uuid", "Ссылка на факт должна быть UUID")
			}
		}
		if len(s.Numbers) > 100 {
			fe.Add(prefix+".numbers", "too_many", "Слишком много числовых утверждений в разделе")
		}
	}
	return fe.Err()
}

// ReviewDecisionInput — тело утверждения/отклонения.
type ReviewDecisionInput struct {
	ExpectedRevision     *int     `json:"expected_revision,omitempty"`
	Comment              string   `json:"comment,omitempty"`
	AcknowledgedFindings []string `json:"acknowledged_findings,omitempty"`
}

// Validate проверяет решение эксперта.
func (in ReviewDecisionInput) Validate() error {
	var fe FieldErrors
	if in.ExpectedRevision == nil {
		fe.Add("expected_revision", "required", "Укажите expected_revision")
	} else if *in.ExpectedRevision < 1 {
		fe.Add("expected_revision", "invalid", "expected_revision должен быть положительным целым")
	}
	if len([]rune(in.Comment)) > 2000 {
		fe.Add("comment", "too_long", "Комментарий не должен превышать 2000 символов")
	}
	if len(in.AcknowledgedFindings) > 100 {
		fe.Add("acknowledged_findings", "too_many", "Слишком много подтверждённых замечаний")
	}
	return fe.Err()
}

// ComparableDecisionInput — тело PATCH /comparables/{id}.
type ComparableDecisionInput struct {
	Status           string `json:"status"`
	SelectionReason  string `json:"selection_reason,omitempty"`
	ExpectedRevision *int   `json:"expected_revision,omitempty"`
}

// Validate проверяет решение по аналогу.
func (in ComparableDecisionInput) Validate() error {
	var fe FieldErrors
	if in.Status != "approved" && in.Status != "rejected" {
		fe.Add("status", "invalid_value", "Статус аналога: approved или rejected")
	}
	if in.ExpectedRevision == nil {
		fe.Add("expected_revision", "required", "Укажите expected_revision")
	} else if *in.ExpectedRevision < 1 {
		fe.Add("expected_revision", "invalid", "expected_revision должен быть положительным целым")
	}
	if len([]rune(in.SelectionReason)) > 2000 {
		fe.Add("selection_reason", "too_long", "Причина выбора не должна превышать 2000 символов")
	}
	return fe.Err()
}

// ComparableCreateInput — тело POST /comparables (ручное добавление).
type ComparableCreateInput struct {
	ObservationID    string         `json:"observation_id,omitempty"`
	SelectionReason  string         `json:"selection_reason,omitempty"`
	Snapshot         map[string]any `json:"snapshot"`
	ExpectedRevision *int           `json:"expected_revision,omitempty"`
}

// Validate проверяет ручной аналог.
func (in ComparableCreateInput) Validate() error {
	var fe FieldErrors
	if len(in.Snapshot) == 0 {
		fe.Add("snapshot", "required", "Снимок аналога обязателен: перечислите исходные поля объекта")
	}
	if len([]rune(in.SelectionReason)) > 2000 {
		fe.Add("selection_reason", "too_long", "Причина выбора не должна превышать 2000 символов")
	}
	return fe.Err()
}
