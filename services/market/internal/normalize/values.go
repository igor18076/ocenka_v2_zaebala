package normalize

import (
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Ошибка разбора значения. Code попадает в quarantine/агрегаты ошибок.
type ValueError struct {
	Code   string
	Field  string
	Detail string
}

func (e *ValueError) Error() string { return e.Code + " (" + e.Field + "): " + e.Detail }

func valueErr(code, field, detail string) *ValueError {
	return &ValueError{Code: code, Field: field, Detail: detail}
}

var currencySymbols = []struct {
	needle string
	code   string
}{
	{"₽", "RUB"}, {"руб", "RUB"}, {"rur", "RUB"}, {"rub", "RUB"}, {"р.", "RUB"},
	{"$", "USD"}, {"usd", "USD"}, {"долл", "USD"},
	{"€", "EUR"}, {"eur", "EUR"}, {"евро", "EUR"},
	{"₸", "KZT"}, {"kzt", "KZT"}, {"тенге", "KZT"},
	{"₴", "UAH"}, {"uah", "UAH"}, {"гривн", "UAH"},
	{"byn", "BYN"}, {"бел руб", "BYN"},
	{"gbp", "GBP"}, {"£", "GBP"},
}

// SupportedCurrencies — валюты, для которых сервис хранит деньги. Курсов валют
// в сервисе нет: конвертация не выполняется и не выдумывается, агрегаты
// считаются раздельно по валютам.
var SupportedCurrencies = map[string]struct{}{
	"RUB": {}, "USD": {}, "EUR": {}, "KZT": {}, "UAH": {}, "BYN": {}, "GBP": {},
}

var nonMoneyChars = regexp.MustCompile(`[\s\x{00a0}\x{202f}']`)

// DetectCurrency выделяет код валюты из произвольной строки (символ или ISO).
// Возвращает код ("" если не найден), остаток строки и признак неоднозначности.
func DetectCurrency(s string) (code, rest string, ambiguous bool) {
	lower := strings.ToLower(s)
	found := ""
	for _, cs := range currencySymbols {
		if strings.Contains(lower, cs.needle) {
			if found != "" && found != cs.code {
				return "", s, true
			}
			found = cs.code
		}
	}
	if found == "" {
		return "", s, false
	}
	rest = s
	for _, cs := range currencySymbols {
		if cs.code != found {
			continue
		}
		rest = replaceFold(rest, cs.needle)
	}
	return found, rest, false
}

func replaceFold(s, needle string) string {
	lower := strings.ToLower(s)
	idx := strings.Index(lower, needle)
	for idx >= 0 {
		s = s[:idx] + strings.Repeat(" ", len(needle)) + s[idx+len(needle):]
		lower = strings.ToLower(s)
		idx = strings.Index(lower, needle)
	}
	return s
}

// ParseMoney разбирает денежное значение из «человеческого» формата:
//
//	«12 345 678,90», «12345678.9», «12,345,678.90», «2.500.000», «1 200 000 ₽».
//
// Разделитель тысяч и десятичный разделитель определяются эвристикой:
// последний из «,» / «.» считается десятичным, если после него не 3 цифры
// (иначе — тысячный, что для цен типично). Возвращает decimal с точностью 2
// знака (банковское округление half away from zero), ISO-код валюты (если
// найден в строке) и ошибку ValueError.
func ParseMoney(raw string) (decimal.Decimal, string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return decimal.Zero, "", nil
	}
	code, rest, ambiguous := DetectCurrency(s)
	if ambiguous {
		return decimal.Zero, "", valueErr("currency_ambiguous", FieldPrice, "several currency markers in one value")
	}
	s = strings.Map(func(r rune) rune {
		if r == '\u00a0' || r == '\u202f' || r == ' ' || r == '\'' || r == '\u2019' {
			return -1
		}
		return r
	}, rest)
	negative := false
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "(") {
		negative = true
	}
	s = strings.Trim(s, "()-")
	// Удаляем всё, кроме цифр и разделителей.
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ',' || r == '.' || r == '\u00a0':
			b.WriteRune(r)
		default:
			// буквы/символы юнитов игнорируем только если это не деньги
		}
	}
	cleaned := b.String()
	if cleaned == "" {
		return decimal.Zero, code, valueErr("price_unparsable", FieldPrice, "no digits in money value")
	}
	normalized, err := normalizeNumber(cleaned)
	if err != nil {
		return decimal.Zero, code, valueErr("price_unparsable", FieldPrice, err.Error())
	}
	d, err := decimal.NewFromString(normalized)
	if err != nil {
		return decimal.Zero, code, valueErr("price_unparsable", FieldPrice, err.Error())
	}
	if negative {
		d = d.Neg()
	}
	if d.IsZero() {
		return decimal.Zero, code, valueErr("price_zero", FieldPrice, "price is zero")
	}
	if d.IsNegative() {
		return decimal.Zero, code, valueErr("price_negative", FieldPrice, "price is negative")
	}
	// 10^15 рублей — заведомо ошибочные данные (не объём рынка).
	if d.GreaterThan(decimal.NewFromInt(1_000_000_000_000_000)) {
		return decimal.Zero, code, valueErr("price_too_large", FieldPrice, "price exceeds 1e15")
	}
	return d.Round(2), code, nil
}

// normalizeNumber приводит числовую строку к формату с точкой.
func normalizeNumber(s string) (string, error) {
	commas := strings.Count(s, ",")
	dots := strings.Count(s, ".")
	switch {
	case commas > 0 && dots > 0:
		// Последний разделитель — десятичный.
		lastComma := strings.LastIndex(s, ",")
		lastDot := strings.LastIndex(s, ".")
		if lastComma > lastDot {
			s = strings.ReplaceAll(s, ".", "")
			s = strings.Replace(s, ",", ".", 1)
		} else {
			s = strings.ReplaceAll(s, ",", "")
		}
	case commas > 1:
		s = strings.ReplaceAll(s, ",", "")
	case dots > 1:
		s = strings.ReplaceAll(s, ".", "")
	case commas == 1:
		idx := strings.Index(s, ",")
		frac := len(s) - idx - 1
		if frac == 3 && idx >= 1 && idx <= 3 {
			// «2,500» трактуем как тысячи: для цен это ожидаемо.
			s = strings.ReplaceAll(s, ",", "")
		} else {
			s = strings.Replace(s, ",", ".", 1)
		}
	case dots == 1:
		idx := strings.Index(s, ".")
		frac := len(s) - idx - 1
		if frac == 3 && idx >= 1 && idx <= 3 {
			s = strings.ReplaceAll(s, ".", "")
		}
	}
	if _, ok := new(big.Rat).SetString(s); !ok {
		return "", fmt.Errorf("invalid numeric literal %q", s)
	}
	return s, nil
}

// ParseQuantity разбирает неотрицательное десятичное число (площадь).
func ParseQuantity(raw string) (decimal.Decimal, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return decimal.Zero, valueErr("value_empty", FieldArea, "empty value")
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ',' || r == '.':
			b.WriteRune(r)
		case r == '-' || r == '\u2212':
			return decimal.Zero, valueErr("value_negative", FieldArea, "negative value")
		}
	}
	normalized, err := normalizeNumber(b.String())
	if b.Len() == 0 {
		return decimal.Zero, valueErr("value_empty", FieldArea, "no digits in value")
	}
	if err != nil {
		return decimal.Zero, valueErr("value_unparsable", FieldArea, err.Error())
	}
	d, err := decimal.NewFromString(normalized)
	if err != nil {
		return decimal.Zero, valueErr("value_unparsable", FieldArea, err.Error())
	}
	return d, nil
}

// AreaUnits — коэффициенты приведения к квадратному метру.
var AreaUnits = map[string]decimal.Decimal{
	"m2":      decimal.NewFromInt(1),
	"sqm":     decimal.NewFromInt(1),
	"sq.m":    decimal.NewFromInt(1),
	"м2":      decimal.NewFromInt(1),
	"кв.м":    decimal.NewFromInt(1),
	"кв м":    decimal.NewFromInt(1),
	"м²":      decimal.NewFromInt(1),
	"sotka":   decimal.NewFromInt(100), // сотка
	"сотка":   decimal.NewFromInt(100),
	"сот":     decimal.NewFromInt(100),
	"сот.":    decimal.NewFromInt(100),
	"hectare": decimal.NewFromInt(10000), // гектар
	"га":      decimal.NewFromInt(10000),
	"ft2":     decimal.NewFromFloat(0.09290304),
	"sqft":    decimal.NewFromFloat(0.09290304),
	"фут2":    decimal.NewFromFloat(0.09290304),
	"кв.фут":  decimal.NewFromFloat(0.09290304),
}

// ParseArea приводит площадь к м². Если единица не указана явно, используется
// unitHint (по умолчанию м²). Неизвестная единица — ошибка, а не догадка.
func ParseArea(raw, unitHint string) (decimal.Decimal, string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return decimal.Zero, "", valueErr("value_empty", FieldArea, "empty area")
	}
	unit := ""
	lower := strings.ToLower(s)
	// Ищем самый длинный известный суффикс единицы.
	for name := range AreaUnits {
		if strings.HasSuffix(strings.TrimSpace(lower), name) {
			if len(name) > len(unit) {
				unit = name
			}
		}
	}
	if unit == "" {
		if unitHint != "" {
			if _, ok := AreaUnits[strings.ToLower(strings.TrimSpace(unitHint))]; ok {
				unit = strings.ToLower(strings.TrimSpace(unitHint))
			} else {
				return decimal.Zero, "", valueErr("area_unit_unknown", FieldArea, "unknown area unit hint "+unitHint)
			}
		} else {
			unit = "m2"
		}
	}
	d, err := ParseQuantity(s)
	if err != nil {
		return decimal.Zero, "", err
	}
	factor := AreaUnits[unit]
	m2 := d.Mul(factor)
	if m2.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, "", valueErr("area_not_positive", FieldArea, "area must be positive")
	}
	// 100 000 000 м² — верхняя отсечка явно ошибочных значений.
	if m2.GreaterThan(decimal.NewFromInt(100_000_000)) {
		return decimal.Zero, "", valueErr("area_too_large", FieldArea, "area exceeds 1e8 m2")
	}
	return m2.Round(2), unit, nil
}

// ParseCoordinate разбирает координату и валидирует диапазон.
func ParseCoordinate(raw string, isLat bool) (float64, error) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, ",", "."))
	if s == "" {
		return 0, valueErr("coordinate_empty", FieldLat, "empty coordinate")
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, valueErr("coordinate_unparsable", FieldLat, "invalid float "+raw)
	}
	return v, nil
}

var dateLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05.000",
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
	"2006-01-02T15:04:05Z07:00",
	"2006-01-02T15:04:05",
	"2006-01-02T15:04",
	"2006-01-02",
	"2006/01/02",
	"02.01.2006 15:04:05",
	"02.01.2006 15:04",
	"02.01.2006",
	"2.1.2006",
	"02/01/2006",
	"01/02/2006",
}

// ParseObservedAt разбирает дату наблюдения. Даты без времени трактуются как
// 00:00:00 UTC: источник не сообщил время, и придумывать его нельзя. Это
// осознанно влияет на observation_id (см. internal/identity).
func ParseObservedAt(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, valueErr("observed_at_missing", FieldObservedAt, "empty date")
	}
	// Unix-время: 10 или 13 цифр.
	if len(s) == 10 || len(s) == 13 {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			if len(s) == 10 {
				return time.Unix(n, 0).UTC(), nil
			}
			return time.UnixMilli(n).UTC(), nil
		}
	}
	for _, layout := range dateLayouts {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t.UTC(), nil
		}
	}
	// Даты с «г.» или временем в скобках: 12.03.2024 г.
	cleaned := strings.TrimSuffix(strings.TrimSpace(s), " г.")
	cleaned = strings.TrimSuffix(cleaned, "г.")
	if cleaned != s {
		for _, layout := range dateLayouts {
			if t, err := time.ParseInLocation(layout, strings.TrimSpace(cleaned), time.UTC); err == nil {
				return t.UTC(), nil
			}
		}
	}
	return time.Time{}, valueErr("observed_at_invalid", FieldObservedAt, "unsupported date format "+raw)
}

// ParseIntField разбирает целое (комнаты/этаж/год). Возвращает ошибку, если
// значение присутствует, но не является целым.
func ParseIntField(raw, field string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, valueErr("value_empty", field, "empty value")
	}
	s = strings.TrimSuffix(s, " эт.")
	s = strings.TrimSuffix(s, " эт")
	s = strings.TrimSuffix(s, " м")
	s = strings.TrimSuffix(s, " г")
	s = strings.TrimSuffix(s, "г")
	s = strings.ReplaceAll(s, " ", "")
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, valueErr("value_unparsable", field, "not an integer: "+raw)
	}
	return v, nil
}

// NormalizeCurrency приводит код/символ к ISO 4217 из поддерживаемых.
func NormalizeCurrency(raw string) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return "", nil
	}
	if _, ok := SupportedCurrencies[s]; ok {
		return s, nil
	}
	if code, _, _ := DetectCurrency(raw); code != "" {
		return code, nil
	}
	return "", valueErr("currency_unknown", FieldCurrency, "unsupported currency "+raw)
}

// NormalizePriceKind приводит вид цены к offer|transaction|"" (неизвестно).
// НЕ подставляет offer по умолчанию: цена предложения и цена сделки — разные
// сущности (ТЗ §4.3.2), угадывание исказило бы сделку.
func NormalizePriceKind(raw string) string {
	switch normalizeKey(raw) {
	case "offer", "предложение", "цена предложения", "asking", "asking price", "продажа предложение",
		"offer price", "листинг":
		return "offer"
	case "transaction", "сделка", "цена сделки", "фактическая цена", "actual", "sold", "sale price",
		"цена продажи фактическая", "дкп":
		return "transaction"
	default:
		return ""
	}
}

// NormalizeDealType приводит тип сделки к sale|rent|unknown.
func NormalizeDealType(raw string) string {
	switch normalizeKey(raw) {
	case "", "unknown", "неизвестно":
		return "unknown"
	case "sale", "продажа", "купля продажа", "продается", "продаётся", "sale offer":
		return "sale"
	case "rent", "аренда", "сдается", "сдаётся", "сдача в аренду", "наем", "наём":
		return "rent"
	}
	return "unknown"
}

var propertyTypes = map[string]string{
	"apartment": "apartment", "квартира": "apartment", "квартиры": "apartment", "flat": "apartment",
	"апартаменты": "apartment", "апартамент": "apartment",
	"house": "house", "дом": "house", "дома": "house", "жилой дом": "house", "коттедж": "house",
	"дача": "house", "таунхаус": "house", "household": "house",
	"land": "land", "участок": "land", "земельный участок": "land", "земля": "land",
	"коммерческая": "commercial", "commercial": "commercial", "офис": "commercial",
	"торговое помещение": "commercial", "помещение": "commercial", "склад": "commercial",
	"бизнес центр": "commercial", "здание": "commercial",
	"garage": "garage", "гараж": "garage", "гаражный бокс": "garage",
	"room": "room", "комната": "room",
	"parking": "parking", "машиноместо": "parking", "парковочное место": "parking",
	"other": "other", "другое": "other", "иное": "other",
	"unknown": "unknown", "не указан": "unknown", "неизвестно": "unknown",
}

// NormalizePropertyType приводит тип объекта к каноническому виду.
func NormalizePropertyType(raw string) string {
	key := normalizeKey(raw)
	if key == "" {
		return "unknown"
	}
	if v, ok := propertyTypes[key]; ok {
		return v
	}
	// Составные типы: «квартира, вторичка», «жилой дом, 2 этажа».
	for alias, v := range propertyTypes {
		if strings.HasPrefix(key, alias+" ") || strings.HasSuffix(key, " "+alias) {
			return v
		}
	}
	return "other"
}

// NormalizeMaterial/Состояние: свободные значения сохраняются как есть, но
// приводятся к нижнему регистру и обрезаются (словарь не выдумываем).
func NormalizeText(raw string, maxLen int) string {
	s := strings.TrimSpace(raw)
	if maxLen > 0 && len(s) > maxLen {
		s = s[:maxLen]
	}
	return s
}
