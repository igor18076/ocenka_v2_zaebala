package methodology

import (
	"fmt"
	"time"

	"ocenka/services/valuation/internal/numeric"
)

// validateCommon проверяет общие для всех методик поля снимка.
func validateCommon(in Input, b *faultBuilder) {
	if in.Currency != "" && in.Currency != CurrencyRUB {
		b.add("currency", "unsupported_currency",
			fmt.Sprintf("поддерживается только %s, получено %q (несовместимые единицы/валюта)", CurrencyRUB, in.Currency))
	}
	if in.ValuationDate != "" {
		if _, err := time.Parse("2006-01-02", in.ValuationDate); err != nil {
			b.add("valuation_date", "invalid_date", "ожидается дата ISO YYYY-MM-DD")
		}
	}
}

// effectiveCurrency возвращает валюту результата.
func effectiveCurrency(in Input) string {
	if in.Currency == "" {
		return CurrencyRUB
	}
	return in.Currency
}

// requirePositive требует наличие поля и значение > 0.
func requirePositive(b *faultBuilder, field string, v *numeric.Dec) bool {
	if v == nil {
		b.add(field, "required", "обязательное поле отсутствует")
		return false
	}
	if v.IsZero() {
		b.add(field, "must_be_positive", "значение должно быть больше нуля (нулевой знаменатель/мощность)")
		return false
	}
	if v.IsNegative() {
		b.add(field, "must_be_positive", "отрицательное значение недопустимо")
		return false
	}
	return true
}

// requireNonNegative требует наличие поля и значение >= 0.
func requireNonNegative(b *faultBuilder, field string, v *numeric.Dec) bool {
	if v == nil {
		b.add(field, "required", "обязательное поле отсутствует")
		return false
	}
	if v.IsNegative() {
		b.add(field, "must_be_non_negative", "отрицательное значение недопустимо")
		return false
	}
	return true
}

// optionalPositive проверяет необязательное поле: nil допустим, значение > 0.
func optionalPositive(b *faultBuilder, field string, v *numeric.Dec) bool {
	if v == nil {
		return true
	}
	if v.IsZero() || v.IsNegative() {
		b.add(field, "must_be_positive", "коэффициент должен быть больше нуля")
		return false
	}
	return true
}

// inPercentRange проверяет процентный диапазон [lo, hi].
func inPercentRange(b *faultBuilder, field string, v *numeric.Dec, lo, hi int64) bool {
	if v == nil {
		b.add(field, "required", "обязательное поле отсутствует")
		return false
	}
	if v.CmpInt(lo) < 0 || v.CmpInt(hi) > 0 {
		b.add(field, "out_of_range", fmt.Sprintf("процент должен быть в диапазоне [%d, %d]", lo, hi))
		return false
	}
	return true
}

// weightRange проверяет вес подхода: [0,100].
func weightRange(b *faultBuilder, field string, v *numeric.Dec) bool {
	if v == nil {
		b.add(field, "required", "обязательное поле отсутствует")
		return false
	}
	if v.IsNegative() {
		b.add(field, "weight_negative", "вес не может быть отрицательным")
		return false
	}
	if v.CmpInt(100) > 0 {
		b.add(field, "weight_out_of_range", "вес не может превышать 100")
		return false
	}
	return true
}

// validateComparative проверяет вход сравнительного подхода.
func validateComparative(in Input, prefix string, b *faultBuilder) bool {
	ok := true
	if !requirePositive(b, joinPath(prefix, "subject_area_m2"), in.SubjectAreaM2) {
		ok = false
	}
	if len(in.ComparableRows) == 0 {
		b.add(joinPath(prefix, "comparable_rows"), "required",
			"нужна хотя бы одна расчётная строка сравнительного подхода")
		ok = false
	}
	for i, row := range in.ComparableRows {
		rowPath := fmt.Sprintf("%s[%d]", joinPath(prefix, "comparable_rows"), i)
		if !row.PricePresent() {
			b.add(rowPath+".price", "required", "цена аналога обязательна")
			ok = false
		} else if row.price().IsNegative() {
			b.add(rowPath+".price", "must_be_non_negative", "отрицательная цена недопустима")
			ok = false
		}
		if !row.AreaPresent() {
			b.add(rowPath+".area_m2", "required", "площадь аналога обязательна")
			ok = false
		} else if row.areaM2().IsNegative() {
			b.add(rowPath+".area_m2", "must_be_non_negative", "отрицательная площадь недопустима")
			ok = false
		}
		if row.Weight != nil && row.Weight.IsNegative() {
			b.add(rowPath+".weight", "weight_negative", "вес не может быть отрицательным")
			ok = false
		}
	}
	return ok
}

// validateIncome проверяет вход доходного подхода.
func validateIncome(in Input, prefix string, b *faultBuilder) bool {
	ok := true
	p := joinPath(prefix, "income")
	if in.Income == nil {
		b.add(p, "required", "раздел income обязателен для доходного подхода")
		return false
	}
	inc := in.Income
	if !requirePositive(b, p+".area_m2", inc.AreaM2) {
		ok = false
	}
	if !requireNonNegative(b, p+".rent_per_m2_month", inc.RentPerM2Month) {
		ok = false
	}
	if !inPercentRange(b, p+".vacancy_pct", inc.VacancyPct, 0, 100) {
		ok = false
	}
	if !inPercentRange(b, p+".opex_pct", inc.OpexPct, 0, 100) {
		ok = false
	}
	if inc.CapRatePct == nil {
		b.add(p+".cap_rate_pct", "required", "обязательное поле отсутствует")
		ok = false
	} else if inc.CapRatePct.IsNegative() {
		b.add(p+".cap_rate_pct", "invalid_cap_rate", "ставка капитализации не может быть отрицательной")
		ok = false
	}
	for i, ra := range inc.RentAnalogs {
		rp := fmt.Sprintf("%s[%d]", p+".rent_analogs", i)
		if !requireNonNegative(b, rp+".rent_per_m2_month", ra.RentPerM2Month) {
			ok = false
		}
		if ra.Weight == nil {
			b.add(rp+".weight", "required", "вес аналога по аренде обязателен (доли или проценты)")
			ok = false
		} else if ra.Weight.IsNegative() {
			b.add(rp+".weight", "weight_negative", "вес не может быть отрицательным")
			ok = false
		}
	}
	return ok
}

// validateCost проверяет вход затратного подхода (без выбора строк НЦС).
func validateCost(in Input, prefix string, b *faultBuilder) bool {
	ok := true
	p := joinPath(prefix, "cost")
	if in.Cost == nil {
		b.add(p, "required", "раздел cost обязателен для затратного подхода")
		return false
	}
	c := in.Cost
	if !requireNonNegative(b, p+".n", c.N) {
		ok = false
	}
	if !requirePositive(b, p+".m", c.M) {
		ok = false
	}
	if !optionalPositive(b, p+".k_per", c.KPer) {
		ok = false
	}
	if !optionalPositive(b, p+".k_reg", c.KReg) {
		ok = false
	}
	if !optionalPositive(b, p+".k_zon", c.KZon) {
		ok = false
	}
	if !optionalPositive(b, p+".k_seis", c.KSeis) {
		ok = false
	}
	if !optionalPositive(b, p+".k_f", c.KF) {
		ok = false
	}
	if c.Zd != nil && c.Zd.IsNegative() {
		b.add(p+".zd", "must_be_non_negative", "дополнительные затраты не могут быть отрицательными")
		ok = false
	}
	if !optionalPositive(b, p+".k_ind", c.KInd) {
		ok = false
	}
	if c.VatPct != nil && (c.VatPct.IsNegative() || c.VatPct.CmpInt(100) > 0) {
		b.add(p+".vat_pct", "out_of_range", "НДС должен быть в диапазоне [0, 100]")
		ok = false
	}
	return ok
}

// validateWeights проверяет веса и включённость подходов согласующей методики.
func validateWeights(in Input, prefix string, b *faultBuilder) bool {
	ok := true
	if in.Weights == nil {
		b.add(joinPath(prefix, "weights"), "required", "веса подходов обязательны для согласования")
		return false
	}
	if !weightRange(b, joinPath(prefix, "weights.comp"), in.Weights.Comp) {
		ok = false
	}
	if !weightRange(b, joinPath(prefix, "weights.income"), in.Weights.Income) {
		ok = false
	}
	if !weightRange(b, joinPath(prefix, "weights.cost"), in.Weights.Cost) {
		ok = false
	}
	if in.Applied == nil {
		b.add(joinPath(prefix, "applied"), "required",
			"признаки включённости подходов обязательны: молчаливый дефолт исказил бы согласование")
		return false
	}
	if in.Applied.Comp == nil {
		b.add(joinPath(prefix, "applied.comp"), "required", "обязательное поле отсутствует")
		ok = false
	}
	if in.Applied.Income == nil {
		b.add(joinPath(prefix, "applied.income"), "required", "обязательное поле отсутствует")
		ok = false
	}
	if in.Applied.Cost == nil {
		b.add(joinPath(prefix, "applied.cost"), "required", "обязательное поле отсутствует")
		ok = false
	}
	return ok
}
