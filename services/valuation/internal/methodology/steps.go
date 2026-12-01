package methodology

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"ocenka/services/valuation/internal/numeric"
)

// Step — один шаг расчёта. Хранится в calculation_steps и возвращается API,
// чтобы результат можно было проверить вручную.
type Step struct {
	StepNo  int               `json:"step_no"`
	Code    string            `json:"code"`
	Label   string            `json:"label"`
	Formula string            `json:"formula"`
	Inputs  map[string]string `json:"inputs,omitempty"`
	Output  *numeric.Dec      `json:"output,omitempty"`
	Unit    string            `json:"unit"`
	Note    string            `json:"note,omitempty"`
}

// stepRecorder накапливает шаги и нормализует output до StepScale знаков.
type stepRecorder struct {
	steps []Step
}

// add добавляет шаг; output округляется до StepScale (документированная шкала
// отображения). Для денежного итога это no-op: он уже целый.
func (r *stepRecorder) add(code, label, formula string, inputs map[string]string, output *numeric.Dec, unit, note string) {
	no := len(r.steps) + 1
	var out *numeric.Dec
	if output != nil {
		v := output.RoundHalfUpTo(StepScale)
		out = &v
	}
	r.steps = append(r.steps, Step{
		StepNo:  no,
		Code:    code,
		Label:   label,
		Formula: formula,
		Inputs:  inputs,
		Output:  out,
		Unit:    unit,
		Note:    note,
	})
}

// mark возвращает указатель на значение (для output).
func mark(v numeric.Dec) *numeric.Dec { return &v }

// all возвращает записанные шаги.
func (r *stepRecorder) all() []Step {
	if r.steps == nil {
		return []Step{}
	}
	return r.steps
}

// RoundingSpec — документированное правило округления, попадающее в результат.
type RoundingSpec struct {
	Mode              string `json:"mode"`
	Scale             int    `json:"scale"`
	Currency          string `json:"currency"`
	DivisionPrecision int    `json:"division_precision"`
	Note              string `json:"note"`
}

// roundingSpec возвращает правило округления методики.
func roundingSpec(currency string) RoundingSpec {
	return RoundingSpec{
		Mode:              "half_up_ties_towards_positive_infinity",
		Scale:             0,
		Currency:          currency,
		DivisionPrecision: numeric.DivisionPrecision,
		Note: "Округление до целых единиц валюты в самом конце расчёта воспроизводит Math.round " +
			"из legacy-калькулятора (половина — к +Infinity). Деление выполняется decimal с " +
			"24 знаками после запятой. Промежуточные шаги показываются с 6 знаками.",
	}
}

// Component — вклад одного подхода в согласованный результат.
type Component struct {
	Key            string       `json:"key"`
	MethodCode     string       `json:"method_code"`
	MethodVersion  int          `json:"method_version"`
	Applied        bool         `json:"applied"`
	Value          *numeric.Dec `json:"value,omitempty"`
	Weight         *numeric.Dec `json:"weight,omitempty"`
	WeightSharePct *numeric.Dec `json:"weight_share_pct,omitempty"`
	Warnings       []string     `json:"warnings,omitempty"`
}

// Result — сохранённый и хешируемый результат расчёта. Структура детерминирована:
// поля в фиксированном порядке, map-ы сортируются encoding/json, decimal — строкой.
type Result struct {
	Approach           string                 `json:"approach"`
	MethodCode         string                 `json:"method_code"`
	MethodVersion      int                    `json:"method_version"`
	Currency           string                 `json:"currency"`
	Value              numeric.Dec            `json:"value"`
	ValuePerM2         *numeric.Dec           `json:"value_per_m2,omitempty"`
	WeightedPricePerM2 *numeric.Dec           `json:"weighted_price_per_m2,omitempty"`
	WeightSum          *numeric.Dec           `json:"weight_sum,omitempty"`
	RowsUsed           *int                   `json:"rows_used,omitempty"`
	RowsExcluded       *int                   `json:"rows_excluded,omitempty"`
	RateCode           string                 `json:"rate_code,omitempty"`
	Components         []Component            `json:"components,omitempty"`
	Intermediates      map[string]numeric.Dec `json:"intermediates,omitempty"`
	LegacyDisplay      map[string]numeric.Dec `json:"display_legacy,omitempty"`
	Rounding           RoundingSpec           `json:"rounding"`
	RangeNote          string                 `json:"range_note,omitempty"`
	Warnings           []string               `json:"warnings"`
	ResultHash         string                 `json:"result_hash,omitempty"`
}

// Outcome — полный результат вычисления: результат, шаги и стоимость.
type Outcome struct {
	Result Result
	Steps  []Step
	// Value — итоговая стоимость (равно Result.Value), удобно для событий.
	Value numeric.Dec
}

// ComputeHash считает result_hash по каноническому JSON результата без самого
// result_hash. Одинаковые вход и версия методики → одинаковый хеш.
func (r Result) ComputeHash() (string, error) {
	c := r
	c.ResultHash = ""
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// finalize выставляет ResultHash и заполняет служебные поля.
func finalize(out *Outcome) error {
	if out.Result.Warnings == nil {
		out.Result.Warnings = []string{}
	}
	h, err := out.Result.ComputeHash()
	if err != nil {
		return err
	}
	out.Result.ResultHash = h
	if out.Steps == nil {
		out.Steps = []Step{}
	}
	out.Value = out.Result.Value
	return nil
}

// warn форматирует предупреждение как "код: текст" — машиночитаемый префикс.
func warn(code, message string) string { return code + ": " + message }
