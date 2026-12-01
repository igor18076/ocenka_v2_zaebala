package numeric

import (
	"encoding/json"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestParseTolerant(t *testing.T) {
	cases := map[string]string{
		"214.6":       "214.6",
		"214,6":       "214.6",
		"1 050":       "1050",
		"1\u00a0050":  "1050",
		"\u22123":     "-3",
		"+12.50":      "12.5",
		"  60 ":       "60",
		"0.000000001": "0.000000001",
	}
	for raw, want := range cases {
		got, err := Parse(raw)
		require.NoError(t, err, "raw=%q", raw)
		require.Equal(t, want, got.String(), "raw=%q", raw)
	}

	bad := []string{"", "abc", "12 м²", "1e5", "--1", "1.2.3", "₽100"}
	for _, raw := range bad {
		_, err := Parse(raw)
		require.Error(t, err, "raw=%q должно быть отвергнуто", raw)
	}
}

func TestCanonicalString(t *testing.T) {
	// Хвостовые нули и -0 нормализуются: один и тот же вход даёт один input_hash.
	require.Equal(t, "1.1", MustParse("1.10").String())
	require.Equal(t, "60", MustParse("60.00").String())
	require.Equal(t, "0", MustParse("-0").String())
	require.Equal(t, "-2.5", MustParse("-2.50").String())

	long := decimal.RequireFromString("1.1234567890123456789012345")
	require.Equal(t, "1.123456789012345679", NewFromDecimal(long).String(),
		"канонизация ограничивает 18 знаками")
}

func TestDivByZero(t *testing.T) {
	_, err := MustParse("1").Div(Zero())
	require.Error(t, err, "деление на ноль — контролируемая ошибка, не NaN/Inf")
	require.Equal(t, "0", MustParse("1").DivOrZero(Zero()).String())
}

func TestJSRoundTies(t *testing.T) {
	require.Equal(t, "1", JSRound(MustParse("0.5")).String())
	require.Equal(t, "0", JSRound(MustParse("0.4999999999999999")).String())
	require.Equal(t, "0", JSRound(MustParse("-0.5")).String())
	require.Equal(t, "-1", JSRound(MustParse("-1.5")).String())
	require.Equal(t, "-2", JSRound(MustParse("-1.51")).String())
	require.Equal(t, "28577982", JSRound(MustParse("28577981.88")).String())
	require.Equal(t, "13093461", JSRound(MustParse("13093461.333333333333333333333333")).String())
}

func TestRoundWeight(t *testing.T) {
	require.Equal(t, "66.67", RoundWeight(MustParse("66.666666666666666666666666")).String())
	require.Equal(t, "33.33", RoundWeight(MustParse("33.333333333333333333333333")).String())
	require.Equal(t, "60", RoundWeight(MustParse("60")).String())
	require.Equal(t, "0.01", RoundWeight(MustParse("0.005")).String())
}

func TestJSONRoundTrip(t *testing.T) {
	type payload struct {
		Amount Dec `json:"amount"`
	}
	var fromString payload
	require.NoError(t, json.Unmarshal([]byte(`{"amount":"23200000.00"}`), &fromString))
	require.Equal(t, "23200000", fromString.Amount.String())

	var fromNumber payload
	require.NoError(t, json.Unmarshal([]byte(`{"amount":214.6}`), &fromNumber))
	require.Equal(t, "214.6", fromNumber.Amount.String())

	out, err := json.Marshal(payload{Amount: MustParse("119481.788856305")})
	require.NoError(t, err)
	require.JSONEq(t, `{"amount":"119481.788856305"}`, string(out))

	var nullValue payload
	require.NoError(t, json.Unmarshal([]byte(`{"amount":null}`), &nullValue))
	require.Equal(t, "0", nullValue.Amount.String())
}

func TestSQLValueScan(t *testing.T) {
	v := MustParse("214.60")
	raw, err := v.Value()
	require.NoError(t, err)
	require.Equal(t, "214.6", raw)

	var scanned Dec
	require.NoError(t, scanned.Scan("214.60"))
	require.Equal(t, "214.6", scanned.String())

	var fromBytes Dec
	require.NoError(t, fromBytes.Scan([]byte("95000.000")))
	require.Equal(t, "95000", fromBytes.String())

	var fromFloat Dec
	require.NoError(t, fromFloat.Scan(float64(214.6)))
	require.Equal(t, "214.6", fromFloat.String())
}

func TestParseLegacyNumber(t *testing.T) {
	cases := map[string]string{
		"56,82":      "56.82",
		"1 050 м²":   "1050",
		"\u22124.0%": "4",
		"12,5 %":     "12.5",
		"0,001":      "0.001",
	}
	for raw, want := range cases {
		got, err := ParseLegacyNumber(raw)
		require.NoError(t, err, "raw=%q", raw)
		require.Equal(t, want, got.String(), "raw=%q", raw)
	}
	_, err := ParseLegacyNumber("н/д")
	require.Error(t, err)
}
