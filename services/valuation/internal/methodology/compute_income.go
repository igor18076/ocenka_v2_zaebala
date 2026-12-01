package methodology

import (
	"fmt"

	"ocenka/services/valuation/internal/numeric"
)

// RentAnalogRate переносит rentAnalogRate() из CalcScreenV2.jsx:103-109:
//
//	R = round( Σ_i [ rentPerM2_i × (1 + (adjLoc_i + adjCond_i)/100) × w_i / Σw ] )
//
// При Σw = 0 legacy возвращает 0 (делитель `|| 1`, числитель 0); здесь то же
// самое, но с предупреждением. Ставка НЕ подставляется в inc.rent автоматически:
// в legacy её применяет кнопка «Применить ставку» (:410).
func RentAnalogRate(analogs []RentAnalog) (numeric.Dec, []string) {
	warnings := []string{}
	totalWeight := numeric.Zero()
	for _, a := range analogs {
		totalWeight = totalWeight.Add(decOrZero(a.Weight))
	}
	if totalWeight.IsZero() {
		warnings = append(warnings, warn("rent_weights_sum_zero",
			"сумма весов арендных аналогов = 0: ставка по аналогам = 0 (legacy: делитель || 1)"))
		return numeric.Zero(), warnings
	}
	hundred := numeric.NewFromInt(100)
	one := numeric.NewFromInt(1)
	sum := numeric.Zero()
	for _, a := range analogs {
		factor := one.Add(decOrZero(a.AdjLocPct).Add(decOrZero(a.AdjCondPct)).DivOrZero(hundred))
		adjusted := decOrZero(a.RentPerM2Month).Mul(factor)
		share := decOrZero(a.Weight).DivOrZero(totalWeight)
		sum = sum.Add(adjusted.Mul(share))
	}
	return numeric.JSRound(sum), warnings
}

// computeIncome переносит incVal() из CalcScreenV2.jsx:183-189.
//
//	PGI = A × R × 12
//	NOI = PGI × (1 − vacancy/100) × (1 − opex/100)
//	C_inc = max(0, round(NOI / (cap/100)))   при cap > 0, иначе 0
//
// Прямая капитализация: без дисконтирования, прогнозного периода, налогов и
// CAPEX — этих полей в исходной системе нет (§4.2, §9 VALUATION_FORMULAS.md).
func (e *Engine) computeIncome(in Input, prefix string, rec *stepRecorder) (*Result, *Fault) {
	b := &faultBuilder{}
	validateCommon(in, b)
	validateIncome(in, prefix, b)
	if f := b.err("invalid_income_input", "вход доходного подхода не прошёл проверку"); f != nil {
		return nil, f
	}

	inc := in.Income
	currency := effectiveCurrency(in)
	warnings := []string{}
	hundred := numeric.NewFromInt(100)
	one := numeric.NewFromInt(1)

	intermediates := map[string]numeric.Dec{
		"area_m2":           *inc.AreaM2,
		"rent_per_m2_month": *inc.RentPerM2Month,
		"vacancy_pct":       *inc.VacancyPct,
		"opex_pct":          *inc.OpexPct,
		"cap_rate_pct":      *inc.CapRatePct,
	}
	display := map[string]numeric.Dec{}

	// Ставка по арендным аналогам считается всегда, когда аналоги переданы, но
	// на стоимость влияет только через inc.rent (в legacy — вручную).
	if len(inc.RentAnalogs) > 0 {
		rate, w := RentAnalogRate(inc.RentAnalogs)
		warnings = append(warnings, w...)
		intermediates["rent_analog_rate"] = rate
		rec.add("income.rent_analog_rate", "Ставка аренды по аналогам",
			"round(Σ [ rentPerM2_i × (1 + (adjLoc_i + adjCond_i)/100) × w_i / Σw ])",
			map[string]string{
				"rent_analogs_count": fmt.Sprint(len(inc.RentAnalogs)),
				"rent_per_m2_month":  inc.RentPerM2Month.String(),
			},
			mark(rate), "RUB/m2/month",
			"В расчёт не подставляется автоматически: в legacy ставку применяет пользователь кнопкой «Применить ставку»")
		if rate.Cmp(*inc.RentPerM2Month) != 0 {
			warnings = append(warnings, warn("rent_analog_rate_not_applied", fmt.Sprintf(
				"ставка по аналогам = %s ₽/м²/мес, в расчёте использована rent_per_m2_month = %s ₽/м²/мес",
				rate.String(), inc.RentPerM2Month.String())))
		}
	}

	capRate := *inc.CapRatePct
	if capRate.IsZero() {
		warnings = append(warnings, warn("cap_rate_zero",
			"ставка капитализации = 0: стоимость доходного подхода = 0 (поведение legacy incVal(), без Infinity/NaN)"))
		zero := numeric.Zero()
		rec.add("income.cap_guard", "Защита от нулевой ставки капитализации",
			"if cap <= 0 → 0", map[string]string{"cap_rate_pct": capRate.String()}, mark(zero), "RUB",
			"Деление на ноль не выполняется (CalcScreenV2.jsx:184-185)")
		res := &Result{
			Approach:      "income",
			MethodCode:    MethodIncome,
			MethodVersion: 1,
			Currency:      currency,
			Value:         zero,
			Intermediates: intermediates,
			LegacyDisplay: display,
			Rounding:      roundingSpec(currency),
			Warnings:      warnings,
		}
		return res, nil
	}

	pgi := inc.AreaM2.Mul(*inc.RentPerM2Month).Mul(numeric.NewFromInt(12))
	vacancyFactor := one.Sub(inc.VacancyPct.DivOrZero(hundred))
	opexFactor := one.Sub(inc.OpexPct.DivOrZero(hundred))
	noi := pgi.Mul(vacancyFactor).Mul(opexFactor)
	intermediates["pgi"] = pgi
	intermediates["noi"] = noi
	intermediates["vacancy_factor"] = vacancyFactor
	intermediates["opex_factor"] = opexFactor

	rec.add("income.pgi", "Потенциальный валовой доход (PGI)",
		"PGI = A × R × 12",
		map[string]string{
			"area_m2":           inc.AreaM2.String(),
			"rent_per_m2_month": inc.RentPerM2Month.String(),
		},
		mark(pgi), "RUB/year", "")
	rec.add("income.noi", "Чистый операционный доход (NOI)",
		"NOI = PGI × (1 − vacancy/100) × (1 − opex/100)",
		map[string]string{
			"pgi":         pgi.String(),
			"vacancy_pct": inc.VacancyPct.String(),
			"opex_pct":    inc.OpexPct.String(),
		},
		mark(noi), "RUB/year",
		"Проценты применяются последовательно мультипликативно: расходы считаются от EGI, а не от PGI")

	capFraction := capRate.DivOrZero(hundred)
	raw := noi.DivOrZero(capFraction)
	value := numeric.JSRound(raw)
	if value.IsNegative() {
		value = numeric.Zero()
	}
	if value.IsZero() {
		warnings = append(warnings, warn("zero_income_value",
			"NOI = 0 при недозагрузке/расходах 100%: стоимость доходного подхода = 0 (legacy Math.max(0, …))"))
	}
	rec.add("income.value", "Стоимость по доходному подходу",
		"max(0, round(NOI / (cap/100)))",
		map[string]string{"noi": noi.String(), "cap_rate_pct": capRate.String()},
		mark(value), "RUB", "Прямая капитализация, округление одно — в конце")

	// Витрина legacy: KPI-карточки округляют каждый шаг (CalcScreenV2.jsx:368-370)
	// и потому могут отличаться от величины, ушедшей в incVal(), на ±1 ₽.
	pgiDisplay := numeric.JSRound(pgi)
	egiDisplay := numeric.JSRound(pgiDisplay.Mul(vacancyFactor))
	noiDisplay := numeric.JSRound(egiDisplay.Mul(opexFactor))
	display["pgi_rounded"] = pgiDisplay
	display["egi_rounded"] = egiDisplay
	display["noi_rounded"] = noiDisplay
	if noiDisplay.Cmp(noi.RoundHalfUpTo(0)) != 0 {
		warnings = append(warnings, warn("legacy_kpi_rounding", fmt.Sprintf(
			"KPI-карточки legacy показывают NOI = %s ₽ (округление на каждом шаге), в формулу ушло NOI = %s ₽",
			noiDisplay.String(), noi.String())))
	}

	res := &Result{
		Approach:      "income",
		MethodCode:    MethodIncome,
		MethodVersion: 1,
		Currency:      currency,
		Value:         value,
		Intermediates: intermediates,
		LegacyDisplay: display,
		Rounding:      roundingSpec(currency),
		Warnings:      warnings,
	}
	return res, nil
}
