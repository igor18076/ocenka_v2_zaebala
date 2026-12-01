package methodology

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"ocenka/services/valuation/internal/numeric"
)

// demoFixture — статические демонстрационные значения существующего приложения.
type demoFixture struct {
	Source   string `json:"source"`
	Approach []struct {
		Key      string  `json:"key"`
		Applied  bool    `json:"applied"`
		Value    *string `json:"value"`
		ValueRaw string  `json:"value_raw"`
		Weight   string  `json:"weight"`
	} `json:"approaches"`
	ValuationResult struct {
		Value    string `json:"value"`
		Low      string `json:"low"`
		High     string `json:"high"`
		ValueRaw string `json:"value_raw"`
	} `json:"valuation_result"`
}

func loadDemoFixture(t *testing.T) demoFixture {
	t.Helper()
	var d demoFixture
	require.NoError(t, json.Unmarshal(readFixture(t, "seed-approaches-demo.json"), &d))
	return d
}

// TestDemoSeedValuesAreNotReproducible — главное расхождение постановки.
//
// В seed (`approaches` + `valuation_results`) записаны статические значения:
// сравнительный 23 200 000, затратный 28 578 000, итог 23 840 000, диапазон
// 22 600 000–25 100 000. Формулами существующего кода они НЕ воспроизводятся:
//   - сравнительный по формуле даёт 25 640 792, а не 23 200 000;
//   - затратный даёт 28 577 982, а не 28 578 000 (разница — округление до тысяч);
//   - согласование 60/10/30 даёт 25 267 216;
//   - 23 840 000 не достигается ни одной комбинацией весов (см. ниже);
//   - диапазон в коде не вычисляется вообще (нет формулы).
//
// Тест фиксирует это как факт и НЕ подгоняет математику под seed.
func TestDemoSeedValuesAreNotReproducible(t *testing.T) {
	e := newEngine(t)
	demo := loadDemoFixture(t)

	// 1. Статические числа перенесены из seed без изменений.
	require.Equal(t, "23200000", *demo.Approach[0].Value)
	require.Equal(t, "28578000", *demo.Approach[2].Value)
	require.Equal(t, "23840000", demo.ValuationResult.Value)
	require.Equal(t, "22600000", demo.ValuationResult.Low)
	require.Equal(t, "25100000", demo.ValuationResult.High)

	// 2. Расчёт по формулам даёт другие значения.
	comp := compute(t, e, MethodComparative, seedInput(t))
	cost := compute(t, e, MethodCost, seedInput(t))
	combined := compute(t, e, MethodCombined, seedInput(t))
	require.Equal(t, "25640792", comp.Result.Value.String())
	require.Equal(t, "28577982", cost.Result.Value.String())
	require.Equal(t, "25267216", combined.Result.Value.String())

	require.NotEqual(t, numeric.MustParse(*demo.Approach[0].Value), comp.Result.Value,
		"сравнительный подход из seed (23 200 000) не воспроизводится формулой")
	require.Equal(t, "2440792", comp.Result.Value.Sub(numeric.MustParse(*demo.Approach[0].Value)).String(),
		"разница между расчётом и статическим значением сравнительного подхода")
	require.Equal(t, "18", numeric.MustParse(*demo.Approach[2].Value).Sub(cost.Result.Value).String(),
		"затратный подход из seed округлён до тысяч: 28 578 000 против 28 577 982")

	// 3. Согласование по seed-весам 60/10/30 даёт 25 267 216 — на 1 427 216 больше
	//    статического итога 23 840 000.
	require.Equal(t, "1427216", combined.Result.Value.Sub(numeric.MustParse(demo.ValuationResult.Value)).String())

	// 4. Наивная попытка «согласовать» статические значения подходов с весами
	//    60/40 (как в таблице approaches) тоже не даёт 23 840 000:
	//    0.6 × 23 200 000 + 0.4 × 28 578 000 = 25 351 200.
	naive := numeric.MustParse("23200000").Mul(numeric.MustParse("0.6")).
		Add(numeric.MustParse("28578000").Mul(numeric.MustParse("0.4")))
	require.Equal(t, "25351200", naive.String())
	require.NotEqual(t, numeric.MustParse(demo.ValuationResult.Value), naive)

	// 5. Гипотеза аудита: 60/10/30 при выключенном затратном подходе даёт
	//    23 848 316 — на 8 316 больше 23 840 000. Это ближайшее совпадение при
	//    seed-весах, но НЕ точное; поэтому итог из seed считается статическим.
	hypothesis := seedInput(t)
	off := false
	hypothesis.Applied.Cost = &off
	h := compute(t, e, MethodCombined, hypothesis)
	require.Equal(t, "23848316", h.Result.Value.String())
	require.Equal(t, "8316", h.Result.Value.Sub(numeric.MustParse(demo.ValuationResult.Value)).String())
}

// TestDemoValueReachableOnlyWithNonSeedWeights — анализ числа 23 840 000.
//
// Факт, установленный перебором: при ПРОИЗВОЛЬНЫХ весах (шаг 0.01 %, сумма 100 %)
// значение 23 840 000 достижимо — например comp=8.32 %, income=29.02 %,
// cost=62.66 % (находится ниже). Но ни этих весов, ни близких нет ни в seed
// (`calculation.weights` = 60/10/30, `approaches` = 60/0/40), ни в дефолтах UI.
// Поэтому итог из seed нельзя объявить результатом формулы: совпадение
// достигается только специально подобранным вектором весов, который в исходных
// данных отсутствует.
//
// При seed-весах ни одна комбинация из трёх подходов не даёт 23 840 000:
//
//	60/10/30 → 25 267 216; 60/10 (cost off) → 23 848 316; 60/40 (income off) → 26 815 668;
//	статические значения подходов 0.6×23 200 000 + 0.4×28 578 000 → 25 351 200.
func TestDemoValueReachableOnlyWithNonSeedWeights(t *testing.T) {
	e := newEngine(t)
	const target = int64(23840000)
	const units = int64(10000) // 100 % с шагом 0.01 %

	values := map[string]int64{
		"comp":   25640792,
		"income": 13093461,
		"cost":   28577982,
	}

	// Seed-веса 60/10/30 с включёнными подходами дают 25 267 216.
	require.NotEqual(t, target, int64(25267216))

	// Ближайшие пары (полный перебор): comp+income — 250 ₽, income+cost — 281 ₽,
	// comp+cost — 1 800 792 ₽. Ни одна пара не попадает в 23 840 000.
	pairs := [][2]string{{"comp", "income"}, {"comp", "cost"}, {"income", "cost"}}
	for _, pair := range pairs {
		a, b := values[pair[0]], values[pair[1]]
		closest := int64(1 << 62)
		for n := int64(0); n <= units; n++ {
			v := divRoundHalfUp(a*n+b*(units-n), units)
			require.NotEqual(t, target, v, "пара %v при весах %d/%d", pair, n/100, (units-n)/100)
			if diff := absInt(v - target); diff < closest {
				closest = diff
			}
		}
		t.Logf("ближайшее для пары %v: разница %d ₽", pair, closest)
	}

	// Три подхода: перебор с шагом 0.01 %. Находим первое совпадение и
	// фиксируем его как единственный способ получить 23 840 000.
	var hitN1, hitN2 int64 = -1, -1
	lo := target*units - units/2
	hi := target*units + units/2
	c1, c2, c3 := values["comp"], values["income"], values["cost"]
	for n1 := int64(0); n1 <= units && hitN1 < 0; n1++ {
		base := c1*n1 + c3*(units-n1)
		maxN2 := units - n1
		for n2 := int64(0); n2 <= maxN2; n2++ {
			sum := base + (c2-c3)*n2
			if sum >= lo && sum < hi {
				hitN1, hitN2 = n1, n2
				break
			}
		}
	}
	require.GreaterOrEqual(t, hitN1, int64(0), "ожидалось, что произвольные веса позволяют попасть в 23 840 000")
	hitN3 := units - hitN1 - hitN2
	t.Logf("23 840 000 достижимо при весах comp=%d.%02d%% income=%d.%02d%% cost=%d.%02d%%",
		hitN1/100, hitN1%100, hitN2/100, hitN2%100, hitN3/100, hitN3%100)

	// Проверяем найденные веса реальным расчётом сервиса.
	in := seedInput(t)
	w1 := numeric.NewFromInt(hitN1).DivOrZero(numeric.NewFromInt(100))
	w2 := numeric.NewFromInt(hitN2).DivOrZero(numeric.NewFromInt(100))
	w3 := numeric.NewFromInt(hitN3).DivOrZero(numeric.NewFromInt(100))
	in.Weights.Comp, in.Weights.Income, in.Weights.Cost = &w1, &w2, &w3
	out := compute(t, e, MethodCombined, in)
	require.Equal(t, "23840000", out.Result.Value.String(),
		"подобранные веса действительно дают статический итог — это и есть источник риска подгонки")

	// Эти веса не совпадают с seed-весами 60/10/30.
	require.NotEqual(t, "60", in.Weights.Comp.String())
	require.NotEqual(t, "30", in.Weights.Cost.String())

	// При seed-весах 60/10 и выключенном затратном подходе — 23 848 316 (8 316 ₽):
	// wSum = 70, результат нормируется на фактическую сумму весов.
	seedPair := divRoundHalfUp(values["comp"]*int64(6000)+values["income"]*int64(1000), 7000)
	require.Equal(t, int64(23848316), seedPair)
}

// TestNoRangeFormula — диапазон в исходной системе не вычисляется.
func TestNoRangeFormula(t *testing.T) {
	e := newEngine(t)
	out := compute(t, e, MethodCombined, seedInput(t))
	require.Contains(t, out.Result.RangeNote, "22 600 000")
	require.Contains(t, out.Result.RangeNote, "25 100 000")
	require.Contains(t, out.Result.RangeNote, "Формулы")

	raw, err := json.Marshal(out.Result)
	require.NoError(t, err)
	require.NotContains(t, string(raw), `"low"`)
	require.NotContains(t, string(raw), `"high"`)
	require.NotContains(t, string(raw), `"range":`)
}

func absInt(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// divRoundHalfUp — JSRound для рационального sum/units с units > 0.
func divRoundHalfUp(sum, units int64) int64 {
	if sum >= 0 {
		return (sum + units/2) / units
	}
	return -((-sum + units/2 - 1) / units)
}
