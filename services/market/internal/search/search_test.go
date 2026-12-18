package search

import (
	"fmt"
	"math"
	"strings"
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
func ptrInt(v int) *int           { return &v }
func ptrStr(v string) *string     { return &v }
func ptrBool(v bool) *bool        { return &v }

func obs(id string, lat, lon float64, area, pricePerM2 string, observedAt time.Time) domain.Observation {
	o := domain.Observation{
		ObservationID: id,
		ListingID:     "listing-" + id,
		PropertyType:  "apartment",
		ObservedAt:    observedAt,
		Lat:           ptrFloat(lat),
		Lon:           ptrFloat(lon),
	}
	if area != "" {
		o.AreaM2 = mustDec(area)
	}
	if pricePerM2 != "" {
		o.PricePerM2 = mustDec(pricePerM2)
	}
	return o
}

// fullApartment — «полный» аналог, совпадающий с объектом оценки по всем
// доступным критериям (год/состояние в данных сейчас отсутствуют, но в тесте
// они заданы, чтобы проверить и эти компоненты).
func fullApartment(id string, ref time.Time) domain.Observation {
	pub := ref
	return domain.Observation{
		ObservationID: id,
		ListingID:     "l-" + id,
		PropertyType:  "apartment",
		ObservedAt:    ref,
		PublishedAt:   &pub,
		Lat:           ptrFloat(55.75),
		Lon:           ptrFloat(37.62),
		AreaM2:        mustDec("60"),
		Price:         mustDec("10000000"),
		PricePerM2:    mustDec("166666.67"),
		Rooms:         ptrInt(2),
		Floor:         ptrInt(5),
		FloorsTotal:   ptrInt(9),
		YearBuilt:     ptrInt(2005),
		WallMaterial:  "Панельный",
		Condition:     "хорошее",
	}
}

func apartmentSubject() Subject {
	return Subject{
		Lat: ptrFloat(55.75), Lon: ptrFloat(37.62), AreaM2: mustDec("60"),
		PropertyType: "apartment", RadiusM: 3000, Rooms: ptrInt(2),
		Floor: ptrInt(5), FloorsTotal: ptrInt(9), YearBuilt: ptrInt(2005),
		WallMaterial: "Панельный", Condition: "хорошее",
	}
}

func TestWeightProfilesAreCompleteAndSumToOne(t *testing.T) {
	wantProfiles := []string{"apartment", "house", "land", "commercial", "room", "garage", "other"}
	if len(weightProfiles) != len(wantProfiles) {
		t.Fatalf("profiles: got %d, want %d", len(weightProfiles), len(wantProfiles))
	}
	for _, p := range wantProfiles {
		w, ok := weightProfiles[p]
		if !ok {
			t.Fatalf("profile %q missing", p)
		}
		sum := 0.0
		for _, name := range componentOrder {
			v, ok := w[name]
			if !ok {
				t.Errorf("profile %q: no weight for %q", p, name)
			}
			if v < 0 || v > 1 {
				t.Errorf("profile %q: weight %q=%v out of [0,1]", p, name, v)
			}
			sum += v
		}
		if len(w) != len(componentOrder) {
			t.Errorf("profile %q: unexpected extra weights (%d != %d)", p, len(w), len(componentOrder))
		}
		if math.Abs(sum-1.0) > 1e-9 {
			t.Errorf("profile %q sum = %v, want 1", p, sum)
		}
	}
}

func TestCategoryWeightsDiffer(t *testing.T) {
	// Земля: площадь/география важнее, комнат/этажа нет вовсе.
	if weightProfiles["land"]["area"] <= weightProfiles["apartment"]["area"] {
		t.Fatalf("land area weight must exceed apartment area weight")
	}
	if weightProfiles["land"]["geo"] <= weightProfiles["apartment"]["geo"] {
		t.Fatalf("land geo weight must exceed apartment geo weight")
	}
	if weightProfiles["land"]["rooms"] != 0 || weightProfiles["land"]["floor"] != 0 {
		t.Fatalf("land must not weight rooms/floor")
	}
	// Дом: год и стены важнее, чем у квартиры.
	if weightProfiles["house"]["year"] <= weightProfiles["apartment"]["year"] {
		t.Fatalf("house year weight must exceed apartment year weight")
	}
	if weightProfiles["house"]["building"] <= weightProfiles["apartment"]["building"] {
		t.Fatalf("house building weight must exceed apartment building weight")
	}
	// Квартира: комнаты важнее, чем у дома.
	if weightProfiles["apartment"]["rooms"] <= weightProfiles["house"]["rooms"] {
		t.Fatalf("apartment rooms weight must exceed house rooms weight")
	}
}

func TestScoreDeterministicExplainedAndCalibrated(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subj := apartmentSubject()
	o := fullApartment("perfect", ref)

	h1 := ScoreObservation(&o, subj, ref)
	h2 := ScoreObservation(&o, subj, ref)
	if h1.Score != h2.Score {
		t.Fatalf("score is not deterministic: %v != %v", h1.Score, h2.Score)
	}
	if h1.Explanation.AlgorithmVersion != AlgorithmVersion {
		t.Fatalf("algorithm version missing")
	}
	if AlgorithmVersion != "workflow-v1" {
		t.Fatalf("algorithm version: %s", AlgorithmVersion)
	}
	if h1.Explanation.Profile != "apartment" {
		t.Fatalf("profile = %q, want apartment", h1.Explanation.Profile)
	}
	if h1.DistanceM == nil || *h1.DistanceM != 0 {
		t.Fatalf("distance must be computed: %v", h1.DistanceM)
	}
	if h1.Explanation.GeoMode != "exact" || h1.Explanation.AreaMode != "exact" || h1.Explanation.RoomsMode != "exact" {
		t.Fatalf("modes: %+v", h1.Explanation)
	}
	// Полное совпадение по всем критериям → score 1, coverage 1, 10 компонентов.
	if h1.Score != 1 {
		t.Fatalf("perfect match score = %v, want 1", h1.Score)
	}
	if h1.Explanation.Coverage != 1 {
		t.Fatalf("coverage = %v, want 1", h1.Explanation.Coverage)
	}
	if len(h1.Explanation.Components) != len(componentOrder) {
		t.Fatalf("expected %d score components, got %d", len(componentOrder), len(h1.Explanation.Components))
	}
	if len(h1.Explanation.Missing) != 0 {
		t.Fatalf("unexpected missing: %v", h1.Explanation.Missing)
	}
	seen := map[string]bool{}
	sumWeights, sumContrib := 0.0, 0.0
	for _, c := range h1.Explanation.Components {
		seen[c.Name] = true
		if !c.Available {
			t.Errorf("component %q must be available", c.Name)
		}
		sumWeights += c.Weight
		sumContrib += c.Contribution
		if c.Contribution > c.Weight+1e-9 {
			t.Errorf("component %q contribution %v > weight %v", c.Name, c.Contribution, c.Weight)
		}
	}
	for _, name := range componentOrder {
		if !seen[name] {
			t.Errorf("component %q missing from explanation", name)
		}
	}
	if math.Abs(sumWeights-1) > 1e-6 {
		t.Fatalf("component weights sum = %v, want 1", sumWeights)
	}
	if math.Abs(sumContrib-h1.Score) > 1e-6 {
		t.Fatalf("sum of contributions %v != score %v", sumContrib, h1.Score)
	}
	if h1.Score <= 0 || h1.Score > 1 {
		t.Fatalf("score out of range: %v", h1.Score)
	}
}

func TestScoreCloserIsHigher(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subj := apartmentSubject()
	near := fullApartment("near", ref)
	near.Lat, near.Lon = ptrFloat(55.751), ptrFloat(37.621)
	far := fullApartment("far", ref)
	far.Lat, far.Lon = ptrFloat(55.90), ptrFloat(37.90)
	hn := ScoreObservation(&near, subj, ref)
	hf := ScoreObservation(&far, subj, ref)
	if hn.Score <= hf.Score {
		t.Fatalf("closer observation must score higher: near=%v far=%v", hn.Score, hf.Score)
	}
	if hn.Score > hn.Explanation.Coverage+1e-9 {
		t.Fatalf("score %v cannot exceed coverage %v", hn.Score, hn.Explanation.Coverage)
	}
}

func TestScoreAreaCloserIsHigher(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subj := apartmentSubject()
	closeO := fullApartment("close", ref)
	closeO.AreaM2 = mustDec("61")
	off := fullApartment("off", ref)
	off.AreaM2 = mustDec("120")
	hc := ScoreObservation(&closeO, subj, ref)
	ho := ScoreObservation(&off, subj, ref)
	if hc.Score <= ho.Score {
		t.Fatalf("area-close must score higher: %v vs %v", hc.Score, ho.Score)
	}
}

func TestScoreRoomsMatchHigher(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subj := apartmentSubject()
	match := fullApartment("match", ref)
	mismatch := fullApartment("mismatch", ref)
	mismatch.Rooms = ptrInt(4)
	hm := ScoreObservation(&match, subj, ref)
	hx := ScoreObservation(&mismatch, subj, ref)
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
			if c.Weight != round4(weightProfiles["apartment"]["rooms"]) || c.Value != 1 || !c.Available {
				t.Fatalf("rooms component: %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("rooms component is missing")
	}
}

// Отсутствие данных не должно давать более высокий score, чем известное
// несовпадение: иначе «пустой» аналог ранжировался бы выше проверяемого.
func TestMissingDataNeverBeatsKnownMismatch(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subj := apartmentSubject()

	// Этаж: у A данных нет, у B известное несовпадение (9/16 против 5/9).
	missingFloor := fullApartment("no-floor", ref)
	missingFloor.Floor, missingFloor.FloorsTotal = nil, nil
	wrongFloor := fullApartment("wrong-floor", ref)
	wrongFloor.Floor, wrongFloor.FloorsTotal = ptrInt(9), ptrInt(16)
	hm := ScoreObservation(&missingFloor, subj, ref)
	hw := ScoreObservation(&wrongFloor, subj, ref)
	if hw.Score < hm.Score {
		t.Fatalf("known floor mismatch (%v) must not score below missing floor (%v)", hw.Score, hm.Score)
	}
	if hm.Explanation.GeoMode == "" {
		t.Fatal("geo mode must be set")
	}
	foundMissing := false
	for _, c := range hm.Explanation.Components {
		if c.Name == "floor" {
			foundMissing = true
			if c.Available || c.Value != 0 || c.Contribution != 0 {
				t.Fatalf("missing floor component must be available=false, value=0: %+v", c)
			}
			if !strings.Contains(c.Detail, "нет данных") {
				t.Fatalf("missing floor detail must say нет данных: %q", c.Detail)
			}
			if c.Weight == 0 {
				t.Fatalf("missing floor must keep its weight in denominator")
			}
		}
	}
	if !foundMissing {
		t.Fatal("floor component missing")
	}
	if len(hm.Explanation.Missing) == 0 {
		t.Fatal("missing criteria must be listed in explanation.missing")
	}

	// География: у A нет координат, у B известное далёкое расстояние.
	missingGeo := fullApartment("no-geo", ref)
	missingGeo.Lat, missingGeo.Lon = nil, nil
	farGeo := fullApartment("far-geo", ref)
	farGeo.Lat, farGeo.Lon = ptrFloat(56.5), ptrFloat(38.5)
	hg := ScoreObservation(&missingGeo, subj, ref)
	hf := ScoreObservation(&farGeo, subj, ref)
	if hf.Score < hg.Score {
		t.Fatalf("known far geo (%v) must not score below missing geo (%v)", hf.Score, hg.Score)
	}
	if hg.DistanceM != nil {
		t.Fatalf("distance must be nil without coordinates, got %v", *hg.DistanceM)
	}
	if hg.Explanation.GeoMode != "unavailable" {
		t.Fatalf("geo mode = %q, want unavailable", hg.Explanation.GeoMode)
	}
}

func TestMissingCriteriaKeepWeightInDenominator(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subj := apartmentSubject()
	o := fullApartment("partial", ref)
	// В данных сейчас нет year_built/condition — имитируем отсутствие.
	o.YearBuilt, o.Condition = nil, ""
	h := ScoreObservation(&o, subj, ref)
	if h.Score >= 1 {
		t.Fatalf("missing criteria must reduce score: %v", h.Score)
	}
	wantCoverage := 1.0 - weightProfiles["apartment"]["year"] - weightProfiles["apartment"]["condition"]
	if math.Abs(h.Explanation.Coverage-wantCoverage) > 1e-3 {
		t.Fatalf("coverage = %v, want ~%v", h.Explanation.Coverage, wantCoverage)
	}
	if h.Score >= h.Explanation.Coverage {
		t.Fatalf("score %v must not exceed coverage %v (missing criteria must not be redistributed)", h.Score, h.Explanation.Coverage)
	}
	if len(h.Explanation.Missing) != 2 {
		t.Fatalf("missing = %v, want year+condition", h.Explanation.Missing)
	}
	for _, c := range h.Explanation.Components {
		if c.Name == "year" || c.Name == "condition" {
			if c.Available || c.Value != 0 {
				t.Fatalf("%s must be unavailable with value 0: %+v", c.Name, c)
			}
		}
	}
}

func TestScoreFloorYearBuildingCondition(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subj := apartmentSubject()

	// Этаж: ближе — выше.
	same := fullApartment("same-floor", ref)
	near := fullApartment("near-floor", ref)
	near.Floor = ptrInt(6)
	far := fullApartment("far-floor", ref)
	far.Floor = ptrInt(12)
	hSame := ScoreObservation(&same, subj, ref)
	hNear := ScoreObservation(&near, subj, ref)
	hFar := ScoreObservation(&far, subj, ref)
	if !(hSame.Score > hNear.Score && hNear.Score > hFar.Score) {
		t.Fatalf("floor closeness order broken: %v %v %v", hSame.Score, hNear.Score, hFar.Score)
	}

	// Год: |Δ|=15 → value ≈ 0.5 (half-life 15 лет).
	sameYear := fullApartment("same-year", ref)
	diffYear := fullApartment("diff-year", ref)
	diffYear.YearBuilt = ptrInt(2020)
	hy := ScoreObservation(&diffYear, subj, ref)
	for _, c := range hy.Explanation.Components {
		if c.Name == "year" {
			if math.Abs(c.Value-0.5) > 0.001 {
				t.Fatalf("year value at |Δ|=15 = %v, want 0.5", c.Value)
			}
		}
	}
	if hy.Score >= hSame.Score {
		t.Fatalf("different year must score lower")
	}
	_ = sameYear

	// Материал стен: «Кирпич» и «Кирпичный» — один материал; панельный — другой.
	brick := fullApartment("brick", ref)
	brick.WallMaterial = "Кирпичный"
	subjBrick := subj
	subjBrick.WallMaterial = "Кирпич"
	hb := ScoreObservation(&brick, subjBrick, ref)
	for _, c := range hb.Explanation.Components {
		if c.Name == "building" && (c.Value != 1 || !c.Available) {
			t.Fatalf("Кирпич vs Кирпичный must match: %+v", c)
		}
	}
	panel := fullApartment("panel", ref)
	panel.WallMaterial = "Панельный"
	hp := ScoreObservation(&panel, subjBrick, ref)
	if hp.Score >= hb.Score {
		t.Fatalf("different wall material must score lower")
	}

	// Состояние: совпадение выше несовпадения.
	badCond := fullApartment("bad-cond", ref)
	badCond.Condition = "требует ремонта"
	hBad := ScoreObservation(&badCond, subj, ref)
	if hBad.Score >= hSame.Score {
		t.Fatalf("different condition must score lower")
	}
}

func TestScoreRecencyUsesPublicationDate(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subj := apartmentSubject()
	recent := fullApartment("recent", ref)
	oldPub := ref.AddDate(0, 0, -360)
	old := fullApartment("old", ref)
	old.PublishedAt = &oldPub
	old.ObservedAt = ref // наблюдалось сегодня, но опубликовано год назад
	hr := ScoreObservation(&recent, subj, ref)
	ho := ScoreObservation(&old, subj, ref)
	if hr.Score <= ho.Score {
		t.Fatalf("recent publication must score higher: recent=%v old=%v", hr.Score, ho.Score)
	}
	for _, c := range ho.Explanation.Components {
		if c.Name == "recency" {
			if !strings.Contains(c.Detail, "публикация") {
				t.Fatalf("recency detail must mention publication date: %q", c.Detail)
			}
			if math.Abs(c.Value-0.25) > 0.01 {
				t.Fatalf("360 days old → value ≈ 0.25, got %v", c.Value)
			}
		}
	}
	// Без published_at используется observed_at.
	noPub := fullApartment("no-pub", ref)
	noPub.PublishedAt = nil
	noPub.ObservedAt = ref.AddDate(0, 0, -180)
	hn := ScoreObservation(&noPub, subj, ref)
	for _, c := range hn.Explanation.Components {
		if c.Name == "recency" {
			if math.Abs(c.Value-0.5) > 0.01 {
				t.Fatalf("180 days observed → value ≈ 0.5, got %v", c.Value)
			}
			if !strings.Contains(c.Detail, "наблюдение") {
				t.Fatalf("recency detail must mention observation date: %q", c.Detail)
			}
		}
	}
}

func TestScoreCompleteness(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subj := apartmentSubject()
	full := fullApartment("full", ref)
	sparse := fullApartment("sparse", ref)
	sparse.PublishedAt = nil
	sparse.Rooms = nil
	sparse.Floor = nil
	sparse.FloorsTotal = nil
	sparse.YearBuilt = nil
	sparse.WallMaterial = ""
	sparse.Condition = ""
	hFull := ScoreObservation(&full, subj, ref)
	hSparse := ScoreObservation(&sparse, subj, ref)
	getCompl := func(h domain.SearchHit) domain.ScoreComponent {
		for _, c := range h.Explanation.Components {
			if c.Name == "completeness" {
				return c
			}
		}
		t.Fatal("completeness component missing")
		return domain.ScoreComponent{}
	}
	cf, cs := getCompl(hFull), getCompl(hSparse)
	if cf.Value != 1 {
		t.Fatalf("full completeness = %v, want 1", cf.Value)
	}
	if cs.Value >= cf.Value || cs.Value <= 0 {
		t.Fatalf("sparse completeness = %v, want in (0,1)", cs.Value)
	}
	if hSparse.Score >= hFull.Score {
		t.Fatalf("sparse must score lower")
	}
	if !strings.Contains(cs.Detail, "нет:") {
		t.Fatalf("completeness detail must list missing fields: %q", cs.Detail)
	}
}

func TestScoreByCategoryProfile(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	// Земля: комнаты/этаж не применяются (weight 0), профиль land.
	landSubject := Subject{Lat: ptrFloat(52.3), Lon: ptrFloat(104.3), AreaM2: mustDec("1000"),
		PropertyType: "land", RadiusM: 5000}
	land := domain.Observation{
		ObservationID: "land-1", ListingID: "l-land-1", PropertyType: "land",
		ObservedAt: ref, Lat: ptrFloat(52.31), Lon: ptrFloat(104.31), AreaM2: mustDec("1000"),
		Price: mustDec("1500000"), PricePerM2: mustDec("1500"),
	}
	h := ScoreObservation(&land, landSubject, ref)
	if h.Explanation.Profile != "land" {
		t.Fatalf("profile = %q, want land", h.Explanation.Profile)
	}
	for _, c := range h.Explanation.Components {
		switch c.Name {
		case "rooms", "floor", "building":
			if c.Weight != 0 || c.Available {
				t.Fatalf("land %s must be not applicable (weight 0, available false): %+v", c.Name, c)
			}
			if !strings.Contains(c.Detail, "не применяется") {
				t.Fatalf("land %s detail: %q", c.Name, c.Detail)
			}
		}
	}
	// У земли доля geo+area+recency+completeness должна быть определяющей.
	if weightProfiles["land"]["geo"]+weightProfiles["land"]["area"] < 0.55 {
		t.Fatalf("land geo+area weight too low")
	}

	// Помещение/гараж: профиль garage для parking.
	parkingSubject := Subject{PropertyType: "parking"}
	if p, _ := profileFor("parking"); p != "garage" {
		t.Fatalf("parking profile = %q, want garage", p)
	}
	_ = parkingSubject
	if p, _ := profileFor(""); p != "other" {
		t.Fatalf("empty property type profile = %q, want other", p)
	}
}

func TestWeightOverrides(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subj := apartmentSubject()
	// Переопределение заменяет вес указанного критерия; остальные веса
	// профиля сохраняются. Обнуляем остальные, чтобы score = value(area).
	subj.Weights = map[string]float64{"geo": 0, "area": 100, "rooms": 0, "type": 0, "floor": 0,
		"year": 0, "building": 0, "condition": 0, "recency": 0, "completeness": 0}
	o := fullApartment("area-only", ref)
	o.AreaM2 = mustDec("120") // |Δ|/60 = 1 → value 0.5
	h := ScoreObservation(&o, subj, ref)
	if h.Score != 0.5 {
		t.Fatalf("area-only score = %v, want 0.5; weights=%v", h.Score, h.Explanation.Weights)
	}
	sum := 0.0
	for _, c := range h.Explanation.Components {
		sum += c.Weight
		if c.Name != "area" && c.Weight != 0 {
			t.Fatalf("override: %s weight = %v, want 0", c.Name, c.Weight)
		}
	}
	if math.Abs(sum-1) > 1e-6 {
		t.Fatalf("weights sum = %v, want 1", sum)
	}
	if h.Explanation.Coverage != 1 {
		t.Fatalf("coverage = %v, want 1 (only area weighted and known)", h.Explanation.Coverage)
	}
}

func TestScoreMissingGeoAndAreaNotInflated(t *testing.T) {
	ref := time.Now().UTC()
	o := obs("nogeo", 0, 0, "50", "100000", ref.AddDate(0, 0, -5))
	o.Lat, o.Lon = nil, nil
	subj := Subject{Lat: ptrFloat(55.75), Lon: ptrFloat(37.62), RadiusM: 1000}
	h := ScoreObservation(&o, subj, ref)
	if h.DistanceM != nil {
		t.Fatalf("distance must be nil without coordinates")
	}
	if h.Explanation.GeoMode != "unavailable" {
		t.Fatalf("geo mode = %q", h.Explanation.GeoMode)
	}
	if h.Score <= 0 || h.Score > 1 {
		t.Fatalf("score out of range: %v", h.Score)
	}
	if h.Explanation.Coverage >= 1 {
		t.Fatalf("coverage must be <1 without geo/area/rooms: %v", h.Explanation.Coverage)
	}
	// Без subject.property_type — профиль other, type недоступен.
	if h.Explanation.Profile != "other" {
		t.Fatalf("profile = %q, want other", h.Explanation.Profile)
	}
}

func TestSortHitsModes(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	mk := func(id string, score float64, price, area, ppm string, observed time.Time) domain.SearchHit {
		h := domain.SearchHit{Observation: obs(id, 0, 0, area, ppm, observed), Score: score}
		h.Observation.PropertyType = "apartment"
		if price != "" {
			h.Observation.Price = mustDec(price)
		}
		if area != "" {
			h.Observation.AreaM2 = mustDec(area)
		}
		if ppm != "" {
			h.Observation.PricePerM2 = mustDec(ppm)
		}
		return h
	}
	newHits := func() []domain.SearchHit {
		return []domain.SearchHit{
			mk("b", 0.5, "200000", "50", "4000", ref.AddDate(0, 0, -2)),
			mk("a", 0.9, "100000", "40", "2500", ref.AddDate(0, 0, -1)),
			mk("c", 0.1, "", "", "", ref.AddDate(0, 0, -3)),
			mk("d", 0.5, "100000", "60", "1600", ref.AddDate(0, 0, -1)),
		}
	}
	cases := []struct {
		mode string
		want []string
	}{
		// b и d — score 0.5; tie-break relevance — observed_at DESC (d свежее b).
		{"relevance", []string{"a", "d", "b", "c"}},
		{"score_desc", []string{"a", "d", "b", "c"}},
		{"observed_at_desc", []string{"a", "d", "b", "c"}},
		{"observed_at_asc", []string{"c", "b", "a", "d"}},
		{"price_asc", []string{"a", "d", "b", "c"}},
		{"price_desc", []string{"b", "a", "d", "c"}},
		{"area_asc", []string{"a", "b", "d", "c"}},
		{"area_desc", []string{"d", "b", "a", "c"}},
		{"price_per_m2_asc", []string{"d", "a", "b", "c"}},
		{"price_per_m2_desc", []string{"b", "a", "d", "c"}},
	}
	for _, c := range cases {
		hits := newHits()
		sortHits(hits, c.mode)
		if got := ids(hits); strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("mode %s: got %v, want %v", c.mode, got, c.want)
		}
	}
}

func ids(hits []domain.SearchHit) []string {
	out := make([]string, len(hits))
	for i := range hits {
		out[i] = hits[i].Observation.ObservationID
	}
	return out
}

func allPaginationModes() []string {
	return []string{
		"relevance", "observed_at_asc", "observed_at_desc",
		"price_asc", "price_desc", "area_asc", "area_desc",
		"price_per_m2_asc", "price_per_m2_desc", "distance_asc",
	}
}

func paginationHits() []domain.SearchHit {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	hits := []domain.SearchHit{
		{Observation: obs("o05", 0, 0, "50", "200000", ref.AddDate(0, 0, -2)), Score: 0.5, DistanceM: ptrFloat(100)},
		{Observation: obs("o01", 0, 0, "40", "100000", ref.AddDate(0, 0, -1)), Score: 0.9, DistanceM: ptrFloat(300)},
		{Observation: obs("o03", 0, 0, "50", "", ref.AddDate(0, 0, -3)), Score: 0.1},
		{Observation: obs("o02", 0, 0, "60", "100000", ref.AddDate(0, 0, -2)), Score: 0.5, DistanceM: ptrFloat(100)},
		{Observation: obs("o04", 0, 0, "", "150000", ref.AddDate(0, 0, -1)), Score: 0.7, DistanceM: ptrFloat(50)},
		{Observation: obs("o06", 0, 0, "50", "100000", ref.AddDate(0, 0, -4)), Score: 0.5, DistanceM: ptrFloat(100)},
	}
	hits[0].Observation.Price = mustDec("200000")
	hits[1].Observation.Price = mustDec("100000")
	hits[2].Observation.Price = nil
	hits[3].Observation.Price = mustDec("100000")
	hits[4].Observation.Price = mustDec("100000")
	hits[5].Observation.Price = mustDec("100000")
	hits[2].Observation.PricePerM2 = nil
	hits[4].Observation.PricePerM2 = nil
	hits[3].Observation.AreaM2 = mustDec("60")
	return hits
}

// TestCursorPaginationAllSortModes — для каждого режима сортировки keyset-
// курсор отдаёт все элементы без дублей и потерь, с сохранением порядка.
func TestCursorPaginationAllSortModes(t *testing.T) {
	now := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)
	for _, mode := range allPaginationModes() {
		t.Run(mode, func(t *testing.T) {
			hits := paginationHits()
			sortHits(hits, mode)
			seen := map[string]bool{}
			page := hits
			var cursor Cursor
			for pageNo := 0; pageNo < 20; pageNo++ {
				if pageNo > 0 {
					page = dropBeforeCursor(hits, mode, cursor)
					if len(page) == 0 {
						break
					}
				}
				limit := 2
				if len(page) < limit {
					limit = len(page)
				}
				batch := page[:limit]
				for i := range batch {
					id := batch[i].Observation.ObservationID
					if seen[id] {
						t.Fatalf("duplicate across pages: %s (page %d)", id, pageNo)
					}
					seen[id] = true
					if i > 0 && compareHits(&batch[i-1], &batch[i], mode) > 0 {
						t.Fatalf("page order broken: %s > %s", batch[i-1].Observation.ObservationID, id)
					}
				}
				last := batch[len(batch)-1]
				cursor = newCursor("hash", now, mode, last)
				decoded, err := DecodeCursor(EncodeCursor(cursor))
				if err != nil {
					t.Fatalf("decode cursor: %v", err)
				}
				if decoded.ObsID != last.Observation.ObservationID || decoded.Sort != mode {
					t.Fatalf("cursor round trip lost data: %+v", decoded)
				}
				cursor = decoded
			}
			if len(seen) != len(hits) {
				t.Fatalf("pagination lost items: seen %d of %d", len(seen), len(hits))
			}
		})
	}
}

func TestCursorRoundTripAndFilterBinding(t *testing.T) {
	c := Cursor{FilterHash: "abc", ObsID: "x", SnapshotMS: time.Now().UnixMilli(), Sort: "price_asc", Price: "100.00"}
	raw := EncodeCursor(c)
	decoded, err := DecodeCursor(raw)
	if err != nil || decoded.FilterHash != "abc" || decoded.Price != "100.00" || decoded.Sort != "price_asc" {
		t.Fatalf("decode: %v %+v", err, decoded)
	}
	if _, err := DecodeCursor("not-base64!!"); err == nil {
		t.Fatal("invalid cursor must fail")
	}
	// Курсор старой версии отклоняется.
	old := EncodeCursor(Cursor{FilterHash: "abc", ObsID: "x"})
	old = strings.Replace(old, "eyJ2Ijoy", "eyJ2Ijox", 1)
	if _, err := DecodeCursor(old); err == nil {
		t.Fatal("cursor version 1 must be rejected")
	}
	if _, err := DecodeCursor(""); err != nil {
		t.Fatalf("empty cursor must be allowed: %v", err)
	}
}

func TestHashFiltersStableAndDistinct(t *testing.T) {
	base := domain.SearchRequest{
		Domain:    "real_estate",
		ScopeKeys: []string{"system", "tenant:11111111-1111-1111-1111-111111111111"},
		Filters:   domain.SearchFilter{PropertyType: "apartment"},
		Sort:      []string{"relevance"},
	}
	subj := Subject{PropertyType: "apartment", RadiusM: 1000}
	h1, err := hashFilters(base, subj)
	if err != nil {
		t.Fatal(err)
	}
	h2, _ := hashFilters(base, subj)
	if h1 != h2 {
		t.Fatal("filter hash must be stable")
	}
	other := base
	other.Filters.PropertyType = "house"
	h3, _ := hashFilters(other, subj)
	if h1 == h3 {
		t.Fatal("different filters must have different hashes")
	}
	// Subject и веса входят в хеш курсора: их смена меняет порядок/score.
	subjArea := subj
	subjArea.AreaM2 = mustDec("60")
	h4, _ := hashFilters(base, subjArea)
	if h1 == h4 {
		t.Fatal("different subject must have different hashes")
	}
	subjWeights := subj
	subjWeights.Weights = map[string]float64{"geo": 2}
	h5, _ := hashFilters(base, subjWeights)
	if h1 == h5 {
		t.Fatal("different weights must have different hashes")
	}
}

func TestBuildRequestAllowlistAndValidation(t *testing.T) {
	s := &Service{}
	str := func(v string) *string { return &v }
	limit := 10

	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"valid", Request{Domain: "real_estate", Filters: Filters{PropertyType: str("квартира")}, Limit: limit}, true},
		{"valid extended", Request{Domain: "real_estate", Limit: limit, Filters: Filters{
			District: str("Ленинский"), Address: str("Ленина"), Metro: str("Павелецкая"),
			WallMaterial: str("Панельный"), MarketSegment: str("вторичка"),
			PricePerM2Min: mustDec("100000"), AreaLivingMin: mustDec("20"),
			RoomsMin: ptrInt(1), RoomsMax: ptrInt(3), FloorMin: ptrInt(1), FloorsTotalMax: ptrInt(25),
			QualityMin: ptrInt(70), HasAnomalies: ptrBool(false), HasCoords: ptrBool(true),
			PublishedFrom: ptrTime(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)),
			LatMin:        ptrFloat(55.5), LatMax: ptrFloat(55.9), LonMin: ptrFloat(37.3), LonMax: ptrFloat(37.9),
		}}, true},
		{"house_type alias", Request{Domain: "real_estate", Limit: limit, Filters: Filters{HouseType: str("Кирпичный")}}, true},
		{"street alias", Request{Domain: "real_estate", Limit: limit, Filters: Filters{Street: str("Ленина")}}, true},
		{"bad domain", Request{Domain: "crypto"}, false},
		{"bad property type", Request{Domain: "real_estate", Filters: Filters{PropertyType: str("starship")}}, false},
		{"bad sort", Request{Domain: "real_estate", Sort: []string{"price; DROP TABLE"}}, false},
		{"limit too big", Request{Domain: "real_estate", Limit: 1000}, false},
		{"bad radius", Request{Domain: "real_estate", Filters: Filters{Lat: ptrFloat(55), Lon: ptrFloat(37), RadiusM: intPtr(999999)}}, false},
		{"radius without coords", Request{Domain: "real_estate", Filters: Filters{RadiusM: ptrInt(1000)}}, false},
		{"half coords", Request{Domain: "real_estate", Filters: Filters{Lat: ptrFloat(55)}}, false},
		{"price range inverted", Request{Domain: "real_estate", Filters: Filters{PriceMin: mustDec("10"), PriceMax: mustDec("5")}}, false},
		{"ppm range inverted", Request{Domain: "real_estate", Filters: Filters{PricePerM2Min: mustDec("10"), PricePerM2Max: mustDec("5")}}, false},
		{"living range inverted", Request{Domain: "real_estate", Filters: Filters{AreaLivingMin: mustDec("10"), AreaLivingMax: mustDec("5")}}, false},
		{"bad rooms", Request{Domain: "real_estate", Filters: Filters{RoomsMin: ptrInt(3), RoomsMax: ptrInt(1)}}, false},
		{"bad rooms high", Request{Domain: "real_estate", Filters: Filters{RoomsMax: ptrInt(1000)}}, false},
		{"bad floor", Request{Domain: "real_estate", Filters: Filters{FloorMin: ptrInt(-1)}}, false},
		{"bad quality", Request{Domain: "real_estate", Filters: Filters{QualityMin: ptrInt(101)}}, false},
		{"bad min score", Request{Domain: "real_estate", Filters: Filters{MinScore: ptrFloat(1.5)}}, false},
		{"bad market segment", Request{Domain: "real_estate", Filters: Filters{MarketSegment: str("элитка")}}, false},
		{"bad bbox partial", Request{Domain: "real_estate", Filters: Filters{LatMin: ptrFloat(55)}}, false},
		{"bad bbox order", Request{Domain: "real_estate", Filters: Filters{LatMin: ptrFloat(56), LatMax: ptrFloat(55), LonMin: ptrFloat(37), LonMax: ptrFloat(38)}}, false},
		{"bad bbox latitude", Request{Domain: "real_estate", Filters: Filters{LatMin: ptrFloat(-91), LatMax: ptrFloat(55), LonMin: ptrFloat(37), LonMax: ptrFloat(38)}}, false},
		{"same wall and house_type", Request{Domain: "real_estate", Limit: limit, Filters: Filters{WallMaterial: str("Панельный"), HouseType: str("Панельный")}}, true},
		{"conflicting wall and house_type", Request{Domain: "real_estate", Filters: Filters{WallMaterial: str("Панельный"), HouseType: str("Кирпичный")}}, false},
		{"conflicting address and street", Request{Domain: "real_estate", Filters: Filters{Address: str("Ленина"), Street: str("Мира")}}, false},
		{"published inverted", Request{Domain: "real_estate", Filters: Filters{PublishedFrom: ptrTime(time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)), PublishedTo: ptrTime(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))}}, false},
		{"deviation without reference", Request{Domain: "real_estate", Filters: Filters{PriceDeviationPct: ptrFloat(10)}}, false},
		{"deviation bad pct", Request{Domain: "real_estate", Filters: Filters{PriceDeviationPct: ptrFloat(150), PriceMax: mustDec("100")}}, false},
		{"distance sort without coords", Request{Domain: "real_estate", Sort: []string{"distance_asc"}}, false},
		{"distance sort with coords", Request{Domain: "real_estate", Sort: []string{"distance_asc"}, Subject: &SubjectInput{Lat: ptrFloat(55.75), Lon: ptrFloat(37.62)}}, true},
		{"bad weight name", Request{Domain: "real_estate", Weights: map[string]float64{"magic": 1}}, false},
		{"bad weight value", Request{Domain: "real_estate", Weights: map[string]float64{"geo": -1}}, false},
		{"all zero weights", Request{Domain: "real_estate", Weights: map[string]float64{"geo": 0, "area": 0, "rooms": 0, "type": 0, "floor": 0, "year": 0, "building": 0, "condition": 0, "recency": 0, "completeness": 0}}, false},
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

func ptrTime(t time.Time) *time.Time { return &t }

func intPtr(v int) *int { return &v }

func TestBuildRequestNormalizesAndMapsExtendedFilters(t *testing.T) {
	s := &Service{}
	req := Request{Domain: "real_estate", Limit: 10, Filters: Filters{
		PropertyType: ptrStr("квартира"), DealType: ptrStr("продажа"),
		RegionCode: ptrStr("  иркутская область "), City: ptrStr(" Иркутск "),
		District: ptrStr(" Октябрьский "), Address: ptrStr(" Ленина "),
		Metro: ptrStr(" Павелецкая "), WallMaterial: ptrStr(" Панельный "),
		HouseType: ptrStr(" панельный "), MarketSegment: ptrStr(" Новостройка "),
		PricePerM2Min: mustDec("100000"), PricePerM2Max: mustDec("300000"),
		AreaLivingMin: mustDec("20"), AreaLivingMax: mustDec("40"),
		AreaKitchenMin: mustDec("8"), QualityMin: ptrInt(70),
		RoomsMin: ptrInt(1), RoomsMax: ptrInt(3), FloorMin: ptrInt(2), FloorMax: ptrInt(9),
		FloorsTotalMin: ptrInt(5), FloorsTotalMax: ptrInt(25),
		HasPriceCut: ptrBool(true), HasAnomalies: ptrBool(false), HasCoords: ptrBool(true), AreaValid: ptrBool(true),
		LatMin: ptrFloat(52.2), LatMax: ptrFloat(52.4), LonMin: ptrFloat(104.2), LonMax: ptrFloat(104.4),
		MinScore: ptrFloat(0.5),
	}}
	dr, err := s.buildRequest(req, []string{"system"})
	if err != nil {
		t.Fatalf("buildRequest: %v", err)
	}
	f := dr.Filters
	if f.PropertyType != "apartment" || f.DealType != "sale" {
		t.Fatalf("normalized type/deal: %q/%q", f.PropertyType, f.DealType)
	}
	if f.RegionCode != "ИРКУТСКАЯ ОБЛАСТЬ" {
		t.Fatalf("region = %q", f.RegionCode)
	}
	if f.City != "Иркутск" || f.District != "Октябрьский" || f.Address != "Ленина" || f.Metro != "Павелецкая" {
		t.Fatalf("trim: %+v", f)
	}
	if f.WallMaterial != "панельный" {
		t.Fatalf("wall = %q (house_type normalized case kept as given)", f.WallMaterial)
	}
	if f.MarketSegment != "new" {
		t.Fatalf("segment = %q", f.MarketSegment)
	}
	if f.LatMin == nil || *f.LonMax != 104.4 {
		t.Fatalf("bbox not mapped: %+v", f)
	}
	if f.HasPriceCut == nil || !*f.HasPriceCut || f.HasAnomalies == nil || *f.HasAnomalies || f.MinScore == nil || *f.MinScore != 0.5 {
		t.Fatalf("bool/min_score not mapped: %+v", f)
	}
	if f.HasPriceCut == nil || f.HasCoords == nil || f.AreaValid == nil {
		t.Fatalf("bool filters lost")
	}
}

func TestPriceDeviationSemantics(t *testing.T) {
	s := &Service{}
	// 1) От середины price_min/price_max: 10M..20M → ref 15M, ±10% → 13.5M..16.5M.
	dr, err := s.buildRequest(Request{Domain: "real_estate", Filters: Filters{
		PriceMin: mustDec("10000000"), PriceMax: mustDec("20000000"), PriceDeviationPct: ptrFloat(10),
	}}, []string{"system"})
	if err != nil {
		t.Fatalf("buildRequest: %v", err)
	}
	if dr.Filters.PriceMin.String() != "13500000" || dr.Filters.PriceMax.String() != "16500000" {
		t.Fatalf("deviation from midpoint: %v..%v", dr.Filters.PriceMin, dr.Filters.PriceMax)
	}
	if dr.Filters.PriceDeviationPct == nil || *dr.Filters.PriceDeviationPct != 10 {
		t.Fatalf("deviation pct not stored")
	}
	// 2) От subject.price: 10M ±5% → 9.5M..10.5M; пересекается с price_max=10.2M.
	dr, err = s.buildRequest(Request{Domain: "real_estate", Filters: Filters{
		PriceMax: mustDec("10200000"), PriceDeviationPct: ptrFloat(5),
	}, Subject: &SubjectInput{Price: mustDec("10000000")}}, []string{"system"})
	if err != nil {
		t.Fatalf("buildRequest subject ref: %v", err)
	}
	if dr.Filters.PriceMin.String() != "9500000" || dr.Filters.PriceMax.String() != "10200000" {
		t.Fatalf("deviation from subject: %v..%v", dr.Filters.PriceMin, dr.Filters.PriceMax)
	}
	// 3) Нулевая погрешность — точное значение.
	dr, err = s.buildRequest(Request{Domain: "real_estate", Filters: Filters{
		PriceDeviationPct: ptrFloat(0),
	}, Subject: &SubjectInput{Price: mustDec("10000000")}}, []string{"system"})
	if err != nil {
		t.Fatalf("buildRequest zero deviation: %v", err)
	}
	if dr.Filters.PriceMin.String() != "10000000" || dr.Filters.PriceMax.String() != "10000000" {
		t.Fatalf("zero deviation: %v..%v", dr.Filters.PriceMin, dr.Filters.PriceMax)
	}
	// 4) Пустой диапазон после пересечения — ошибка.
	_, err = s.buildRequest(Request{Domain: "real_estate", Filters: Filters{
		PriceMax: mustDec("5000000"), PriceDeviationPct: ptrFloat(5),
	}, Subject: &SubjectInput{Price: mustDec("10000000")}}, []string{"system"})
	if err == nil {
		t.Fatal("empty range after deviation must fail")
	}
}

func TestBuildSubjectValidationAndFallback(t *testing.T) {
	// Fallback: координаты/тип/радиус из фильтров.
	subj, err := buildSubject(Request{
		Filters: Filters{Lat: ptrFloat(55.75), Lon: ptrFloat(37.62), RadiusM: ptrInt(2500), PropertyType: ptrStr("квартира")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if subj.Lat == nil || subj.RadiusM != 2500 || subj.PropertyType != "apartment" {
		t.Fatalf("fallback subject: %+v", subj)
	}
	if subj.RadiusM == 0 || subj.RadiusM != 2500 {
		t.Fatalf("radius fallback: %+v", subj)
	}
	// Явный subject перекрывает фильтры; пустой радиус → 1000.
	subj, err = buildSubject(Request{
		Filters: Filters{Lat: ptrFloat(55.75), Lon: ptrFloat(37.62), RadiusM: ptrInt(2500)},
		Subject: &SubjectInput{AreaM2: mustDec("60"), Rooms: ptrInt(2), Floor: ptrInt(5), FloorsTotal: ptrInt(9),
			YearBuilt: ptrInt(2005), WallMaterial: ptrStr(" Панельный "), Condition: ptrStr("хорошее"), Price: mustDec("9000000")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if subj.WallMaterial != "Панельный" || subj.YearBuilt == nil || *subj.YearBuilt != 2005 || subj.Price == nil {
		t.Fatalf("subject fields: %+v", subj)
	}
	bad := []*SubjectInput{
		{Lat: ptrFloat(55.75)},
		{AreaM2: mustDec("0")},
		{Price: mustDec("-1")},
		{Rooms: ptrInt(101)},
		{Floor: ptrInt(-1)},
		{YearBuilt: ptrInt(1000)},
		{PropertyType: ptrStr("starship")},
	}
	for i, in := range bad {
		if _, err := buildSubject(Request{Subject: in}); err == nil {
			t.Errorf("case %d: expected validation error", i)
		}
	}
}

func TestSortModeOf(t *testing.T) {
	if got := sortModeOf(nil); got != "relevance" {
		t.Fatalf("default sort = %q", got)
	}
	if got := sortModeOf([]string{"score_desc"}); got != "relevance" {
		t.Fatalf("score_desc = %q", got)
	}
	if got := sortModeOf([]string{"relevance", "price_asc"}); got != "price_asc" {
		t.Fatalf("legacy multi-sort = %q", got)
	}
	if got := sortModeOf([]string{"distance_asc"}); got != "distance_asc" {
		t.Fatalf("distance = %q", got)
	}
}

func TestDistanceSortNilLastAndCursor(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	hits := []domain.SearchHit{
		{Observation: obs("far", 0, 0, "50", "100000", ref), DistanceM: ptrFloat(500)},
		{Observation: obs("none", 0, 0, "50", "100000", ref)},
		{Observation: obs("near", 0, 0, "50", "100000", ref), DistanceM: ptrFloat(100)},
		{Observation: obs("mid", 0, 0, "50", "100000", ref), DistanceM: ptrFloat(100)},
	}
	sortHits(hits, "distance_asc")
	// near и mid на одном расстоянии 100 м → tie-break observation_id ASC.
	want := []string{"mid", "near", "far", "none"}
	if got := ids(hits); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("distance order = %v, want %v", got, want)
	}
	cur := newCursor("h", ref, "distance_asc", hits[1]) // mid, distance 100
	rest := dropBeforeCursor(hits, "distance_asc", cur)
	if got := ids(rest); strings.Join(got, ",") != "far,none" {
		t.Fatalf("after mid: %v", got)
	}
	// nil-курсор (последний элемент без расстояния) → пусто.
	cur = newCursor("h", ref, "distance_asc", hits[3])
	if got := dropBeforeCursor(hits, "distance_asc", cur); len(got) != 0 {
		t.Fatalf("after last nil: %v", ids(got))
	}
}

func TestCompletenessFieldsByProfile(t *testing.T) {
	land := completenessFields("land")
	for _, f := range land {
		if f == "rooms" || f == "floor" || f == "wall_material" || f == "condition" {
			t.Fatalf("land completeness must not include %q", f)
		}
	}
	apt := completenessFields("apartment")
	if len(apt) != 10 {
		t.Fatalf("apartment completeness fields = %d, want 10", len(apt))
	}
}

func TestScoreGeographyRadiusClamp(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	subj := apartmentSubject()
	subj.RadiusM = 0 // → minRadiusM=250
	same := fullApartment("same", ref)
	h := ScoreObservation(&same, subj, ref)
	for _, c := range h.Explanation.Components {
		if c.Name == "geo" && !strings.Contains(c.Detail, "250") {
			t.Fatalf("radius clamp not applied: %q", c.Detail)
		}
	}
}

// Компиляционная проверка, что Explanation содержит все критерии и что
// отсутствующие поля не приводят к NaN/Inf в JSON (score конечен).
func TestScoreFiniteForDegenerateInputs(t *testing.T) {
	ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		o    domain.Observation
		subj Subject
	}{
		{"zero values", domain.Observation{ObservationID: "empty"}, Subject{}},
		{"zero area", domain.Observation{ObservationID: "za", AreaM2: mustDec("0")}, Subject{AreaM2: mustDec("0"), PropertyType: "apartment"}},
		{"zero rooms", domain.Observation{ObservationID: "zr", Rooms: ptrInt(0)}, Subject{Rooms: ptrInt(0), PropertyType: "room"}},
	}
	for _, c := range cases {
		h := ScoreObservation(&c.o, c.subj, ref)
		if math.IsNaN(h.Score) || math.IsInf(h.Score, 0) || h.Score < 0 || h.Score > 1 {
			t.Errorf("%s: bad score %v", c.name, h.Score)
		}
		if len(h.Explanation.Components) != len(componentOrder) {
			t.Errorf("%s: components = %d", c.name, len(h.Explanation.Components))
		}
	}
}

// TestUnknownFieldNotAcceptedBySearchDTODocumented — список разрешённых
// сортировок и фильтров синхронизирован с OpenAPI (ручная проверка в
// ANALOG_SEARCH.md); здесь фиксируем, что неподдерживаемые поля не появятся
// в DTO (в search.Filters их нет).
func TestSortAllowlist(t *testing.T) {
	for _, m := range []string{"relevance", "score_desc", "price_asc", "price_desc", "area_asc", "area_desc", "distance_asc", "observed_at_asc", "observed_at_desc", "price_per_m2_asc", "price_per_m2_desc"} {
		if _, ok := allowedSorts[m]; !ok {
			t.Errorf("sort %q missing from allowlist", m)
		}
	}
	if _, ok := allowedSorts["score_asc"]; ok {
		t.Errorf("score_asc must not be allowed")
	}
}

// Legacy-аналитика (FINAL) не должна получать attribute-фильтры/min_score:
// иначе возможны 500/многосекундные запросы. Проверяем явный список.
func TestAnalyticsUnsupportedFilters(t *testing.T) {
	none := domain.SearchFilter{PropertyType: "apartment", RegionCode: "МОСКВА", FloorMin: ptrInt(2), QualityMin: ptrInt(70)}
	if got := analyticsUnsupportedFilters(none); len(got) != 0 {
		t.Fatalf("column filters must be allowed in analytics: %v", got)
	}
	cases := []struct {
		name string
		f    domain.SearchFilter
		want string
	}{
		{"metro", domain.SearchFilter{Metro: "Павелецкая"}, "metro"},
		{"segment", domain.SearchFilter{MarketSegment: "new"}, "market_segment"},
		{"living", domain.SearchFilter{AreaLivingMin: mustDec("15")}, "area_living_*"},
		{"kitchen", domain.SearchFilter{AreaKitchenMax: mustDec("12")}, "area_kitchen_*"},
		{"min_score", domain.SearchFilter{MinScore: ptrFloat(0.5)}, "min_score"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := analyticsUnsupportedFilters(c.f)
			if len(got) != 1 || got[0] != c.want {
				t.Fatalf("got %v, want [%s]", got, c.want)
			}
		})
	}
}

var _ = fmt.Sprintf
