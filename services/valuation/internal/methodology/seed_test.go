package methodology

import (
	"testing"

	"github.com/stretchr/testify/require"

	"ocenka/services/valuation/internal/numeric"
)

// TestSeedComparativeGolden — golden §10.1 docs/audit/VALUATION_FORMULAS.md.
func TestSeedComparativeGolden(t *testing.T) {
	e := newEngine(t)
	out := compute(t, e, MethodComparative, seedInput(t))

	require.Equal(t, "25640792", out.Result.Value.String(), "C_comp для seed-строк")
	require.Equal(t, "119482", out.Result.ValuePerM2.String(), "round(C_comp / 214.6)")
	require.Equal(t, "119481.788856", out.Result.WeightedPricePerM2.RoundHalfUpTo(6).String())
	require.Equal(t, 3, *out.Result.RowsUsed)
	require.Equal(t, 0, *out.Result.RowsExcluded)
	require.Empty(t, out.Result.Warnings, "валидный seed-вход не должен давать предупреждений")

	// Поправки складываются в один процент, а не перемножаются.
	// Строка 2: adjTorg=-3, adjLoc=+3 → множитель ровно 1.00 (а не 0.97×1.03).
	require.Equal(t, "1", out.Result.Intermediates["row_2.adjustment_factor"].String())
	require.Equal(t, "0.97", out.Result.Intermediates["row_1.adjustment_factor"].String())
	require.Equal(t, "1.02", out.Result.Intermediates["row_3.adjustment_factor"].String())

	// Вклад строки 3: 19 900 000/170 × 1.02 × 0.35 = 41 790 ровно.
	require.Equal(t, "41790", out.Result.Intermediates["row_3.contribution"].String())
}

// TestSeedIncomeGolden — golden §10.2.
func TestSeedIncomeGolden(t *testing.T) {
	e := newEngine(t)
	out := compute(t, e, MethodIncome, seedInput(t))

	require.Equal(t, "13093461", out.Result.Value.String(), "C_inc = round(NOI / 0.09)")
	require.Equal(t, "2060160", out.Result.Intermediates["pgi"].String())
	require.Equal(t, "1178411.52", out.Result.Intermediates["noi"].String())
	require.Equal(t, "1178412", out.Result.LegacyDisplay["noi_rounded"].String(),
		"KPI-карточка legacy округляет NOI до целого")

	// Ставка по арендным аналогам §10.3: 1 198 ₽/м²/мес. В расчёт она не
	// подставляется (legacy: ручная кнопка), поэтому есть предупреждение.
	require.Equal(t, "1198", out.Result.Intermediates["rent_analog_rate"].String())
	require.Contains(t, joinWarnings(out.Result.Warnings), "rent_analog_rate_not_applied")
}

// TestSeedIncomeWithAppliedRentRate — сценарий «Применить ставку» (§10.2):
// если подставить ставку аналогов 1 198 вместо 800, C_inc = 19 607 458.
func TestSeedIncomeWithAppliedRentRate(t *testing.T) {
	e := newEngine(t)
	in := seedInput(t)
	in.Income.RentPerM2Month = ptrDec(t, "1198")

	out := compute(t, e, MethodIncome, in)
	require.Equal(t, "19607458", out.Result.Value.String())
	require.Equal(t, "3085089.6", out.Result.Intermediates["pgi"].String())
	require.Equal(t, "1764671.2512", out.Result.Intermediates["noi"].String())
	require.Empty(t, out.Result.Warnings, "ставка совпала с rent — предупреждения нет")
}

// TestSeedCostGolden — golden §10.4.
func TestSeedCostGolden(t *testing.T) {
	e := newEngine(t)
	out := compute(t, e, MethodCost, seedInput(t))

	require.Equal(t, "28577982", out.Result.Value.String(), "C_cost для seed-параметров")
	require.Equal(t, "20387000", out.Result.Intermediates["n_times_m"].String())
	require.Equal(t, "1.03", out.Result.Intermediates["coefficients"].String())
	require.Equal(t, "20998610", out.Result.Intermediates["base_with_coefficients"].String())
	require.Equal(t, "21848610", out.Result.Intermediates["with_extra"].String())
	require.Equal(t, "23814984.9", out.Result.Intermediates["indexed"].String())
	require.Equal(t, "4762996.98", out.Result.Intermediates["vat_amount"].String())
	require.Equal(t, "01-02-001-01", out.Result.RateCode)
	require.Empty(t, out.Result.Warnings)
}

// TestSeedCombinedGolden — golden §10.5: итог 25 267 216 и 117 741 ₽/м².
func TestSeedCombinedGolden(t *testing.T) {
	e := newEngine(t)
	out := compute(t, e, MethodCombined, seedInput(t))

	require.Equal(t, "25267216", out.Result.Value.String())
	require.Equal(t, "117741", out.Result.ValuePerM2.String())
	require.Equal(t, "100", out.Result.WeightSum.String())
	require.Len(t, out.Result.Components, 3)
	require.Equal(t, "25640792", out.Result.Components[0].Value.String())
	require.Equal(t, "13093461", out.Result.Components[1].Value.String())
	require.Equal(t, "28577982", out.Result.Components[2].Value.String())
	require.Equal(t, "60", out.Result.Components[0].WeightSharePct.String())
	require.Equal(t, "10", out.Result.Components[1].WeightSharePct.String())
	require.Equal(t, "30", out.Result.Components[2].WeightSharePct.String())

	// Диапазон не вычисляется: в legacy это статические строки без формулы.
	require.Contains(t, joinWarnings(out.Result.Warnings), "rent_analog_rate_not_applied",
		"seed: ставка аналогов 1198 не применена к rent=800 — сервис сообщает об этом")
	require.Contains(t, out.Result.RangeNote, "22 600 000")
	require.Contains(t, out.Result.RangeNote, "Формулы")
}

// TestCombinedWeightsVariants — golden §10.5 (таблица расхождений) и §10.7 #13-14.
func TestCombinedWeightsVariants(t *testing.T) {
	e := newEngine(t)

	t.Run("comp 60 / income 10, cost off", func(t *testing.T) {
		in := seedInput(t)
		f := false
		in.Applied.Cost = &f
		out := compute(t, e, MethodCombined, in)
		require.Equal(t, "23848316", out.Result.Value.String())
		require.Equal(t, "70", out.Result.WeightSum.String())
		require.Nil(t, out.Result.Components[2].Value, "невключённый подход не рассчитывается")
	})

	t.Run("comp 60 / cost 40, income off", func(t *testing.T) {
		in := seedInput(t)
		f := false
		in.Applied.Income = &f
		in.Weights.Income = ptrDec(t, "0")
		in.Weights.Cost = ptrDec(t, "40")
		out := compute(t, e, MethodCombined, in)
		require.Equal(t, "26815668", out.Result.Value.String())
		require.Equal(t, "100", out.Result.WeightSum.String())
	})

	t.Run("all weights zero", func(t *testing.T) {
		in := seedInput(t)
		in.Weights.Comp = ptrDec(t, "0")
		in.Weights.Income = ptrDec(t, "0")
		in.Weights.Cost = ptrDec(t, "0")
		out := compute(t, e, MethodCombined, in)
		require.Equal(t, "0", out.Result.Value.String())
		require.Contains(t, joinWarnings(out.Result.Warnings), "zero_weight_sum")
	})

	t.Run("weights not summing to 100 are normalised", func(t *testing.T) {
		in := seedInput(t)
		in.Weights.Comp = ptrDec(t, "1")
		in.Weights.Income = ptrDec(t, "1")
		in.Weights.Cost = ptrDec(t, "1")
		out := compute(t, e, MethodCombined, in)
		expected := numeric.JSRound(
			numeric.MustParse("25640792").Add(numeric.MustParse("13093461")).Add(numeric.MustParse("28577982")).
				DivOrZero(numeric.MustParse("3")))
		require.Equal(t, expected.String(), out.Result.Value.String())
	})
}

// joinWarnings склеивает предупреждения для поиска кода.
func joinWarnings(ws []string) string {
	out := ""
	for _, w := range ws {
		out += w + "\n"
	}
	return out
}

// ptrDec — helper указателя на decimal.
func ptrDec(t *testing.T, s string) *numeric.Dec {
	t.Helper()
	v := numeric.MustParse(s)
	return &v
}
