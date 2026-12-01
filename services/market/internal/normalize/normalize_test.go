package normalize

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/domain"
)

func TestParseMoney(t *testing.T) {
	cases := []struct {
		in       string
		want     string
		currency string
		wantErr  string
	}{
		{"12 345 678,90", "12345678.9", "", ""},
		{"12345678.9", "12345678.9", "", ""},
		{"12,345,678.90", "12345678.9", "", ""},
		{"2.500.000", "2500000", "", ""},
		{"1 200 000 ₽", "1200000", "RUB", ""},
		{"$1,200,000", "1200000", "USD", ""},
		{"1,2 млн", "1.2", "", ""}, // мусорные буквы игнорируются, но значение разобрано
		{"", "0", "", ""},
		{"0", "", "", "price_zero"},
		{"-500", "", "", "price_negative"},
		{"abc", "", "", "price_unparsable"},
		{"1 000 ₽ $", "", "", "currency_ambiguous"},
	}
	for _, c := range cases {
		got, cur, err := ParseMoney(c.in)
		if c.wantErr != "" {
			if err == nil {
				t.Fatalf("ParseMoney(%q): expected error %s, got %v", c.in, c.wantErr, got)
			}
			ve, ok := err.(*ValueError)
			if !ok || ve.Code != c.wantErr {
				t.Fatalf("ParseMoney(%q): expected code %s, got %v", c.in, c.wantErr, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParseMoney(%q): unexpected error: %v", c.in, err)
		}
		want, _ := decimal.NewFromString(c.want)
		if !got.Equal(want) {
			t.Errorf("ParseMoney(%q) = %s, want %s", c.in, got, want)
		}
		if c.currency != "" && cur != c.currency {
			t.Errorf("ParseMoney(%q) currency = %q, want %q", c.in, cur, c.currency)
		}
	}
}

func TestParseArea(t *testing.T) {
	cases := []struct {
		in, unit, want, wantUnit string
		wantErr                  string
	}{
		{"54,5", "", "54.5", "m2", ""},
		{"54,5 м²", "", "54.5", "м²", ""},
		{"5,4 сот", "", "540", "сот", ""},
		{"0,54 га", "", "5400", "га", ""},
		{"580 sqft", "", "53.88", "sqft", ""},
		{"100", "sotka", "10000", "sotka", ""},
		{"-5", "", "", "", "value_negative"},
		{"0", "", "", "", "area_not_positive"},
		{"abc", "", "", "", "value_empty"},
	}
	for _, c := range cases {
		got, unit, err := ParseArea(c.in, c.unit)
		if c.wantErr != "" {
			if err == nil {
				t.Fatalf("ParseArea(%q): expected error %s", c.in, c.wantErr)
			}
			ve, ok := err.(*ValueError)
			if !ok || ve.Code != c.wantErr {
				t.Fatalf("ParseArea(%q): expected code %s, got %v", c.in, c.wantErr, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParseArea(%q): unexpected error %v", c.in, err)
		}
		want, _ := decimal.NewFromString(c.want)
		if !got.Equal(want) {
			t.Errorf("ParseArea(%q) = %s, want %s", c.in, got, want)
		}
		if c.wantUnit != "" && unit != c.wantUnit {
			t.Errorf("ParseArea(%q) unit = %q, want %q", c.in, unit, c.wantUnit)
		}
	}
}

func TestParseObservedAt(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"2024-03-12", "2024-03-12T00:00:00Z"},
		{"2024-03-12T15:30:00Z", "2024-03-12T15:30:00Z"},
		{"12.03.2024 15:30", "2024-03-12T15:30:00Z"},
		{"12.03.2024", "2024-03-12T00:00:00Z"},
		{"1710000000", time.Unix(1710000000, 0).UTC().Format(time.RFC3339)},
		{"1710000000000", time.UnixMilli(1710000000000).UTC().Format(time.RFC3339)},
	}
	for _, c := range cases {
		got, err := ParseObservedAt(c.in)
		if err != nil {
			t.Fatalf("ParseObservedAt(%q): %v", c.in, err)
		}
		want, _ := time.Parse(time.RFC3339, c.want)
		if !got.Equal(want) {
			t.Errorf("ParseObservedAt(%q) = %s, want %s", c.in, got.Format(time.RFC3339), want.Format(time.RFC3339))
		}
	}
	if _, err := ParseObservedAt(""); err == nil {
		t.Fatal("empty date must fail")
	}
	if _, err := ParseObservedAt("32.13.2024"); err == nil {
		t.Fatal("invalid date must fail")
	}
}

func TestNormalizeFromRussianHeaders(t *testing.T) {
	fields := map[string]string{
		"ID объявления":   "A-100",
		"Дата наблюдения": "12.03.2024",
		"Цена":            "12 500 000 ₽",
		"Тип объекта":     "квартира",
		"Тип сделки":      "продажа",
		"Тип цены":        "предложение",
		"Площадь":         "54,5",
		"Регион":          "Синтетический регион 1",
		"Код региона":     "SYN-01",
		"Город":           "Синтетический город 1",
		"Адрес":           "ул. Тестовая, 1",
		"Широта":          "55.7500",
		"Долгота":         "37.6200",
		"Комнаты":         "2",
		"Этаж":            "5",
		"Этажность":       "12",
		"Год постройки":   "2005",
		"Описание":        "тестовое объявление",
		"Дополнительное":  "значение",
	}
	cfg := Config{
		Scope:           domain.TenantScope(uuid.MustParse("11111111-1111-1111-1111-111111111111")),
		Domain:          domain.DomainRealEstate,
		SourceCode:      "test-source",
		SchemaVersion:   1,
		BatchID:         uuid.MustParse("22222222-2222-2222-2222-222222222222"),
		Now:             time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		DefaultCurrency: "RUB",
		Columns:         map[string]string{},
	}
	// План колонок как у CSV-парсера: canonical → заголовок.
	for header := range fields {
		if canonical, ok := MatchField(header); ok {
			cfg.Columns[canonical] = header
		}
	}
	res := Normalize(fields, cfg)
	if res.Failed() {
		t.Fatalf("unexpected reject: %+v", res.Errors)
	}
	o := res.Observation
	if o.ExternalID != "A-100" {
		t.Errorf("external_id = %q", o.ExternalID)
	}
	if o.Price == nil || !o.Price.Equal(decimal.RequireFromString("12500000")) {
		t.Errorf("price = %v", o.Price)
	}
	if o.Currency != "RUB" {
		t.Errorf("currency = %q", o.Currency)
	}
	if o.AreaM2 == nil || !o.AreaM2.Equal(decimal.RequireFromString("54.5")) {
		t.Errorf("area = %v", o.AreaM2)
	}
	if o.PricePerM2 == nil || !o.PricePerM2.Equal(decimal.RequireFromString("229357.8")) {
		t.Errorf("price_per_m2 = %v", o.PricePerM2)
	}
	if o.PropertyType != "apartment" || o.DealType != "sale" || o.PriceKind != "offer" {
		t.Errorf("types = %s/%s/%s", o.PropertyType, o.DealType, o.PriceKind)
	}
	if o.RegionCode != "SYN-01" || o.City != "Синтетический город 1" {
		t.Errorf("geo = %s/%s", o.RegionCode, o.City)
	}
	if o.Lat == nil || o.Lon == nil || *o.Lat != 55.75 || *o.Lon != 37.62 {
		t.Errorf("coords = %v/%v", o.Lat, o.Lon)
	}
	if o.H3Cell == 0 {
		t.Error("h3 cell must be computed for valid coordinates")
	}
	if o.Attributes["Дополнительное"] != "значение" {
		t.Errorf("attributes lost extra column: %v", o.Attributes)
	}
	if o.QualityScore <= 0 || o.QualityScore > 100 {
		t.Errorf("quality score out of range: %d", o.QualityScore)
	}
	if o.ObservationID == "" || o.ListingID == "" {
		t.Error("stable identity must be present")
	}
	if o.Description == "" {
		t.Error("description must be preserved")
	}
}

func TestNormalizeMissingFieldsAreNotZero(t *testing.T) {
	cfg := Config{
		Scope:           domain.SystemScope(),
		Domain:          domain.DomainRealEstate,
		SourceCode:      "src",
		Now:             time.Now().UTC(),
		DefaultCurrency: "RUB",
	}
	fields := map[string]string{"external_id": "X-1", "observed_at": "2024-01-01"}
	res := Normalize(fields, cfg)
	if res.Failed() {
		t.Fatalf("unexpected reject: %+v", res.Errors)
	}
	o := res.Observation
	if o.Price != nil || o.AreaM2 != nil || o.Lat != nil || o.Lon != nil {
		t.Fatalf("missing values must stay nil, got price=%v area=%v lat=%v", o.Price, o.AreaM2, o.Lat)
	}
	flags := map[string]bool{}
	for _, f := range o.QualityFlags {
		flags[f] = true
	}
	for _, want := range []string{"missing_price", "missing_area", "missing_coordinates"} {
		if !flags[want] {
			t.Errorf("missing quality flag %q in %v", want, o.QualityFlags)
		}
	}
}

func TestNormalizeRejectsInvalidRows(t *testing.T) {
	base := map[string]string{
		"external_id": "X-1",
		"observed_at": "2024-01-01",
		"price":       "1000000",
		"area":        "50",
	}
	cases := []struct {
		name  string
		patch map[string]string
		code  string
	}{
		{"missing id", map[string]string{"external_id": ""}, "missing_external_id"},
		{"bad date", map[string]string{"observed_at": "not-a-date"}, "observed_at_invalid"},
		{"zero price", map[string]string{"price": "0"}, "price_zero"},
		{"bad area", map[string]string{"area": "-3"}, "value_negative"},
		{"bad coords", map[string]string{"lat": "999", "lon": "37"}, "coordinate_invalid"},
		{"half coords", map[string]string{"lat": "55"}, "coordinate_incomplete"},
		{"unknown currency", map[string]string{"currency": "XYZ"}, "currency_unknown"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fields := map[string]string{}
			for k, v := range base {
				fields[k] = v
			}
			for k, v := range c.patch {
				fields[k] = v
			}
			cfg := Config{
				Scope: domain.SystemScope(), Domain: domain.DomainRealEstate,
				SourceCode: "src", Now: time.Now().UTC(), DefaultCurrency: "RUB",
			}
			res := Normalize(fields, cfg)
			if !res.Failed() {
				t.Fatalf("expected reject %s", c.code)
			}
			if res.Errors[0].Code != c.code {
				t.Fatalf("code = %q, want %q (errors %+v)", res.Errors[0].Code, c.code, res.Errors)
			}
		})
	}
}

func TestSwappedCoordinatesAreDetected(t *testing.T) {
	fields := map[string]string{
		"external_id": "X-2",
		"observed_at": "2024-01-01",
		"lat":         "140.5",
		"lon":         "55.7",
	}
	cfg := Config{Scope: domain.SystemScope(), Domain: domain.DomainRealEstate,
		SourceCode: "src", Now: time.Now().UTC()}
	res := Normalize(fields, cfg)
	if res.Failed() {
		t.Fatalf("swapped coords should be recovered, got %+v", res.Errors)
	}
	o := res.Observation
	if o.Lat == nil || o.Lon == nil || *o.Lat != 55.7 {
		t.Fatalf("coords not swapped: %v/%v", o.Lat, o.Lon)
	}
	found := false
	for _, f := range o.QualityFlags {
		if f == "coordinate_swapped" {
			found = true
		}
	}
	if !found {
		t.Errorf("coordinate_swapped flag missing: %v", o.QualityFlags)
	}
}
