// Package methodology — воспроизводимый расчёт стоимости по формулам
// существующего приложения (ui_kits/ocenka-app-v2/CalcScreenV2.jsx).
//
// Пакет не зависит от HTTP и БД: на вход — неизменяемый снимок параметров,
// на выход — результат, шаги расчёта и предупреждения. Один и тот же вход при
// одной и той же версии методики даёт один и тот же результат (см. hash.go).
//
// Источники формул (docs/audit/VALUATION_FORMULAS.md):
//   - сравнительный: CalcScreenV2.jsx:175-182 (§3);
//   - доходный:      CalcScreenV2.jsx:183-189 (§4);
//   - затратный:     CalcScreenV2.jsx:190-193 (§5);
//   - согласование:  CalcScreenV2.jsx:194-196 (§6).
package methodology

import (
	"ocenka/services/valuation/internal/numeric"
)

// CurrencyRUB — единственная валюта, подтверждённая исходным кодом.
const CurrencyRUB = "RUB"

// StepScale — число знаков после запятой у output шага расчёта. Округление
// выполняется в сервисе до записи, поэтому значение в БД и при пересчёте
// совпадает бит-в-бит (в отличие от незначащих хвостов деления).
const StepScale int32 = 6

// Input — неизменяемый снимок входа расчёта. Один снимок может быть использован
// разными методиками (каждая берёт нужный раздел); это соответствует тому, что
// в legacy-приложении все три подхода считались из одного состояния экрана.
//
// Деньги, площади, проценты и коэффициенты передаются как numeric.Dec
// (в JSON — строкой), см. numeric.Dec.MarshalJSON.
type Input struct {
	// SubjectAreaM2 — площадь объекта оценки, м² (subjectArea).
	// Обязательна для сравнительного и согласующего подходов.
	SubjectAreaM2 *numeric.Dec `json:"subject_area_m2,omitempty"`
	// Currency — валюта результата; допускается только RUB. По умолчанию RUB.
	Currency string `json:"currency,omitempty"`
	// ValuationDate — дата оценки ISO YYYY-MM-DD (переносится как есть, в
	// арифметике не участвует). Необязательна.
	ValuationDate string `json:"valuation_date,omitempty"`
	// Weights — веса подходов в процентах (seed: 60/10/30), см. CalcScreenV2.jsx:24.
	Weights *Weights `json:"weights,omitempty"`
	// Applied — включённость подходов (seed: все true), см. CalcScreenV2.jsx:25.
	Applied *Applied `json:"applied,omitempty"`
	// ComparableRows — расчётные строки сравнительного подхода.
	ComparableRows []ComparableRow `json:"comparable_rows,omitempty"`
	// Income — параметры доходного подхода.
	Income *Income `json:"income,omitempty"`
	// Cost — параметры затратного подхода (НЦС).
	Cost *Cost `json:"cost,omitempty"`
	// NCS — выбор строк таблиц НЦС; применяется только затратным подходом.
	NCS *NCSSelection `json:"ncs,omitempty"`
}

// Weights — веса подходов в процентах. В отличие от UI (который clamp-ит
// значения), сервис проверяет диапазон [0,100] и возвращает ошибку вне него.
type Weights struct {
	Comp   *numeric.Dec `json:"comp"`
	Income *numeric.Dec `json:"income"`
	Cost   *numeric.Dec `json:"cost"`
}

// Applied — какие подходы участвуют в согласовании.
type Applied struct {
	Comp   *bool `json:"comp"`
	Income *bool `json:"income"`
	Cost   *bool `json:"cost"`
}

// ComparableRow — расчётная строка сравнительного подхода
// (calculation_comparable_rows; initial-data.json:1067-1104).
type ComparableRow struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	Source string `json:"source,omitempty"`
	// Price — цена аналога, ₽. Обязательна.
	Price *numeric.Dec `json:"price"`
	// AreaM2 — площадь аналога, м². Обязательна.
	AreaM2 *numeric.Dec `json:"area_m2"`
	// Weight — вес строки. В legacy это доли (0.4/0.25/0.35), но формула
	// нормирует на сумму, поэтому проценты (40/30/30) дают тот же результат.
	Weight *numeric.Dec `json:"weight,omitempty"`
	// Поправки в процентах: складываются в один множитель 1+(T+L+R+F)/100.
	AdjTorgPct *numeric.Dec `json:"adj_torg_pct,omitempty"`
	AdjLocPct  *numeric.Dec `json:"adj_loc_pct,omitempty"`
	AdjRepPct  *numeric.Dec `json:"adj_rep_pct,omitempty"`
	AdjFlrPct  *numeric.Dec `json:"adj_flr_pct,omitempty"`
}

// adjTorg и т.д. — доступ с legacy-семантикой toNum(undefined) = 0.
func (r ComparableRow) adjTorg() numeric.Dec { return decOrZero(r.AdjTorgPct) }
func (r ComparableRow) adjLoc() numeric.Dec  { return decOrZero(r.AdjLocPct) }
func (r ComparableRow) adjRep() numeric.Dec  { return decOrZero(r.AdjRepPct) }
func (r ComparableRow) adjFlr() numeric.Dec  { return decOrZero(r.AdjFlrPct) }
func (r ComparableRow) weight() numeric.Dec  { return decOrZero(r.Weight) }
func (r ComparableRow) price() numeric.Dec   { return decOrZero(r.Price) }
func (r ComparableRow) areaM2() numeric.Dec  { return decOrZero(r.AreaM2) }
func (r ComparableRow) PricePresent() bool   { return r.Price != nil }
func (r ComparableRow) AreaPresent() bool    { return r.AreaM2 != nil }

// Income — параметры доходного подхода (initial-data.json:1105-1148).
type Income struct {
	// AreaM2 — площадь для PGI, м².
	AreaM2 *numeric.Dec `json:"area_m2"`
	// RentPerM2Month — рыночная арендная ставка, ₽/м²/мес.
	RentPerM2Month *numeric.Dec `json:"rent_per_m2_month"`
	// VacancyPct — недозагрузка, % (0..100).
	VacancyPct *numeric.Dec `json:"vacancy_pct"`
	// OpexPct — операционные расходы, % от EGI (0..100).
	OpexPct *numeric.Dec `json:"opex_pct"`
	// CapRatePct — ставка капитализации, %.
	CapRatePct *numeric.Dec `json:"cap_rate_pct"`
	// RentAnalogs — аналоги по аренде (таблица 6). На стоимость напрямую не
	// влияют: в legacy ставка применяется вручную кнопкой «Применить ставку».
	RentAnalogs []RentAnalog `json:"rent_analogs,omitempty"`
}

// RentAnalog — аналог по аренде (rentAnalogs).
type RentAnalog struct {
	ID             string       `json:"id,omitempty"`
	Address        string       `json:"address,omitempty"`
	Source         string       `json:"source,omitempty"`
	RentPerM2Month *numeric.Dec `json:"rent_per_m2_month"`
	AreaM2         *numeric.Dec `json:"area_m2,omitempty"`
	AdjLocPct      *numeric.Dec `json:"adj_loc_pct,omitempty"`
	AdjCondPct     *numeric.Dec `json:"adj_cond_pct,omitempty"`
	Weight         *numeric.Dec `json:"weight,omitempty"`
}

// Cost — параметры затратного подхода по НЦС (initial-data.json:1149-1161).
// Отсутствующие коэффициенты получают документированные дефолты legacy
// (CalcScreenV2.jsx:112): kPer..kF=1, zd=0, kInd=1, vat=20.
type Cost struct {
	RateCode string       `json:"rate_code,omitempty"`
	N        *numeric.Dec `json:"n"`
	M        *numeric.Dec `json:"m"`
	KPer     *numeric.Dec `json:"k_per,omitempty"`
	KReg     *numeric.Dec `json:"k_reg,omitempty"`
	KZon     *numeric.Dec `json:"k_zon,omitempty"`
	KSeis    *numeric.Dec `json:"k_seis,omitempty"`
	KF       *numeric.Dec `json:"k_f,omitempty"`
	Zd       *numeric.Dec `json:"zd,omitempty"`
	KInd     *numeric.Dec `json:"k_ind,omitempty"`
	VatPct   *numeric.Dec `json:"vat_pct,omitempty"`
}

func (c Cost) kPer() numeric.Dec  { return decOrOne(c.KPer) }
func (c Cost) kReg() numeric.Dec  { return decOrOne(c.KReg) }
func (c Cost) kZon() numeric.Dec  { return decOrOne(c.KZon) }
func (c Cost) kSeis() numeric.Dec { return decOrOne(c.KSeis) }
func (c Cost) kF() numeric.Dec    { return decOrOne(c.KF) }
func (c Cost) kInd() numeric.Dec  { return decOrOne(c.KInd) }
func (c Cost) zd() numeric.Dec    { return decOrZero(c.Zd) }

// vatDefaultPercent — дефолт НДС из legacy (CalcScreenV2.jsx:112).
func (c Cost) vatPct() numeric.Dec {
	if c.VatPct == nil {
		return numeric.NewFromInt(20)
	}
	return *c.VatPct
}

func (c Cost) n() numeric.Dec { return decOrZero(c.N) }
func (c Cost) m() numeric.Dec { return decOrZero(c.M) }

// NCSSelection — выбор строк во встроенных таблицах НЦС. Каждое поле заменяет
// соответствующий параметр затратного подхода (как клик по строке в UI,
// CalcScreenV2.jsx:135-152). Значение из таблицы имеет приоритет над
// параметром cost.*, это фиксируется предупреждением.
type NCSSelection struct {
	BaseRate *NCSRowRef `json:"base_rate,omitempty"` // targetField=n: код расценки → n, m, rate_code
	KPer     *NCSRowRef `json:"k_per,omitempty"`     // targetField=kPer: регион
	KZon     *NCSRowRef `json:"k_zon,omitempty"`     // targetField=kZon: регион
	KReg     *NCSRowRef `json:"k_reg,omitempty"`     // targetField=kReg: регион
	KSeis    *NCSRowRef `json:"k_seis,omitempty"`    // targetField=kSeis: регион
	KF       *NCSRowRef `json:"k_f,omitempty"`       // targetField=kF: регион
}

// NCSRowRef — ссылка на строку таблицы: код расценки или регион.
type NCSRowRef struct {
	// TableID — необязательный ключ таблицы; при отсутствии выбирается
	// единственная таблица с нужным targetField.
	TableID string `json:"table_id,omitempty"`
	Code    string `json:"code,omitempty"`
	Region  string `json:"region,omitempty"`
}

// decOrZero — legacy toNum(undefined) = 0.
func decOrZero(d *numeric.Dec) numeric.Dec {
	if d == nil {
		return numeric.Zero()
	}
	return *d
}

// decOrOne — legacy toNum(undefined, 1) = 1.
func decOrOne(d *numeric.Dec) numeric.Dec {
	if d == nil {
		return numeric.NewFromInt(1)
	}
	return *d
}
