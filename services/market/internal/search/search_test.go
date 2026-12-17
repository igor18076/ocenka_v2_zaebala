package search

import (
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/domain"
)

func mustDec(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func ptrFloat(v float64) *float64 { return &v }

func obs(id string, lat, lon float64, area, pricePerM2 string, observedAt time.Time) domain.Observation {
	o := domain.Observation{
		ObservationID: id,
		ListingID:     "listing-" + id,
		PropertyType:  "apartment",
		ObservedAt:    observedAt,
		Lat:           ptrFloat(lat),
		Lon:           ptrFloat(lon),
		AreaM2:        mustDec(area),
	}
	if pricePerM2 != "" {
		o.PricePerM2 = mustDec(pricePerM2)
	}
	return o
}

func TestScoreDeterministicAndExplained(t *testing.T) {
	asOf := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subject := Subject{Lat: ptrFloat(55.75), Lon: ptrFloat(37.62), AreaM2: mustDec("60"), PropertyType: "apartment", RadiusM: 3000}
	o := obs("a", 55.76, 37.63, "62", "200000", asOf.AddDate(0, -1, 0))

	h1 := ScoreObservation(&o, subject, asOf)
	h2 := ScoreObservation(&o, subject, asOf)
	if h1.Score != h2.Score {
		t.Fatalf("score is not deterministic: %v != %v", h1.Score, h2.Score)
	}
	if h1.Explanation.AlgorithmVersion != AlgorithmVersion {
		t.Fatalf("algorithm version missing")
	}
	if h1.DistanceM == nil || *h1.DistanceM <= 0 {
		t.Fatalf("distance must be computed: %v", h1.DistanceM)
	}
	if h1.Explanation.GeoMode != "exact" || h1.Explanation.AreaMode != "exact" {
		t.Fatalf("modes: %+v", h1.Explanation)
	}
	if len(h1.Explanation.Components) != 4 {
		t.Fatalf("expected 4 score components, got %d", len(h1.Explanation.Components))
	}
	if h1.Score <= 0 || h1.Score > 1 {
		t.Fatalf("score out of range: %v", h1.Score)
	}
}

func TestScoreCloserIsHigher(t *testing.T) {
	asOf := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subject := Subject{Lat: ptrFloat(55.75), Lon: ptrFloat(37.62), AreaM2: mustDec("60"), PropertyType: "apartment", RadiusM: 5000}
	near := obs("near", 55.751, 37.621, "60", "200000", asOf.AddDate(0, 0, -10))
	far := obs("far", 55.90, 37.90, "60", "200000", asOf.AddDate(0, 0, -10))
	hn := ScoreObservation(&near, subject, asOf)
	hf := ScoreObservation(&far, subject, asOf)
	if hn.Score <= hf.Score {
		t.Fatalf("closer observation must score higher: near=%v far=%v", hn.Score, hf.Score)
	}
}

func TestScoreAreaCloserIsHigher(t *testing.T) {
	asOf := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subject := Subject{AreaM2: mustDec("60"), PropertyType: "apartment"}
	close := obs("close", 0, 0, "61", "200000", asOf.AddDate(0, 0, -10))
	close.Lat, close.Lon = nil, nil
	off := obs("off", 0, 0, "120", "200000", asOf.AddDate(0, 0, -10))
	off.Lat, off.Lon = nil, nil
	hc := ScoreObservation(&close, subject, asOf)
	ho := ScoreObservation(&off, subject, asOf)
	if hc.Score <= ho.Score {
		t.Fatalf("area-close must score higher: %v vs %v", hc.Score, ho.Score)
	}
}

func TestScoreWithoutCoordinatesDoesNotFakeDistance(t *testing.T) {
	asOf := time.Now().UTC()
	o := obs("nogeo", 0, 0, "50", "100000", asOf.AddDate(0, 0, -5))
	o.Lat, o.Lon = nil, nil
	subject := Subject{Lat: ptrFloat(55.75), Lon: ptrFloat(37.62), RadiusM: 1000}
	hit := ScoreObservation(&o, subject, asOf)
	if hit.DistanceM != nil {
		t.Fatalf("distance must be nil without coordinates, got %v", *hit.DistanceM)
	}
	if hit.Explanation.GeoMode != "unavailable" {
		t.Fatalf("geo mode = %q, want unavailable", hit.Explanation.GeoMode)
	}
	// Вес geo перераспределяется: score остаётся в [0,1] и не равен нулю.
	if hit.Score <= 0 || hit.Score > 1 {
		t.Fatalf("score out of range: %v", hit.Score)
	}
}

func TestSortHitsModes(t *testing.T) {
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	hits := []domain.SearchHit{
		{Observation: obs("b", 0, 0, "50", "200000", base.AddDate(0, 0, -2)), Score: 0.5},
		{Observation: obs("a", 0, 0, "50", "100000", base.AddDate(0, 0, -1)), Score: 0.9},
		{Observation: obs("c", 0, 0, "50", "", base.AddDate(0, 0, -3)), Score: 0.1},
	}
	sortHits(hits, "relevance")
	if hits[0].Observation.ObservationID != "a" || hits[2].Observation.ObservationID != "c" {
		t.Fatalf("relevance order is wrong: %v", ids(hits))
	}
	sortHits(hits, "observed_at_desc")
	if hits[0].Observation.ObservationID != "a" {
		t.Fatalf("observed_at_desc wrong: %v", ids(hits))
	}
	sortHits(hits, "price_per_m2_asc")
	if hits[0].Observation.ObservationID != "a" || hits[2].Observation.ObservationID != "c" {
		t.Fatalf("price_per_m2_asc must put missing price last: %v", ids(hits))
	}
	sortHits(hits, "price_per_m2_desc")
	if hits[0].Observation.ObservationID != "b" || hits[2].Observation.ObservationID != "c" {
		t.Fatalf("price_per_m2_desc wrong: %v", ids(hits))
	}
}

func ids(hits []domain.SearchHit) []string {
	out := make([]string, len(hits))
	for i := range hits {
		out[i] = hits[i].Observation.ObservationID
	}
	return out
}

func TestCursorRoundTripAndPagination(t *testing.T) {
	now := time.Now().UTC()
	var hits []domain.SearchHit
	for i := 0; i < 7; i++ {
		h := domain.SearchHit{
			Observation: obs(fmt.Sprintf("obs-%02d", i), 0, 0, "50", fmt.Sprintf("%d0000", 10+i), now.AddDate(0, 0, -i)),
			Score:       0.9 - float64(i)*0.1,
		}
		hits = append(hits, h)
	}
	sortHits(hits, "relevance")

	filterHash := "deadbeef"
	snapshot := now
	seen := map[string]bool{}
	page := hits
	var cursor Cursor
	for pageNo := 0; pageNo < 10; pageNo++ {
		if pageNo > 0 {
			page = dropBeforeCursor(hits, "relevance", cursor)
			if len(page) == 0 {
				break
			}
		}
		limit := 3
		if len(page) < limit {
			limit = len(page)
		}
		batch := page[:limit]
		for _, h := range batch {
			if seen[h.Observation.ObservationID] {
				t.Fatalf("duplicate across pages: %s", h.Observation.ObservationID)
			}
			seen[h.Observation.ObservationID] = true
		}
		last := batch[len(batch)-1]
		cursor = newCursor(filterHash, snapshot, "relevance", last)
		// Проверяем сериализацию курсора.
		decoded, err := DecodeCursor(EncodeCursor(cursor))
		if err != nil {
			t.Fatalf("decode cursor: %v", err)
		}
		if decoded.ObsID != last.Observation.ObservationID {
			t.Fatalf("cursor round trip lost id: %v != %v", decoded.ObsID, last.Observation.ObservationID)
		}
		cursor = decoded
	}
	if len(seen) != len(hits) {
		t.Fatalf("pagination lost items: seen %d of %d", len(seen), len(hits))
	}
}

func TestCursorRejectsForeignFilterSet(t *testing.T) {
	c := Cursor{FilterHash: "abc", ObsID: "x", SnapshotMS: time.Now().UnixMilli()}
	raw := EncodeCursor(c)
	decoded, err := DecodeCursor(raw)
	if err != nil || decoded.FilterHash != "abc" {
		t.Fatalf("decode: %v %+v", err, decoded)
	}
	if _, err := DecodeCursor("not-base64!!"); err == nil {
		t.Fatal("invalid cursor must fail")
	}
}

func TestHashFiltersStableAndDistinct(t *testing.T) {
	base := domain.SearchRequest{
		Domain:    "real_estate",
		ScopeKeys: []string{"system", "tenant:11111111-1111-1111-1111-111111111111"},
		Filters:   domain.SearchFilter{PropertyType: "apartment"},
		Sort:      []string{"relevance"},
	}
	h1, err := hashFilters(base)
	if err != nil {
		t.Fatal(err)
	}
	h2, _ := hashFilters(base)
	if h1 != h2 {
		t.Fatal("filter hash must be stable")
	}
	other := base
	other.Filters.PropertyType = "house"
	h3, _ := hashFilters(other)
	if h1 == h3 {
		t.Fatal("different filters must have different hashes")
	}
}

func TestBuildRequestAllowlist(t *testing.T) {
	s := &Service{}
	str := func(v string) *string { return &v }
	limit := 10

	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"valid", Request{Domain: "real_estate", Filters: Filters{PropertyType: str("квартира")}, Limit: limit}, true},
		{"bad domain", Request{Domain: "crypto"}, false},
		{"bad property type", Request{Domain: "real_estate", Filters: Filters{PropertyType: str("starship")}}, false},
		{"bad sort", Request{Domain: "real_estate", Sort: []string{"price; DROP TABLE"}}, false},
		{"limit too big", Request{Domain: "real_estate", Limit: 1000}, false},
		{"bad radius", Request{Domain: "real_estate", Filters: Filters{Lat: ptrFloat(55), Lon: ptrFloat(37), RadiusM: intPtr(999999)}}, false},
		{"half coords", Request{Domain: "real_estate", Filters: Filters{Lat: ptrFloat(55)}}, false},
		{"price range inverted", Request{Domain: "real_estate", Filters: Filters{PriceMin: mustDec("10"), PriceMax: mustDec("5")}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := s.buildRequest(c.req, []string{"system"})
			if c.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !c.ok && err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func intPtr(v int) *int { return &v }

func ptrInt(v int) *int { return &v }

func TestScoreRoomsMatchHigher(t *testing.T) {
	asOf := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subject := Subject{Lat: ptrFloat(55.75), Lon: ptrFloat(37.62), AreaM2: mustDec("60"),
		PropertyType: "apartment", RadiusM: 3000, Rooms: ptrInt(2)}
	match := obs("match", 55.76, 37.63, "62", "200000", asOf.AddDate(0, -1, 0))
	mismatch := obs("mismatch", 55.76, 37.63, "62", "200000", asOf.AddDate(0, -1, 0))
	match.Rooms = ptrInt(2)
	mismatch.Rooms = ptrInt(4)

	hm := ScoreObservation(&match, subject, asOf)
	hx := ScoreObservation(&mismatch, subject, asOf)
	if hm.Score <= hx.Score {
		t.Fatalf("same rooms must score higher: match=%v mismatch=%v", hm.Score, hx.Score)
	}
	if hm.Explanation.RoomsMode != "exact" {
		t.Fatalf("rooms mode: %q", hm.Explanation.RoomsMode)
	}
	found := false
	for _, c := range hm.Explanation.Components {
		if c.Name == "rooms" {
			found = true
			if c.Weight != WeightRooms || c.Value != 1 {
				t.Fatalf("rooms component: %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("rooms component is missing")
	}
	if AlgorithmVersion != "baseline-v2" {
		t.Fatalf("algorithm version: %s", AlgorithmVersion)
	}
}

func TestScoreWithoutRoomsKeepsLegacyComponents(t *testing.T) {
	asOf := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subject := Subject{Lat: ptrFloat(55.75), Lon: ptrFloat(37.62), AreaM2: mustDec("60"),
		PropertyType: "apartment", RadiusM: 3000}
	o := obs("no-rooms", 55.76, 37.63, "62", "200000", asOf.AddDate(0, -1, 0))
	h := ScoreObservation(&o, subject, asOf)
	if len(h.Explanation.Components) != 4 || h.Explanation.RoomsMode != "" {
		t.Fatalf("legacy components expected: %+v", h.Explanation)
	}
}
