package parser

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/transform"

	"ocenka/services/market/internal/normalize"
)

// CSV парсит разделённые файлы с настраиваемой кодировкой и разделителем.
//
// Кодировки: UTF-8 (с BOM и без), windows-1251. Автоопределение: BOM, затем
// валидность UTF-8 в первых килобайтах; иначе windows-1251. Разделитель
// определяется по первой строке (;, ,, tab, |), но может быть задан явно.
//
// Возобновление: при ResumeOffset > 0 заголовок читается с начала файла (для
// плана колонок), затем поток переставляется на offset — повторный разбор уже
// записанных chunk'ов не выполняется. Offset — смещение в декодированном
// потоке; для файлов с BOM оно отличается от файлового на 3 байта, поэтому
// resume для BOM-файлов не гарантируется (импорт в этом случае безопасно
// перезапускается с начала).
type CSV struct {
	cr      *csv.Reader
	guard   *lineGuard
	counter *countingReader
	plan    map[string]string
	headers []string
	line    int
	skip    int
	maxRaw  int
}

// NewCSV создаёт CSV-парсер.
func NewCSV(rs io.ReadSeeker, opts Options) (*CSV, error) {
	if opts.MaxRowBytes <= 0 {
		opts.MaxRowBytes = 1 << 20
	}
	head := bufio.NewReaderSize(rs, 64*1024)
	sample, _ := head.Peek(64 * 1024)

	enc := strings.ToLower(strings.TrimSpace(opts.Encoding))
	if enc == "" || enc == "auto" {
		enc = detectEncoding(sample)
	}
	delim := opts.Delimiter
	if delim == "" {
		delim = detectDelimiter(sample)
	}
	if len([]rune(delim)) != 1 {
		return nil, fmt.Errorf("csv delimiter must be a single character, got %q", delim)
	}

	c := &CSV{skip: opts.SkipRows, maxRaw: opts.MaxRowBytes}
	resume := opts.ResumeOffset
	if resume < 0 {
		resume = 0
	}
	if resume > 0 {
		headerBundle, err := newCSVBundle(head, enc, delim, opts.MaxRowBytes)
		if err != nil {
			return nil, err
		}
		for i := 0; i < opts.SkipRows; i++ {
			if _, err := headerBundle.cr.Read(); err != nil {
				return nil, fmt.Errorf("skip rows: %w", err)
			}
		}
		header, err := headerBundle.cr.Read()
		if err != nil {
			return nil, fmt.Errorf("read csv header: %w", err)
		}
		if err := c.buildPlan(header, opts.Columns); err != nil {
			return nil, err
		}
		if _, err := rs.Seek(resume, io.SeekStart); err != nil {
			return nil, fmt.Errorf("seek to resume offset %d: %w", resume, err)
		}
		bodyHead := bufio.NewReaderSize(rs, 64*1024)
		body, err := newCSVBundle(bodyHead, enc, delim, opts.MaxRowBytes)
		if err != nil {
			return nil, err
		}
		body.counter.base = resume
		c.cr = body.cr
		c.guard = body.guard
		c.counter = body.counter
		return c, nil
	}

	body, err := newCSVBundle(head, enc, delim, opts.MaxRowBytes)
	if err != nil {
		return nil, err
	}
	c.cr = body.cr
	c.guard = body.guard
	c.counter = body.counter
	if opts.HasHeader {
		if err := c.readHeader(opts.Columns); err != nil {
			return nil, err
		}
	}
	return c, nil
}

type csvReaderBundle struct {
	cr      *csv.Reader
	guard   *lineGuard
	counter *countingReader
}

// newCSVBundle собирает csv.Reader над уже забуференным потоком: BOM
// отбрасывается, кодировка декодируется, длина строки ограничивается.
func newCSVBundle(br *bufio.Reader, enc, delim string, maxRowBytes int) (*csvReaderBundle, error) {
	var decoded io.Reader = br
	switch enc {
	case "utf-8", "utf8":
		if b, _ := br.Peek(3); len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
			_, _ = br.Discard(3)
		}
	case "windows-1251", "cp1251", "win-1251":
		decoded = transform.NewReader(br, charmap.Windows1251.NewDecoder())
	default:
		return nil, fmt.Errorf("unsupported encoding %q", enc)
	}
	counter := &countingReader{r: decoded}
	guard := &lineGuard{r: counter, max: maxRowBytes}
	cr := csv.NewReader(guard)
	cr.Comma = []rune(delim)[0]
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = false
	cr.LazyQuotes = true
	cr.TrimLeadingSpace = true
	return &csvReaderBundle{cr: cr, guard: guard, counter: counter}, nil
}

func (c *CSV) readHeader(manual map[string]string) error {
	for i := 0; i < c.skip; i++ {
		if _, err := c.cr.Read(); err != nil {
			return fmt.Errorf("skip rows: %w", err)
		}
	}
	header, err := c.cr.Read()
	if err != nil {
		return fmt.Errorf("read csv header: %w", err)
	}
	return c.buildPlan(header, manual)
}

func (c *CSV) buildPlan(header []string, manual map[string]string) error {
	c.headers = header
	plan := map[string]string{}
	for canonical, sourceHeader := range manual {
		if !normalize.IsCanonicalField(canonical) {
			return fmt.Errorf("unknown canonical column %q in column configuration", canonical)
		}
		idx := -1
		for i, h := range header {
			if strings.EqualFold(strings.TrimSpace(h), strings.TrimSpace(sourceHeader)) {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("configured column %q not found in file header", sourceHeader)
		}
		plan[canonical] = strings.TrimSpace(header[idx])
	}
	for _, h := range header {
		canonical, ok := normalize.MatchField(h)
		if !ok {
			continue
		}
		if _, exists := plan[canonical]; exists {
			continue // первый матч побеждает
		}
		plan[canonical] = strings.TrimSpace(h)
	}
	if _, ok := plan[normalize.FieldExternalID]; !ok {
		return fmt.Errorf("csv header has no external id column (expected one of: id, external_id, номер объявления)")
	}
	if _, ok := plan[normalize.FieldObservedAt]; !ok {
		return fmt.Errorf("csv header has no observation date column (expected: observed_at, дата)")
	}
	c.plan = plan
	return nil
}

// Columns возвращает план колонок.
func (c *CSV) Columns() map[string]string { return c.plan }

// Next читает следующую запись.
func (c *CSV) Next() (Row, error) {
	rec, err := c.cr.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return Row{}, io.EOF
		}
		if errors.Is(err, ErrRowTooLong) {
			return Row{}, ErrRowTooLong
		}
		return Row{}, fmt.Errorf("csv parse: %w", err)
	}
	c.line++
	fields := make(map[string]string, len(c.headers))
	for i, h := range c.headers {
		if i >= len(rec) {
			break
		}
		fields[strings.TrimSpace(h)] = rec[i]
	}
	raw := strings.Join(rec, "\t")
	if len(raw) > c.maxRaw {
		raw = raw[:c.maxRaw]
	}
	return Row{
		Fields:     fields,
		ColumnPlan: c.plan,
		Line:       c.line,
		Offset:     c.counter.Offset(),
		Raw:        raw,
	}, nil
}

// Close освобождает ресурсы (исходный reader закрывает вызывающий).
func (c *CSV) Close() error { return nil }

type countingReader struct {
	r    io.Reader
	n    int64
	base int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// Offset возвращает абсолютное смещение с учётом базы (resume).
func (c *countingReader) Offset() int64 { return c.base + c.n }

// lineGuard следит за максимальной длиной строки.
type lineGuard struct {
	r   io.Reader
	max int
	cur int
}

func (g *lineGuard) Read(p []byte) (int, error) {
	n, err := g.r.Read(p)
	for i := 0; i < n; i++ {
		if p[i] == '\n' {
			g.cur = 0
			continue
		}
		g.cur++
		if g.cur > g.max {
			return i, ErrRowTooLong
		}
	}
	return n, err
}

func detectEncoding(head []byte) string {
	if len(head) >= 3 && head[0] == 0xEF && head[1] == 0xBB && head[2] == 0xBF {
		return "utf-8"
	}
	sample := head
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if validUTF8(sample) {
		return "utf-8"
	}
	return "windows-1251"
}

func validUTF8(b []byte) bool {
	if utf8.Valid(b) {
		return true
	}
	for i := 1; i <= 3 && i < len(b); i++ {
		if utf8.Valid(b[:len(b)-i]) {
			return true
		}
	}
	return false
}

func detectDelimiter(head []byte) string {
	line := head
	if idx := bytes.IndexByte(head, '\n'); idx >= 0 {
		line = head[:idx]
	}
	if len(line) == 0 {
		return ","
	}
	best := ","
	bestCount := 0
	for _, cand := range []string{";", ",", "\t", "|"} {
		n := bytes.Count(line, []byte(cand))
		if n > bestCount {
			best, bestCount = cand, n
		}
	}
	return best
}
