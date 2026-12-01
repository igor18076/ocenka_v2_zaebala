package methodology

import (
	"fmt"

	"ocenka/services/valuation/internal/numeric"
)

// rangeNote — объяснение отсутствия диапазона стоимости.
const rangeNote = "Диапазон стоимости в legacy-приложении — статические строки valuation_results.low/high " +
	"(22 600 000 / 25 100 000, initial-data.json:444-445). Формулы расчёта диапазона в коде нет " +
	"(docs/audit/VALUATION_FORMULAS.md §9), поэтому сервис его не вычисляет и не подставляет."

// computeCombined переносит согласование подходов из CalcScreenV2.jsx:194-196:
//
//	wSum  = roundWeight(Σ w_k по включённым подходам)      // 2 знака
//	C_итог = wSum ? round(Σ (включённый ? C_k × w_k : 0) / wSum) : 0
//
// Деление на фактическую сумму весов означает нормировку даже при Σw ≠ 100.
// При Σw = 0 итог = 0 без ошибки (поведение legacy), но с предупреждением.
func (e *Engine) computeCombined(in Input, prefix string, rec *stepRecorder) (*Result, *Fault) {
	b := &faultBuilder{}
	validateCommon(in, b)
	validateWeights(in, prefix, b)

	compApplied := in.Applied != nil && in.Applied.Comp != nil && *in.Applied.Comp
	incomeApplied := in.Applied != nil && in.Applied.Income != nil && *in.Applied.Income
	costApplied := in.Applied != nil && in.Applied.Cost != nil && *in.Applied.Cost

	if !compApplied {
		// Площадь нужна и для value_per_m2, и для сравнительного подхода; при
		// включённом сравнительном её проверяет validateComparative.
		requirePositive(b, joinPath(prefix, "subject_area_m2"), in.SubjectAreaM2)
	}
	if compApplied {
		validateComparative(in, prefix, b)
	}
	if incomeApplied {
		validateIncome(in, prefix, b)
	}
	if costApplied {
		validateCost(in, prefix, b)
		if in.NCS != nil && in.Cost == nil {
			b.add(joinPath(prefix, "ncs"), "ncs_without_cost",
				"выбор строк НЦС применим только вместе с разделом cost")
		}
	}
	if f := b.err("invalid_combined_input", "вход согласующей методики не прошёл проверку"); f != nil {
		return nil, f
	}

	type compSpec struct {
		key     string
		code    string
		applied bool
		weight  numeric.Dec
		compute func(*stepRecorder) (*Result, *Fault)
	}
	specs := []compSpec{
		{key: "comp", code: MethodComparative, applied: compApplied, weight: *in.Weights.Comp,
			compute: func(r *stepRecorder) (*Result, *Fault) { return e.computeComparative(in, prefix, r) }},
		{key: "income", code: MethodIncome, applied: incomeApplied, weight: *in.Weights.Income,
			compute: func(r *stepRecorder) (*Result, *Fault) { return e.computeIncome(in, prefix, r) }},
		{key: "cost", code: MethodCost, applied: costApplied, weight: *in.Weights.Cost,
			compute: func(r *stepRecorder) (*Result, *Fault) { return e.computeCost(in, prefix, r) }},
	}

	warnings := []string{}
	if !compApplied {
		warnings = append(warnings, warn("approach_disabled", "сравнительный подход исключён из согласования (applied.comp = false)"))
	}
	if !incomeApplied {
		warnings = append(warnings, warn("approach_disabled", "доходный подход исключён из согласования (applied.income = false)"))
	}
	if !costApplied {
		warnings = append(warnings, warn("approach_disabled", "затратный подход исключён из согласования (applied.cost = false)"))
	}

	components := make([]Component, 0, len(specs))
	componentValues := map[string]numeric.Dec{}
	weightSum := numeric.Zero()
	for _, spec := range specs {
		comp := Component{
			Key:           spec.key,
			MethodCode:    spec.code,
			MethodVersion: 1,
			Applied:       spec.applied,
			Weight:        &spec.weight,
		}
		if spec.applied {
			weightSum = weightSum.Add(numeric.RoundWeight(spec.weight))
			sub, fault := spec.compute(rec)
			if fault != nil {
				return nil, fault
			}
			value := sub.Value
			comp.Value = &value
			comp.Warnings = make([]string, 0, len(sub.Warnings))
			for _, w := range sub.Warnings {
				comp.Warnings = append(comp.Warnings, w)
				warnings = append(warnings, fmt.Sprintf("[%s] %s", spec.key, w))
			}
			componentValues[spec.key] = value
		}
		components = append(components, comp)
	}

	rec.add("comb.weight_sum", "Сумма весов включённых подходов",
		"Σ w_k (по включённым подходам), округление веса до 2 знаков (roundWeight)",
		map[string]string{
			"weights.comp":   in.Weights.Comp.String(),
			"weights.income": in.Weights.Income.String(),
			"weights.cost":   in.Weights.Cost.String(),
		},
		mark(weightSum), "%", "Деление идёт на фактическую сумму, а не на 100")

	weighted := numeric.Zero()
	for _, comp := range components {
		if !comp.Applied || comp.Value == nil {
			continue
		}
		weight := numeric.RoundWeight(*comp.Weight)
		product := comp.Value.Mul(weight)
		weighted = weighted.Add(product)
		rec.add("comb.component."+comp.Key, fmt.Sprintf("Вклад подхода «%s» в согласование", comp.Key),
			"C_k × w_k",
			map[string]string{
				"value":  comp.Value.String(),
				"weight": weight.String(),
			},
			mark(product), "RUB·%", "")
	}

	value := numeric.Zero()
	if !weightSum.IsZero() {
		raw := weighted.DivOrZero(weightSum)
		value = numeric.JSRound(raw)
		rec.add("comb.final", "Согласованная итоговая стоимость",
			"round(Σ (C_k × w_k) / Σw)",
			map[string]string{"weighted_sum": weighted.String(), "weight_sum": weightSum.String()},
			mark(value), "RUB", "Единственное округление итога (Math.round)")
		for i := range components {
			if components[i].Applied && components[i].Value != nil && components[i].Weight != nil {
				share := numeric.RoundWeight(*components[i].Weight).Mul(numeric.NewFromInt(100)).DivOrZero(weightSum)
				share = share.RoundHalfUpTo(6)
				components[i].WeightSharePct = &share
			}
		}
	} else {
		warnings = append(warnings, warn("zero_weight_sum",
			"сумма весов включённых подходов = 0: итоговая стоимость = 0 (поведение legacy без деления на ноль)"))
		rec.add("comb.final", "Согласованная итоговая стоимость",
			"Σw = 0 → 0", map[string]string{"weighted_sum": weighted.String(), "weight_sum": "0"},
			mark(value), "RUB", "Деление на ноль не выполняется")
	}

	intermediates := map[string]numeric.Dec{
		"weight_sum":      weightSum,
		"weighted_sum":    weighted,
		"subject_area_m2": *in.SubjectAreaM2,
	}
	for k, v := range componentValues {
		intermediates["component."+k] = v
	}

	var valuePerM2 *numeric.Dec
	if !in.SubjectAreaM2.IsZero() {
		v := numeric.JSRound(value.DivOrZero(*in.SubjectAreaM2))
		valuePerM2 = &v
		rec.add("comb.value_per_m2", "Согласованная цена за 1 м²",
			"round(final / S)",
			map[string]string{"final": value.String(), "subject_area_m2": in.SubjectAreaM2.String()},
			mark(v), "RUB/m2", "Совпадает с KPI «Согл. цена за 1 м²» (CalcScreenV2.jsx:255)")
	}

	res := &Result{
		Approach:      "combined",
		MethodCode:    MethodCombined,
		MethodVersion: 1,
		Currency:      effectiveCurrency(in),
		Value:         value,
		ValuePerM2:    valuePerM2,
		WeightSum:     &weightSum,
		Components:    components,
		Intermediates: intermediates,
		Rounding:      roundingSpec(effectiveCurrency(in)),
		RangeNote:     rangeNote,
		Warnings:      warnings,
	}
	return res, nil
}
