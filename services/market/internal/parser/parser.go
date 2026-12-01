// Package parser — потоковые парсеры рыночных файлов (CSV, JSONL, Parquet).
//
// Все парсеры работают построчно/побатчево и не загружают файл целиком в
// память. Парсер отдаёт «сырые» поля строки; приведение типов, валидация и
// идентичность выполняются в internal/normalize.
package parser

import (
	"errors"
	"fmt"
	"io"
)

// ErrRowTooLong — строка превысила настроенный лимит. Поток после этого
// невосстановим, поэтому партия завершается контролируемой ошибкой, а не
// молчаливым усечением.
var ErrRowTooLong = errors.New("row exceeds configured maximum size")

// Row — одна строка файла.
type Row struct {
	// Fields — значения. Для CSV ключи — заголовки файла; для JSONL/Parquet —
	// канонические имена полей (см. normalize.MatchField).
	Fields map[string]string
	// ColumnPlan — соответствие «каноническое поле → ключ в Fields» для CSV.
	ColumnPlan map[string]string
	// Line — номер строки данных (1-based, без заголовка).
	Line int
	// Offset — байтовое смещение (CSV/JSONL) или индекс строки (Parquet) после
	// прочтения записи; используется для checkpoint/resume.
	Offset int64
	// Raw — усечённое исходное представление строки для quarantine.
	Raw string
}

// Parser — потоковый источник строк.
type Parser interface {
	// Next возвращает следующую строку или io.EOF.
	Next() (Row, error)
	// Columns возвращает план колонок, если он определён (CSV).
	Columns() map[string]string
	// Close освобождает ресурсы парсера (не закрывает исходный reader).
	Close() error
}

// Options — настройки разбора.
type Options struct {
	Delimiter   string            // разделитель CSV; пусто = автоопределение
	Encoding    string            // utf-8 | windows-1251 | auto
	Columns     map[string]string // ручное соответствие canonical → заголовок
	SkipRows    int               // сколько строк пропустить до заголовка
	HasHeader   bool              // есть ли строка заголовка (по умолчанию да)
	MaxRowBytes int               // лимит длины строки
	BatchRows   int               // размер батча чтения для Parquet
	TempDir     string            // для распаковки Parquet во временный файл
	// ResumeOffset — точка возобновления: байтовое смещение для csv/jsonl,
	// индекс строки для parquet. 0 — читать с начала.
	ResumeOffset int64
}

// DefaultOptions заполняет безопасные значения по умолчанию.
func DefaultOptions() Options {
	return Options{
		Encoding:    "auto",
		HasHeader:   true,
		MaxRowBytes: 1 << 20,
		BatchRows:   512,
	}
}

// Open создаёт парсер по формату: csv|jsonl|parquet.
// r — поток для csv/jsonl (обязателен ReadSeeker при ResumeOffset > 0);
// для parquet нужен ReaderAt (файл во временном каталоге, см. pipeline).
func Open(format string, r io.Reader, ra io.ReaderAt, size int64, opts Options) (Parser, error) {
	seekable, _ := r.(io.ReadSeeker)
	switch format {
	case "csv":
		if r == nil {
			return nil, fmt.Errorf("csv parser requires a stream")
		}
		if seekable == nil {
			return nil, fmt.Errorf("csv parser requires a seekable stream")
		}
		return NewCSV(seekable, opts)
	case "jsonl":
		if r == nil {
			return nil, fmt.Errorf("jsonl parser requires a stream")
		}
		if seekable == nil {
			return nil, fmt.Errorf("jsonl parser requires a seekable stream")
		}
		return NewJSONL(seekable, opts)
	case "parquet":
		if ra == nil {
			return nil, fmt.Errorf("parquet parser requires a random-access reader")
		}
		return NewParquet(ra, size, opts)
	default:
		return nil, fmt.Errorf("unsupported format %q", format)
	}
}

// DetectFormat определяет формат по расширению файла и первым байтам.
// Расширение не является доверенным: при неоднозначности побеждает содержимое.
func DetectFormat(filename string, head []byte) string {
	ext := lowerExt(filename)
	switch {
	case hasPrefix(head, "PAR1"):
		return "parquet"
	case ext == ".parquet":
		return "parquet"
	case ext == ".jsonl" || ext == ".ndjson" || ext == ".json":
		return "jsonl"
	case ext == ".csv" || ext == ".tsv" || ext == ".txt":
		return "csv"
	}
	// Эвристика по содержимому: JSON-объект на первой позиции → JSONL.
	trimmed := trimLeftSpace(head)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		return "jsonl"
	}
	return "csv"
}

func hasPrefix(b []byte, p string) bool {
	return len(b) >= len(p) && string(b[:len(p)]) == p
}

func trimLeftSpace(b []byte) []byte {
	for len(b) > 0 {
		switch b[0] {
		case ' ', '\t', '\r', '\n':
			b = b[1:]
		default:
			return b
		}
	}
	return b
}

func lowerExt(name string) string {
	lower := make([]byte, 0, len(name))
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		lower = append(lower, c)
	}
	ext := ""
	for i := len(lower) - 1; i >= 0; i-- {
		if lower[i] == '.' {
			ext = string(lower[i:])
			break
		}
		if lower[i] == '/' || lower[i] == '\\' {
			break
		}
	}
	// .csv.gz / .jsonl.gz — снимаем .gz, формат определяется по внутреннему.
	if len(ext) > 3 && ext[len(ext)-3:] == ".gz" {
		inner := ext[:len(ext)-3]
		if inner == ".csv" || inner == ".jsonl" || inner == ".ndjson" || inner == ".json" {
			return inner
		}
	}
	return ext
}

// IsGzip сообщает, что файл сжат gzip (по расширению или magic-байтам).
func IsGzip(filename string, head []byte) bool {
	if len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b {
		return true
	}
	ext := lowerExt(filename)
	return len(ext) >= 3 && ext[len(ext)-3:] == ".gz"
}
