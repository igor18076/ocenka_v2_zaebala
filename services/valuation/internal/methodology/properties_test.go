package methodology

import (
	"testing"

	"github.com/stretchr/testify/require"

	"ocenka/services/valuation/internal/numeric"
)

// TestComparativeEdgeCases — регрессии §10.7 #2-#4.
func TestComparativeEdgeCases(t *testing.T) {
	e := newEngine(t)

	t.Run("все веса 0 → 0", func(t *testing.T) {
		in := seedInput(t)
		for i := range in.ComparableRows {
			in.ComparableRows[i].Weight = ptrDec(t, "0")
		}
		out := compute(t, e, MethodComparative, in)
		require.Equal(t, "0", out.Result.Value.String())
		require.Contains(t, joinWarnings(out.Result.Warnings), "weights_sum_zero")
	})

	t.Run("строка с ценой 0 исключается и не входит в сумму весов", func(t *testing.T) {
		// Только строка 2 (price 21.5M, area 186, adjTorg −3, adjLoc +3).
		validOnly := seedInput(t)
		validOnly.ComparableRows = []ComparableRow{validOnly.ComparableRows[1]}

		withZero := seedInput(t)
		withZero.ComparableRows = withZero.ComparableRows[:2]
		zeroRow := withZero.ComparableRows[0]
		zeroRow.Price = ptrDec(t, "0")
		zeroRow.Weight = ptrDec(t, "0.9") // большой вес не должен влиять: строка исключена
		withZero.ComparableRows[0] = zeroRow

		a := compute(t, e, MethodComparative, validOnly)
		b := compute(t, e, MethodComparative, withZero)
		require.Equal(t, a.Result.Value.String(), b.Result.Value.String(),
			"исключённая строка не влияет ни на числитель, ни на Σw")
		require.Equal(t, 1, *b.Result.RowsExcluded)
		require.Contains(t, joinWarnings(b.Result.Warnings), "row_excluded")
	})

	t.Run("все строки исключены → 0 с предупреждением", func(t *testing.T) {
		in := seedInput(t)
		for i := range in.ComparableRows {
			in.ComparableRows[i].AreaM2 = ptrDec(t, "0")
		}
		out := compute(t, e, MethodComparative, in)
		require.Equal(t, "0", out.Result.Value.String())
		require.Contains(t, joinWarnings(out.Result.Warnings), "no_valid_rows")
	})

	t.Run("поправки -3 и +3 дают множитель ровно 1", func(t *testing.T) {
		in := seedInput(t)
		in.ComparableRows = in.ComparableRows[:1]
		in.ComparableRows[0].AdjTorgPct = ptrDec(t, "-3")
		in.ComparableRows[0].AdjLocPct = ptrDec(t, "3")
		in.ComparableRows[0].Weight = ptrDec(t, "1")
		out := compute(t, e, MethodComparative, in)
		require.Equal(t, "1", out.Result.Intermediates["row_1.adjustment_factor"].String())
		// (24 900 000 / 198) × 214.6 = 26 987 575.7575… → 26 987 576
		require.Equal(t, "26987576", out.Result.Value.String())
	})

	t.Run("веса в процентах и в долях дают одинаковый результат", func(t *testing.T) {
		shares := seedInput(t)
		percents := seedInput(t)
		for i := range percents.ComparableRows {
			w := numeric.MustParse(percents.ComparableRows[i].Weight.String()).Mul(numeric.NewFromInt(100))
			percents.ComparableRows[i].Weight = &w
		}
		a := compute(t, e, MethodComparative, shares)
		b := compute(t, e, MethodComparative, percents)
		require.Equal(t, a.Result.Value.String(), b.Result.Value.String())
	})
}

// TestIncomeEdgeCases — регрессии §10.7 #5-#8.
func TestIncomeEdgeCases(t *testing.T) {
	e := newEngine(t)

	t.Run("cap = 0 → 0 без Infinity", func(t *testing.T) {
		in := seedInput(t)
		in.Income.CapRatePct = ptrDec(t, "0")
		out := compute(t, e, MethodIncome, in)
		require.Equal(t, "0", out.Result.Value.String())
		require.Contains(t, joinWarnings(out.Result.Warnings), "cap_rate_zero")
	})

	t.Run("недозагрузка 100% → 0 с предупреждением", func(t *testing.T) {
		in := seedInput(t)
		in.Income.VacancyPct = ptrDec(t, "100")
		out := compute(t, e, MethodIncome, in)
		require.Equal(t, "0", out.Result.Value.String())
		require.Contains(t, joinWarnings(out.Result.Warnings), "zero_income_value")
	})

	t.Run("все веса арендных аналогов 0 → ставка 0", func(t *testing.T) {
		in := seedInput(t)
		for i := range in.Income.RentAnalogs {
			in.Income.RentAnalogs[i].Weight = ptrDec(t, "0")
		}
		out := compute(t, e, MethodIncome, in)
		require.Equal(t, "0", out.Result.Intermediates["rent_analog_rate"].String())
		require.Contains(t, joinWarnings(out.Result.Warnings), "rent_weights_sum_zero")
	})
}

// TestRentAnalogRate — прямой тест формулы ставки (§10.3).
func TestRentAnalogRate(t *testing.T) {
	in := seedInput(t)
	rate, warnings := RentAnalogRate(in.Income.RentAnalogs)
	require.Equal(t, "1198", rate.String())
	require.Empty(t, warnings)

	empty, warnings := RentAnalogRate(nil)
	require.Equal(t, "0", empty.String())
	require.Contains(t, joinWarnings(warnings), "rent_weights_sum_zero")
}

// TestCostEdgeCases — регрессии §10.7 #9-#11 и подстановка строки НЦС.
func TestCostEdgeCases(t *testing.T) {
	e := newEngine(t)

	t.Run("vat=0, zd=0, kInd=1, коэффициенты 1 → round(N×M)", func(t *testing.T) {
		in := seedInput(t)
		in.Cost.VatPct = ptrDec(t, "0")
		in.Cost.Zd = ptrDec(t, "0")
		in.Cost.KInd = ptrDec(t, "1")
		in.Cost.KPer = ptrDec(t, "1")
		in.Cost.KReg = ptrDec(t, "1")
		in.Cost.KZon = ptrDec(t, "1")
		in.Cost.KSeis = ptrDec(t, "1")
		in.Cost.KF = ptrDec(t, "1")
		out := compute(t, e, MethodCost, in)
		require.Equal(t, "20387000", out.Result.Value.String())
	})

	t.Run("строка НЦС 01-02-001-01 → n=56 820, m=1050, 81 489 486", func(t *testing.T) {
		in := seedInput(t)
		in.NCS = &NCSSelection{BaseRate: &NCSRowRef{Code: "01-02-001-01"}}
		out := compute(t, e, MethodCost, in)
		require.Equal(t, "56820", out.Result.Intermediates["n"].String())
		require.Equal(t, "1050", out.Result.Intermediates["m"].String())
		require.Equal(t, "01-02-001-01", out.Result.RateCode)
		require.Equal(t, "81489486", out.Result.Value.String())
		require.Contains(t, joinWarnings(out.Result.Warnings), "ncs_override")
	})

	t.Run("коэффициент по региону", func(t *testing.T) {
		in := seedInput(t)
		in.NCS = &NCSSelection{KPer: &NCSRowRef{Region: "Иркутская область (1 зона)"}}
		out := compute(t, e, MethodCost, in)
		require.Equal(t, "1.06", out.Result.Intermediates["k_per"].String())
		// 95 000 × 214.6 × 1.06 × 1.03 + 850 000, затем ×1.09×1.2, round.
		expected := numeric.MustParse("95000").
			Mul(numeric.MustParse("214.6")).
			Mul(numeric.MustParse("1.06")).
			Mul(numeric.MustParse("1.03")).
			Add(numeric.MustParse("850000")).
			Mul(numeric.MustParse("1.09")).
			Mul(numeric.MustParse("1.2"))
		require.Equal(t, numeric.JSRound(expected).String(), out.Result.Value.String())
	})

	t.Run("таблица 3: ключ региона во второй колонке", func(t *testing.T) {
		in := seedInput(t)
		in.NCS = &NCSSelection{KReg: &NCSRowRef{Region: "Республика Адыгея"}}
		out := compute(t, e, MethodCost, in)
		require.Equal(t, "0.99", out.Result.Intermediates["k_reg"].String())
	})

	t.Run("неизвестный код расценки", func(t *testing.T) {
		in := seedInput(t)
		in.NCS = &NCSSelection{BaseRate: &NCSRowRef{Code: "99-99-999-99"}}
		_, err := e.Compute(MethodCost, 0, in)
		require.Error(t, err)
		fault, ok := err.(*Fault)
		require.True(t, ok)
		require.Equal(t, "ncs_row_not_found", fault.Fields[0].Code)
		require.Equal(t, "ncs.base_rate", fault.Fields[0].Field)
	})

	t.Run("неизвестный регион", func(t *testing.T) {
		in := seedInput(t)
		in.NCS = &NCSSelection{KZon: &NCSRowRef{Region: "Атлантида"}}
		_, err := e.Compute(MethodCost, 0, in)
		require.Error(t, err)
		fault, ok := err.(*Fault)
		require.True(t, ok)
		require.Equal(t, "ncs_row_not_found", fault.Fields[0].Code)
	})

	t.Run("выбор строки без раздела cost", func(t *testing.T) {
		in := seedInput(t)
		in.Cost = nil
		in.NCS = &NCSSelection{BaseRate: &NCSRowRef{Code: "01-02-001-01"}}
		_, err := e.Compute(MethodCost, 0, in)
		require.Error(t, err)
	})

	t.Run("таблица не соответствует целевому полю", func(t *testing.T) {
		in := seedInput(t)
		in.NCS = &NCSSelection{KPer: &NCSRowRef{TableID: "seismicCoefficient", Region: "Московская область"}}
		_, err := e.Compute(MethodCost, 0, in)
		require.Error(t, err)
		fault, ok := err.(*Fault)
		require.True(t, ok)
		require.Equal(t, "ncs_table_invalid", fault.Fields[0].Code)
	})
}

// TestStepsInvariants — шаги расчёта полны и последовательны.
func TestStepsInvariants(t *testing.T) {
	e := newEngine(t)
	for _, code := range []string{MethodComparative, MethodIncome, MethodCost, MethodCombined} {
		t.Run(code, func(t *testing.T) {
			out := compute(t, e, code, seedInput(t))
			require.NotEmpty(t, out.Steps)
			seen := map[string]bool{}
			for i, s := range out.Steps {
				require.Equal(t, i+1, s.StepNo)
				require.NotEmpty(t, s.Code)
				require.NotEmpty(t, s.Label)
				require.NotEmpty(t, s.Formula, "шаг %s должен содержать формулу", s.Code)
				require.NotEmpty(t, s.Unit, "шаг %s должен содержать единицу", s.Code)
				require.False(t, seen[s.Code], "дубликат кода шага %q", s.Code)
				seen[s.Code] = true
				if s.Output != nil {
					require.Equal(t, s.Output.String(), s.Output.RoundHalfUpTo(StepScale).String(),
						"output шага должен быть округлён до %d знаков", StepScale)
				}
			}
		})
	}
}
