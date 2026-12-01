// Command gen — генератор масштабируемых синтетических рыночных данных.
//
// Свойства:
//   - фиксированный SEED → воспроизводимый результат;
//   - потоковая запись: память не зависит от SCALE (буферизуется один файл);
//   - SCALE до 1 млрд наблюдений; большие прогоны требуют явного --allow-large;
//   - региональный перекос, разные типы/даты, дубли, повторные партии,
//     ошибочные строки, пропуски, обновления цен, разные scope-файлы.
//
// Данные СИНТЕТИЧЕСКИЕ и не эквивалентны production: справочник территорий —
// синтетический (SYN-*), идентификаторы начинаются с GEN-.
//
// Примеры:
//
//	go run ./services/market/cmd/gen -scale 100000 -seed 42 -concurrency 4 \
//	    -format csv -out .cache/market-gen/100k -batches 10
//	go run ./services/market/cmd/gen -scale 1000000000 -seed 7 -allow-large \
//	    -format parquet -out /data/market-gen/1b -batches 1000
package main

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/parquet-go/parquet-go"
	"golang.org/x/sync/errgroup"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
)

// citySeed — синтетический город с центром и разбросом координат.
type citySeed struct {
	RegionCode string
	Region     string
	City       string
	Lat, Lon   float64
	Weight     int
}

var cities = []citySeed{
	{"SYN-01", "Синтетический регион 1", "Синтетический город 1", 55.75, 37.62, 30},
	{"SYN-01", "Синтетический регион 1", "Синтетический город 2", 55.95, 37.40, 12},
	{"SYN-02", "Синтетический регион 2", "Синтетический город 3", 59.94, 30.31, 20},
	{"SYN-02", "Синтетический регион 2", "Синтетический город 4", 60.05, 30.20, 8},
	{"SYN-03", "Синтетический регион 3", "Синтетический город 5", 56.84, 60.65, 10},
	{"SYN-04", "Синтетический регион 4", "Синтетический город 6", 55.03, 82.92, 9},
	{"SYN-04", "Синтетический регион 4", "Синтетический город 7", 54.90, 83.10, 4},
	{"SYN-05", "Синтетический регион 5", "Синтетический город 8", 48.48, 135.07, 4},
	{"SYN-05", "Синтетический регион 5", "Синтетический город 9", 48.30, 135.30, 2},
	{"SYN-05", "Синтетический регион 5", "Синтетический город 10", 48.70, 134.80, 1},
}

var propertyTypes = []struct {
	Name   string
	Weight int
	AreaLo float64
	AreaHi float64
	PpmLo  float64 // цена за м²
	PpmHi  float64
}{
	{"apartment", 55, 25, 140, 120000, 420000},
	{"house", 20, 60, 400, 40000, 180000},
	{"land", 8, 400, 3000, 1500, 25000},
	{"commercial", 8, 30, 800, 60000, 250000},
	{"garage", 4, 12, 40, 25000, 90000},
	{"room", 3, 8, 30, 90000, 300000},
	{"parking", 2, 10, 25, 30000, 120000},
}

// params — параметры прогона.
type params struct {
	scale         int64
	seed          int64
	concurrency   int
	format        string
	out           string
	batches       int
	rowsPerFile   int64
	errorRate     float64
	dupRate       float64
	obsPerListing float64
	encoding      string
	delimiter     string
	scopeLabel    string
	repeat        int
	allowLarge    bool
}

func main() {
	var p params
	flag.Int64Var(&p.scale, "scale", 100_000, "число наблюдений: 100000, 1000000, 10000000, 160000000, 1000000000")
	flag.Int64Var(&p.seed, "seed", 42, "фиксированный seed генератора")
	flag.IntVar(&p.concurrency, "concurrency", 4, "число параллельных писателей файлов")
	flag.StringVar(&p.format, "format", "csv", "csv | jsonl | parquet")
	flag.StringVar(&p.out, "out", ".cache/market-gen", "каталог для файлов")
	flag.IntVar(&p.batches, "batches", 0, "число партий (0 = по размеру файла)")
	flag.Int64Var(&p.rowsPerFile, "rows-per-file", 100_000, "строк в файле (если batches=0)")
	flag.Float64Var(&p.errorRate, "error-rate", 0.02, "доля ошибочных строк")
	flag.Float64Var(&p.dupRate, "dup-rate", 0.05, "доля дублей (точных повторов)")
	flag.Float64Var(&p.obsPerListing, "obs-per-listing", 1.6, "наблюдений на объявление (обновления цен)")
	flag.StringVar(&p.encoding, "encoding", "windows-1251", "кодировка CSV: utf-8 | windows-1251")
	flag.StringVar(&p.delimiter, "delimiter", ";", "разделитель CSV")
	flag.StringVar(&p.scopeLabel, "scope-label", "system", "метка scope в имени каталога (не влияет на импорт)")
	flag.IntVar(&p.repeat, "repeat-batches", 1, "сколько первых файлов повторить (проверка идемпотентности)")
	flag.BoolVar(&p.allowLarge, "allow-large", false, "разрешить scale > 10 млн (только на выделенной среде)")
	flag.Parse()

	if err := run(p); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run(p params) error {
	if p.scale <= 0 {
		return errors.New("scale must be positive")
	}
	if p.scale > 100_000_000_000 {
		return errors.New("scale is unreasonably large (max 100e9)")
	}
	if p.scale > 10_000_000 && !p.allowLarge {
		return fmt.Errorf("scale %d exceeds 10M: pass -allow-large on a dedicated environment", p.scale)
	}
	switch p.format {
	case "csv", "jsonl", "parquet":
	default:
		return fmt.Errorf("unsupported format %q", p.format)
	}
	if p.concurrency < 1 {
		p.concurrency = 1
	}
	dir := filepath.Join(p.out, fmt.Sprintf("scale-%d-seed-%d", p.scale, p.seed))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	files := p.batches
	if files <= 0 {
		if p.rowsPerFile <= 0 {
			p.rowsPerFile = 100_000
		}
		files = int((p.scale + p.rowsPerFile - 1) / p.rowsPerFile)
	}
	if files < 1 {
		files = 1
	}
	rowsPerFile := p.scale / int64(files)
	remainder := p.scale % int64(files)

	start := time.Now()
	var written atomic.Int64
	g := new(errgroup.Group)
	g.SetLimit(p.concurrency)
	for i := 0; i < files; i++ {
		idx := i
		rows := rowsPerFile
		if int64(idx) < remainder {
			rows++
		}
		g.Go(func() error {
			name := fmt.Sprintf("batch-%04d.%s", idx, p.format)
			path := filepath.Join(dir, name)
			startIndex := int64(idx) * rowsPerFile
			if int64(idx) >= remainder {
				startIndex += remainder
			}
			if err := writeFile(path, startIndex, rows, int64(idx), p); err != nil {
				return err
			}
			n := written.Add(rows)
			if n%1_000_000 < rows {
				rate := float64(n) / time.Since(start).Seconds()
				fmt.Fprintf(os.Stderr, "generated %d/%d rows (%.0f rows/s)\n", n, p.scale, rate)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}

	// Повторные партии: побайтово те же файлы (проверка идемпотентности импорта).
	for r := 0; r < p.repeat; r++ {
		for i := 0; i < files; i++ {
			src := filepath.Join(dir, fmt.Sprintf("batch-%04d.%s", i, p.format))
			dst := filepath.Join(dir, fmt.Sprintf("batch-%04d-repeat%d.%s", i, r+1, p.format))
			if err := copyFile(src, dst); err != nil {
				return err
			}
		}
	}

	meta := map[string]any{
		"scale":             p.scale,
		"seed":              p.seed,
		"format":            p.format,
		"files":             files,
		"rows_per_file":     rowsPerFile,
		"observations":      p.scale,
		"listings_estimate": int64(float64(p.scale) / p.obsPerListing),
		"error_rate":        p.errorRate,
		"duplicate_rate":    p.dupRate,
		"encoding":          p.encoding,
		"delimiter":         p.delimiter,
		"scope_label":       p.scopeLabel,
		"repeat_batches":    p.repeat,
		"generated_at":      time.Now().UTC().Format(time.RFC3339Nano),
		"duration_seconds":  time.Since(start).Seconds(),
		"synthetic":         true,
		"note":              "synthetic data, not equivalent to production; geo reference is synthetic SYN-*",
	}
	raw, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "generation.json"), raw, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "done: %d rows in %d files → %s (%.1fs)\n",
		p.scale, files, dir, time.Since(start).Seconds())
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// genRow — сгенерированная строка до форматирования.
type genRow struct {
	ExternalID   string
	SourceURL    string
	ObservedAt   time.Time
	Price        *float64
	Currency     string
	PriceKind    string
	DealType     string
	PropertyType string
	AreaM2       *float64
	RegionCode   string
	Region       string
	City         string
	District     string
	Address      string
	Lat          *float64
	Lon          *float64
	Rooms        *int
	Floor        *int
	FloorsTotal  *int
	YearBuilt    *int
	WallMaterial string
	Condition    string
	Status       string
	Description  string
	ErrKind      string // пусто = валидная строка
}

// makeRow детерминированно строит строку по глобальному индексу.
func makeRow(globalIndex int64, p params) genRow {
	rnd := rand.New(rand.NewSource(p.seed*1_000_003 + globalIndex*7919))
	listings := int64(float64(p.scale) / p.obsPerListing)
	if listings < 1 {
		listings = 1
	}
	listingIdx := (globalIndex * 7919) % listings
	version := (globalIndex / listings) % 5 // 0..4 обновления цены

	city := pickCity(rnd)
	pt := pickPropertyType(rnd)

	base := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	// Смещение к свежим датам: половина наблюдений — последние 12 месяцев.
	var dayOffset int
	if rnd.Float64() < 0.5 {
		dayOffset = 730 + rnd.Intn(400) // 2024-12 .. 2026-01
	} else {
		dayOffset = rnd.Intn(730)
	}
	observed := base.AddDate(0, 0, dayOffset).Add(time.Duration(rnd.Intn(24)) * time.Hour)

	area := pt.AreaLo + rnd.Float64()*(pt.AreaHi-pt.AreaLo)
	ppm := pt.PpmLo + rnd.Float64()*(pt.PpmHi-pt.PpmLo)
	// Региональный перекос цен.
	switch city.RegionCode {
	case "SYN-02":
		ppm *= 1.25
	case "SYN-04":
		ppm *= 0.8
	case "SYN-05":
		ppm *= 0.9
	}
	price := area * ppm * (1 + 0.01*float64(version))
	price = float64(int64(price/1000) * 1000)

	row := genRow{
		ExternalID:   fmt.Sprintf("GEN-%08d", listingIdx),
		SourceURL:    fmt.Sprintf("https://synthetic.local/listing/%d", listingIdx),
		ObservedAt:   observed,
		Price:        &price,
		Currency:     "RUB",
		PriceKind:    "offer",
		DealType:     "sale",
		PropertyType: pt.Name,
		AreaM2:       &area,
		RegionCode:   city.RegionCode,
		Region:       city.Region,
		City:         city.City,
		District:     fmt.Sprintf("Район %d", rnd.Intn(8)+1),
		Address:      fmt.Sprintf("ул. Синтетическая, д. %d", rnd.Intn(200)+1),
		WallMaterial: pick(rnd, []string{"panel", "brick", "monolith", "wood"}),
		Condition:    pick(rnd, []string{"good", "normal", "needs_repair"}),
		Status:       "active",
		Description:  "синтетическое объявление для нагрузочных испытаний",
	}
	if pt.Name == "land" {
		row.Rooms, row.Floor, row.FloorsTotal, row.YearBuilt = nil, nil, nil, nil
	} else {
		rooms := 1 + rnd.Intn(4)
		floors := 5 + rnd.Intn(20)
		floor := 1 + rnd.Intn(floors)
		year := 1950 + rnd.Intn(75)
		row.Rooms, row.Floor, row.FloorsTotal, row.YearBuilt = &rooms, &floor, &floors, &year
	}
	// 8% без координат, 5% без площади — «пропуски», а не нули.
	if rnd.Float64() >= 0.08 {
		dLat := (rnd.Float64() - 0.5) * 0.12
		dLon := (rnd.Float64() - 0.5) * 0.16
		lat, lon := city.Lat+dLat, city.Lon+dLon
		row.Lat, row.Lon = &lat, &lon
	}
	if rnd.Float64() < 0.05 {
		row.AreaM2 = nil
	}
	// 2% снятых объявлений (последняя версия).
	if version == 4 && rnd.Float64() < 0.15 {
		row.Status = "removed"
	}

	// Ошибочные строки: попадут в quarantine.
	if rnd.Float64() < p.errorRate {
		switch rnd.Intn(6) {
		case 0:
			bad := 0.0
			row.Price = &bad
			row.ErrKind = "price_zero"
		case 1:
			row.ObservedAt = time.Time{}
			row.ErrKind = "observed_at_missing"
		case 2:
			row.ExternalID = ""
			row.ErrKind = "missing_external_id"
		case 3:
			bad := 999.0
			row.Lat = &bad
			row.ErrKind = "coordinate_invalid"
		case 4:
			row.Currency = "XYZ"
			row.ErrKind = "currency_unknown"
		default:
			neg := -100.0
			row.AreaM2 = &neg
			row.ErrKind = "area_not_positive"
		}
	}
	return row
}

func pickCity(rnd *rand.Rand) citySeed {
	total := 0
	for _, c := range cities {
		total += c.Weight
	}
	n := rnd.Intn(total)
	for _, c := range cities {
		if n < c.Weight {
			return c
		}
		n -= c.Weight
	}
	return cities[0]
}

func pickPropertyType(rnd *rand.Rand) struct {
	Name   string
	Weight int
	AreaLo float64
	AreaHi float64
	PpmLo  float64
	PpmHi  float64
} {
	total := 0
	for _, t := range propertyTypes {
		total += t.Weight
	}
	n := rnd.Intn(total)
	for _, t := range propertyTypes {
		if n < t.Weight {
			return t
		}
		n -= t.Weight
	}
	return propertyTypes[0]
}

func pick(rnd *rand.Rand, values []string) string {
	return values[rnd.Intn(len(values))]
}

// CSV-заголовки на русском: так проверяется реальный формат существующего
// приложения и сопоставление колонок по синонимам.
var csvHeaders = []string{
	"ID объявления", "Ссылка", "Дата наблюдения", "Цена", "Валюта", "Тип цены",
	"Тип сделки", "Тип объекта", "Площадь", "Регион", "Код региона", "Город",
	"Район", "Адрес", "Широта", "Долгота", "Комнаты", "Этаж", "Этажность",
	"Год постройки", "Материал стен", "Состояние", "Статус", "Описание",
}

func fmtFloat(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', 2, 64)
}

func fmtInt(v *int) string {
	if v == nil {
		return ""
	}
	return strconv.Itoa(*v)
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04:05")
}

func csvRecord(r genRow) []string {
	return []string{
		r.ExternalID, r.SourceURL, fmtTime(r.ObservedAt), fmtFloat(r.Price), r.Currency,
		r.PriceKind, r.DealType, r.PropertyType, fmtFloat(r.AreaM2), r.Region, r.RegionCode,
		r.City, r.District, r.Address, fmtFloat(r.Lat), fmtFloat(r.Lon), fmtInt(r.Rooms),
		fmtInt(r.Floor), fmtInt(r.FloorsTotal), fmtInt(r.YearBuilt), r.WallMaterial,
		r.Condition, r.Status, r.Description,
	}
}

// writeFile пишет один файл партии с собственным seed (воспроизводимо).
func writeFile(path string, startIndex, rows int64, fileIndex int64, p params) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	bw := bufio.NewWriterSize(f, 1<<20)
	defer bw.Flush()

	var enc io.WriteCloser
	out := io.Writer(bw)
	if p.format == "csv" && strings.EqualFold(p.encoding, "windows-1251") {
		enc = newWindows1251Writer(bw)
		out = enc
	}
	defer func() {
		if enc != nil {
			_ = enc.Close()
		}
	}()

	switch p.format {
	case "csv":
		w := csv.NewWriter(out)
		w.Comma = []rune(p.delimiter)[0]
		if err := w.Write(csvHeaders); err != nil {
			return err
		}
		for i := int64(0); i < rows; i++ {
			row := makeRow(startIndex+i, p)
			if err := w.Write(csvRecord(row)); err != nil {
				return err
			}
			// Дубли: точный повтор предыдущей строки (тот же observation_id).
			if p.dupRate > 0 && i > 0 && rand.New(rand.NewSource(p.seed+startIndex+i)).Float64() < p.dupRate {
				prev := makeRow(startIndex+i-1, p)
				if err := w.Write(csvRecord(prev)); err != nil {
					return err
				}
			}
		}
		w.Flush()
		return w.Error()
	case "jsonl":
		for i := int64(0); i < rows; i++ {
			row := makeRow(startIndex+i, p)
			if err := writeJSONL(out, row); err != nil {
				return err
			}
			if p.dupRate > 0 && i > 0 && rand.New(rand.NewSource(p.seed+startIndex+i)).Float64() < p.dupRate {
				prev := makeRow(startIndex+i-1, p)
				if err := writeJSONL(out, prev); err != nil {
					return err
				}
			}
		}
		return nil
	case "parquet":
		return writeParquet(out, startIndex, rows, p)
	}
	return fmt.Errorf("unsupported format %q", p.format)
}

func writeJSONL(w io.Writer, r genRow) error {
	obj := map[string]any{
		"external_id":    r.ExternalID,
		"source_url":     r.SourceURL,
		"observed_at":    fmtTime(r.ObservedAt),
		"currency":       r.Currency,
		"price_kind":     r.PriceKind,
		"deal_type":      r.DealType,
		"property_type":  r.PropertyType,
		"region":         r.Region,
		"region_code":    r.RegionCode,
		"city":           r.City,
		"district":       r.District,
		"address":        r.Address,
		"wall_material":  r.WallMaterial,
		"condition":      r.Condition,
		"listing_status": r.Status,
		"description":    r.Description,
	}
	if r.Price != nil {
		obj["price"] = *r.Price
	}
	if r.AreaM2 != nil {
		obj["area_m2"] = *r.AreaM2
	}
	if r.Lat != nil {
		obj["lat"] = *r.Lat
	}
	if r.Lon != nil {
		obj["lon"] = *r.Lon
	}
	if r.Rooms != nil {
		obj["rooms"] = *r.Rooms
	}
	if r.Floor != nil {
		obj["floor"] = *r.Floor
	}
	if r.FloorsTotal != nil {
		obj["floors_total"] = *r.FloorsTotal
	}
	if r.YearBuilt != nil {
		obj["year_built"] = *r.YearBuilt
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	if _, err := w.Write(append(b, '\n')); err != nil {
		return err
	}
	return nil
}

// windows1251Writer — потоковый энкодер windows-1251.
type windows1251Writer struct {
	target  io.Writer
	encoder *encoding.Encoder
}

func newWindows1251Writer(w io.Writer) *windows1251Writer {
	return &windows1251Writer{target: w, encoder: charmap.Windows1251.NewEncoder()}
}

func (w *windows1251Writer) Write(p []byte) (int, error) {
	encoded, err := w.encoder.Bytes(p)
	if err == nil {
		if _, werr := w.target.Write(encoded); werr != nil {
			return 0, werr
		}
		return len(p), nil
	}
	// Символ вне windows-1251 (например «—»): заменяем на «?», а не теряем строку.
	var out []byte
	for _, r := range string(p) {
		b, rerr := w.encoder.Bytes([]byte(string(r)))
		if rerr != nil {
			out = append(out, '?')
			continue
		}
		out = append(out, b...)
	}
	if _, werr := w.target.Write(out); werr != nil {
		return 0, werr
	}
	return len(p), nil
}

func (w *windows1251Writer) Close() error { return nil }

// parquetInputRow — схема входного Parquet-файла (канонические поля).
type parquetInputRow struct {
	ExternalID   string   `parquet:"external_id"`
	SourceURL    string   `parquet:"source_url"`
	ObservedAtMS int64    `parquet:"observed_at"`
	Price        *float64 `parquet:"price"`
	Currency     string   `parquet:"currency"`
	PriceKind    string   `parquet:"price_kind"`
	DealType     string   `parquet:"deal_type"`
	PropertyType string   `parquet:"property_type"`
	AreaM2       *float64 `parquet:"area_m2"`
	Region       string   `parquet:"region"`
	RegionCode   string   `parquet:"region_code"`
	City         string   `parquet:"city"`
	District     string   `parquet:"district"`
	Address      string   `parquet:"address"`
	Lat          *float64 `parquet:"lat"`
	Lon          *float64 `parquet:"lon"`
	Rooms        *int32   `parquet:"rooms"`
	Floor        *int32   `parquet:"floor"`
	FloorsTotal  *int32   `parquet:"floors_total"`
	YearBuilt    *int32   `parquet:"year_built"`
	WallMaterial string   `parquet:"wall_material"`
	Condition    string   `parquet:"condition"`
	Status       string   `parquet:"listing_status"`
	Description  string   `parquet:"description"`
}

func writeParquet(w io.Writer, startIndex, rows int64, p params) error {
	pw := newParquetWriter(w)
	defer pw.Close()
	toI32 := func(v *int) *int32 {
		if v == nil {
			return nil
		}
		x := int32(*v)
		return &x
	}
	emit := func(r genRow) error {
		row := parquetInputRow{
			ExternalID: r.ExternalID, SourceURL: r.SourceURL,
			Currency: r.Currency, PriceKind: r.PriceKind, DealType: r.DealType,
			PropertyType: r.PropertyType, Region: r.Region, RegionCode: r.RegionCode,
			City: r.City, District: r.District, Address: r.Address,
			WallMaterial: r.WallMaterial, Condition: r.Condition, Status: r.Status,
			Description: r.Description, Price: r.Price, AreaM2: r.AreaM2,
			Lat: r.Lat, Lon: r.Lon, Rooms: toI32(r.Rooms), Floor: toI32(r.Floor),
			FloorsTotal: toI32(r.FloorsTotal), YearBuilt: toI32(r.YearBuilt),
		}
		if !r.ObservedAt.IsZero() {
			row.ObservedAtMS = r.ObservedAt.UTC().UnixMilli()
		}
		return pw.Write(row)
	}
	for i := int64(0); i < rows; i++ {
		row := makeRow(startIndex+i, p)
		if err := emit(row); err != nil {
			return err
		}
		if p.dupRate > 0 && i > 0 && rand.New(rand.NewSource(p.seed+startIndex+i)).Float64() < p.dupRate {
			if err := emit(makeRow(startIndex+i-1, p)); err != nil {
				return err
			}
		}
	}
	return pw.Flush()
}

// parquetWriter буферизует строки и пишет row group'ами (память ограничена).
type parquetWriter struct {
	w   *parquet.GenericWriter[parquetInputRow]
	buf []parquetInputRow
}

func newParquetWriter(out io.Writer) *parquetWriter {
	return &parquetWriter{
		w:   parquet.NewGenericWriter[parquetInputRow](out, parquet.Compression(&parquet.Zstd)),
		buf: make([]parquetInputRow, 0, 4096),
	}
}

func (p *parquetWriter) Write(r parquetInputRow) error {
	p.buf = append(p.buf, r)
	if len(p.buf) >= cap(p.buf) {
		return p.Flush()
	}
	return nil
}

func (p *parquetWriter) Flush() error {
	if len(p.buf) == 0 {
		return nil
	}
	if _, err := p.w.Write(p.buf); err != nil {
		return err
	}
	p.buf = p.buf[:0]
	return nil
}

func (p *parquetWriter) Close() error {
	if err := p.Flush(); err != nil {
		return err
	}
	return p.w.Close()
}
