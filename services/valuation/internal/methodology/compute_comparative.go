package methodology

import (
	"fmt"

	"ocenka/services/valuation/internal/numeric"
)

// computeComparative переносит compVal() из CalcScreenV2.jsx:175-182.
//
//	C_comp = round( S × Σ_i [ (P_i / A_i) × (1 + (T_i+L_i+R_i+F_i)/100) × w⁺_i / Σ w⁺ ] )
//
// Свойства, сохранённые буквально:
//   - поправки складываются в один процент и применяются ОДНИМ множителем
//     (это не (1+t)(1+l)(1+r)(1+f));
//   - веса нормируются на сумму положительных весов;
//   - строки с price = 0 или area = 0 исключаются (в отличие от legacy —
//     с предупреждением, а не молча);
//   - округление одно, в конце: Math.round(Σ × S).
func (e *Engine) computeComparative(in Input, prefix string, rec *stepRecorder) (*Result, *Fault) {
	b := &faultBuilder{}
	validateCommon(in, b)
	validateComparative(in, prefix, b)
	if f := b.err("invalid_comparative_input", "вход сравнительного подхода не прошёл проверку"); f != nil {
		return nil, f
	}

	subjectArea := *in.SubjectAreaM2
	currency := effectiveCurrency(in)
	warnings := []string{}

	// Сумма весов только по валидным строкам: legacy `validRows.reduce(...)`.
	weightSum := numeric.Zero()
	validIndexes := make([]int, 0, len(in.ComparableRows))
	excluded := 0
	for i, row := range in.ComparableRows {
		if row.price().IsZero() || row.areaM2().IsZero() {
			excluded++
			warnings = append(warnings, warn("row_excluded", fmt.Sprintf(
				"строка %d (id=%q) исключена: цена и площадь должны быть > 0 — как в legacy compVal(), но с явным предупреждением",
				i+1, row.ID)))
			continue
		}
		validIndexes = append(validIndexes, i)
		weightSum = weightSum.Add(row.weight())
	}
	if len(validIndexes) == 0 {
		warnings = append(warnings, warn("no_valid_rows",
			"нет ни одной расчётной строки с ценой и площадью > 0: стоимость сравнительного подхода = 0 (поведение legacy)"))
	}
	if weightSum.IsZero() {
		warnings = append(warnings, warn("weights_sum_zero",
			"сумма весов = 0: стоимость сравнительного подхода = 0 (legacy: делитель || 1 и нулевой числитель)"))
	}

	rec.add("comp.rows", "Отбор расчётных строк",
		"validRows = rows where price > 0 and area > 0",
		map[string]string{
			"rows_total":    fmt.Sprint(len(in.ComparableRows)),
			"rows_used":     fmt.Sprint(len(validIndexes)),
			"rows_excluded": fmt.Sprint(excluded),
		},
		mark(numeric.NewFromInt(int64(len(validIndexes)))), "rows",
		"Строки с нулевой ценой или площадью не участвуют ни в числителе, ни в знаменателе (CalcScreenV2.jsx:176)")

	intermediates := map[string]numeric.Dec{
		"subject_area_m2": subjectArea,
		"weight_sum":      weightSum,
		"rows_used":       numeric.NewFromInt(int64(len(validIndexes))),
		"rows_excluded":   numeric.NewFromInt(int64(excluded)),
	}
	display := map[string]numeric.Dec{}

	hundred := numeric.NewFromInt(100)
	sum := numeric.Zero()
	correctedSum := numeric.Zero()
	for _, i := range validIndexes {
		row := in.ComparableRows[i]
		n := i + 1
		key := fmt.Sprintf("row_%d", n)

		pricePerM2, err := row.price().Div(row.areaM2())
		if err != nil {
			return nil, validationFault("invalid_comparative_input", "деление на площадь аналога",
				fmt.Sprintf("%s.comparable_rows[%d].area_m2", prefix, i), "division_by_zero",
				"площадь аналога должна быть > 0")
		}
		adjPct := row.adjTorg().Add(row.adjLoc()).Add(row.adjRep()).Add(row.adjFlr())
		factor := numeric.NewFromInt(1).Add(adjPct.DivOrZero(hundred))
		share := numeric.Zero()
		if !weightSum.IsZero() {
			share, err = row.weight().Div(weightSum)
			if err != nil {
				return nil, validationFault("invalid_comparative_input", "деление на сумму весов",
					joinPath(prefix, "comparable_rows"), "division_by_zero", "сумма весов должна быть > 0")
			}
		}
		contribution := pricePerM2.Mul(factor).Mul(share)

		intermediates[key+".price_per_m2"] = pricePerM2
		intermediates[key+".adjustment_sum_pct"] = adjPct
		intermediates[key+".adjustment_factor"] = factor
		intermediates[key+".weight_share"] = share
		intermediates[key+".contribution"] = contribution

		// Витрина legacy (промежуточные округления экрана, :344-347, :354).
		m2b := numeric.JSRound(pricePerM2)
		aft := numeric.JSRound(m2b.Mul(numeric.NewFromInt(1).Add(row.adjTorg().DivOrZero(hundred))))
		fct := numeric.NewFromInt(1).Add(row.adjLoc().Add(row.adjRep()).Add(row.adjFlr()).DivOrZero(hundred))
		sc := numeric.JSRound(m2b.Mul(numeric.NewFromInt(1).Add(adjPct.DivOrZero(hundred))))
		display[key+".price_per_m2_rounded"] = m2b
		display[key+".after_torg_rounded"] = aft
		display[key+".factor_display_4dp"] = fct.RoundHalfUpTo(4)
		display[key+".corrected_price_per_m2_rounded"] = sc
		if !weightSum.IsZero() {
			display[key+".weight_share_pct_rounded"] = numeric.JSRound(row.weight().Mul(hundred).DivOrZero(weightSum))
		}

		inputs := map[string]string{
			"price":   row.price().String(),
			"area_m2": row.areaM2().String(),
			"row_id":  row.ID,
			"adj_pct": adjPct.String(),
		}
		rec.add("comp."+key+".price_per_m2", fmt.Sprintf("Цена 1 м² аналога %d", n),
			"P_i / A_i", inputs, mark(pricePerM2), "RUB/m2", "")
		rec.add("comp."+key+".adjustment_factor", fmt.Sprintf("Множитель поправок аналога %d", n),
			"1 + (adjTorg + adjLoc + adjRep + adjFlr) / 100",
			map[string]string{
				"adj_torg_pct": row.adjTorg().String(),
				"adj_loc_pct":  row.adjLoc().String(),
				"adj_rep_pct":  row.adjRep().String(),
				"adj_flr_pct":  row.adjFlr().String(),
			},
			mark(factor), "ratio",
			"Поправки складываются алгебраически (не перемножаются последовательно)")
		rec.add("comp."+key+".weight_share", fmt.Sprintf("Нормированный вес аналога %d", n),
			"w_i / Σ w⁺", map[string]string{"weight": row.weight().String(), "weight_sum": weightSum.String()},
			mark(share), "ratio", "")
		rec.add("comp."+key+".contribution", fmt.Sprintf("Вклад аналога %d в цену 1 м²", n),
			"(P_i / A_i) × factor × share", inputs, mark(contribution), "RUB/m2", "")

		sum = sum.Add(contribution)
		correctedSum = correctedSum.Add(pricePerM2.Mul(factor))
	}

	intermediates["weighted_price_per_m2"] = sum
	rec.add("comp.weighted_price_per_m2", "Взвешенная скорректированная цена 1 м²",
		"Σ [ (P_i / A_i) × factor_i × share_i ]",
		map[string]string{"weight_sum": weightSum.String(), "subject_area_m2": subjectArea.String()},
		mark(sum), "RUB/m2", "")

	value := numeric.JSRound(sum.Mul(subjectArea))
	rec.add("comp.value", "Стоимость по сравнительному подходу",
		"round(Σ × S)", map[string]string{"weighted_price_per_m2": sum.String(), "subject_area_m2": subjectArea.String()},
		mark(value), "RUB", "Единственное округление в формуле (Math.round)")

	valuePerM2 := numeric.JSRound(value.DivOrZero(subjectArea))
	if len(validIndexes) > 0 {
		// Витрина: «Медиана 1 м²» и «Средняя 1 м²» в legacy показывают одно и то
		// же число — среднее арифметическое скорр. цен (CalcScreenV2.jsx:240,
		// :320-321). Сохраняем это как display_legacy, а не как расчёт.
		display["avg_corrected_price_per_m2_rounded"] = numeric.JSRound(
			correctedSum.DivOrZero(numeric.NewFromInt(int64(len(validIndexes)))))
	}

	rowsUsed := len(validIndexes)
	rowsExcluded := excluded
	res := &Result{
		Approach:           "comparative",
		MethodCode:         MethodComparative,
		MethodVersion:      1,
		Currency:           currency,
		Value:              value,
		ValuePerM2:         &valuePerM2,
		WeightedPricePerM2: &sum,
		RowsUsed:           &rowsUsed,
		RowsExcluded:       &rowsExcluded,
		Intermediates:      intermediates,
		LegacyDisplay:      display,
		Rounding:           roundingSpec(currency),
		Warnings:           warnings,
	}
	return res, nil
}
