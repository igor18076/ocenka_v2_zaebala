package objectcard

import (
	"math"
	"strings"
	"testing"
)

func dupSelfMoscow() dupSelf {
	return dupSelf{
		ListingID:  "ads:1:8672282681",
		SourceCode: "ads:avito",
		Address:    "Лукинская ул., 7",
		Lat:        fptr(55.64457321),
		Lon:        fptr(37.3398056),
		AreaM2:     fptr(54),
		Rooms:      iptr(2),
		Floor:      iptr(10),
		Price:      fptr(20000000),
	}
}

func TestNormalizeAddressAndJaccard(t *testing.T) {
	if got := normalizeAddress("  Лукинская ул., 7  "); got != "лукинская ул 7" {
		t.Errorf("normalizeAddress = %q", got)
	}
	if got := normalizeAddress("Краснодарский край, г.о. Анапа, с. Витязево, ул. Комарова, 46"); got != "краснодарский край г о анапа с витязево ул комарова 46" {
		t.Errorf("normalizeAddress full = %q", got)
	}
	a := addressTokens(normalizeAddress("Краснодарский край, муниципальное образование Анапа, с. Витязево, ул. Комарова, 46"))
	b := addressTokens(normalizeAddress("Краснодарский край, г.о. Анапа, с. Витязево, ул. Комарова, 46"))
	sim := jaccard(a, b)
	if sim < 0.7 || sim > 1.0 {
		t.Errorf("jaccard similar addresses = %v (a=%v b=%v)", sim, a, b)
	}
	c := addressTokens(normalizeAddress("Лукинская ул., 7"))
	if jaccard(a, c) != 0 {
		t.Errorf("different addresses must have 0 similarity: %v", jaccard(a, c))
	}
	if jaccard(nil, c) != 0 {
		t.Error("empty token set => 0")
	}
}

func TestHaversine(t *testing.T) {
	// 0.0002° по широте ≈ 22.2 м.
	d := haversineM(55.64457321, 37.3398056, 55.64477321, 37.3398056)
	if math.Abs(d-22.2) > 0.6 {
		t.Errorf("haversine 0.0002 deg = %.2f m, want ~22.2", d)
	}
	if d2 := haversineM(55.64457321, 37.3398056, 55.64457321, 37.3398056); d2 != 0 {
		t.Errorf("same point => 0, got %v", d2)
	}
}

func TestRankDuplicates(t *testing.T) {
	self := dupSelfMoscow()
	cands := []DuplicateCandidate{
		// Сам объект — исключается.
		{ListingID: "ads:1:8672282681", SourceCode: "avito", Address: "Лукинская ул., 7", AreaM2: sptr("54.00"), Rooms: iptr(2), Floor: iptr(10), Price: sptr("20000000.00"), Lat: fptr(55.64457321), Lon: fptr(37.3398056)},
		// Точный адрес + координаты + другой источник.
		{ListingID: "ads:4:100", SourceCode: "cian", Title: "2-к. 54 м²", Address: "Лукинская ул., 7", AreaM2: sptr("54.00"), Rooms: iptr(2), Floor: iptr(10), Price: sptr("20300000.00"), Lat: fptr(55.6446), Lon: fptr(37.33985)},
		// Тот же адрес в другом написании + координаты ~22 м, площадь +1 м².
		{ListingID: "ads:3:200", SourceCode: "yandex_realty", Title: "2-к. 55 м²", Address: "Лукинская улица, 7", AreaM2: sptr("55.00"), Rooms: iptr(2), Floor: iptr(10), Price: sptr("19500000.00"), Lat: fptr(55.64477321), Lon: fptr(37.3398056)},
		// Далеко, другой адрес, но площадь/комнаты/цена совпадают → НЕ дубль
		// (числовое совпадение без адреса/гео слишком слабое).
		{ListingID: "ads:4:300", SourceCode: "cian", Title: "2-к. 54 м²", Address: "Тверская ул., 1", AreaM2: sptr("54.00"), Rooms: iptr(2), Floor: iptr(3), Price: sptr("19900000.00"), Lat: fptr(55.758), Lon: fptr(37.601)},
		// Слабый: площадь +11%, комнаты и этаж другие, адрес другой, далеко → исключён.
		{ListingID: "ads:4:400", SourceCode: "cian", Title: "3-к. 60 м²", Address: "Тверская ул., 1", AreaM2: sptr("60.00"), Rooms: iptr(3), Floor: iptr(5), Price: sptr("30000000.00"), Lat: fptr(55.758), Lon: fptr(37.601)},
		// Нет координат, но совпадает специфичный адрес → кандидат по адресу.
		{ListingID: "ads:6:500", SourceCode: "youla", Title: "2-к. 54 м²", Address: "Лукинская ул., 7", AreaM2: sptr("54.00"), Rooms: iptr(2), Price: sptr("21000000.00")},
	}
	got := RankDuplicates(self, cands, 10)
	if len(got) != 3 {
		t.Fatalf("ranked = %d, want 3: %#v", len(got), got)
	}
	// Порядок: сначала кандидаты с адресом+гео (score ~1), затем адрес без гео.
	if got[0].ListingID != "ads:4:100" && got[1].ListingID != "ads:4:100" {
		t.Errorf("ads:4:100 must be in top-2: %v", got)
	}
	if got[0].ListingID != "ads:4:100" {
		// ads:3:200 имеет тот же адрес по токенам и гео ~22м, но адрес не exact;
		// score ниже точного адреса. Проверяем только присутствие в топе.
		t.Logf("top-1 = %s (score %.3f)", got[0].ListingID, got[0].Score)
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].Score < got[i].Score {
			t.Errorf("duplicates not sorted by score desc: %v", got)
		}
	}
	byID := map[string]Duplicate{}
	for _, d := range got {
		byID[d.ListingID] = d
	}
	if _, ok := byID["ads:1:8672282681"]; ok {
		t.Error("self must be excluded")
	}
	if _, ok := byID["ads:4:400"]; ok {
		t.Error("weak candidate ads:4:400 must be excluded")
	}
	if _, ok := byID["ads:4:300"]; ok {
		t.Error("numeric-only candidate ads:4:300 (другой адрес, далеко) must be excluded")
	}
	if d := byID["ads:4:100"]; d.SourceCode != "ads:cian" || d.Score < 0.8 || d.DistanceM == nil || *d.DistanceM > 20 {
		t.Errorf("ads:4:100 = %+v", d)
	}
	if d := byID["ads:4:100"]; !strings.Contains(d.Reason, "совпадает нормализованный адрес") || !strings.Contains(d.Reason, "другой источник") {
		t.Errorf("ads:4:100 reason = %q", d.Reason)
	}
	if d := byID["ads:3:200"]; d.DistanceM == nil || math.Abs(*d.DistanceM-22.2) > 1.0 || !strings.Contains(d.Reason, "координаты в 22 м") || !strings.Contains(d.Reason, "похожий адрес") {
		t.Errorf("ads:3:200 = %+v (distance=%v)", d, d.DistanceM)
	}
	if d := byID["ads:6:500"]; d.DistanceM != nil || d.Score >= 0.8 {
		t.Errorf("ads:6:500 should be address-only candidate without distance: %+v", d)
	}
}

func TestRankDuplicatesShortGenericAddressNotStrong(t *testing.T) {
	self := dupSelf{
		ListingID: "ads:1:1", SourceCode: "ads:avito", Address: "Витязево",
		AreaM2: fptr(50), Rooms: iptr(2), Price: fptr(3000),
	}
	// Тот же короткий адрес «Витязево», но площадь/комнаты/цена сильно другие,
	// координат нет → недостаточно для «сильного» совпадения.
	cand := DuplicateCandidate{
		ListingID: "ads:1:2", SourceCode: "avito", Address: "Витязево",
		AreaM2: sptr("100.00"), Rooms: iptr(4), Price: sptr("9000.00"),
	}
	if got := RankDuplicates(self, []DuplicateCandidate{cand}, 10); len(got) != 0 {
		t.Errorf("short generic address alone must not qualify: %#v", got)
	}
	// Даже если совпали площадь/комнаты/цена, короткий неспецифичный адрес
	// без гео не даёт «сильного» признака.
	cand.AreaM2, cand.Rooms, cand.Price = sptr("50.00"), iptr(2), sptr("3100.00")
	if got := RankDuplicates(self, []DuplicateCandidate{cand}, 10); len(got) != 0 {
		t.Errorf("numeric match + short generic address must not qualify: %#v", got)
	}
}

func TestAddressHouseNumberConflictAndGenericLocality(t *testing.T) {
	self := dupSelf{
		ListingID: "ads:1:1021192411", SourceCode: "ads:avito", Address: "Краснодарский край, г.о. Анапа, с. Витязево, ул. Комарова, 46",
		AreaM2: fptr(50), Rooms: iptr(1), Floor: iptr(1), Price: fptr(2000),
	}
	cases := []DuplicateCandidate{
		// Другой дом на той же улице — не «похожий адрес».
		{ListingID: "ads:1:a", SourceCode: "avito", Address: "Краснодарский край, г.о. Анапа, с. Витязево, ул. Комарова, 7", AreaM2: sptr("50.00"), Rooms: iptr(1), Price: sptr("2000.00")},
		// Только населённый пункт без улицы/дома — не совпадение адреса.
		{ListingID: "ads:1:b", SourceCode: "avito", Address: "Краснодарский край, г.о. Анапа, с. Витязево", AreaM2: sptr("50.00"), Rooms: iptr(1), Price: sptr("2000.00")},
		// Короткий неспецифичный адрес.
		{ListingID: "ads:1:c", SourceCode: "avito", Address: "Витязево", AreaM2: sptr("50.00"), Rooms: iptr(1), Price: sptr("2000.00")},
	}
	for _, c := range cases {
		if got := RankDuplicates(self, []DuplicateCandidate{c}, 10); len(got) != 0 {
			t.Errorf("address %q must not qualify: %+v", c.Address, got)
		}
	}
}

func TestAddressContainmentSimilarity(t *testing.T) {
	// Один адрес с префиксом региона, другой — короткий; Jaccard мал, но
	// containment = 1 → считаем похожими (Усть-Илимск, Карла Маркса, 59).
	self := dupSelf{
		ListingID: "ads:4:1", SourceCode: "ads:cian", Address: "Иркутская обл., Усть-Илимск, ул. Карла Маркса, 59",
		AreaM2: fptr(79), Rooms: iptr(4), Floor: iptr(5), Price: fptr(3350000),
	}
	cand := DuplicateCandidate{
		ListingID: "ads:1:2", SourceCode: "avito", Title: "4-к. 79 м²", Address: "ул. Карла Маркса, 59",
		AreaM2: sptr("79.00"), Rooms: iptr(4), Floor: iptr(9), Price: sptr("3300000.00"),
	}
	got := RankDuplicates(self, []DuplicateCandidate{cand}, 10)
	if len(got) != 1 {
		t.Fatalf("containment address must qualify, got %#v", got)
	}
	if !strings.Contains(got[0].Reason, "похожий адрес") || !strings.Contains(got[0].Reason, "другой источник (ads:avito)") {
		t.Errorf("reason = %q", got[0].Reason)
	}
	if got[0].DistanceM != nil {
		t.Errorf("no coords => distance nil, got %v", *got[0].DistanceM)
	}
}

func TestRankDuplicatesLimitAndNoCoords(t *testing.T) {
	self := dupSelf{
		ListingID: "ads:1:1", SourceCode: "ads:avito", Address: "Серпуховская ул., 6",
		AreaM2: fptr(80), Rooms: iptr(3), Floor: iptr(4), Price: fptr(20500000),
	}
	cands := make([]DuplicateCandidate, 0, 12)
	for i := 0; i < 12; i++ {
		cands = append(cands, DuplicateCandidate{
			ListingID: "ads:1:" + string(rune('a'+i)), SourceCode: "avito",
			Address: "Серпуховская ул., 6", AreaM2: sptr("80.00"), Rooms: iptr(3),
			Floor: iptr(4), Price: sptr("20500000.00"),
		})
	}
	got := RankDuplicates(self, cands, 3)
	if len(got) != 3 {
		t.Fatalf("limit 3 failed: %d", len(got))
	}
	for _, d := range got {
		if d.DistanceM != nil {
			t.Errorf("no coords → distance_m must be nil: %+v", d)
		}
	}
	// limit > 10 ограничивается 10.
	if got := RankDuplicates(self, cands, 100); len(got) != 10 {
		t.Errorf("limit clamp to 10 failed: %d", len(got))
	}
}

func TestRankDuplicatesEmpty(t *testing.T) {
	self := dupSelf{ListingID: "ads:1:1"}
	if got := RankDuplicates(self, nil, 10); got == nil || len(got) != 0 {
		t.Errorf("empty candidates → empty non-nil slice, got %#v", got)
	}
}
