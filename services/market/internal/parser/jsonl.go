package parser

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"ocenka/services/market/internal/normalize"
)

// JSONL парсит построчный JSON (JSON Lines). Каждая непустая строка — один
// объект. Вложенные объекты/массивы сохраняются как атрибуты с точечными
// именами (attributes.floor и т.п.). JSON-массив целиком не поддерживается:
// потоковый формат — «одна строка — одно наблюдение».
//
// Возобновление: ResumeOffset — байтовое смещение начала следующей строки.
type JSONL struct {
	sc      *bufio.Scanner
	counter *countingReader
	line    int
	maxRaw  int
}

// NewJSONL создаёт JSONL-парсер.
func NewJSONL(rs io.ReadSeeker, opts Options) (*JSONL, error) {
	if opts.MaxRowBytes <= 0 {
		opts.MaxRowBytes = 1 << 20
	}
	resume := opts.ResumeOffset
	if resume < 0 {
		resume = 0
	}
	if resume > 0 {
		if _, err := rs.Seek(resume, io.SeekStart); err != nil {
			return nil, fmt.Errorf("seek jsonl to %d: %w", resume, err)
		}
	}
	cr := &countingReader{r: rs, base: resume}
	sc := bufio.NewScanner(cr)
	sc.Buffer(make([]byte, 64*1024), opts.MaxRowBytes)
	return &JSONL{sc: sc, counter: cr, maxRaw: opts.MaxRowBytes}, nil
}

// Columns для JSONL не задаются: ключи канонизируются при чтении.
func (j *JSONL) Columns() map[string]string { return nil }

// Next возвращает следующую JSON-строку.
func (j *JSONL) Next() (Row, error) {
	for {
		if !j.sc.Scan() {
			if err := j.sc.Err(); err != nil {
				if strings.Contains(err.Error(), "token too long") {
					return Row{}, ErrRowTooLong
				}
				return Row{}, fmt.Errorf("jsonl read: %w", err)
			}
			return Row{}, io.EOF
		}
		j.line++
		line := j.sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		fields := map[string]string{}
		if err := decodeJSONObject(line, fields, ""); err != nil {
			return Row{}, fmt.Errorf("jsonl line %d: %w", j.line, err)
		}
		raw := string(line)
		if len(raw) > j.maxRaw {
			raw = raw[:j.maxRaw]
		}
		return Row{Fields: fields, Line: j.line, Offset: j.counter.Offset(), Raw: raw}, nil
	}
}

// Close ничего не освобождает.
func (j *JSONL) Close() error { return nil }

// decodeJSONObject разворачивает JSON-объект в плоскую map строк.
func decodeJSONObject(data []byte, out map[string]string, prefix string) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	flattenObject(raw, out, prefix)
	return nil
}

func flattenObject(obj map[string]any, out map[string]string, prefix string) {
	for k, v := range obj {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		canonical := key
		if f, ok := normalize.MatchField(k); ok {
			canonical = f
		} else if prefix != "" {
			canonical = key
		}
		switch t := v.(type) {
		case nil:
			// отсутствующее значение
		case string:
			out[canonical] = t
		case bool:
			out[canonical] = strconv.FormatBool(t)
		case float64:
			out[canonical] = formatJSONNumber(t)
		case json.Number:
			out[canonical] = t.String()
		case map[string]any:
			flattenObject(t, out, key)
		case []any:
			parts := make([]string, 0, len(t))
			for _, item := range t {
				switch it := item.(type) {
				case string:
					parts = append(parts, it)
				case float64:
					parts = append(parts, formatJSONNumber(it))
				case bool:
					parts = append(parts, strconv.FormatBool(it))
				default:
					if b, err := json.Marshal(it); err == nil {
						parts = append(parts, string(b))
					}
				}
			}
			out[canonical] = strings.Join(parts, ",")
		default:
			if b, err := json.Marshal(t); err == nil {
				out[canonical] = string(b)
			}
		}
	}
}

func formatJSONNumber(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return ""
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}
