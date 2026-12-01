package methodology

import (
	"fmt"
)

// Коды методик (version 1). Одна версия = одна неизменяемая спецификация;
// изменение формулы требует новой версии, иначе уже выпущенные расчёты нельзя
// воспроизвести.
const (
	MethodComparative = "comparative.real_estate.v1"
	MethodIncome      = "income.real_estate.v1"
	MethodCost        = "cost.real_estate.ncs.v1"
	MethodCombined    = "combined.real_estate.v1"
)

// FieldSpec описывает входное поле методики.
type FieldSpec struct {
	Path     string `json:"path"`
	Unit     string `json:"unit"`
	Required bool   `json:"required"`
	Note     string `json:"note,omitempty"`
}

// Spec — спецификация версии методики. Сохраняется в method_versions.spec,
// хешируется в method_versions.checksum и публикуется через GET /methods/{code}.
type Spec struct {
	Code           string       `json:"code"`
	Version        int          `json:"version"`
	Title          string       `json:"title"`
	Domain         string       `json:"domain"`
	Approach       string       `json:"approach"`
	Currency       string       `json:"currency"`
	Formula        string       `json:"formula"`
	AdditionalForm []string     `json:"additional_formulas,omitempty"`
	Rounding       RoundingSpec `json:"rounding"`
	Inputs         []FieldSpec  `json:"inputs"`
	Limitations    []string     `json:"limitations"`
	LegacyBehavior []string     `json:"legacy_behavior"`
	SourceRefs     []string     `json:"source_refs"`
	ReviewStatus   string       `json:"review_status"`
}

// ReviewStatusRequired — методика перенесена из кода, но не подтверждена
// экспертом-оценщиком как соответствующая нормативам.
const ReviewStatusRequired = "requires_expert_review"

// Definition — методика каталога вместе с версией и контрольной суммой.
type Definition struct {
	Code       string
	Name       string
	Domain     string
	Approach   string
	Status     string
	Version    int
	SourceNote string
	Spec       Spec
	Checksum   string
}

// Catalog — каталог методик, поддерживаемых сервисом.
type Catalog struct {
	defs   []Definition
	byCode map[string]Definition
}

// DefaultCatalog собирает каталог version 1 из определений в коде.
func DefaultCatalog() (*Catalog, error) {
	defs, err := buildDefinitions()
	if err != nil {
		return nil, err
	}
	c := &Catalog{defs: defs, byCode: make(map[string]Definition, len(defs))}
	for _, d := range defs {
		if _, dup := c.byCode[d.Code]; dup {
			return nil, fmt.Errorf("methodology: duplicate method code %q", d.Code)
		}
		c.byCode[d.Code] = d
	}
	return c, nil
}

// Definitions возвращает все методики.
func (c *Catalog) Definitions() []Definition { return c.defs }

// Lookup возвращает методику по коду.
func (c *Catalog) Lookup(code string) (Definition, bool) {
	d, ok := c.byCode[code]
	return d, ok
}

// specChecksum считает checksum спецификации.
func specChecksum(s Spec) (string, error) {
	raw, err := CanonicalJSON(s)
	if err != nil {
		return "", err
	}
	return HashBytes(raw), nil
}

// buildDefinitions возвращает определения четырёх методик.
func buildDefinitions() ([]Definition, error) {
	rounding := roundingSpec(CurrencyRUB)

	comparative := Spec{
		Code:     MethodComparative,
		Version:  1,
		Title:    "Сравнительный подход (недвижимость)",
		Domain:   "real_estate",
		Approach: "comparative",
		Currency: CurrencyRUB,
		Formula: "C = round( S × Σ_i [ (P_i / A_i) × (1 + (adjTorg_i + adjLoc_i + adjRep_i + adjFlr_i)/100)" +
			" × w⁺_i / Σ_j w⁺_j ] ), где w⁺ = max(0, w)",
		Rounding: rounding,
		Inputs: []FieldSpec{
			{Path: "subject_area_m2", Unit: "m2", Required: true, Note: "площадь объекта оценки (subjectArea)"},
			{Path: "comparable_rows[].price", Unit: "RUB", Required: true, Note: "цена аналога"},
			{Path: "comparable_rows[].area_m2", Unit: "m2", Required: true, Note: "площадь аналога"},
			{Path: "comparable_rows[].weight", Unit: "ratio|%", Required: false,
				Note: "вес строки; нормируется на сумму положительных весов, поэтому доли 0.4 и проценты 40 эквивалентны"},
			{Path: "comparable_rows[].adj_torg_pct", Unit: "%", Required: false,
				Note: "поправка на торг; отсутствие = 0 (legacy toNum(undefined))"},
			{Path: "comparable_rows[].adj_loc_pct", Unit: "%", Required: false, Note: "поправка на локацию"},
			{Path: "comparable_rows[].adj_rep_pct", Unit: "%", Required: false, Note: "поправка на ремонт/состояние"},
			{Path: "comparable_rows[].adj_flr_pct", Unit: "%", Required: false, Note: "поправка на этаж"},
			{Path: "currency", Unit: "code", Required: false, Note: "по умолчанию RUB; другие валюты не поддерживаются"},
		},
		Limitations: []string{
			"Поправки складываются алгебраически и применяются одним множителем; последовательного перемножения (1+t)(1+l)(1+r)(1+f) в исходной системе нет.",
			"Веса нормируются на сумму положительных весов по валидным строкам; при Σw = 0 стоимость = 0 с предупреждением.",
			"Строки с ценой или площадью 0 исключаются (в legacy — молча, здесь — с предупреждением).",
			"Округление одно: до целых рублей после умножения на площадь.",
			"Медиана стоимости 1 м² не вычисляется: в legacy обе карточки «Медиана» и «Средняя» показывают среднее арифметическое (дефект сохранён только в display_legacy).",
		},
		LegacyBehavior: []string{
			"subjectArea с fallback 214.6 (CalcScreenV2.jsx:90) не воспроизводится: нулевая/отсутствующая площадь — ошибка.",
			"Непарсящиеся числа legacy молча приводил к 0 (toNum); здесь — ошибка разбора с полем.",
		},
		SourceRefs: []string{
			"ui_kits/ocenka-app-v2/CalcScreenV2.jsx:175-182",
			"ui_kits/ocenka-app-v2/CalcScreenV2.jsx:237-240",
			"ui_kits/ocenka-app-v2/ReportScreenV2.jsx:46-51",
			"backend/seed/initial-data.json:1067-1104",
			"docs/audit/VALUATION_FORMULAS.md#3",
		},
		ReviewStatus: ReviewStatusRequired,
	}

	income := Spec{
		Code:     MethodIncome,
		Version:  1,
		Title:    "Доходный подход (прямая капитализация)",
		Domain:   "real_estate",
		Approach: "income",
		Currency: CurrencyRUB,
		Formula:  "PGI = A × R × 12; NOI = PGI × (1 − vacancy/100) × (1 − opex/100); C = max(0, round(NOI / (cap/100))) при cap > 0, иначе 0",
		AdditionalForm: []string{
			"R_analog = round( Σ_i [ rentPerM2_i × (1 + (adjLoc_i + adjCond_i)/100) × w_i / Σw ] ) — справочно, в расчёт не подставляется",
		},
		Rounding: rounding,
		Inputs: []FieldSpec{
			{Path: "income.area_m2", Unit: "m2", Required: true, Note: "площадь для PGI (может отличаться от площади объекта)"},
			{Path: "income.rent_per_m2_month", Unit: "RUB/m2/month", Required: true, Note: "рыночная арендная ставка"},
			{Path: "income.vacancy_pct", Unit: "%", Required: true, Note: "недозагрузка, 0..100"},
			{Path: "income.opex_pct", Unit: "%", Required: true, Note: "операционные расходы, % от EGI, 0..100"},
			{Path: "income.cap_rate_pct", Unit: "%", Required: true, Note: "ставка капитализации; 0 → стоимость 0 (legacy)"},
			{Path: "income.rent_analogs[]", Unit: "list", Required: false, Note: "аналоги по аренде, только справочно"},
		},
		Limitations: []string{
			"Прямая капитализация без дисконтирования, прогнозного периода и терминальной стоимости.",
			"НДС, налог на имущество, налог на прибыль, CAPEX, амортизация, страховка в исходной формуле отсутствуют и не добавлены.",
			"vacancy и opex применяются последовательно мультипликативно: расходы считаются от EGI, а не от PGI.",
			"Ставка по арендным аналогам не подставляется автоматически (в legacy — ручная кнопка).",
		},
		LegacyBehavior: []string{
			"cap = 0 → 0 без деления на ноль (поведение incVal сохранено с предупреждением).",
			"Отрицательная ставка капитализации — ошибка (в legacy дала бы отрицательную стоимость и clamp 0).",
			"KPI-карточки legacy округляют PGI/EGI/NOI на каждом шаге (display_legacy); в формулу идёт неокруглённый NOI.",
		},
		SourceRefs: []string{
			"ui_kits/ocenka-app-v2/CalcScreenV2.jsx:183-189",
			"ui_kits/ocenka-app-v2/CalcScreenV2.jsx:103-109",
			"ui_kits/ocenka-app-v2/CalcScreenV2.jsx:368-370",
			"backend/seed/initial-data.json:1105-1148",
			"docs/audit/VALUATION_FORMULAS.md#4",
		},
		ReviewStatus: ReviewStatusRequired,
	}

	cost := Spec{
		Code:     MethodCost,
		Version:  1,
		Title:    "Затратный подход по НЦС",
		Domain:   "real_estate",
		Approach: "cost",
		Currency: CurrencyRUB,
		Formula:  "C = max(0, round( (N × M × Kper × Kreg × Kzon × Kseis × Kf + Zd) × Kind × (1 + VAT/100) ))",
		Rounding: rounding,
		Inputs: []FieldSpec{
			{Path: "cost.n", Unit: "RUB/m2", Required: true, Note: "базовый показатель НЦС"},
			{Path: "cost.m", Unit: "m2", Required: true, Note: "мощность объекта"},
			{Path: "cost.k_per", Unit: "ratio", Required: false, Note: "по умолчанию 1"},
			{Path: "cost.k_reg", Unit: "ratio", Required: false, Note: "по умолчанию 1"},
			{Path: "cost.k_zon", Unit: "ratio", Required: false, Note: "по умолчанию 1"},
			{Path: "cost.k_seis", Unit: "ratio", Required: false, Note: "по умолчанию 1"},
			{Path: "cost.k_f", Unit: "ratio", Required: false, Note: "по умолчанию 1"},
			{Path: "cost.zd", Unit: "RUB", Required: false, Note: "дополнительные затраты, по умолчанию 0"},
			{Path: "cost.k_ind", Unit: "ratio", Required: false, Note: "индекс-дефлятор, по умолчанию 1"},
			{Path: "cost.vat_pct", Unit: "%", Required: false, Note: "НДС, по умолчанию 20"},
			{Path: "cost.rate_code", Unit: "code", Required: false, Note: "код расценки (информативно, на расчёт не влияет)"},
			{Path: "ncs.base_rate", Unit: "row-ref", Required: false, Note: "выбор строки сводной таблицы НЦС по коду расценки: подставляет n, m, rate_code"},
			{Path: "ncs.k_per", Unit: "row-ref", Required: false, Note: "выбор строки таблицы 1 по региону"},
			{Path: "ncs.k_zon", Unit: "row-ref", Required: false, Note: "выбор строки таблицы 2 по региону"},
			{Path: "ncs.k_reg", Unit: "row-ref", Required: false, Note: "выбор строки таблицы 3 по региону"},
			{Path: "ncs.k_seis", Unit: "row-ref", Required: false, Note: "выбор строки пункта 34 по региону"},
			{Path: "ncs.k_f", Unit: "row-ref", Required: false, Note: "выбор строки таблицы 4 по региону"},
		},
		Limitations: []string{
			"НЦС даёт стоимость строительства; износ и стоимость земельного участка в формуле отсутствуют.",
			"Интерполяции по мощности нет: используется выбранная строка как есть.",
			"Значение cost.n = 95000 из seed не совпадает с таблицей НЦС для кода 01-02-001-01 (56 820 ₽/м² при мощности 1050 м²); источник истины требует решения эксперта.",
		},
		LegacyBehavior: []string{
			"Отсутствующие коэффициенты получают дефолты legacy: 1 (kPer..kf, kInd), 0 (Zd), 20 (НДС).",
			"Разбивка на экране округляет каждый шаг (:460-465) и может отличаться от формулы на 1–2 ₽ (display_legacy).",
			"Выбор строки НЦС заменяет параметры cost.* (как клик в UI) и фиксируется предупреждением ncs_override.",
		},
		SourceRefs: []string{
			"ui_kits/ocenka-app-v2/CalcScreenV2.jsx:190-193",
			"ui_kits/ocenka-app-v2/CalcScreenV2.jsx:460-465",
			"ui_kits/ocenka-app-v2/CalcScreenV2.jsx:135-152",
			"backend/seed/ncs-tables.json:1452-1466",
			"backend/seed/initial-data.json:1149-1161",
			"docs/audit/VALUATION_FORMULAS.md#5",
		},
		ReviewStatus: ReviewStatusRequired,
	}

	combined := Spec{
		Code:     MethodCombined,
		Version:  1,
		Title:    "Согласование подходов",
		Domain:   "real_estate",
		Approach: "combined",
		Currency: CurrencyRUB,
		Formula:  "C_итог = Σw = 0 ? 0 : round( Σ_k (applied_k ? C_k × w_k : 0) / Σ_k (applied_k ? w_k : 0) ), где веса округлены до 2 знаков (roundWeight)",
		AdditionalForm: []string{
			"₽/м² = round(C_итог / subject_area_m2)",
		},
		Rounding: rounding,
		Inputs: []FieldSpec{
			{Path: "subject_area_m2", Unit: "m2", Required: true, Note: "для цены за 1 м² и сравнительного подхода"},
			{Path: "weights.comp", Unit: "%", Required: true, Note: "0..100"},
			{Path: "weights.income", Unit: "%", Required: true, Note: "0..100"},
			{Path: "weights.cost", Unit: "%", Required: true, Note: "0..100"},
			{Path: "applied.comp", Unit: "bool", Required: true, Note: "включённость подхода"},
			{Path: "applied.income", Unit: "bool", Required: true, Note: "включённость подхода"},
			{Path: "applied.cost", Unit: "bool", Required: true, Note: "включённость подхода"},
			{Path: "comparable_rows[]", Unit: "list", Required: true, Note: "при applied.comp = true"},
			{Path: "income", Unit: "object", Required: true, Note: "при applied.income = true"},
			{Path: "cost", Unit: "object", Required: true, Note: "при applied.cost = true"},
		},
		Limitations: []string{
			"Диапазон стоимости (low/high) не вычисляется: в legacy это статические строки без формулы.",
			"Весовой матрицы коэффициентов согласования (критерии достоверности, баллы) в исходной системе нет.",
			"Невключённые подходы не рассчитываются: в компоненте остаётся только вес.",
			"Веса нормируются на фактическую сумму включённых весов; UI-автоперераспределение до 100% не воспроизводится.",
		},
		LegacyBehavior: []string{
			"Σw = 0 → итог 0 с предупреждением (legacy без деления на ноль).",
			"Веса и applied обязательны: молчаливые дефолты UI 60/10/30 и «все true» не применяются.",
			"Приоритет сохранённого final в ReportScreenV2.jsx:67 не воспроизводится: сервис всегда пересчитывает.",
		},
		SourceRefs: []string{
			"ui_kits/ocenka-app-v2/CalcScreenV2.jsx:194-196",
			"ui_kits/ocenka-app-v2/CalcScreenV2.jsx:255",
			"ui_kits/ocenka-app-v2/CalcScreenV2.jsx:28",
			"ui_kits/ocenka-app-v2/ReportScreenV2.jsx:46-67",
			"docs/audit/VALUATION_FORMULAS.md#6",
		},
		ReviewStatus: ReviewStatusRequired,
	}

	defs := []struct {
		code       string
		name       string
		approach   string
		sourceNote string
		spec       Spec
	}{
		{
			code:     MethodComparative,
			name:     "Сравнительный подход (недвижимость)",
			approach: "comparative",
			sourceNote: "Перенос compVal() из ui_kits/ocenka-app-v2/CalcScreenV2.jsx:175-182; эталон — " +
				"docs/audit/VALUATION_FORMULAS.md §3, seed backend/seed/initial-data.json:1067-1104. " +
				"Формулы существующей системы, не нормативная методика.",
			spec: comparative,
		},
		{
			code:     MethodIncome,
			name:     "Доходный подход (прямая капитализация)",
			approach: "income",
			sourceNote: "Перенос incVal() и rentAnalogRate() из ui_kits/ocenka-app-v2/CalcScreenV2.jsx:183-189, :103-109; " +
				"эталон — docs/audit/VALUATION_FORMULAS.md §4, seed :1105-1148. Формулы существующей системы.",
			spec: income,
		},
		{
			code:     MethodCost,
			name:     "Затратный подход по НЦС",
			approach: "cost",
			sourceNote: "Перенос cstVal() и applyNcsRow() из ui_kits/ocenka-app-v2/CalcScreenV2.jsx:190-193, :135-152; " +
				"таблицы backend/seed/ncs-tables.json (§5.2). Формулы существующей системы.",
			spec: cost,
		},
		{
			code:     MethodCombined,
			name:     "Согласование подходов",
			approach: "combined",
			sourceNote: "Перенос согласования из ui_kits/ocenka-app-v2/CalcScreenV2.jsx:194-196; " +
				"дубль в ReportScreenV2.jsx:46-67 (приоритет savedCalc.final не воспроизводится). " +
				"Диапазон low/high в исходном коде — статические строки без формулы.",
			spec: combined,
		},
	}

	out := make([]Definition, 0, len(defs))
	for _, d := range defs {
		sum, err := specChecksum(d.spec)
		if err != nil {
			return nil, fmt.Errorf("methodology: checksum %s: %w", d.code, err)
		}
		out = append(out, Definition{
			Code:       d.code,
			Name:       d.name,
			Domain:     "real_estate",
			Approach:   d.approach,
			Status:     "active",
			Version:    d.spec.Version,
			SourceNote: d.sourceNote,
			Spec:       d.spec,
			Checksum:   sum,
		})
	}
	return out, nil
}
