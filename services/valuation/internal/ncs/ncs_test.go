package ncs

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"ocenka/services/valuation/internal/numeric"
)

// TestLoadEmbeddedTables — 6 таблиц, ожидаемая структура и метаданные
// (docs/audit/VALUATION_FORMULAS.md §5.2).
func TestLoadEmbeddedTables(t *testing.T) {
	set, err := Load()
	require.NoError(t, err)
	require.Equal(t, 6, set.Len())

	want := map[string]struct {
		rows      int
		columns   int
		valueCol  int
		mult      string
		rateCode  *int
		power     *int
		keyColumn int
	}{
		"target:kPer":            {rows: 86, columns: 2, valueCol: 1, mult: "1", keyColumn: 0},
		"target:kZon":            {rows: 62, columns: 2, valueCol: 1, mult: "1", keyColumn: 0},
		"target:kReg":            {rows: 137, columns: 4, valueCol: 3, mult: "1", keyColumn: 1},
		"ncsBaseRates2025":       {rows: 52, columns: 4, valueCol: 3, mult: "1000", rateCode: intPtr(0), power: intPtr(2), keyColumn: 0},
		"snowRemovalCoefficient": {rows: 5, columns: 2, valueCol: 1, mult: "1", keyColumn: 0},
		"seismicCoefficient":     {rows: 2, columns: 2, valueCol: 1, mult: "1", keyColumn: 0},
	}
	for _, meta := range set.Meta() {
		exp, ok := want[meta.Key]
		require.True(t, ok, "неожиданная таблица %q", meta.Key)
		require.Equal(t, exp.rows, meta.RowCount, meta.Key)
		require.Equal(t, exp.columns, len(meta.Columns), meta.Key)
		require.Equal(t, exp.valueCol, meta.ValueColumn, meta.Key)
		require.Equal(t, exp.mult, meta.ValueMultiplier, meta.Key)
		require.Equal(t, exp.keyColumn, meta.RowKeyColumn, meta.Key)
		require.NotEmpty(t, meta.Title)
		if exp.rateCode == nil {
			require.Nil(t, meta.RateCodeColumn, meta.Key)
		} else {
			require.NotNil(t, meta.RateCodeColumn, meta.Key)
			require.Equal(t, *exp.rateCode, *meta.RateCodeColumn, meta.Key)
		}
		if exp.power == nil {
			require.Nil(t, meta.PowerColumn, meta.Key)
		} else {
			require.NotNil(t, meta.PowerColumn, meta.Key)
			require.Equal(t, *exp.power, *meta.PowerColumn, meta.Key)
		}
	}
}

// TestParseLegacyNumber — воспроизведение parseNcsNumber
// (CalcScreenV2.jsx:128-134), включая запятую, пробелы и U+2212.
func TestParseLegacyNumber(t *testing.T) {
	cases := map[string]string{
		"56,82":            "56.82",
		"1 050 м²":         "1050",
		"1,00":             "1",
		"0,99":             "0.99",
		"\u22124.0%":       "4", // legacy parseNcsNumber вырезает U+2212: знак теряется (дефект, см. ниже)
		"2 060 160 ₽":      "2060160",
		"1.2.3":            "1.2", // parseFloat берёт числовой префикс
		"12,5 %":           "12.5",
		"\u00a01\u00a0000": "1000",
	}
	for raw, want := range cases {
		got, err := numeric.ParseLegacyNumber(raw)
		require.NoError(t, err, "raw=%q", raw)
		require.Equal(t, want, got.String(), "raw=%q", raw)
	}

	for _, bad := range []string{"", "н/д", "—", "-"} {
		_, err := numeric.ParseLegacyNumber(bad)
		require.Error(t, err, "raw=%q должно быть отвергнуто", bad)
	}
}

// TestBaseRateRow — выбор строки сводной таблицы по коду расценки и применение
// коэффициентов (n = 56,82 × 1000 = 56 820, m = 1050, rateCode).
func TestBaseRateRow(t *testing.T) {
	set, err := Load()
	require.NoError(t, err)
	table, err := set.Resolve("n", "")
	require.NoError(t, err)
	require.Equal(t, "ncsBaseRates2025", table.Key())

	row, idx, found := table.RowByCode("01-02-001-01")
	require.True(t, found)
	require.GreaterOrEqual(t, idx, 0)

	params, err := table.ApplyRow(row)
	require.NoError(t, err)
	require.Equal(t, "n", params.TargetField)
	require.Equal(t, "56820", params.Value.String())
	require.NotNil(t, params.RateCode)
	require.Equal(t, "01-02-001-01", *params.RateCode)
	require.NotNil(t, params.Power)
	require.Equal(t, "1050", params.Power.String())

	_, _, found = table.RowByCode("99-99-999-99")
	require.False(t, found)
}

// TestRegionRowSelection — поиск по региону, регистронезависимость и разные
// раскладки колонок (таблица 3 ищет территорию во второй колонке).
func TestRegionRowSelection(t *testing.T) {
	set, err := Load()
	require.NoError(t, err)

	t.Run("kPer: Московская область = 1,00", func(t *testing.T) {
		table, err := set.Resolve("kPer", "")
		require.NoError(t, err)
		row, _, found := table.RowByKey(table.KeyColumn(), "Московская область")
		require.True(t, found)
		params, err := table.ApplyRow(row)
		require.NoError(t, err)
		require.Equal(t, "1", params.Value.String())
		require.Nil(t, params.RateCode)
	})

	t.Run("kReg: ключ во второй колонке (Республика Адыгея = 0,99)", func(t *testing.T) {
		table, err := set.Resolve("kReg", "")
		require.NoError(t, err)
		require.Equal(t, 1, table.KeyColumn())
		row, _, found := table.RowByKey(table.KeyColumn(), "Республика Адыгея")
		require.True(t, found)
		params, err := table.ApplyRow(row)
		require.NoError(t, err)
		require.Equal(t, "0.99", params.Value.String())
	})

	t.Run("kZon: Коми (2 зона)", func(t *testing.T) {
		table, err := set.Resolve("kZon", "")
		require.NoError(t, err)
		row, _, found := table.RowByKey(table.KeyColumn(), "Республика Коми (2 зона)")
		require.True(t, found)
		params, err := table.ApplyRow(row)
		require.NoError(t, err)
		require.Equal(t, "1.03", params.Value.String())
	})

	t.Run("нормализация ключа", func(t *testing.T) {
		table, err := set.Resolve("kPer", "")
		require.NoError(t, err)
		_, _, found := table.RowByKey(table.KeyColumn(), "  московская   ОБЛАСТЬ ")
		require.True(t, found)
	})

	t.Run("kSeis: без сейсмического удорожания", func(t *testing.T) {
		table, err := set.Resolve("kSeis", "")
		require.NoError(t, err)
		row, _, found := table.RowByKey(table.KeyColumn(), "Без сейсмического удорожания")
		require.True(t, found)
		params, err := table.ApplyRow(row)
		require.NoError(t, err)
		require.Equal(t, "1", params.Value.String())
	})
}

// TestResolve — разрешение таблицы по targetField и проверка несовместимости.
func TestResolve(t *testing.T) {
	set, err := Load()
	require.NoError(t, err)

	table, err := set.Resolve("kF", "snowRemovalCoefficient")
	require.NoError(t, err)
	require.Equal(t, "kF", table.TargetField)

	_, err = set.Resolve("kF", "noSuchTable")
	require.Error(t, err)

	_, err = set.Resolve("kF", "seismicCoefficient")
	require.Error(t, err, "таблица сейсмичности не может подставляться в kF")

	_, err = set.Resolve("unknownField", "")
	require.Error(t, err)
}

// TestNewSetValidation — структурные ошибки таблиц не игнорируются.
func TestNewSetValidation(t *testing.T) {
	_, err := NewSet(nil)
	require.Error(t, err)

	bad := []Table{{Title: "", TargetField: "n", Columns: []string{"a"}, Rows: [][]string{{"1"}}}}
	_, err = NewSet(bad)
	require.Error(t, err)

	dup := []Table{
		{Title: "a", TargetField: "n", Columns: []string{"a"}, Rows: [][]string{{"1"}}},
		{Title: "b", TargetField: "n", Columns: []string{"a"}, Rows: [][]string{{"2"}}},
	}
	_, err = NewSet(dup)
	require.Error(t, err)

	outOfRange := []Table{{Title: "a", TargetField: "n", Columns: []string{"a"}, Rows: [][]string{{}},
		ValueColumn: intPtr(3)}}
	_, err = NewSet(outOfRange)
	require.Error(t, err)
}

// TestEmbeddedCopyMatchesSeedFile — копия не должна разойтись с
// backend/seed/ncs-tables.json. Файл читается из репозитория; при отсутствии
// (например, в образе без backend/) тест пропускается.
func TestEmbeddedCopyMatchesSeedFile(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "backend", "seed", "ncs-tables.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("seed-файл недоступен (%v) — проверка дрейфа пропущена", err)
	}
	sum := sha256.Sum256(raw)
	require.Equal(t, hex.EncodeToString(sum[:]), EmbeddedSHA256Known)
	embedded := sha256.Sum256(EmbeddedBytes())
	require.Equal(t, EmbeddedSHA256Known, hex.EncodeToString(embedded[:]))
}

func intPtr(v int) *int { return &v }
