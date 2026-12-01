package identity

import (
	"testing"
	"time"
)

var observed = time.Date(2024, 3, 12, 15, 30, 0, 0, time.UTC)

func TestObservationIDIsDeterministic(t *testing.T) {
	a := ObservationID("system", "avito", "A-1", observed, 1, 2)
	b := ObservationID("system", "avito", "A-1", observed, 1, 2)
	if a != b {
		t.Fatalf("observation_id is not deterministic: %s != %s", a, b)
	}
	if len(a) != 64 {
		t.Fatalf("observation_id must be sha256 hex (64 chars), got %d", len(a))
	}
	// Другая версия нормализации — другой идентификатор (новая версия данных,
	// а не перезапись истории).
	if c := ObservationID("system", "avito", "A-1", observed, 1, 3); c == a {
		t.Fatal("normalization version must change observation_id")
	}
	if c := ObservationID("system", "avito", "A-1", observed, 2, 2); c == a {
		t.Fatal("schema version must change observation_id")
	}
}

func TestObservationIDScopeAndListing(t *testing.T) {
	tenantA := ObservationID("tenant:11111111-1111-1111-1111-111111111111", "avito", "A-1", observed, 1, 2)
	tenantB := ObservationID("tenant:22222222-2222-2222-2222-222222222222", "avito", "A-1", observed, 1, 2)
	system := ObservationID("system", "avito", "A-1", observed, 1, 2)
	if tenantA == tenantB || tenantA == system || tenantB == system {
		t.Fatal("observation identity must include scope")
	}
	// Другой источник с тем же external_id — другое наблюдение.
	if x := ObservationID("system", "cian", "A-1", observed, 1, 2); x == system {
		t.Fatal("source code must be part of identity")
	}
	// Разное время наблюдения одного объявления — разные наблюдения.
	if x := ObservationID("system", "avito", "A-1", observed.Add(time.Second), 1, 2); x == system {
		t.Fatal("observed_at must be part of identity")
	}
}

func TestListingIDStableAcrossObservations(t *testing.T) {
	a := ListingID("system", "avito", "A-1")
	b := ListingID("system", "avito", "A-1")
	if a != b {
		t.Fatal("listing_id is not deterministic")
	}
	// Цена/характеристики не входят в listing_id: он не зависит от времени.
	// Разные объявления различаются.
	if c := ListingID("system", "avito", "A-2"); c == a {
		t.Fatal("different external ids must have different listing ids")
	}
	if c := ListingID("system", "cian", "A-1"); c == a {
		t.Fatal("different sources must have different listing ids")
	}
}

func TestObservedAtKeyMillisecondPrecision(t *testing.T) {
	base := time.Date(2024, 3, 12, 15, 30, 0, 0, time.UTC)
	withNanos := base.Add(123456 * time.Nanosecond) // 0.123456 ms → усекается до base
	a := ObservationID("system", "src", "X", base, 1, 1)
	b := ObservationID("system", "src", "X", withNanos, 1, 1)
	if a != b {
		t.Fatalf("identity must truncate sub-millisecond precision, got %s != %s", a, b)
	}
	// Разные миллисекунды — разные наблюдения.
	c := ObservationID("system", "src", "X", base.Add(2*time.Millisecond), 1, 1)
	if a == c {
		t.Fatal("different milliseconds must produce different observation ids")
	}
	// Одно и то же время в разных зонах — одинаковое наблюдение (UTC).
	other := base.In(time.FixedZone("UTC+3", 3*3600))
	if a != ObservationID("system", "src", "X", other, 1, 1) {
		t.Fatal("time zone must not change identity (UTC normalization)")
	}
}

// Коллизия идентичности — это одинаковый observation_id при разном содержимом.
// Импорт обрабатывает её как конфликт (quarantine), а не молчаливую перезапись:
// тест фиксирует, что payload_sha256 в таком случае различается.
func TestPayloadHashDetectsIdentityConflict(t *testing.T) {
	id1 := ObservationID("system", "src", "X", observed, 1, 1)
	id2 := ObservationID("system", "src", "X", observed, 1, 1)
	if id1 != id2 {
		t.Fatal("same inputs must give same observation id")
	}
	h1 := PayloadHash(map[string]string{"price": "1000000.00"})
	h2 := PayloadHash(map[string]string{"price": "1200000.00"})
	if h1 == h2 {
		t.Fatal("different payload must have different hash (conflict detection)")
	}
	// Порядок полей не влияет на хеш.
	a := PayloadHash(map[string]string{"price": "1", "area": "2"})
	b := PayloadHash(map[string]string{"area": "2", "price": "1"})
	if a != b {
		t.Fatal("payload hash must be order-independent")
	}
	// Отсутствующее поле и ноль — разные payload.
	if PayloadHash(map[string]string{"price": ""}) == PayloadHash(map[string]string{"price": "0"}) {
		t.Fatal("missing value must differ from zero")
	}
}

func TestValidateSHA256Hex(t *testing.T) {
	valid := HashBytes([]byte("data"))
	if err := ValidateSHA256Hex(valid); err != nil {
		t.Fatalf("valid hash rejected: %v", err)
	}
	if err := ValidateSHA256Hex("xyz"); err == nil {
		t.Fatal("invalid hash accepted")
	}
}
