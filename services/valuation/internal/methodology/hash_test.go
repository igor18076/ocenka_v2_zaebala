package methodology

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"ocenka/services/valuation/internal/numeric"
)

// TestDeterminism — одинаковый вход и версия методики дают одинаковый результат,
// одинаковые шаги и одинаковый result_hash.
func TestDeterminism(t *testing.T) {
	e := newEngine(t)
	for _, code := range []string{MethodComparative, MethodIncome, MethodCost, MethodCombined} {
		t.Run(code, func(t *testing.T) {
			a := compute(t, e, code, seedInput(t))
			b := compute(t, e, code, seedInput(t))
			require.Equal(t, a.Result.ResultHash, b.Result.ResultHash)
			require.Equal(t, a.Result.Value.String(), b.Result.Value.String())

			ja, err := json.Marshal(a.Steps)
			require.NoError(t, err)
			jb, err := json.Marshal(b.Steps)
			require.NoError(t, err)
			require.JSONEq(t, string(ja), string(jb))

			ha, err := InputHash(seedInput(t))
			require.NoError(t, err)
			hb, err := InputHash(seedInput(t))
			require.NoError(t, err)
			require.Equal(t, ha, hb)
		})
	}
}

// TestInputHashKeyOrderIndependent — порядок ключей в исходном JSON не влияет на
// input_hash: вход разбирается в типизированную структуру и сериализуется заново.
func TestInputHashKeyOrderIndependent(t *testing.T) {
	raw := readFixture(t, "seed-input.json")

	var in1 Input
	decodeStrict(t, raw, &in1)

	// Переставляем ключи верхнего уровня и внутри вложенных объектов.
	shuffled := []byte(`{
		"cost": {"vat_pct":"20","k_ind":"1.09","zd":"850000","k_f":"1.03","k_seis":"1","k_zon":"1","k_reg":"1","k_per":"1","m":"214.6","n":"95000","rate_code":"01-02-001-01"},
		"income": {"cap_rate_pct":"9","opex_pct":"35","vacancy_pct":"12","rent_per_m2_month":"800","area_m2":"214.6",
			"rent_analogs": [
				{"weight":"0.001","adj_cond_pct":"-3","adj_loc_pct":"0","area_m2":"205","rent_per_m2_month":"1250","source":"ЦИАН","address":"пос. Барвиха, ул. Сосновая, 9","id":"RA-001"},
				{"weight":"0.001","adj_cond_pct":"0","adj_loc_pct":"2","area_m2":"190","rent_per_m2_month":"1180","source":"Авито","address":"пос. Жуковка, ул. Полевая, 12","id":"RA-002"},
				{"weight":"0.001","adj_cond_pct":"5","adj_loc_pct":"4","area_m2":"175","rent_per_m2_month":"1080","source":"Домклик","address":"пос. Усово, ул. Речная, 18","id":"RA-003"}
			]},
		"comparable_rows": [
			{"id":"1","name":"Аналог 1 · Барвиха, Озёрная","source":"ЦИАН","price":"24900000","area_m2":"198","weight":"0.4","adj_torg_pct":"-3","adj_loc_pct":"0","adj_rep_pct":"0","adj_flr_pct":"0"},
			{"id":"2","name":"Аналог 2 · Жуковка, Полевая","source":"Авито","price":"21500000","area_m2":"186","weight":"0.25","adj_torg_pct":"-3","adj_loc_pct":"3","adj_rep_pct":"0","adj_flr_pct":"0"},
			{"id":"3","name":"Аналог 3 · Усово, Речная","source":"ЦИАН","price":"19900000","area_m2":"170","weight":"0.35","adj_torg_pct":"-3","adj_loc_pct":"5","adj_rep_pct":"0","adj_flr_pct":"0"}
		],
		"applied": {"cost":true,"income":true,"comp":true},
		"weights": {"cost":"30","income":"10","comp":"60"},
		"currency": "RUB",
		"subject_area_m2": "214.6"
	}`)
	var in2 Input
	decodeStrict(t, shuffled, &in2)

	h1, err := InputHash(in1)
	require.NoError(t, err)
	h2, err := InputHash(in2)
	require.NoError(t, err)
	require.Equal(t, h1, h2, "порядок ключей не должен влиять на input_hash")
}

// TestInputHashDecimalNormalisation — "214.60" и "214.6" — одно и то же значение.
func TestInputHashDecimalNormalisation(t *testing.T) {
	a := seedInput(t)
	b := seedInput(t)
	b.SubjectAreaM2 = ptrDec(t, "214.60")

	ha, err := InputHash(a)
	require.NoError(t, err)
	hb, err := InputHash(b)
	require.NoError(t, err)
	require.Equal(t, ha, hb)
}

// TestInputHashSensitivity — изменение любого значимого числа меняет хеш.
func TestInputHashSensitivity(t *testing.T) {
	base, err := InputHash(seedInput(t))
	require.NoError(t, err)

	cases := map[string]func(*Input){
		"площадь":       func(in *Input) { in.SubjectAreaM2 = ptrDec(t, "215") },
		"цена аналога":  func(in *Input) { in.ComparableRows[0].Price = ptrDec(t, "24900001") },
		"ставка аренды": func(in *Input) { in.Income.RentPerM2Month = ptrDec(t, "801") },
		"НДС":           func(in *Input) { in.Cost.VatPct = ptrDec(t, "0") },
		"вес":           func(in *Input) { in.Weights.Comp = ptrDec(t, "59") },
		"валюта":        func(in *Input) { in.Currency = "USD" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := seedInput(t)
			mutate(&in)
			h, err := InputHash(in)
			require.NoError(t, err)
			require.NotEqual(t, base, h)
		})
	}
}

// TestInputHashRowOrder — порядок строк входит в хеш (фиксирует снимок), но на
// стоимость не влияет: сложение десятичных точно и коммутативно.
func TestInputHashRowOrder(t *testing.T) {
	e := newEngine(t)
	a := seedInput(t)
	b := seedInput(t)
	b.ComparableRows[0], b.ComparableRows[2] = b.ComparableRows[2], b.ComparableRows[0]

	ha, err := InputHash(a)
	require.NoError(t, err)
	hb, err := InputHash(b)
	require.NoError(t, err)
	require.NotEqual(t, ha, hb)

	oa := compute(t, e, MethodComparative, a)
	ob := compute(t, e, MethodComparative, b)
	require.Equal(t, oa.Result.Value.String(), ob.Result.Value.String(),
		"перестановка строк не меняет сумму, но меняет снимок")
}

// TestResultHashSensitivity — result_hash зависит от величины результата.
func TestResultHashSensitivity(t *testing.T) {
	e := newEngine(t)
	a := compute(t, e, MethodComparative, seedInput(t))

	in := seedInput(t)
	in.ComparableRows[0].Price = ptrDec(t, "24900001")
	b := compute(t, e, MethodComparative, in)

	require.NotEqual(t, a.Result.ResultHash, b.Result.ResultHash)
}

// TestCanonicalJSONStable — каноническая сериализация снимка детерминирована и
// не содержит float-представления денег.
func TestCanonicalJSONStable(t *testing.T) {
	in := seedInput(t)
	raw1, err := CanonicalJSON(in)
	require.NoError(t, err)
	raw2, err := CanonicalJSON(in)
	require.NoError(t, err)
	require.True(t, bytes.Equal(raw1, raw2))

	require.Contains(t, string(raw1), `"subject_area_m2":"214.6"`)
	require.NotContains(t, string(raw1), `214.600000`, "decimal должен быть канонизирован")
}

// TestCatalogChecksums — спецификации неизменяемы: один и тот же код даёт один и
// тот же checksum, разные методики — разные checksum.
func TestCatalogChecksums(t *testing.T) {
	c1, err := DefaultCatalog()
	require.NoError(t, err)
	c2, err := DefaultCatalog()
	require.NoError(t, err)

	seen := map[string]string{}
	for i, d := range c1.Definitions() {
		require.Equal(t, d.Checksum, c2.Definitions()[i].Checksum)
		require.Len(t, d.Checksum, 64)
		if prev, ok := seen[d.Code]; ok {
			require.Equal(t, prev, d.Checksum)
		}
		seen[d.Code] = d.Checksum
	}
	require.Len(t, seen, 4)
	require.Equal(t, MethodComparative, c1.Definitions()[0].Code)
	require.Equal(t, ReviewStatusRequired, c1.Definitions()[0].Spec.ReviewStatus)

	// Правка спецификации меняет её checksum (immutability guard).
	def := c1.Definitions()[0]
	spec := def.Spec
	spec.Formula += " "
	changed, err := specChecksum(spec)
	require.NoError(t, err)
	require.NotEqual(t, def.Checksum, changed)
}

// TestNumericJSRound — округление совпадает с Math.round, включая отрицательные.
func TestNumericJSRound(t *testing.T) {
	cases := map[string]string{
		"0.5":    "1",
		"0.4999": "0",
		"-0.5":   "0",
		"-1.5":   "-1",
		"-1.6":   "-2",
		"2.5":    "3",
		"1e0":    "", // экспоненциальная запись не поддерживается
	}
	for raw, want := range cases {
		v, err := numeric.Parse(raw)
		if want == "" {
			require.Error(t, err, "%s должно отвергаться", raw)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, want, numeric.JSRound(v).String(), "JSRound(%s)", raw)
	}
}
