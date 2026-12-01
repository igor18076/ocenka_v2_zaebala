package parquetx

import (
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/domain"
)

func sampleObs() domain.Observation {
	price := decimal.RequireFromString("12500000.00")
	ppm := decimal.RequireFromString("229357.80")
	area := decimal.RequireFromString("54.50")
	lat, lon := 55.75, 37.62
	rooms, floor, floors, year := 2, 5, 12, 2005
	return domain.Observation{
		ObservationID:        "obs-1",
		ListingID:            "listing-1",
		ScopeKey:             "tenant:11111111-1111-1111-1111-111111111111",
		ScopeKind:            domain.ScopeKindTenant,
		TenantID:             uuid.MustParse("11111111-1111-1111-1111-111111111111"),
		Domain:               domain.DomainRealEstate,
		SourceCode:           "test-source",
		ExternalID:           "A-1",
		SourceURL:            "https://synthetic.local/1",
		ObservedAt:           time.Date(2024, 3, 12, 0, 0, 0, 0, time.UTC),
		IngestedAt:           time.Date(2024, 3, 13, 10, 0, 0, 0, time.UTC),
		SchemaVersion:        1,
		NormalizationVersion: 2,
		PayloadSHA256:        "abc",
		RegionCode:           "SYN-01",
		City:                 "Синтетический город 1",
		PropertyType:         "apartment",
		DealType:             "sale",
		PriceKind:            "offer",
		Currency:             "RUB",
		Price:                &price,
		PricePerM2:           &ppm,
		AreaM2:               &area,
		Lat:                  &lat,
		Lon:                  &lon,
		H3Cell:               123456,
		Rooms:                &rooms,
		Floor:                &floor,
		FloorsTotal:          &floors,
		YearBuilt:            &year,
		QualityScore:         100,
		IsActive:             true,
	}
}

func TestParquetRoundTrip(t *testing.T) {
	obs := sampleObs()
	var buf bytes.Buffer
	w := NewWriter(&buf, 64)
	if err := w.Write(obs); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if buf.Len() == 0 {
		t.Fatal("parquet output is empty")
	}
	if buf.Len() > 64*1024 {
		t.Fatalf("single-row parquet is unexpectedly large: %d bytes", buf.Len())
	}
	// ZSTD: первые байты файла — magic PAR1, сжатие проверяется косвенно
	// (размер/round-trip); схема типизирована.
	if string(buf.Bytes()[:4]) != "PAR1" {
		t.Fatalf("not a parquet file: %q", buf.Bytes()[:4])
	}

	data := buf.Bytes()
	rd := NewReader(bytes.NewReader(data))
	defer rd.Close()
	if rd.NumRows() != 1 {
		t.Fatalf("NumRows = %d, want 1", rd.NumRows())
	}
	bufRows := make([]Row, 4)
	n, err := rd.Read(bufRows)
	if err != nil && err != io.EOF {
		t.Fatalf("read: %v", err)
	}
	if n != 1 {
		t.Fatalf("read %d rows, want 1", n)
	}
	got := FromRow(bufRows[0])
	if got.ObservationID != obs.ObservationID || got.ListingID != obs.ListingID {
		t.Fatalf("identifiers lost: %+v", got)
	}
	if got.Price == nil || !got.Price.Equal(*obs.Price) {
		t.Fatalf("price lost: %v", got.Price)
	}
	if got.PricePerM2 == nil || !got.PricePerM2.Equal(*obs.PricePerM2) {
		t.Fatalf("price_per_m2 lost: %v", got.PricePerM2)
	}
	if got.AreaM2 == nil || !got.AreaM2.Equal(*obs.AreaM2) {
		t.Fatalf("area lost: %v", got.AreaM2)
	}
	if got.Lat == nil || *got.Lat != 55.75 || got.Lon == nil || *got.Lon != 37.62 {
		t.Fatalf("geo lost: %v/%v", got.Lat, got.Lon)
	}
	if got.ObservedAt.UTC() != obs.ObservedAt.UTC() {
		t.Fatalf("observed_at lost: %v", got.ObservedAt)
	}
	if got.Rooms == nil || *got.Rooms != 2 {
		t.Fatalf("rooms lost: %v", got.Rooms)
	}
	if got.PayloadSHA256 != obs.PayloadSHA256 {
		t.Fatalf("payload hash lost")
	}
	if got.ScopeKey != obs.ScopeKey || got.ScopeKind != domain.ScopeKindTenant {
		t.Fatalf("scope lost: %+v", got)
	}
}

func TestParquetMissingValuesAreFlagged(t *testing.T) {
	obs := domain.Observation{
		ObservationID: "obs-2",
		ListingID:     "listing-2",
		ScopeKey:      "system",
		Domain:        domain.DomainRealEstate,
		SourceCode:    "src",
		ExternalID:    "B-1",
		ObservedAt:    time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		IngestedAt:    time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		PropertyType:  "house",
		DealType:      "sale",
		Currency:      "RUB",
	}
	var buf bytes.Buffer
	w := NewWriter(&buf, 8)
	if err := w.Write(obs); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	rd := NewReader(bytes.NewReader(buf.Bytes()))
	defer rd.Close()
	rows := make([]Row, 4)
	n, _ := rd.Read(rows)
	if n != 1 {
		t.Fatalf("read %d rows", n)
	}
	got := FromRow(rows[0])
	if got.Price != nil || got.AreaM2 != nil || got.Lat != nil {
		t.Fatal("missing values must be restored as nil, not zero")
	}
	if got.Rooms != nil || got.Floor != nil {
		t.Fatal("missing integers must be nil")
	}
	if got.ScopeKind != domain.ScopeKindSystem {
		t.Fatalf("scope kind = %q", got.ScopeKind)
	}
}
