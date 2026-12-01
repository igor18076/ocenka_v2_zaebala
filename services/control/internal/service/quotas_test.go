package service

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"ocenka/services/control/internal/model"
	"ocenka/services/control/internal/seed"
)

func dec(t *testing.T, raw string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(raw)
	require.NoError(t, err)
	return d
}

func TestParseUnits(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		ok    bool
		value string
	}{
		{"integer", "150000", true, "150000"},
		{"fraction", "10.5", true, "10.5"},
		{"spaces", " 42 ", true, "42"},
		{"too many decimals", "10.12345", true, "10.123"},
		{"zero", "0", false, ""},
		{"negative", "-5", false, ""},
		{"garbage", "many", false, ""},
		{"empty", "", false, ""},
		{"too large", "999999999999999999", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseUnits(tc.raw, "units")
			if !tc.ok {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.value, got.String())
		})
	}
}

func TestQuotaExceeded(t *testing.T) {
	limit := dec(t, "500000")
	require.False(t, quotaExceeded(limit, dec(t, "100"), dec(t, "200"), dec(t, "499700")),
		"exact remaining must be allowed")
	require.True(t, quotaExceeded(limit, dec(t, "100"), dec(t, "200"), dec(t, "499701")),
		"one unit over the limit must be rejected")
	require.True(t, quotaExceeded(limit, dec(t, "500000"), dec(t, "0"), dec(t, "1")),
		"usage over limit must be rejected")
}

func TestQuotaRemaining(t *testing.T) {
	require.Equal(t, "300", quotaRemaining(dec(t, "500"), dec(t, "100"), dec(t, "100")).String())
	require.Equal(t, "0", quotaRemaining(dec(t, "100"), dec(t, "100"), dec(t, "50")).String(),
		"remaining must never be negative")
}

func TestOperationPattern(t *testing.T) {
	for _, op := range []string{
		"market.import.rows",
		"llm.tokens",
		"report.render",
		"valuation.calculation",
		"document.extract",
	} {
		require.True(t, operationPattern.MatchString(op), op)
	}
	for _, op := range []string{"", "Market.Import", "-bad", "bad op", "1abc"} {
		require.False(t, operationPattern.MatchString(op), op)
	}
}

func TestValidSlug(t *testing.T) {
	require.True(t, validSlug("ocenka-stolica"))
	require.True(t, validSlug("ab"))
	require.False(t, validSlug("a"))
	require.False(t, validSlug("-abc"))
	require.False(t, validSlug("abc-"))
	require.False(t, validSlug("Оценка"))
	require.False(t, validSlug("abc_def"))
}

func TestValidEmail(t *testing.T) {
	require.True(t, validEmail("appraiser@ocenka.local"))
	require.False(t, validEmail(""))
	require.False(t, validEmail("no-at-sign"))
	require.False(t, validEmail("@ocenka.local"))
	require.False(t, validEmail("user@"))
	require.False(t, validEmail("user name@example.com"))
}

// TestSeedIdentifiersAlignment проверяет, что демо-seed использует системный
// tenant из модели и детерминированные идентификаторы.
func TestSeedIdentifiersAlignment(t *testing.T) {
	require.Equal(t, model.SystemTenantID, seed.SystemTenantID)
	require.Equal(t, "11111111-1111-4111-8111-111111111111", seed.TenantStolica)
	require.Equal(t, "22222222-2222-4222-8222-222222222222", seed.TenantBalt)
	require.NotEqual(t, seed.TenantStolica, seed.TenantBalt)
}
