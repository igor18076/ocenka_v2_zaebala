// Package legacy — контролируемый импорт данных старого приложения (AC16/LA21).
//
// Пользователь загружает JSON-экспорт, сформированный старым приложением
// (`scripts/legacy-import/export.mjs`, схема `ocenka.legacy.v1`). Этот пакет
// проверяет структуру, преобразует поддерживаемые сущности в актуальную модель
// (проект + объект) и формирует отчёт. Неподдерживаемые сущности не теряются:
// исходный файл сохраняется в S3, а их количество и причины попадают в отчёт.
package legacy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// SchemaV1 — единственная поддерживаемая версия формата экспорта.
const SchemaV1 = "ocenka.legacy.v1"

// MaxPayloadBytes ограничивает размер загружаемого JSON (32 МиБ).
const MaxPayloadBytes = 32 << 20

// MaxProjects ограничивает число импортируемых проектов за один файл.
const MaxProjects = 2000

// Export — JSON старого приложения.
type Export struct {
	Schema  string                      `json:"schema"`
	Counts  map[string]int              `json:"counts"`
	Data    map[string][]map[string]any `json:"data"`
	Source  string                      `json:"source_db"`
	Created string                      `json:"exported_at"`
}

// ProjectPlan — проект и объект, готовые к созданию.
type ProjectPlan struct {
	LegacyID string
	Code     string
	Title    string
	Asset    AssetPlan
}

// AssetPlan — характеристики объекта из legacy-записи.
type AssetPlan struct {
	Kind       string
	Address    string
	Region     string
	City       string
	Cadastral  string
	AreaM2     string
	Floors     string
	YearBuilt  string
	Walls      string
	Condition  string
	Attributes map[string]string
}

// Preview — результат проверки файла без записи в БД.
type Preview struct {
	Valid          bool           `json:"valid"`
	Schema         string         `json:"schema"`
	SHA256         string         `json:"sha256"`
	Errors         []string       `json:"errors"`
	Warnings       []string       `json:"warnings"`
	Projects       []ProjectPlan  `json:"-"`
	ProjectCount   int            `json:"project_count"`
	MissingFields  map[string]int `json:"missing_fields"`
	Conflicts      []string       `json:"conflicts"`
	Unsupported    map[string]int `json:"unsupported"`
	DocumentsCount int            `json:"documents_count"`
	Note           string         `json:"note"`
}

// UnsupportedEntities — сущности экспорта, которые не преобразуются в текущую
// модель автоматически. Они сохраняются в исходном файле и перечисляются в отчёте.
var UnsupportedEntities = []string{
	"users", "clients", "requests", "analogs", "analog_adjustments",
	"calculation_settings", "calculation_comparable_rows", "valuation_results",
	"fso_items", "report_sections", "object_documents",
}

// Parse проверяет JSON, схему и размер, но не преобразует данные.
func Parse(raw []byte) (Export, string, []string) {
	var out Export
	var errs []string
	sum := sha256.Sum256(raw)
	sha := hex.EncodeToString(sum[:])
	if len(raw) == 0 {
		return out, sha, []string{"файл пуст"}
	}
	if len(raw) > MaxPayloadBytes {
		return out, sha, []string{fmt.Sprintf("файл больше %d МиБ", MaxPayloadBytes>>20)}
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, sha, []string{"некорректный JSON: " + err.Error()}
	}
	if out.Schema == "" {
		errs = append(errs, "не указана схема (поле schema)")
	} else if out.Schema != SchemaV1 {
		errs = append(errs, fmt.Sprintf("неподдерживаемая схема %q (ожидается %s)", out.Schema, SchemaV1))
	}
	if len(out.Data) == 0 {
		errs = append(errs, "в файле нет данных (поле data)")
	}
	if objects := out.Data["objects"]; len(objects) > MaxProjects {
		errs = append(errs, fmt.Sprintf("слишком много объектов: %d (максимум %d)", len(objects), MaxProjects))
	}
	return out, sha, errs
}

// BuildPreview преобразует объекты в проекты и проверяет конфликты кодов с уже
// существующими проектами организации.
func BuildPreview(exp Export, sha string, existingCodes map[string]bool) Preview {
	preview := Preview{
		Valid:         true,
		Schema:        exp.Schema,
		SHA256:        sha,
		Errors:        []string{},
		Warnings:      []string{},
		Conflicts:     []string{},
		MissingFields: map[string]int{},
		Unsupported:   map[string]int{},
	}
	for _, key := range UnsupportedEntities {
		if count := len(exp.Data[key]); count > 0 {
			preview.Unsupported[key] = count
			if key == "object_documents" {
				preview.DocumentsCount = count
			}
		}
	}
	objects := exp.Data["objects"]
	for index, object := range objects {
		plan, missing := convertObject(object, index)
		for _, field := range missing {
			preview.MissingFields[field]++
		}
		if forCode, ok := existingCodes[plan.Code]; ok && forCode {
			preview.Conflicts = append(preview.Conflicts, plan.Code)
			continue
		}
		preview.Projects = append(preview.Projects, plan)
	}
	preview.ProjectCount = len(preview.Projects)
	if preview.ProjectCount == 0 {
		preview.Warnings = append(preview.Warnings, "в файле нет объектов для импорта")
	}
	if len(preview.MissingFields) > 0 {
		preview.Warnings = append(preview.Warnings, "часть характеристик отсутствует и будет сохранена пустой")
	}
	if preview.DocumentsCount > 0 {
		preview.Warnings = append(preview.Warnings,
			fmt.Sprintf("%d документов не импортируются: бинарные файлы в JSON-экспорте отсутствуют, метаданные остаются в исходном файле", preview.DocumentsCount))
	}
	if preview.Conflicts != nil {
		preview.Warnings = append(preview.Warnings,
			fmt.Sprintf("%d объектов пропущено: проект с таким кодом уже существует", len(preview.Conflicts)))
	}
	sort.Strings(preview.Conflicts)
	preview.Note = "импорт создаёт проекты и объекты; остальные сущности сохраняются в исходном файле (S3) и перечислены в отчёте"
	return preview
}

// convertObject строит проект/объект из legacy-записи таблицы objects.
func convertObject(object map[string]any, index int) (ProjectPlan, []string) {
	str := func(key string) string {
		value, ok := object[key]
		if !ok || value == nil {
			return ""
		}
		switch typed := value.(type) {
		case string:
			return strings.TrimSpace(typed)
		case float64:
			return strconv.FormatFloat(typed, 'f', -1, 64)
		default:
			return strings.TrimSpace(fmt.Sprint(typed))
		}
	}
	legacyID := str("id")
	if legacyID == "" {
		legacyID = fmt.Sprintf("row-%d", index)
	}
	code := "LEG-" + sanitizeCode(legacyID)
	title := str("title")
	if title == "" {
		title = "Объект " + legacyID
	}
	var missing []string
	plan := ProjectPlan{
		LegacyID: legacyID,
		Code:     code,
		Title:    title,
		Asset: AssetPlan{
			Kind:      normalizeKind(firstNonEmpty(str("type"), str("kind"))),
			Address:   str("address"),
			Region:    str("region"),
			City:      str("city"),
			Cadastral: str("cadastral"),
			AreaM2:    str("area"),
			Floors:    str("floors"),
			YearBuilt: str("year"),
			Walls:     str("wall_material"),
			Condition: str("cond"),
			Attributes: map[string]string{
				"legacy_id":  legacyID,
				"purpose":    str("purpose"),
				"value_type": str("value_type"),
				"client":     str("client"),
			},
		},
	}
	for name, value := range map[string]string{
		"address": plan.Asset.Address, "area": plan.Asset.AreaM2,
		"cadastral": plan.Asset.Cadastral, "year": plan.Asset.YearBuilt,
	} {
		if value == "" {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return plan, missing
}

// normalizeKind приводит тип объекта старого приложения к допустимым видам
// текущей модели (иначе CreateAsset отклонит значение).
func normalizeKind(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case value == "":
		return "other"
	case strings.Contains(value, "кварт"), strings.Contains(value, "apart"):
		return "apartment"
	case strings.Contains(value, "дом"), strings.Contains(value, "house"), strings.Contains(value, "коттедж"):
		return "residential_house"
	case strings.Contains(value, "земл"), strings.Contains(value, "участ"), strings.Contains(value, "land"):
		return "land"
	case strings.Contains(value, "коммер"), strings.Contains(value, "офис"),
		strings.Contains(value, "магазин"), strings.Contains(value, "склад"),
		strings.Contains(value, "commercial"), strings.Contains(value, "office"), strings.Contains(value, "retail"):
		return "commercial"
	case value == "residential_house", value == "apartment", value == "commercial", value == "land", value == "other":
		return value
	default:
		return "other"
	}
}

func sanitizeCode(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 28 {
		out = out[:28]
	}
	if out == "" {
		out = uuid.NewString()[:8]
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
