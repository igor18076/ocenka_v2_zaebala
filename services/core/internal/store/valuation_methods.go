package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
)

// Коды методик каталога valuation. Legacy-алиас comparative_market сохранён
// для обратной совместимости старых клиентов/тестов.
const (
	MethodComparative = "comparative.real_estate.v1"
	MethodIncome      = "income.real_estate.v1"
	MethodCost        = "cost.real_estate.ncs.v1"
	MethodCombined    = "combined.real_estate.v1"
)

// CanonicalMethodCode нормализует код методики (legacy alias → канонический).
func CanonicalMethodCode(code string) string {
	c := strings.TrimSpace(code)
	switch c {
	case "comparative_market", "comparative":
		return MethodComparative
	}
	return c
}

// MethodRequirements — workflow-требования методики (не формула; формула и
// валидация входов остаются в valuation и версионируются отдельно).
// Требования применяются core до создания задания расчёта и в readiness.
type MethodRequirements struct {
	Code                   string   `json:"code"`
	Title                  string   `json:"title"`
	Approach               string   `json:"approach"`
	Summary                string   `json:"summary"`
	RequiresComparables    bool     `json:"requires_comparables"`
	ConditionalComparables bool     `json:"conditional_comparables,omitempty"`
	MinComparables         int      `json:"min_comparables"`
	RequiresSubjectArea    bool     `json:"requires_subject_area"`
	RequiredInputs         []string `json:"required_inputs"`
	OptionalInputs         []string `json:"optional_inputs"`
	RequiredObjectFields   []string `json:"required_object_fields"`
	Applicability          []string `json:"applicability"`
	Limitations            []string `json:"limitations"`
	ComparableRule         string   `json:"comparable_rule,omitempty"`
	ComparableQualityRule  string   `json:"comparable_quality_rule,omitempty"`
	RequirementsVersion    string   `json:"requirements_version"`
}

// RequirementsVersion — версия workflow-конфигурации (не методики).
const RequirementsVersion = "requirements-v1"

// RequirementsCatalog возвращает конфигурацию требований по всем методикам.
func RequirementsCatalog() []MethodRequirements {
	return []MethodRequirements{
		{
			Code: MethodComparative, Title: "Сравнительный подход (недвижимость)", Approach: "comparative",
			Summary:             "Стоимость объекта по утверждённым аналогам с поправками и весами.",
			RequiresComparables: true, MinComparables: 1, RequiresSubjectArea: true,
			RequiredInputs:       []string{"subject_area_m2", "comparable_rows[].price", "comparable_rows[].area_m2"},
			OptionalInputs:       []string{"comparable_rows[].weight", "comparable_rows[].adj_torg_pct", "comparable_rows[].adj_loc_pct", "comparable_rows[].adj_rep_pct", "comparable_rows[].adj_flr_pct"},
			RequiredObjectFields: []string{"area_m2"},
			Applicability:        []string{"Объекты, для которых есть сопоставимые рыночные предложения (квартиры, комнаты, дома, участки, коммерческая, гаражи).", "Требуется площадь объекта оценки и минимум один утверждённый аналог с ценой и площадью."},
			Limitations: []string{
				"Поправки складываются алгебраически и применяются одним множителем.",
				"Веса нормируются на сумму положительных весов; при Σw = 0 стоимость = 0 с предупреждением.",
				"Строки с ценой или площадью ≤ 0 исключаются с предупреждением.",
			},
			ComparableRule:        "Нужен хотя бы один утверждённый аналог (min=1); нерассмотренные кандидаты расчёт не блокируют и в расчёт не входят.",
			ComparableQualityRule: "У каждого утверждённого аналога должны быть цена > 0 и площадь > 0; корректировки задаются в снимке аналога.",
			RequirementsVersion:   RequirementsVersion,
		},
		{
			Code: MethodCost, Title: "Затратный подход по НЦС", Approach: "cost",
			Summary:             "Стоимость строительства/воспроизводства по НЦС и коэффициентам; аналоги не требуются.",
			RequiresComparables: false, MinComparables: 0, RequiresSubjectArea: false,
			RequiredInputs:       []string{"cost.n", "cost.m"},
			OptionalInputs:       []string{"cost.k_per", "cost.k_reg", "cost.k_zon", "cost.k_seis", "cost.k_f", "cost.zd", "cost.k_ind", "cost.vat_pct", "cost.rate_code"},
			RequiredObjectFields: []string{},
			Applicability:        []string{"Оценка затрат на воспроизводство/замещение объекта по нормативам НЦС.", "Аналоги и подтверждённые факты для расчёта не требуются; нужны базовый показатель НЦС и мощность объекта."},
			Limitations: []string{
				"НЦС даёт стоимость строительства; износ и стоимость земельного участка в формуле отсутствуют.",
				"Интерполяции по мощности нет: выбранная строка НЦС используется как есть.",
				"Значение cost.n должно быть обосновано выбранной таблицей/расценкой НЦС.",
			},
			ComparableRule:      "Методика не требует объектов-аналогов; наличие/отсутствие аналогов не блокирует расчёт.",
			RequirementsVersion: RequirementsVersion,
		},
		{
			Code: MethodIncome, Title: "Доходный подход (прямая капитализация)", Approach: "income",
			Summary:             "Стоимость через рыночную арендную ставку, недозагрузку, расходы и ставку капитализации; аналоги не требуются.",
			RequiresComparables: false, MinComparables: 0, RequiresSubjectArea: false,
			RequiredInputs:       []string{"income.area_m2", "income.rent_per_m2_month", "income.vacancy_pct", "income.opex_pct", "income.cap_rate_pct"},
			OptionalInputs:       []string{"income.rent_analogs[]"},
			RequiredObjectFields: []string{},
			Applicability:        []string{"Объекты, приносящие доход (аренда).", "Аналоги и подтверждённые факты для расчёта не требуются; нужны параметры income.*."},
			Limitations: []string{
				"Прямая капитализация без дисконтирования, прогнозного периода и терминальной стоимости.",
				"vacancy и opex применяются последовательно мультипликативно; НДС/налог на имущество/CAPEX не добавлены.",
				"Ставка по арендным аналогам не подставляется автоматически (справочно).",
			},
			ComparableRule:      "Методика не требует объектов-аналогов; наличие/отсутствие аналогов не блокирует расчёт.",
			RequirementsVersion: RequirementsVersion,
		},
		{
			Code: MethodCombined, Title: "Согласование подходов", Approach: "combined",
			Summary:                "Взвешенное согласование сравнительного, доходного и затратного подходов.",
			ConditionalComparables: true, RequiresComparables: false, MinComparables: 1, RequiresSubjectArea: true,
			RequiredInputs:       []string{"subject_area_m2", "weights.comp", "weights.income", "weights.cost", "applied.comp", "applied.income", "applied.cost"},
			OptionalInputs:       []string{"income.*", "cost.*"},
			RequiredObjectFields: []string{"area_m2"},
			Applicability:        []string{"Итоговая оценка согласованием применимых подходов.", "Аналоги нужны только если включён сравнительный подход (applied.comp=true); доходный/затратный — при своих applied-флагах."},
			Limitations: []string{
				"Итог = Σ(применённый подход × вес) / Σ(применённые веса); веса округляются до 2 знаков.",
				"Сравнительный подход использует только утверждённые аналоги; доходный/затратный — параметры income/cost.",
			},
			ComparableRule:        "Аналоги обязательны только при applied.comp=true (min=1); при applied.comp=false не требуются.",
			ComparableQualityRule: "Для включённого сравнительного подхода — цена и площадь > 0 у каждого утверждённого аналога.",
			RequirementsVersion:   RequirementsVersion,
		},
	}
}

// MethodRequirementsFor возвращает требования по каноническому коду.
func MethodRequirementsFor(code string) (MethodRequirements, bool) {
	c := CanonicalMethodCode(code)
	for _, r := range RequirementsCatalog() {
		if r.Code == c {
			return r, true
		}
	}
	return MethodRequirements{}, false
}

// methodAppliesToArea сообщает, требуется ли subject_area_m2 (для UI/readiness).
func methodAppliesToArea(code string) bool {
	switch CanonicalMethodCode(code) {
	case MethodComparative, MethodCombined:
		return true
	}
	return false
}

// truthyParam интерпретирует bool/строку/число из JSON-параметров.
func truthyParam(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "true" || s == "1" || s == "on" || s == "yes" || s == "да"
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	}
	return false
}

// getParam ищет значение по пути "a.b" в map.
func getParam(m map[string]any, path string) (any, bool) {
	if m == nil {
		return nil, false
	}
	parts := strings.Split(path, ".")
	var cur any = m
	for _, part := range parts {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = mm[part]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// hasParamValue — значение задано и не пустое.
func hasParamValue(m map[string]any, path string) bool {
	v, ok := getParam(m, path)
	if !ok || v == nil {
		return false
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x) != ""
	}
	return true
}

// comparablesRequirement возвращает (нужны ли аналоги, минимум, причина) с
// учётом conditional-логики combined и переданных параметров.
func comparablesRequirement(code string, params map[string]any) (bool, int, string) {
	req, ok := MethodRequirementsFor(code)
	if !ok {
		return false, 0, ""
	}
	if req.Code == MethodCombined {
		applied, _ := getParam(params, "applied")
		am, _ := applied.(map[string]any)
		if truthyParam(am["comp"]) {
			return true, 1, "включён сравнительный подход (applied.comp=true)"
		}
		return false, 0, "сравнительный подход не включён (applied.comp=false)"
	}
	if req.RequiresComparables {
		return true, req.MinComparables, req.ComparableRule
	}
	return false, 0, req.ComparableRule
}

// missingMethodParams перечисляет отсутствующие обязательные параметры
// методики, которые вводятся пользователем (overrides) и не берутся из карточки
// объекта. Точные значения/диапазоны проверяет valuation.
func missingMethodParams(code string, params map[string]any) []string {
	c := CanonicalMethodCode(code)
	required := []string{}
	switch c {
	case MethodIncome:
		required = []string{"income.area_m2", "income.rent_per_m2_month", "income.vacancy_pct", "income.opex_pct", "income.cap_rate_pct"}
	case MethodCost:
		required = []string{"cost.n", "cost.m"}
	case MethodCombined:
		required = []string{"weights.comp", "weights.income", "weights.cost", "applied.comp", "applied.income", "applied.cost"}
		applied, _ := getParam(params, "applied")
		am, _ := applied.(map[string]any)
		if truthyParam(am["income"]) {
			required = append(required, "income.area_m2", "income.rent_per_m2_month", "income.vacancy_pct", "income.opex_pct", "income.cap_rate_pct")
		}
		if truthyParam(am["cost"]) {
			required = append(required, "cost.n", "cost.m")
		}
	}
	missing := make([]string, 0)
	for _, path := range required {
		if !hasParamValue(params, path) {
			missing = append(missing, path)
		}
	}
	return missing
}

var paramLabels = map[string]string{
	"subject_area_m2":           "Площадь объекта оценки, м²",
	"comparable_rows":           "Утверждённые аналоги для расчёта",
	"comparable_rows[].price":   "Цена аналога",
	"comparable_rows[].area_m2": "Площадь аналога",
	"income.area_m2":            "Площадь для расчёта дохода (PGI), м²",
	"income.rent_per_m2_month":  "Рыночная арендная ставка, ₽/м² в месяц",
	"income.vacancy_pct":        "Недозагрузка, %",
	"income.opex_pct":           "Операционные расходы, % от EGI",
	"income.cap_rate_pct":       "Ставка капитализации, %",
	"cost.n":                    "Базовый показатель НЦС, ₽/м²",
	"cost.m":                    "Мощность объекта для НЦС, м²",
	"weights.comp":              "Вес сравнительного подхода, %",
	"weights.income":            "Вес доходного подхода, %",
	"weights.cost":              "Вес затратного подхода, %",
	"applied.comp":              "Включить сравнительный подход",
	"applied.income":            "Включить доходный подход",
	"applied.cost":              "Включить затратный подход",
}

// ParamLabel возвращает человекочитаемое имя поля/параметра (или сам путь).
func ParamLabel(path string) string {
	if l, ok := paramLabels[path]; ok {
		return l
	}
	if strings.HasPrefix(path, "comparable_rows[") {
		parts := strings.SplitN(strings.TrimPrefix(path, "comparable_rows["), "]", 2)
		suffix := ""
		if len(parts) > 1 {
			suffix = parts[1]
		}
		switch suffix {
		case ".price":
			return "Цена аналога #" + parts[0]
		case ".area_m2":
			return "Площадь аналога #" + parts[0]
		case ".weight":
			return "Вес аналога #" + parts[0]
		}
		return "Аналог #" + parts[0]
	}
	return path
}

// sanitizeMethodParameters оставляет только известные valuationInput ключи и
// делает глубокую копию JSON-совместимого значения.
func sanitizeMethodParameters(params map[string]any) map[string]any {
	out := map[string]any{}
	if len(params) == 0 {
		return out
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return out
	}
	var full map[string]any
	if err := json.Unmarshal(raw, &full); err != nil {
		return out
	}
	for _, k := range []string{"weights", "applied", "income", "cost", "ncs"} {
		if v, ok := full[k]; ok && v != nil {
			out[k] = v
		}
	}
	return out
}

// mergeMethodParameters глубоко объединяет сохранённые параметры и overrides
// (overrides имеют приоритет; массивы заменяются целиком).
func mergeMethodParameters(base, overrides map[string]any) map[string]any {
	out := sanitizeMethodParameters(base)
	ov := sanitizeMethodParameters(overrides)
	for k, v := range ov {
		if bm, ok := out[k].(map[string]any); ok {
			if vm, ok2 := v.(map[string]any); ok2 {
				merged := map[string]any{}
				for kk, vv := range bm {
					merged[kk] = vv
				}
				for kk, vv := range vm {
					merged[kk] = vv
				}
				out[k] = merged
				continue
			}
		}
		out[k] = v
	}
	return out
}

// resolveMethod выбирает методику: явный запрос → сохранённая в проекте →
// comparative (обратная совместимость). Версия: явная → сохранённая → 1.
func resolveMethod(project *Project, reqCode string, reqVersion int) (string, int) {
	code := CanonicalMethodCode(reqCode)
	if code == "" && project != nil {
		code = CanonicalMethodCode(project.SelectedMethodCode)
	}
	if code == "" {
		code = MethodComparative
	}
	ver := reqVersion
	if ver <= 0 && project != nil {
		ver = project.SelectedMethodVersion
	}
	if ver <= 0 {
		ver = 1
	}
	return code, ver
}

// MethodSelectionInput — тело PUT /projects/{id}/method.
type MethodSelectionInput struct {
	MethodCode       string         `json:"method_code"`
	MethodVersion    int            `json:"method_version,omitempty"`
	Parameters       map[string]any `json:"parameters,omitempty"`
	ExpectedRevision *int           `json:"expected_revision,omitempty"`
}

// SetProjectMethod сохраняет выбранную методику и её параметры (черновик
// входных данных). Не запускает расчёт; повышает ревизию, чтобы прежние
// расчёты были помечены как относящиеся к старой редакции.
func (s *Store) SetProjectMethod(ctx context.Context, p Principal, projectID uuid.UUID,
	in MethodSelectionInput, meta RequestMeta) (*Project, error) {

	code := CanonicalMethodCode(in.MethodCode)
	if code == "" {
		return nil, httpx.Unprocessable("invalid_method", "Укажите код методики",
			[]httpx.FieldError{{Field: "method_code", Code: "required", Message: "Код методики обязателен"}})
	}
	if _, ok := MethodRequirementsFor(code); !ok {
		return nil, httpx.Unprocessable("method_not_found", "Методика "+code+" не найдена в каталоге",
			[]httpx.FieldError{{Field: "method_code", Code: "method_not_found", Message: "Неизвестный код методики"}})
	}
	ver := in.MethodVersion
	if ver <= 0 {
		ver = 1
	}
	if ver != 1 {
		return nil, httpx.Unprocessable("unsupported_method_version",
			fmt.Sprintf("Методика %s поддерживает версию 1, запрошена %d", code, ver),
			[]httpx.FieldError{{Field: "method_version", Code: "unsupported_method_version", Message: "Доступна версия 1"}})
	}
	var result *Project
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if err == pgx.ErrNoRows {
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
			apiErr = httpx.Conflict("project_archived", "Проект в архиве: изменения запрещены")
			return nil
		}
		params := project.MethodParameters
		if in.Parameters != nil {
			params = sanitizeMethodParameters(in.Parameters)
		}
		if _, err := tx.Exec(ctx, `UPDATE projects SET selected_method_code = $3,
			selected_method_version = $4, method_parameters = $5::jsonb
			WHERE id = $1 AND tenant_id = $2`, project.ID, p.TenantID, code, ver, mustJSON(params)); err != nil {
			return err
		}
		project.SelectedMethodCode, project.SelectedMethodVersion, project.MethodParameters = code, ver, params
		if err := bumpRevision(ctx, tx, p, project, "project.method_selected"); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "project.method_selected",
			TargetType: "project", TargetID: project.ID.String(), RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{"method_code": code, "method_version": ver, "revision": project.Revision},
		}); err != nil {
			return err
		}
		result = project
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

// advanceToCalculatingLocked переводит проект из любого pre-calculation этапа
// в CALCULATING по разрешённым переходам диаграммы (без пропуска проверок:
// вызывающий уже проверил readiness). Использует существующие переходы
// DRAFT→EVIDENCE_REVIEW→COMPARABLE_REVIEW→CALCULATING.
func (s *Store) advanceToCalculatingLocked(ctx context.Context, tx pgx.Tx, p Principal,
	project *Project, action string, meta RequestMeta) error {
	chain := map[domain.Status][]domain.Status{
		domain.StatusDraft:            {domain.StatusEvidenceReview, domain.StatusComparableReview, domain.StatusCalculating},
		domain.StatusEvidenceReview:   {domain.StatusComparableReview, domain.StatusCalculating},
		domain.StatusComparableReview: {domain.StatusCalculating},
		domain.StatusCalculating:      {},
	}
	steps, ok := chain[project.Status]
	if !ok {
		return nil
	}
	for _, to := range steps {
		if err := s.transitionLocked(ctx, tx, p, project, to, action, meta, false); err != nil {
			return err
		}
	}
	return nil
}

// allowedPreCalculationStatuses — статусы, из которых разрешён расчёт/завершение
// подбора (при выполненном readiness).
func allowedPreCalculationStatus(s domain.Status) bool {
	switch s {
	case domain.StatusDraft, domain.StatusEvidenceReview, domain.StatusComparableReview,
		domain.StatusCalculating, domain.StatusCalculationReview, domain.StatusDrafting:
		return true
	}
	return false
}

// sortedStrings возвращает отсортированную копию.
func sortedStrings(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

var _ = time.Now
