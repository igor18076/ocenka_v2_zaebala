package methodology

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestValidationErrors — каждый некорректный вход даёт контролируемую ошибку с
// кодом и полем, а не молчаливый ноль.
func TestValidationErrors(t *testing.T) {
	e := newEngine(t)

	type tc struct {
		name   string
		method string
		mutate func(t *testing.T, in *Input)
		field  string
		code   string
	}
	cases := []tc{
		{
			name: "сравнительный: нет площади объекта", method: MethodComparative,
			mutate: func(t *testing.T, in *Input) { in.SubjectAreaM2 = nil },
			field:  "subject_area_m2", code: "required",
		},
		{
			name: "сравнительный: площадь объекта 0", method: MethodComparative,
			mutate: func(t *testing.T, in *Input) { in.SubjectAreaM2 = ptrDec(t, "0") },
			field:  "subject_area_m2", code: "must_be_positive",
		},
		{
			name: "сравнительный: отрицательная площадь объекта", method: MethodComparative,
			mutate: func(t *testing.T, in *Input) { in.SubjectAreaM2 = ptrDec(t, "-214.6") },
			field:  "subject_area_m2", code: "must_be_positive",
		},
		{
			name: "сравнительный: нет строк", method: MethodComparative,
			mutate: func(t *testing.T, in *Input) { in.ComparableRows = nil },
			field:  "comparable_rows", code: "required",
		},
		{
			name: "сравнительный: у строки нет цены", method: MethodComparative,
			mutate: func(t *testing.T, in *Input) { in.ComparableRows[1].Price = nil },
			field:  "comparable_rows[1].price", code: "required",
		},
		{
			name: "сравнительный: у строки нет площади", method: MethodComparative,
			mutate: func(t *testing.T, in *Input) { in.ComparableRows[0].AreaM2 = nil },
			field:  "comparable_rows[0].area_m2", code: "required",
		},
		{
			name: "сравнительный: отрицательная цена", method: MethodComparative,
			mutate: func(t *testing.T, in *Input) { in.ComparableRows[0].Price = ptrDec(t, "-1") },
			field:  "comparable_rows[0].price", code: "must_be_non_negative",
		},
		{
			name: "сравнительный: отрицательная площадь аналога", method: MethodComparative,
			mutate: func(t *testing.T, in *Input) { in.ComparableRows[2].AreaM2 = ptrDec(t, "-170") },
			field:  "comparable_rows[2].area_m2", code: "must_be_non_negative",
		},
		{
			name: "сравнительный: отрицательный вес", method: MethodComparative,
			mutate: func(t *testing.T, in *Input) { in.ComparableRows[0].Weight = ptrDec(t, "-0.4") },
			field:  "comparable_rows[0].weight", code: "weight_negative",
		},
		{
			name: "доходный: нет раздела income", method: MethodIncome,
			mutate: func(t *testing.T, in *Input) { in.Income = nil },
			field:  "income", code: "required",
		},
		{
			name: "доходный: недозагрузка 101%", method: MethodIncome,
			mutate: func(t *testing.T, in *Input) { in.Income.VacancyPct = ptrDec(t, "101") },
			field:  "income.vacancy_pct", code: "out_of_range",
		},
		{
			name: "доходный: отрицательные расходы", method: MethodIncome,
			mutate: func(t *testing.T, in *Input) { in.Income.OpexPct = ptrDec(t, "-1") },
			field:  "income.opex_pct", code: "out_of_range",
		},
		{
			name: "доходный: отрицательная ставка капитализации", method: MethodIncome,
			mutate: func(t *testing.T, in *Input) { in.Income.CapRatePct = ptrDec(t, "-9") },
			field:  "income.cap_rate_pct", code: "invalid_cap_rate",
		},
		{
			name: "доходный: отрицательная аренда", method: MethodIncome,
			mutate: func(t *testing.T, in *Input) { in.Income.RentPerM2Month = ptrDec(t, "-800") },
			field:  "income.rent_per_m2_month", code: "must_be_non_negative",
		},
		{
			name: "затратный: нет раздела cost", method: MethodCost,
			mutate: func(t *testing.T, in *Input) { in.Cost = nil },
			field:  "cost", code: "required",
		},
		{
			name: "затратный: нет N", method: MethodCost,
			mutate: func(t *testing.T, in *Input) { in.Cost.N = nil },
			field:  "cost.n", code: "required",
		},
		{
			name: "затратный: мощность 0", method: MethodCost,
			mutate: func(t *testing.T, in *Input) { in.Cost.M = ptrDec(t, "0") },
			field:  "cost.m", code: "must_be_positive",
		},
		{
			name: "затратный: коэффициент Kf = 0", method: MethodCost,
			mutate: func(t *testing.T, in *Input) { in.Cost.KF = ptrDec(t, "0") },
			field:  "cost.k_f", code: "must_be_positive",
		},
		{
			name: "затратный: НДС 101%", method: MethodCost,
			mutate: func(t *testing.T, in *Input) { in.Cost.VatPct = ptrDec(t, "101") },
			field:  "cost.vat_pct", code: "out_of_range",
		},
		{
			name: "затратный: отрицательный Zd", method: MethodCost,
			mutate: func(t *testing.T, in *Input) { in.Cost.Zd = ptrDec(t, "-1") },
			field:  "cost.zd", code: "must_be_non_negative",
		},
		{
			name: "согласование: нет весов", method: MethodCombined,
			mutate: func(t *testing.T, in *Input) { in.Weights = nil },
			field:  "weights", code: "required",
		},
		{
			name: "согласование: вес 101", method: MethodCombined,
			mutate: func(t *testing.T, in *Input) { in.Weights.Comp = ptrDec(t, "101") },
			field:  "weights.comp", code: "weight_out_of_range",
		},
		{
			name: "согласование: отрицательный вес", method: MethodCombined,
			mutate: func(t *testing.T, in *Input) { in.Weights.Income = ptrDec(t, "-10") },
			field:  "weights.income", code: "weight_negative",
		},
		{
			name: "согласование: нет applied", method: MethodCombined,
			mutate: func(t *testing.T, in *Input) { in.Applied = nil },
			field:  "applied", code: "required",
		},
		{
			name: "валюта не поддержана", method: MethodComparative,
			mutate: func(t *testing.T, in *Input) { in.Currency = "USD" },
			field:  "currency", code: "unsupported_currency",
		},
		{
			name: "некорректная дата оценки", method: MethodComparative,
			mutate: func(t *testing.T, in *Input) { in.ValuationDate = "23.06.2026" },
			field:  "valuation_date", code: "invalid_date",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := seedInput(t)
			c.mutate(t, &in)
			_, err := e.Compute(c.method, 0, in)
			require.Error(t, err)
			fault, ok := err.(*Fault)
			require.True(t, ok, "ожидался *Fault, получено %T", err)
			require.Equal(t, KindValidation, fault.Kind)
			require.NotEmpty(t, fault.Fields)
			found := false
			for _, fe := range fault.Fields {
				if fe.Field == c.field && fe.Code == c.code {
					found = true
				}
			}
			require.True(t, found, "нет ошибки поля %q с кодом %q; получено: %+v", c.field, c.code, fault.Fields)
		})
	}
}

// TestUnknownMethodAndVersion — неизвестная методика/версия дают 404/422-совместимые ошибки.
func TestUnknownMethodAndVersion(t *testing.T) {
	e := newEngine(t)

	_, err := e.Compute("comparative.unknown.v1", 0, seedInput(t))
	require.Error(t, err)
	fault, ok := err.(*Fault)
	require.True(t, ok)
	require.Equal(t, KindNotFound, fault.Kind)
	require.Equal(t, "method_not_found", fault.Code)

	_, err = e.Compute(MethodComparative, 2, seedInput(t))
	require.Error(t, err)
	fault, ok = err.(*Fault)
	require.True(t, ok)
	require.Equal(t, KindUnsupported, fault.Kind)
	require.Equal(t, "unsupported_method_version", fault.Code)
}

// TestLegacySubjectAreaFallbackNotReproduced — осознанное расхождение с legacy:
// `toNum(...) || 214.6` (CalcScreenV2.jsx:90) подставлял жёстко заданную площадь.
// Сервис такое поведение не воспроизводит: отсутствующая/нулевая площадь — ошибка.
func TestLegacySubjectAreaFallbackNotReproduced(t *testing.T) {
	e := newEngine(t)
	in := seedInput(t)
	in.SubjectAreaM2 = ptrDec(t, "0")

	_, err := e.Compute(MethodComparative, 0, in)
	require.Error(t, err)
	fault, ok := err.(*Fault)
	require.True(t, ok)
	require.Equal(t, KindValidation, fault.Kind)
	require.Equal(t, "subject_area_m2", fault.Fields[0].Field)
	require.Equal(t, "must_be_positive", fault.Fields[0].Code)
}
