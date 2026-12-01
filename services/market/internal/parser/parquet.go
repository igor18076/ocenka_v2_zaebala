package parser

import (
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"
	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/normalize"
)

// Parquet читает Parquet-файл побатчево через io.ReaderAt: файл не загружается
// в память целиком, чтение идёт row-group за row-group. Для S3 файл сначала
// скачивается во временный каталог (см. internal/ingest), поэтому ReaderAt
// всегда доступен.
type Parquet struct {
	r       *parquet.Reader
	leaves  []leafColumn
	line    int
	buf     []parquet.Row // текущая порция (len = прочитано)
	readBuf []parquet.Row // буфер чтения (cap = BatchRows)
	bufIdx  int
	batch   int
	done    bool
	size    int64
}

type leafColumn struct {
	name string
	typ  parquet.Type
}

// NewParquet открывает Parquet-файл.
func NewParquet(ra io.ReaderAt, size int64, opts Options) (*Parquet, error) {
	if opts.BatchRows <= 0 {
		opts.BatchRows = 512
	}
	r := parquet.NewReader(ra)
	leaves := collectLeaves(r.Schema().Fields(), "")
	if len(leaves) == 0 {
		_ = r.Close()
		return nil, fmt.Errorf("parquet file has no leaf columns")
	}
	p := &Parquet{
		r:       r,
		leaves:  leaves,
		batch:   opts.BatchRows,
		readBuf: make([]parquet.Row, opts.BatchRows),
		buf:     make([]parquet.Row, 0, opts.BatchRows),
		size:    size,
	}
	if opts.ResumeOffset > 0 {
		if err := p.SeekToRow(opts.ResumeOffset); err != nil {
			_ = r.Close()
			return nil, err
		}
	}
	return p, nil
}

func collectLeaves(fields []parquet.Field, prefix string) []leafColumn {
	var out []leafColumn
	var walk func(fields []parquet.Field, prefix string)
	walk = func(fields []parquet.Field, prefix string) {
		for _, f := range fields {
			name := f.Name()
			full := name
			if prefix != "" {
				full = prefix + "." + name
			}
			if f.Leaf() {
				out = append(out, leafColumn{name: full, typ: f.Type()})
				continue
			}
			walk(f.Fields(), full)
		}
	}
	walk(fields, prefix)
	return out
}

// Columns для Parquet не задаются: ключи канонизируются при чтении.
func (p *Parquet) Columns() map[string]string { return nil }

// Next возвращает следующую строку.
func (p *Parquet) Next() (Row, error) {
	for p.bufIdx >= len(p.buf) {
		if p.done {
			return Row{}, io.EOF
		}
		n, err := p.r.ReadRows(p.readBuf)
		if n == 0 {
			p.done = true
			if err != nil && err != io.EOF {
				return Row{}, fmt.Errorf("parquet read: %w", err)
			}
			return Row{}, io.EOF
		}
		p.buf = p.readBuf[:n]
		p.bufIdx = 0
		if err != nil && err != io.EOF {
			return Row{}, fmt.Errorf("parquet read: %w", err)
		}
	}
	row := p.buf[p.bufIdx]
	p.bufIdx++
	p.line++
	fields := make(map[string]string, len(row))
	for _, v := range row {
		if v.IsNull() {
			continue
		}
		col := v.Column()
		if col < 0 || col >= len(p.leaves) {
			continue
		}
		lf := p.leaves[col]
		val := formatParquetValue(lf.typ, v)
		if val == "" {
			continue
		}
		key := lf.name
		if canonical, ok := normalize.MatchField(lf.name); ok {
			key = canonical
		}
		if _, exists := fields[key]; !exists {
			fields[key] = val
		}
	}
	return Row{
		Fields: fields,
		Line:   p.line,
		Offset: int64(p.line),
		Raw:    fmt.Sprintf("parquet row %d", p.line),
	}, nil
}

// SeekToRow позволяет возобновить чтение с индекса строки (resume).
func (p *Parquet) SeekToRow(index int64) error {
	if index < 0 {
		return fmt.Errorf("negative parquet row index %d", index)
	}
	if err := p.r.SeekToRow(index); err != nil {
		return fmt.Errorf("parquet seek to row %d: %w", index, err)
	}
	p.line = int(index)
	p.buf = p.buf[:0]
	p.bufIdx = 0
	p.done = false
	return nil
}

// NumRows возвращает число строк файла (для прогресса).
func (p *Parquet) NumRows() int64 { return p.r.NumRows() }

// Close закрывает reader.
func (p *Parquet) Close() error { return p.r.Close() }

func formatParquetValue(t parquet.Type, v parquet.Value) string {
	lt := t.LogicalType()
	switch v.Kind() {
	case parquet.Boolean:
		return strconv.FormatBool(v.Boolean())
	case parquet.Int32:
		n := int64(v.Int32())
		if lt != nil {
			switch dec := lt.Value.(type) {
			case *format.DecimalType:
				return decimal.New(n, -dec.Scale).String()
			case *format.DateType:
				return time.Unix(n*86400, 0).UTC().Format("2006-01-02")
			case *format.IntType:
				if !dec.IsSigned && dec.BitWidth == 32 {
					return strconv.FormatInt(int64(uint32(v.Int32())), 10)
				}
			}
		}
		return strconv.FormatInt(n, 10)
	case parquet.Int64:
		n := v.Int64()
		if lt != nil {
			switch dec := lt.Value.(type) {
			case *format.DecimalType:
				return decimal.New(n, -dec.Scale).String()
			case *format.TimestampType:
				unit := int64(time.Millisecond)
				if dec.Unit.Value != nil {
					unit = int64(dec.Unit.Value.Duration())
				}
				return time.Unix(0, n*unit).UTC().Format(time.RFC3339Nano)
			case *format.DateType:
				return time.Unix(n*86400, 0).UTC().Format("2006-01-02")
			}
		}
		return strconv.FormatInt(n, 10)
	case parquet.Float:
		return strconv.FormatFloat(float64(v.Float()), 'f', -1, 32)
	case parquet.Double:
		return strconv.FormatFloat(v.Double(), 'f', -1, 64)
	case parquet.ByteArray, parquet.FixedLenByteArray:
		b := v.ByteArray()
		if lt != nil {
			if dec, ok := lt.Value.(*format.DecimalType); ok {
				return decimalFromTwosComplement(b, dec.Scale).String()
			}
		}
		return string(b)
	default:
		return ""
	}
}

func decimalFromTwosComplement(b []byte, scale int32) decimal.Decimal {
	if len(b) == 0 {
		return decimal.Zero
	}
	i := new(big.Int).SetBytes(b)
	if b[0]&0x80 != 0 {
		// Отрицательное число в дополнительном коде.
		max := new(big.Int).Lsh(big.NewInt(1), uint(len(b)*8))
		i.Sub(i, max)
	}
	return decimal.NewFromBigInt(i, -scale)
}

// EnsureTrailingNewline помогает при записи quarantine JSONL.
func EnsureTrailingNewline(s string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}
