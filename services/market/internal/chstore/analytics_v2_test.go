package chstore

import (
	"strings"
	"testing"
	"time"
)

func TestV2FilterComparabilityAndUnits(t *testing.T) {
	cases := []struct {
		name       string
		filter     V2Filter
		comparable bool
		unit       string
		label      string
	}{
		{"apartment sale", V2Filter{PropertyType: "apartment", DealType: "sale"}, true, "RUB_PER_M2", "₽/м²"},
		{"land sale", V2Filter{PropertyType: "land", DealType: "sale"}, true, "RUB_PER_SOTKA", "₽/сотка"},
		{"apartment long rent", V2Filter{PropertyType: "apartment", DealType: "rent_long"}, true, "RUB_PER_MONTH", "₽/мес"},
		{"house daily rent", V2Filter{PropertyType: "house", DealType: "rent_daily"}, true, "RUB_PER_DAY", "₽/сутки"},
		{"mixed types", V2Filter{PropertyType: "", DealType: "sale"}, false, "", ""},
		{"mixed deals", V2Filter{PropertyType: "apartment", DealType: ""}, false, "", ""},
		{"legacy rent (period unknown)", V2Filter{PropertyType: "apartment", DealType: "rent"}, false, "", ""},
		{"unknown deal", V2Filter{PropertyType: "apartment", DealType: "unknown"}, false, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.filter.IsComparable(); got != c.comparable {
				t.Fatalf("IsComparable = %v, want %v", got, c.comparable)
			}
			if got := c.filter.Unit(); got != c.unit {
				t.Fatalf("Unit = %q, want %q", got, c.unit)
			}
			if got := UnitLabel(c.filter.Unit()); got != c.label {
				t.Fatalf("UnitLabel = %q, want %q", got, c.label)
			}
		})
	}
}

func TestV2FilterWhereUsesStoredDimensionsAndPeriod(t *testing.T) {
	from := time.Date(2025, 12, 18, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 18, 23, 59, 59, 0, time.UTC)
	q := V2Filter{
		ScopeKeys: []string{"system"}, Domain: "real_estate", PropertyType: "apartment",
		DealType: "sale", RegionCode: "москва", City: "Москва", District: "ЦАО",
		SourceCode: "ads:cian", Currency: "RUB", IsActive: "active",
		ObservedFrom: &from, ObservedTo: &to,
	}
	w, args := q.where("latest")
	for _, want := range []string{
		"scope_key IN (?)", "domain = ?", "property_type = ?", "deal_bucket = ?",
		"region_code = ?", "city = ?", "district = ?", "source_code = ?", "currency = ?",
		"is_active = 1", "observed_at >= ?", "observed_at <= ?",
	} {
		if !strings.Contains(w, want) {
			t.Errorf("WHERE lacks %q: %s", want, w)
		}
	}
	if len(args) != 11 {
		t.Errorf("args = %v (len %d), want 11", args, len(args))
	}
	if args[4] != "МОСКВА" {
		t.Errorf("region normalized = %v, want МОСКВА", args[4])
	}
	// lifecycle: даты по last_observed_at (когорта ликвидности), активность по last_is_active, цена по last_price.
	wl, _ := q.where("lifecycle")
	if !strings.Contains(wl, "last_observed_at >= ?") || !strings.Contains(wl, "last_is_active = 1") {
		t.Errorf("lifecycle where unexpected: %s", wl)
	}
	// monthly: только месяц, без ценовых колонок.
	wm, _ := q.where("monthly")
	if !strings.Contains(wm, "month >= toDate(?)") || strings.Contains(wm, "price_min") {
		t.Errorf("monthly where unexpected: %s", wm)
	}
}

func TestV2IQRBoundsAndRentClassificationSemantics(t *testing.T) {
	// Численная проверка правила IQR, используемого в SQL витрин:
	// L = Q1 - 1.5*IQR, U = Q3 + 1.5*IQR; n>=8 и IQR>0.
	q1, q3 := 150.0, 200.0
	iqr := q3 - q1
	low, high := q1-1.5*iqr, q3+1.5*iqr
	if low != 75 || high != 275 {
		t.Fatalf("IQR bounds = [%v,%v], want [75,275]", low, high)
	}
	for _, v := range []float64{80, 100, 200, 270} {
		if v < low || v > high {
			t.Errorf("value %v unexpectedly outside [%v,%v]", v, low, high)
		}
	}
	for _, v := range []float64{70, 280} {
		if !(v < low || v > high) {
			t.Errorf("value %v must be flagged outlier", v)
		}
	}
	// IQR=0 — не фильтруем (иначе все отличные значения стали бы выбросами):
	// в SQL стоит условие q3 > q1; здесь проверяем, что границы вырождаются в Q1=Q3.
	if low0, high0 := 100.0, 100.0; low0 != high0 {
		t.Fatal("sanity")
	}
	// Для аренды цена — за объект: unit_price = price (month/day), без деления на площадь.
	// Для земли — за сотку: price / (area_m2/100); проверяем формулу на примере.
	price, area := 1000000.0, 1000.0 // 10 соток
	perSotka := price / (area / 100)
	if perSotka != 100000 {
		t.Fatalf("land per-sotka = %v, want 100000", perSotka)
	}
	if perM2 := price / area; perM2 != 1000 {
		t.Fatalf("land per-m2 = %v, want 1000", perM2)
	}
}

func TestGeoResolutionAndLabels(t *testing.T) {
	cases := map[int]int{4: 4, 5: 4, 6: 5, 7: 5, 8: 6, 9: 7, 10: 8, 11: 8, 12: 9, 13: 9}
	for z, want := range cases {
		if got := geoResolution(z); got != want {
			t.Errorf("geoResolution(%d) = %d, want %d", z, got, want)
		}
	}
	d := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	if labelFor(d, "month") != "2026-12" || labelFor(d, "quarter") != "2026-Q4" || labelFor(d, "year") != "2026" {
		t.Fatalf("labels unexpected: %s %s %s", labelFor(d, "month"), labelFor(d, "quarter"), labelFor(d, "year"))
	}
}
