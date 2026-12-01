// Package ncs — таблицы НЦС из backend/seed/ncs-tables.json.
//
// Файл скопирован в сервис без изменений (services/valuation/internal/ncs/data/
// ncs-tables.json, sha256 см. ncs_drift_test.go) и встроен через go:embed, чтобы
// образ сервиса был самодостаточным и не зависел от каталога backend/.
//
// Логика выбора строки повторяет applyNcsRow из ui_kits/ocenka-app-v2/
// CalcScreenV2.jsx:135-152: значение берётся из valueColumn (по умолчанию —
// последняя колонка), умножается на valueMultiplier (по умолчанию 1), из
// rateCodeColumn подставляется код расценки, из powerColumn — мощность (M).
// Интерполяции между строками НЕТ: в существующем коде её нет (§5.3
// docs/audit/VALUATION_FORMULAS.md), поэтому сервис её не добавляет.
package ncs

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"ocenka/services/valuation/internal/numeric"
)

//go:embed data/ncs-tables.json
var embeddedTables []byte

// EmbeddedSHA256Known — sha256 файла data/ncs-tables.json на момент переноса.
// Проверяется тестом, чтобы копия не разошлась с backend/seed/ncs-tables.json.
const EmbeddedSHA256Known = "3b84b5a56abb1560b44551cd0a64e5ce1852982fea15a012269c5dfe703125bd"

// Table — одна таблица НЦС (см. docs/audit/VALUATION_FORMULAS.md §5.2).
type Table struct {
	ID              string      `json:"id,omitempty"`
	Title           string      `json:"title"`
	ShortTitle      string      `json:"shortTitle,omitempty"`
	TargetField     string      `json:"targetField,omitempty"`
	Source          string      `json:"source,omitempty"`
	Columns         []string    `json:"columns"`
	Rows            [][]string  `json:"rows"`
	ValueColumn     *int        `json:"valueColumn,omitempty"`
	ValueMultiplier numeric.Dec `json:"valueMultiplier,omitempty"`
	RateCodeColumn  *int        `json:"rateCodeColumn,omitempty"`
	PowerColumn     *int        `json:"powerColumn,omitempty"`
}

// Key — стабильный ключ таблицы: id, а при его отсутствии targetField
// (у трёх таблиц коэффициентов в исходном файле поля id нет).
func (t Table) Key() string {
	if t.ID != "" {
		return t.ID
	}
	if t.TargetField != "" {
		return "target:" + t.TargetField
	}
	return "title:" + t.Title
}

// Meta — описание таблицы для API без самих строк.
type Meta struct {
	Key              string   `json:"key"`
	ID               string   `json:"id,omitempty"`
	Title            string   `json:"title"`
	ShortTitle       string   `json:"short_title,omitempty"`
	TargetField      string   `json:"target_field,omitempty"`
	Source           string   `json:"source,omitempty"`
	Columns          []string `json:"columns"`
	RowCount         int      `json:"row_count"`
	ValueColumn      int      `json:"value_column"`
	ValueMultiplier  string   `json:"value_multiplier"`
	RateCodeColumn   *int     `json:"rate_code_column,omitempty"`
	PowerColumn      *int     `json:"power_column,omitempty"`
	RowKeyColumn     int      `json:"row_key_column"`
	UsesFirstColumn  bool     `json:"uses_first_column_as_key"`
	HasExplicitValue bool     `json:"has_explicit_value_column"`
}

// ValueMultiplierValue возвращает множитель с legacy-семантикой `|| 1`:
// отсутствующее (нулевое) значение трактуется как 1.
func (t Table) ValueMultiplierValue() numeric.Dec {
	if t.ValueMultiplier.IsZero() {
		return numeric.NewFromInt(1)
	}
	return t.ValueMultiplier
}

// ValueColumnIndex — индекс колонки значения: valueColumn ?? len(row)-1.
func (t Table) ValueColumnIndex(row []string) int {
	if t.ValueColumn != nil {
		return *t.ValueColumn
	}
	return len(row) - 1
}

// KeyColumn — индекс колонки, по которой ищется строка (регион/условие/код).
//
// В ncs-tables.json раскладка разная: у таблиц 1, 2 и 4 ключ в первой колонке,
// у таблицы 3 (регионально-климатические условия) первая колонка — «N», а
// территория — вторая; у сводной таблицы НЦС ключ — колонка кода расценки.
// Правило детерминированное и не зависит от конкретных названий регионов:
//   - есть rateCodeColumn → берём её;
//   - первая колонка называется «N», «№» или «номер» → вторая колонка;
//   - иначе первая колонка.
func (t Table) KeyColumn() int {
	if t.RateCodeColumn != nil {
		return *t.RateCodeColumn
	}
	if len(t.Columns) > 1 {
		h := strings.ToLower(strings.TrimSpace(t.Columns[0]))
		if h == "n" || h == "№" || h == "номер" || h == "п/п" {
			return 1
		}
	}
	return 0
}

// Params — результат применения строки таблицы к параметрам затратного подхода.
type Params struct {
	TargetField string       `json:"target_field"`
	Value       numeric.Dec  `json:"value"`
	RateCode    *string      `json:"rate_code,omitempty"`
	Power       *numeric.Dec `json:"power,omitempty"`
}

// Set — набор таблиц НЦС.
type Set struct {
	tables []Table
	byKey  map[string]*Table
	byTF   map[string]*Table
}

var (
	defaultOnce sync.Once
	defaultSet  *Set
	defaultErr  error
)

// Load возвращает встроенный набор таблиц (единственный экземпляр).
func Load() (*Set, error) {
	defaultOnce.Do(func() {
		defaultSet, defaultErr = Parse(embeddedTables)
	})
	return defaultSet, defaultErr
}

// EmbeddedBytes возвращает исходные байты встроенного файла (для тестов дрейфа).
func EmbeddedBytes() []byte { return embeddedTables }

// Parse разбирает JSON-массив таблиц.
func Parse(raw []byte) (*Set, error) {
	var tables []Table
	if err := json.Unmarshal(raw, &tables); err != nil {
		return nil, fmt.Errorf("parse ncs tables: %w", err)
	}
	return NewSet(tables)
}

// NewSet создаёт набор и проверяет структуру таблиц.
func NewSet(tables []Table) (*Set, error) {
	if len(tables) == 0 {
		return nil, fmt.Errorf("ncs: empty table set")
	}
	s := &Set{
		tables: make([]Table, 0, len(tables)),
		byKey:  make(map[string]*Table, len(tables)),
		byTF:   make(map[string]*Table, len(tables)),
	}
	for i := range tables {
		t := tables[i]
		if t.Title == "" {
			return nil, fmt.Errorf("ncs: table %d has no title", i)
		}
		if len(t.Columns) == 0 || len(t.Rows) == 0 {
			return nil, fmt.Errorf("ncs: table %q has no columns or rows", t.Key())
		}
		if t.TargetField == "" {
			return nil, fmt.Errorf("ncs: table %q has no targetField", t.Key())
		}
		for rowIdx, row := range t.Rows {
			if len(row) == 0 {
				return nil, fmt.Errorf("ncs: table %q row %d is empty", t.Key(), rowIdx)
			}
			if col := t.ValueColumnIndex(row); col < 0 || col >= len(row) {
				return nil, fmt.Errorf("ncs: table %q row %d: value column %d out of range (%d cells)",
					t.Key(), rowIdx, col, len(row))
			}
		}
		key := t.Key()
		if _, dup := s.byKey[key]; dup {
			return nil, fmt.Errorf("ncs: duplicate table key %q", key)
		}
		s.tables = append(s.tables, t)
		s.byKey[key] = &s.tables[len(s.tables)-1]
		if _, dup := s.byTF[t.TargetField]; dup {
			return nil, fmt.Errorf("ncs: duplicate targetField %q", t.TargetField)
		}
		s.byTF[t.TargetField] = &s.tables[len(s.tables)-1]
	}
	return s, nil
}

// Len возвращает число таблиц.
func (s *Set) Len() int { return len(s.tables) }

// Tables возвращает таблицы (копия срезов не делается — только чтение).
func (s *Set) Tables() []Table { return s.tables }

// Meta возвращает метаданные всех таблиц.
func (s *Set) Meta() []Meta {
	out := make([]Meta, 0, len(s.tables))
	for _, t := range s.tables {
		m := Meta{
			Key:              t.Key(),
			ID:               t.ID,
			Title:            t.Title,
			ShortTitle:       t.ShortTitle,
			TargetField:      t.TargetField,
			Source:           t.Source,
			Columns:          t.Columns,
			RowCount:         len(t.Rows),
			ValueMultiplier:  t.ValueMultiplierValue().String(),
			RateCodeColumn:   t.RateCodeColumn,
			PowerColumn:      t.PowerColumn,
			RowKeyColumn:     t.KeyColumn(),
			UsesFirstColumn:  t.KeyColumn() == 0,
			HasExplicitValue: t.ValueColumn != nil,
		}
		if t.ValueColumn != nil {
			m.ValueColumn = *t.ValueColumn
		} else if n := len(t.Columns); n > 0 {
			m.ValueColumn = n - 1
		}
		out = append(out, m)
	}
	return out
}

// ByKey находит таблицу по ключу (id или target:<field>).
func (s *Set) ByKey(key string) (*Table, bool) {
	t, ok := s.byKey[key]
	return t, ok
}

// ByTargetField находит таблицу по targetField (kPer, kZon, kReg, n, kF, kSeis).
func (s *Set) ByTargetField(field string) (*Table, bool) {
	t, ok := s.byTF[field]
	return t, ok
}

// Resolve возвращает таблицу по targetField и, если задан, tableID. Несовпадение
// tableID с targetField — контролируемая ошибка (несовместимые единицы/таблица).
func (s *Set) Resolve(targetField, tableID string) (*Table, error) {
	byTF, ok := s.byTF[targetField]
	if !ok {
		return nil, fmt.Errorf("ncs: unknown target field %q", targetField)
	}
	if tableID == "" {
		return byTF, nil
	}
	byKey, ok := s.byKey[tableID]
	if !ok {
		return nil, fmt.Errorf("ncs: unknown table %q", tableID)
	}
	if byKey.TargetField != targetField {
		return nil, fmt.Errorf("ncs: table %q targets %q, expected %q", tableID, byKey.TargetField, targetField)
	}
	return byKey, nil
}

// normKey нормализует текстовый ключ строки: обрезка, схлопывание пробелов,
// нижний регистр. Точное совпадение всегда проверяется первым.
func normKey(s string) string {
	f := strings.Fields(strings.TrimSpace(s))
	return strings.ToLower(strings.Join(f, " "))
}

// RowByKey ищет строку по значению колонки col (регион, код расценки).
// Возвращает строку, её индекс и признак успеха. Поиск детерминирован:
// сначала точное совпадение, затем нормализованное (регистронезависимое).
func (t Table) RowByKey(col int, key string) ([]string, int, bool) {
	want := strings.TrimSpace(key)
	if want == "" {
		return nil, -1, false
	}
	for i, row := range t.Rows {
		if col < len(row) && strings.TrimSpace(row[col]) == want {
			return row, i, true
		}
	}
	nw := normKey(want)
	for i, row := range t.Rows {
		if col < len(row) && normKey(row[col]) == nw {
			return row, i, true
		}
	}
	return nil, -1, false
}

// RowByCode ищет строку по коду расценки (rateCodeColumn). Для сводной таблицы
// базовых показателей НЦС это колонка 0.
func (t Table) RowByCode(code string) ([]string, int, bool) {
	if t.RateCodeColumn == nil {
		return nil, -1, false
	}
	return t.RowByKey(*t.RateCodeColumn, code)
}

// ApplyRow воспроизводит applyNcsRow (CalcScreenV2.jsx:135-152).
func (t Table) ApplyRow(row []string) (Params, error) {
	if len(row) == 0 {
		return Params{}, fmt.Errorf("ncs: table %q: empty row", t.Key())
	}
	if t.TargetField == "" {
		return Params{}, fmt.Errorf("ncs: table %q: targetField is empty", t.Key())
	}
	col := t.ValueColumnIndex(row)
	if col < 0 || col >= len(row) {
		return Params{}, fmt.Errorf("ncs: table %q: value column %d out of range", t.Key(), col)
	}
	value, err := numeric.ParseLegacyNumber(row[col])
	if err != nil {
		return Params{}, fmt.Errorf("ncs: table %q: value cell %q: %w", t.Key(), row[col], err)
	}
	out := Params{TargetField: t.TargetField, Value: value.Mul(t.ValueMultiplierValue())}
	if t.RateCodeColumn != nil {
		if *t.RateCodeColumn < 0 || *t.RateCodeColumn >= len(row) {
			return Params{}, fmt.Errorf("ncs: table %q: rate code column %d out of range", t.Key(), *t.RateCodeColumn)
		}
		code := row[*t.RateCodeColumn]
		out.RateCode = &code
	}
	if t.PowerColumn != nil {
		if *t.PowerColumn < 0 || *t.PowerColumn >= len(row) {
			return Params{}, fmt.Errorf("ncs: table %q: power column %d out of range", t.Key(), *t.PowerColumn)
		}
		power, perr := numeric.ParseLegacyNumber(row[*t.PowerColumn])
		if perr == nil {
			out.Power = &power
		}
		// Как и в legacy: непарсящаяся мощность просто не подставляется.
	}
	return out, nil
}
