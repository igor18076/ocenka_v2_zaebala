package parser

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

const fixturesDir = "../../../../tests/fixtures/market"

func TestCSVWindows1251WithRussianHeaders(t *testing.T) {
	path := filepath.Join(fixturesDir, "market_ru_cp1251.csv")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	// Fixture действительно в windows-1251: UTF-8 декодирование не должно молча
	// «съесть» кириллицу (проверяем, что байты не валидный UTF-8).
	if bytes.Contains(raw, []byte("ID объявления")) {
		t.Fatal("fixture is not windows-1251 encoded")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer f.Close()
	p, err := Open("csv", f, nil, 0, DefaultOptions())
	if err != nil {
		t.Fatalf("open parser: %v", err)
	}
	plan := p.Columns()
	if plan["external_id"] == "" || plan["observed_at"] == "" || plan["price"] == "" {
		t.Fatalf("column plan is incomplete: %v", plan)
	}
	count := 0
	seenCoords := false
	for {
		row, err := p.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("row %d: %v", count, err)
		}
		count++
		if row.Line <= 0 || row.Offset <= 0 {
			t.Fatalf("row metadata is missing: %+v", row)
		}
		if row.Fields[plan["external_id"]] != "" {
			seenCoords = true
		}
		if count > 200 {
			t.Fatal("unexpectedly many rows")
		}
	}
	if count < 60 {
		t.Fatalf("parsed %d rows, expected >= 60", count)
	}
	if !seenCoords {
		t.Fatal("no external ids parsed")
	}
}

func TestCSVResumeOffset(t *testing.T) {
	path := filepath.Join(fixturesDir, "market_ru_cp1251.csv")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := NewCSV(f, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	// Прочитаем 10 строк и запомним смещение.
	var offset int64
	for i := 0; i < 10; i++ {
		row, err := p.Next()
		if err != nil {
			t.Fatalf("row %d: %v", i, err)
		}
		offset = row.Offset
	}
	_ = p.Close()

	f2, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	opts := DefaultOptions()
	opts.ResumeOffset = offset
	p2, err := NewCSV(f2, opts)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	row, err := p2.Next()
	if err != nil {
		t.Fatalf("resume next: %v", err)
	}
	if row.Line != 1 {
		t.Fatalf("resume must start a new numbering, got line %d", row.Line)
	}
	if len(row.Fields) == 0 {
		t.Fatal("resume row has no fields")
	}
}

func TestJSONLFixture(t *testing.T) {
	path := filepath.Join(fixturesDir, "market_utf8.jsonl")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := Open("jsonl", f, nil, 0, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	withCoords := 0
	for {
		row, err := p.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("row %d: %v", count, err)
		}
		count++
		if row.Fields["external_id"] == "" {
			t.Fatalf("row %d has no external_id: %v", row.Line, row.Fields)
		}
		if row.Fields["lat"] != "" {
			withCoords++
		}
	}
	if count < 50 {
		t.Fatalf("parsed %d jsonl rows, expected >= 50", count)
	}
	if withCoords == 0 {
		t.Fatal("expected some rows with coordinates")
	}
}

func TestParquetFixture(t *testing.T) {
	path := filepath.Join(fixturesDir, "market_input.parquet")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Open("parquet", nil, f, st.Size(), DefaultOptions())
	if err != nil {
		t.Fatalf("open parquet: %v", err)
	}
	defer p.Close()
	count := 0
	withPrice := 0
	for {
		row, err := p.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("row %d: %v", count, err)
		}
		count++
		if row.Fields["external_id"] == "" {
			t.Fatalf("parquet row %d has no external_id: %v", row.Line, row.Fields)
		}
		if row.Fields["price"] != "" {
			withPrice++
		}
	}
	if count < 40 {
		t.Fatalf("parsed %d parquet rows, expected >= 40", count)
	}
	if withPrice == 0 {
		t.Fatal("expected rows with price")
	}
}

func TestDetectFormatAndGzip(t *testing.T) {
	cases := []struct {
		name string
		head []byte
		want string
	}{
		{"a.csv", []byte("ID;Цена\n"), "csv"},
		{"a.jsonl", []byte(`{"a":1}`), "jsonl"},
		{"a.parquet", []byte("PAR1...."), "parquet"},
		{"noext", []byte(`{"a":1}`), "jsonl"},
		{"noext", []byte("a;b;c\n"), "csv"},
	}
	for _, c := range cases {
		if got := DetectFormat(c.name, c.head); got != c.want {
			t.Errorf("DetectFormat(%q, %q) = %q, want %q", c.name, c.head, got, c.want)
		}
	}
	if !IsGzip("file.csv.gz", []byte("PK")) {
		t.Error("gz extension must be detected")
	}
	if !IsGzip("file.bin", []byte{0x1f, 0x8b, 0x08}) {
		t.Error("gzip magic must be detected")
	}
}

func TestLineGuard(t *testing.T) {
	long := bytes.Repeat([]byte("a"), 100)
	long = append(long, '\n')
	g := &lineGuard{r: bytes.NewReader(long), max: 10}
	buf := make([]byte, 100)
	if _, err := g.Read(buf); err == nil {
		t.Fatal("expected ErrRowTooLong")
	}
}
