// Package numeric — десятичная арифметика денег, площадей и процентов,
// а также разбор «legacy-строк» существующего приложения.
//
// ПОЧЕМУ НЕ float64. Исходное приложение (ui_kits/ocenka-app-v2/CalcScreenV2.jsx)
// считало всё в IEEE-754 Number. В сервисе деньги и промежуточные величины
// считаются на github.com/shopspring/decimal. Погрешность double на суммах до
// 10^9 ₽ (< 0.5 ₽) не влияет на целые рубли результата, поэтому golden-числа
// совпадают; при переносе новых формул double не использовать.
//
// ТОЧНОСТЬ ДЕЛЕНИЯ. Деление не является конечным (например 24 900 000 / 198),
// поэтому оно выполняется с фиксированным числом знаков DivisionPrecision = 24.
// Это документированное ограничение: 24 знака после запятой, далее — округление
// по правилам shopspring/decimal (округление половины от нуля). Для денежного
// результата выполняется ровно одно округление до целых рублей в конце (см.
// JSRound).
package numeric

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

// DivisionPrecision — число знаков после запятой при делении. Достаточно,
// чтобы воспроизвести целочисленный результат legacy-формул: относительная
// погрешность 10^-24 на суммах порядка 10^7 ₽ даёт < 10^-16 ₽.
const DivisionPrecision = 24

// canonicalScale — число знаков, до которого нормализуется десятичная запись
// при канонизации (влияет на input_hash и на форму ответа).
const canonicalScale = 18

const (
	// maxLen ограничивает длину входной строки, чтобы отсечь мусор.
	maxLen = 64
)

var (
	// half = 0.5 — используется в JSRound.
	half = decimal.New(5, -1)

	decimalString = regexp.MustCompile(`^[+-]?[0-9]+(\.[0-9]+)?$`)

	// jsSpace повторяет JS \s, включая NBSP и узкий NBSP.
	jsSpace = regexp.MustCompile(`[\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]+`)
	// jsNonDigit — класс [^\d.-] из parseNcsNumber (CalcScreenV2.jsx:128-134).
	jsNonDigit = regexp.MustCompile(`[^0-9.\-]`)
	// floatPrefix — префикс, который принимает JS parseFloat.
	floatPrefix = regexp.MustCompile(`^[+-]?([0-9]+(\.[0-9]*)?|\.[0-9]+)`)
)

// Dec — десятичное число с канонической сериализацией.
// В JSON — строка (SERVICE_CONVENTIONS §2: «Деньги и decimal — строкой»),
// в БД — numeric.
type Dec struct {
	d decimal.Decimal
}

// Zero — ноль.
func Zero() Dec { return Dec{} }

// NewFromDecimal оборачивает decimal.Decimal.
func NewFromDecimal(d decimal.Decimal) Dec { return Dec{d: d} }

// NewFromInt создаёт Dec из целого.
func NewFromInt(v int64) Dec { return Dec{d: decimal.NewFromInt(v)} }

// MustParse разбирает строку и паникует при ошибке (только для констант и тестов).
func MustParse(s string) Dec {
	d, err := Parse(s)
	if err != nil {
		panic(err)
	}
	return d
}

// Parse разбирает десятичную запись. Допускается: пробелы/NBSP как разделители
// тысяч, запятая как десятичный разделитель, U+2212 MINUS SIGN, ведущий «+».
// Буквы, валютные символы и проценты НЕ допускаются (для legacy-строк с суффиксами
// есть ParseLegacyNumber).
func Parse(raw string) (Dec, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Dec{}, errors.New("empty decimal string")
	}
	if len(s) > maxLen {
		return Dec{}, fmt.Errorf("decimal string too long (%d > %d)", len(s), maxLen)
	}
	s = jsSpace.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\u2212", "-")
	s = strings.ReplaceAll(s, ",", ".")
	if !decimalString.MatchString(s) {
		return Dec{}, fmt.Errorf("invalid decimal %q", raw)
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return Dec{}, fmt.Errorf("invalid decimal %q: %w", raw, err)
	}
	return Dec{d: d}, nil
}

// ParseLegacyNumber воспроизводит JS-функцию parseNcsNumber
// (ui_kits/ocenka-app-v2/CalcScreenV2.jsx:128-134):
//
//	String(raw).replace(/\s+/g,'').replace(',', '.').replace(/[^\d.-]/g,'') → parseFloat
//
// Первая запятая заменяется на точку, все прочие нецифровые символы вырезаются,
// после чего берётся числовой префикс (поведение parseFloat: "1.2.3" → 1.2).
// Возвращается ошибка, если конечное число не получилось (аналог !Number.isFinite).
func ParseLegacyNumber(raw string) (Dec, error) {
	s := jsSpace.ReplaceAllString(raw, "")
	s = strings.Replace(s, ",", ".", 1) // replace(',', '.') без /g — только первая
	s = jsNonDigit.ReplaceAllString(s, "")
	prefix := floatPrefix.FindString(s)
	if prefix == "" {
		return Dec{}, fmt.Errorf("legacy number %q has no numeric prefix", raw)
	}
	d, err := decimal.NewFromString(prefix)
	if err != nil {
		return Dec{}, fmt.Errorf("legacy number %q: %w", raw, err)
	}
	return Dec{d: d}, nil
}

// D возвращает внутреннее значение decimal.Decimal.
func (d Dec) D() decimal.Decimal { return d.d }

// IsZero сообщает, равен ли нулю.
func (d Dec) IsZero() bool { return d.d.IsZero() }

// Sign возвращает -1, 0 или 1.
func (d Dec) Sign() int { return d.d.Sign() }

// Cmp сравнивает значения: -1, 0, 1.
func (d Dec) Cmp(o Dec) int { return d.d.Cmp(o.d) }

// Add сложение.
func (d Dec) Add(o Dec) Dec { return Dec{d: d.d.Add(o.d)} }

// Sub вычитание.
func (d Dec) Sub(o Dec) Dec { return Dec{d: d.d.Sub(o.d)} }

// Mul умножение.
func (d Dec) Mul(o Dec) Dec { return Dec{d: d.d.Mul(o.d)} }

// Neg смена знака.
func (d Dec) Neg() Dec { return Dec{d: d.d.Neg()} }

// Abs модуль.
func (d Dec) Abs() Dec { return Dec{d: d.d.Abs()} }

// Div деление с DivisionPrecision знаками. Деление на ноль — контролируемая
// ошибка, а не NaN/Inf.
func (d Dec) Div(o Dec) (Dec, error) {
	if o.IsZero() {
		return Dec{}, errors.New("division by zero")
	}
	return Dec{d: d.d.DivRound(o.d, DivisionPrecision)}, nil
}

// DivRoundingHalfUp деление с округлением половины от нуля до scale знаков.
// Используется только там, где нужна фиксированная шкала (шаги расчёта).
func (d Dec) DivRoundingHalfUp(o Dec, scale int32) (Dec, error) {
	if o.IsZero() {
		return Dec{}, errors.New("division by zero")
	}
	return Dec{d: d.d.DivRound(o.d, scale)}, nil
}

// DivOrZero — деление, возвращающее 0 при нулевом делителе. Применяется только
// там, где нулевой делитель уже обработан ветвлением/валидацией (например
// фиксированный делитель 100 или проверенная площадь > 0).
func (d Dec) DivOrZero(o Dec) Dec {
	if o.IsZero() {
		return Dec{}
	}
	return Dec{d: d.d.DivRound(o.d, DivisionPrecision)}
}

// RoundHalfUpTo возвращает число, округлённое до scale знаков (половина — от нуля).
func (d Dec) RoundHalfUpTo(scale int32) Dec { return Dec{d: d.d.Round(scale)} }

// TruncateTo усекает до scale знаков.
func (d Dec) TruncateTo(scale int32) Dec { return Dec{d: d.d.Truncate(scale)} }

// IsNegative сообщает, отрицательно ли значение.
func (d Dec) IsNegative() bool { return d.d.IsNegative() }

// IsInteger сообщает, является ли значение целым.
func (d Dec) IsInteger() bool { return d.d.IsInteger() }

// CmpInt сравнивает с целым.
func (d Dec) CmpInt(v int64) int { return d.d.Cmp(decimal.NewFromInt(v)) }

// Float64 — ТОЛЬКО для метрик/логов, не для расчётов.
func (d Dec) Float64() float64 { f, _ := d.d.Float64(); return f }

// String возвращает каноническую десятичную запись без экспоненты и без
// хвостовых нулей: 1.10 → "1.1", 60.00 → "60", 0 → "0".
func (d Dec) String() string {
	if d.d.Exponent() < -canonicalScale {
		d.d = d.d.Round(canonicalScale)
	}
	s := d.d.String()
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimSuffix(s, ".")
	}
	if s == "-0" || s == "" {
		s = "0"
	}
	return s
}

// MarshalJSON сериализует decimal строкой в каноническом виде.
func (d Dec) MarshalJSON() ([]byte, error) {
	return []byte(`"` + d.String() + `"`), nil
}

// UnmarshalJSON принимает JSON-число или JSON-строку (см. Parse).
// Принимать число разрешено ради снимков, выгруженных из legacy-приложения
// (там всё было number), но канонизация всё равно приводит его к строке.
func (d *Dec) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var raw string
		if err := json.Unmarshal([]byte(s), &raw); err != nil {
			return err
		}
		v, err := Parse(raw)
		if err != nil {
			return err
		}
		d.d = v.d
		return nil
	}
	v, err := decimal.NewFromString(s)
	if err != nil {
		return fmt.Errorf("invalid decimal %s: %w", s, err)
	}
	d.d = v
	return nil
}

// Value реализует driver.Valuer (numeric в PostgreSQL).
func (d Dec) Value() (driver.Value, error) { return d.String(), nil }

// Scan реализует sql.Scanner.
func (d *Dec) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		d.d = decimal.Zero
		return nil
	case string:
		parsed, err := decimal.NewFromString(v)
		if err != nil {
			return err
		}
		d.d = parsed
		return nil
	case []byte:
		parsed, err := decimal.NewFromString(string(v))
		if err != nil {
			return err
		}
		d.d = parsed
		return nil
	case float64:
		d.d = decimal.NewFromFloat(v)
		return nil
	case int64:
		d.d = decimal.NewFromInt(v)
		return nil
	default:
		return fmt.Errorf("numeric: cannot scan %T", src)
	}
}

// JSRound воспроизводит Math.round из JavaScript: округление к ближайшему
// целому, половина — к +Infinity (Math.round(-1.5) = -1, Math.round(-0.5) = 0).
// Это же округление использует shopspring: floor(x + 0.5).
func JSRound(d Dec) Dec {
	return Dec{d: d.d.Add(half).Floor()}
}

// RoundWeight воспроизводит roundWeight из CalcScreenV2.jsx:28:
// Math.round(clamp(value,0,100) * 100) / 100 — два знака после запятой.
// Ограничение диапазона выполняет валидация; здесь только округление.
func RoundWeight(d Dec) Dec {
	hundred := NewFromInt(100)
	return Dec{d: d.Mul(hundred).d.Add(half).Floor().Div(hundred.d)}
}

// MustDiv — Div с паникой (только для тестов/констант).
func MustDiv(a, b Dec) Dec {
	v, err := a.Div(b)
	if err != nil {
		panic(err)
	}
	return v
}
