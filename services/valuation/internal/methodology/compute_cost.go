package methodology

import (
	"fmt"

	"ocenka/services/valuation/internal/numeric"
)

// ncsTargets — соответствие полей выбора НЦС целевым полям таблиц.
var ncsTargets = []struct {
	Field  string // имя поля в NCSSelection
	Target string // targetField таблицы
	Param  string // параметр cost
	Unit   string
	Label  string
}{
	{Field: "base_rate", Target: "n", Param: "n", Unit: "RUB/m2", Label: "Базовый показатель НЦС по коду расценки"},
	{Field: "k_per", Target: "kPer", Param: "k_per", Unit: "ratio", Label: "Коэффициент перехода к ценам субъекта РФ"},
	{Field: "k_zon", Target: "kZon", Param: "k_zon", Unit: "ratio", Label: "Коэффициент ценовой зоны"},
	{Field: "k_reg", Target: "kReg", Param: "k_reg", Unit: "ratio", Label: "Коэффициент регионально-климатических условий"},
	{Field: "k_seis", Target: "kSeis", Param: "k_seis", Unit: "ratio", Label: "Коэффициент сейсмичности"},
	{Field: "k_f", Target: "kF", Param: "k_f", Unit: "ratio", Label: "Прочие технические коэффициенты"},
}

// computeCost переносит cstVal() из CalcScreenV2.jsx:190-193:
//
//	C_cost = max(0, round( (N × M × Kper × Kreg × Kzon × Kseis × Kf + Zd) × Kind × (1 + VAT/100) ))
//
// Порядок операций жёсткий: коэффициенты умножаются на базу ДО добавления Zd,
// индекс-дефлятор применяется ПОСЛЕ Zd, НДС накручивается последним на всё
// вместе. Zd — абсолютные рубли и коэффициентами не индексируется.
func (e *Engine) computeCost(in Input, prefix string, rec *stepRecorder) (*Result, *Fault) {
	b := &faultBuilder{}
	validateCommon(in, b)
	validateCost(in, prefix, b)
	if in.NCS != nil && in.Cost == nil {
		b.add(joinPath(prefix, "ncs"), "ncs_without_cost",
			"выбор строк НЦС применим только вместе с разделом cost")
	}
	if f := b.err("invalid_cost_input", "вход затратного подхода не прошёл проверку"); f != nil {
		return nil, f
	}

	c := in.Cost
	currency := effectiveCurrency(in)
	warnings := []string{}
	n := c.n()
	m := c.m()
	kPer, kReg, kZon, kSeis, kF := c.kPer(), c.kReg(), c.kZon(), c.kSeis(), c.kF()
	kInd := c.kInd()
	zd := c.zd()
	vatPct := c.vatPct()
	rateCode := c.RateCode

	// Применение выбранных строк таблиц НЦС (аналог applyNcsRow).
	if in.NCS != nil {
		rows := map[string]*NCSRowRef{
			"base_rate": in.NCS.BaseRate,
			"k_per":     in.NCS.KPer,
			"k_zon":     in.NCS.KZon,
			"k_reg":     in.NCS.KReg,
			"k_seis":    in.NCS.KSeis,
			"k_f":       in.NCS.KF,
		}
		for _, tgt := range ncsTargets {
			ref := rows[tgt.Field]
			if ref == nil {
				continue
			}
			table, err := e.tables.Resolve(tgt.Target, ref.TableID)
			if err != nil {
				b.add(joinPath(prefix, "ncs."+tgt.Field), "ncs_table_invalid", err.Error())
				continue
			}
			var row []string
			var rowIdx int
			var found bool
			key := ref.Code
			if tgt.Target == "n" {
				if ref.Code == "" {
					b.add(joinPath(prefix, "ncs."+tgt.Field+".code"), "required",
						"для выбора строки базового показателя нужен код расценки")
					continue
				}
				row, rowIdx, found = table.RowByCode(ref.Code)
			} else {
				if ref.Region == "" {
					b.add(joinPath(prefix, "ncs."+tgt.Field+".region"), "required",
						"для выбора строки коэффициента нужен регион (первая колонка таблицы)")
					continue
				}
				key = ref.Region
				row, rowIdx, found = table.RowByKey(table.KeyColumn(), ref.Region)
			}
			if !found {
				b.add(joinPath(prefix, "ncs."+tgt.Field), "ncs_row_not_found", fmt.Sprintf(
					"строка %q не найдена в таблице %q", key, table.Key()))
				continue
			}
			params, perr := table.ApplyRow(row)
			if perr != nil {
				b.add(joinPath(prefix, "ncs."+tgt.Field), "ncs_row_invalid", perr.Error())
				continue
			}
			var before string
			switch tgt.Target {
			case "n":
				before = n.String()
				n = params.Value
				if params.Power != nil {
					m = *params.Power
				}
				if params.RateCode != nil {
					rateCode = *params.RateCode
				}
			case "kPer":
				before = kPer.String()
				kPer = params.Value
			case "kZon":
				before = kZon.String()
				kZon = params.Value
			case "kReg":
				before = kReg.String()
				kReg = params.Value
			case "kSeis":
				before = kSeis.String()
				kSeis = params.Value
			case "kF":
				before = kF.String()
				kF = params.Value
			}
			rawCell := ""
			if len(row) > table.ValueColumnIndex(row) {
				rawCell = row[table.ValueColumnIndex(row)]
			}
			rec.add("ncs."+tgt.Field, tgt.Label,
				"value = parseNcsNumber(cell) × valueMultiplier",
				map[string]string{
					"table":          table.Key(),
					"row_index":      fmt.Sprint(rowIdx),
					"row_key":        key,
					"raw_cell":       rawCell,
					"multiplier":     table.ValueMultiplierValue().String(),
					"previous_value": before,
				},
				mark(params.Value), tgt.Unit,
				"Интерполяции между строками нет: используется выбранная строка как есть")
			if before != "" && before != params.Value.String() {
				warnings = append(warnings, warn("ncs_override", fmt.Sprintf(
					"%s: значение из таблицы НЦС %s заменяет параметр cost.%s = %s",
					tgt.Field, params.Value.String(), tgt.Param, before)))
			}
		}
		if f := b.err("invalid_ncs_selection", "выбор строк таблиц НЦС не прошёл проверку"); f != nil {
			return nil, f
		}
	}

	hundred := numeric.NewFromInt(100)
	coefficients := kPer.Mul(kReg).Mul(kZon).Mul(kSeis).Mul(kF)
	nTimesM := n.Mul(m)
	base := nTimesM.Mul(coefficients)
	withExtra := base.Add(zd)
	indexed := withExtra.Mul(kInd)
	vatAmount := indexed.Mul(vatPct).DivOrZero(hundred)
	raw := indexed.Mul(numeric.NewFromInt(1).Add(vatPct.DivOrZero(hundred)))
	value := numeric.JSRound(raw)
	if value.IsNegative() {
		value = numeric.Zero()
	}

	rec.add("cost.n_times_m", "Базовая стоимость НЦС (N × M)",
		"N × M",
		map[string]string{"n": n.String(), "m": m.String()},
		mark(nTimesM), "RUB", "Первый шаг разбивки legacy (CalcScreenV2.jsx:460)")
	rec.add("cost.base", "База НЦС с коэффициентами",
		"N × M × Kper × Kreg × Kzon × Kseis × Kf",
		map[string]string{
			"n_times_m":    nTimesM.String(),
			"coefficients": coefficients.String(),
			"k_per":        kPer.String(),
			"k_reg":        kReg.String(),
			"k_zon":        kZon.String(),
			"k_seis":       kSeis.String(),
			"k_f":          kF.String(),
		},
		mark(base), "RUB",
		"Коэффициенты умножаются на базу до добавления Zd")
	rec.add("cost.with_extra", "База с дополнительными затратами",
		"base + Zd",
		map[string]string{"base": base.String(), "zd": zd.String()},
		mark(withExtra), "RUB",
		"Zd — абсолютные рубли, коэффициентами не индексируется")
	rec.add("cost.indexed", "Индексация индекс-дефлятором",
		"(base + Zd) × Kind",
		map[string]string{"with_extra": withExtra.String(), "k_ind": kInd.String()},
		mark(indexed), "RUB", "")
	rec.add("cost.vat", "Сумма НДС",
		"indexed × VAT/100",
		map[string]string{"indexed": indexed.String(), "vat_pct": vatPct.String()},
		mark(vatAmount), "RUB", "")
	rec.add("cost.value", "Стоимость по затратному подходу",
		"max(0, round((base + Zd) × Kind × (1 + VAT/100)))",
		map[string]string{
			"base": base.String(), "zd": zd.String(), "k_ind": kInd.String(), "vat_pct": vatPct.String(),
		},
		mark(value), "RUB", "НДС накручивается последним на всё вместе; округление одно — в конце")

	// Витрина legacy: экран округляет каждый шаг (:460-465), из-за чего его
	// «разбивка» может отличаться от cstVal() на 1–2 ₽.
	baseDisplay := numeric.JSRound(n.Mul(m))
	adjustedBaseDisplay := numeric.JSRound(baseDisplay.Mul(coefficients))
	withExtraDisplay := numeric.JSRound(adjustedBaseDisplay.Add(zd))
	indexedDisplay := numeric.JSRound(withExtraDisplay.Mul(kInd))
	vatDisplay := numeric.JSRound(indexedDisplay.Mul(vatPct).DivOrZero(hundred))
	displayTotal := indexedDisplay.Add(vatDisplay)
	display := map[string]numeric.Dec{
		"n_times_m_rounded":       baseDisplay,
		"coefficients_4dp":        coefficients.RoundHalfUpTo(4),
		"adjusted_base_rounded":   adjustedBaseDisplay,
		"with_extra_rounded":      withExtraDisplay,
		"indexed_rounded":         indexedDisplay,
		"vat_amount_rounded":      vatDisplay,
		"breakdown_total_rounded": displayTotal,
	}
	if displayTotal.Cmp(value) != 0 {
		warnings = append(warnings, warn("legacy_breakdown_rounding", fmt.Sprintf(
			"разбивка legacy (округление на каждом шаге) даёт %s ₽, формула cstVal() — %s ₽",
			displayTotal.String(), value.String())))
	}

	intermediates := map[string]numeric.Dec{
		"n":                      n,
		"m":                      m,
		"n_times_m":              nTimesM,
		"coefficients":           coefficients,
		"base_with_coefficients": base,
		"with_extra":             withExtra,
		"indexed":                indexed,
		"vat_amount":             vatAmount,
		"k_per":                  kPer,
		"k_reg":                  kReg,
		"k_zon":                  kZon,
		"k_seis":                 kSeis,
		"k_f":                    kF,
		"k_ind":                  kInd,
		"zd":                     zd,
		"vat_pct":                vatPct,
	}

	res := &Result{
		Approach:      "cost",
		MethodCode:    MethodCost,
		MethodVersion: 1,
		Currency:      currency,
		Value:         value,
		RateCode:      rateCode,
		Intermediates: intermediates,
		LegacyDisplay: display,
		Rounding:      roundingSpec(currency),
		Warnings:      warnings,
	}
	return res, nil
}
