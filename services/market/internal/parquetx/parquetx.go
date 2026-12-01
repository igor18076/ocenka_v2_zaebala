// Package parquetx — запись и чтение нормализованных наблюдений в Parquet.
//
// Схема типизированная и стабильная (версия — FeatureSchemaVersion):
//   - деньги хранятся в минорных единицах (int64, 1 единица = 0.01 валюты) +
//     ISO-код валюты. Это исключает потерю точности и неоднозначность float;
//   - площади — в санти-квадратных метрах (int64, 1 единица = 0.01 м²);
//   - время — unix-миллисекунды UTC;
//   - отсутствующие значения помечены явным Has*-флагом, а не нулём.
//
// Тот же файл читается обратно для replay в ClickHouse (см. internal/ingest).
package parquetx

import (
	"fmt"
	"io"
	"time"

	"github.com/parquet-go/parquet-go"
	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/domain"
)

// FeatureSchemaVersion — версия схемы экспорта/архива.
const FeatureSchemaVersion = 1

// Row — строка Parquet-файла нормализованных наблюдений.
type Row struct {
	ObservationID    string  `parquet:"observation_id"`
	ListingID        string  `parquet:"listing_id"`
	ScopeKey         string  `parquet:"scope_key"`
	Domain           string  `parquet:"domain"`
	SourceCode       string  `parquet:"source_code"`
	ExternalID       string  `parquet:"external_id"`
	SourceURL        string  `parquet:"source_url"`
	ObservedAtMillis int64   `parquet:"observed_at_millis"`
	IngestedAtMillis int64   `parquet:"ingested_at_millis"`
	SchemaVersion    int32   `parquet:"schema_version"`
	NormalizationVer int32   `parquet:"normalization_version"`
	PayloadSHA256    string  `parquet:"payload_sha256"`
	RegionID         uint32  `parquet:"region_id"`
	RegionCode       string  `parquet:"region_code"`
	CityID           uint32  `parquet:"city_id"`
	City             string  `parquet:"city"`
	District         string  `parquet:"district"`
	Address          string  `parquet:"address"`
	PropertyType     string  `parquet:"property_type"`
	DealType         string  `parquet:"deal_type"`
	PriceKind        string  `parquet:"price_kind"`
	Currency         string  `parquet:"currency"`
	PriceMinor       int64   `parquet:"price_minor"`
	HasPrice         bool    `parquet:"has_price"`
	PricePerM2Minor  int64   `parquet:"price_per_m2_minor"`
	HasPricePerM2    bool    `parquet:"has_price_per_m2"`
	AreaCenti        int64   `parquet:"area_m2_centi"`
	HasArea          bool    `parquet:"has_area"`
	Lat              float64 `parquet:"lat"`
	Lon              float64 `parquet:"lon"`
	HasGeo           bool    `parquet:"has_geo"`
	H3Cell           uint64  `parquet:"h3_cell"`
	Rooms            int32   `parquet:"rooms"`
	Floor            int32   `parquet:"floor"`
	FloorsTotal      int32   `parquet:"floors_total"`
	YearBuilt        int32   `parquet:"year_built"`
	QualityScore     int32   `parquet:"quality_score"`
	IsActive         bool    `parquet:"is_active"`
	FeatureSchemaVer int32   `parquet:"feature_schema_version"`
}

// ToRow конвертирует наблюдение в строку Parquet.
func ToRow(o domain.Observation, featureSchemaVersion int32) Row {
	r := Row{
		ObservationID:    o.ObservationID,
		ListingID:        o.ListingID,
		ScopeKey:         o.ScopeKey,
		Domain:           o.Domain,
		SourceCode:       o.SourceCode,
		ExternalID:       o.ExternalID,
		SourceURL:        o.SourceURL,
		ObservedAtMillis: o.ObservedAt.UTC().UnixMilli(),
		IngestedAtMillis: o.IngestedAt.UTC().UnixMilli(),
		SchemaVersion:    int32(o.SchemaVersion),
		NormalizationVer: int32(o.NormalizationVersion),
		PayloadSHA256:    o.PayloadSHA256,
		RegionID:         o.RegionID,
		RegionCode:       o.RegionCode,
		CityID:           o.CityID,
		City:             o.City,
		District:         o.District,
		Address:          o.Address,
		PropertyType:     o.PropertyType,
		DealType:         o.DealType,
		PriceKind:        o.PriceKind,
		Currency:         o.Currency,
		H3Cell:           o.H3Cell,
		QualityScore:     int32(o.QualityScore),
		IsActive:         o.IsActive,
		FeatureSchemaVer: featureSchemaVersion,
	}
	if o.Price != nil {
		r.PriceMinor = o.Price.Mul(decimal.NewFromInt(100)).Round(0).IntPart()
		r.HasPrice = true
	}
	if o.PricePerM2 != nil {
		r.PricePerM2Minor = o.PricePerM2.Mul(decimal.NewFromInt(100)).Round(0).IntPart()
		r.HasPricePerM2 = true
	}
	if o.AreaM2 != nil {
		r.AreaCenti = o.AreaM2.Mul(decimal.NewFromInt(100)).Round(0).IntPart()
		r.HasArea = true
	}
	if o.Lat != nil && o.Lon != nil {
		r.Lat, r.Lon, r.HasGeo = *o.Lat, *o.Lon, true
	}
	if o.Rooms != nil {
		r.Rooms = int32(*o.Rooms)
	} else {
		r.Rooms = -1
	}
	if o.Floor != nil {
		r.Floor = int32(*o.Floor)
	} else {
		r.Floor = -1
	}
	if o.FloorsTotal != nil {
		r.FloorsTotal = int32(*o.FloorsTotal)
	} else {
		r.FloorsTotal = -1
	}
	if o.YearBuilt != nil {
		r.YearBuilt = int32(*o.YearBuilt)
	} else {
		r.YearBuilt = -1
	}
	return r
}

// FromRow восстанавливает наблюдение из строки Parquet (replay).
func FromRow(r Row) domain.Observation {
	o := domain.Observation{
		ObservationID:        r.ObservationID,
		ListingID:            r.ListingID,
		ScopeKey:             r.ScopeKey,
		ScopeKind:            scopeKindOf(r.ScopeKey),
		TenantID:             domain.SystemTenantID,
		Domain:               r.Domain,
		SourceCode:           r.SourceCode,
		ExternalID:           r.ExternalID,
		SourceURL:            r.SourceURL,
		ObservedAt:           time.UnixMilli(r.ObservedAtMillis).UTC(),
		IngestedAt:           time.UnixMilli(r.IngestedAtMillis).UTC(),
		SchemaVersion:        int(r.SchemaVersion),
		NormalizationVersion: int(r.NormalizationVer),
		PayloadSHA256:        r.PayloadSHA256,
		RegionID:             r.RegionID,
		RegionCode:           r.RegionCode,
		CityID:               r.CityID,
		City:                 r.City,
		District:             r.District,
		Address:              r.Address,
		PropertyType:         r.PropertyType,
		DealType:             r.DealType,
		PriceKind:            r.PriceKind,
		Currency:             r.Currency,
		H3Cell:               r.H3Cell,
		QualityScore:         int(r.QualityScore),
		IsActive:             r.IsActive,
	}
	if scope, err := domain.ParseScopeKey(r.ScopeKey); err == nil {
		o.ScopeKind = scope.Kind
		o.TenantID = scope.TenantID
	}
	if r.HasPrice {
		d := decimal.New(r.PriceMinor, -2)
		o.Price = &d
	}
	if r.HasPricePerM2 {
		d := decimal.New(r.PricePerM2Minor, -2)
		o.PricePerM2 = &d
	}
	if r.HasArea {
		d := decimal.New(r.AreaCenti, -2)
		o.AreaM2 = &d
	}
	if r.HasGeo {
		lat, lon := r.Lat, r.Lon
		o.Lat, o.Lon = &lat, &lon
	}
	if r.Rooms >= 0 {
		v := int(r.Rooms)
		o.Rooms = &v
	}
	if r.Floor >= 0 {
		v := int(r.Floor)
		o.Floor = &v
	}
	if r.FloorsTotal >= 0 {
		v := int(r.FloorsTotal)
		o.FloorsTotal = &v
	}
	if r.YearBuilt >= 0 {
		v := int(r.YearBuilt)
		o.YearBuilt = &v
	}
	return o
}

func scopeKindOf(scopeKey string) string {
	if scopeKey == domain.ScopeKindSystem {
		return domain.ScopeKindSystem
	}
	for _, prefix := range []string{"tenant:", "licensed:"} {
		if len(scopeKey) > len(prefix) && scopeKey[:len(prefix)] == prefix {
			return prefix[:len(prefix)-1]
		}
	}
	return domain.ScopeKindTenant
}

// Writer пишет Parquet-файл потоком строк.
type Writer struct {
	w    *parquet.GenericWriter[Row]
	rows []Row
}

// NewWriter создаёт writer. rowsPerBatch ограничивает буфер памяти.
// Сжатие ZSTD: архив и ML-датасеты хранятся сжатыми (по умолчанию parquet-go
// пишет без сжатия, что утроило бы объём data lake).
func NewWriter(out io.Writer, rowsPerBatch int) *Writer {
	if rowsPerBatch <= 0 {
		rowsPerBatch = 4096
	}
	return &Writer{
		w:    parquet.NewGenericWriter[Row](out, parquet.Compression(&parquet.Zstd)),
		rows: make([]Row, 0, rowsPerBatch),
	}
}

// Write добавляет наблюдение.
func (w *Writer) Write(o domain.Observation) error {
	w.rows = append(w.rows, ToRow(o, FeatureSchemaVersion))
	if len(w.rows) >= cap(w.rows) {
		return w.flush()
	}
	return nil
}

func (w *Writer) flush() error {
	if len(w.rows) == 0 {
		return nil
	}
	if _, err := w.w.Write(w.rows); err != nil {
		return fmt.Errorf("parquet write: %w", err)
	}
	w.rows = w.rows[:0]
	return nil
}

// Close сбрасывает буфер и закрывает файл.
func (w *Writer) Close() error {
	if err := w.flush(); err != nil {
		return err
	}
	return w.w.Close()
}

// Reader читает Parquet-файл наблюдений.
type Reader struct {
	r *parquet.GenericReader[Row]
}

// NewReader открывает файл.
func NewReader(ra io.ReaderAt) *Reader {
	return &Reader{r: parquet.NewGenericReader[Row](ra)}
}

// Read возвращает очередную порцию строк.
func (r *Reader) Read(buf []Row) (int, error) {
	return r.r.Read(buf)
}

// NumRows — число строк файла.
func (r *Reader) NumRows() int64 { return r.r.NumRows() }

// Close закрывает reader.
func (r *Reader) Close() error { return r.r.Close() }

// SchemaString возвращает схему для манифеста/OpenAPI (машиночитаемое описание).
func SchemaString() string {
	return parquet.SchemaOf(Row{}).String()
}
