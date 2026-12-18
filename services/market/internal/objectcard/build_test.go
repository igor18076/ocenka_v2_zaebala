package objectcard

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func sptr(s string) *string   { return &s }
func iptr(v int) *int         { return &v }
func bptr(v bool) *bool       { return &v }
func fptr(v float64) *float64 { return &v }

func ts(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("parse time %q: %v", s, err)
	}
	return v
}

func dateUTC(y int, m time.Month) time.Time {
	return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
}

func sampleListing() Listing {
	return Listing{
		ID:         "da5b5c8e-7c55-44b0-b2ac-e7a3461a9e82",
		SourceID:   1,
		SourceCode: "avito",
		Avitoid:    "1021192411",
		IsActual:   bptr(true),
	}
}

// buildFixture — 4 версии ads:1:1021192411; последняя (2026-12) с реальным raw.
func buildFixture(t *testing.T) Input {
	t.Helper()
	listing := sampleListing()

	v1 := Version{
		ID: "v1", SourceID: 1, Avitoid: "1021192411", ListingID: listing.ID,
		VersionMonth: dateUTC(2026, 6), ObservedAt: ts(t, "2026-06-10T10:00:00Z"),
		Price: sptr("18000000.00"), AreaM2: sptr("80.00"), Rooms: iptr(2), Floor: iptr(3), FloorsTotal: iptr(5),
		Title: "2-к. квартира, 80 м², 3/5 эт.", Address: "Санкт-Петербург, Серпуховская ул., 6",
		URL: "https://www.avito.ru/old", Region: "Санкт-Петербург", City: "Санкт-Петербург",
		PropertyType: "apartment", DealType: "sale", APIIsActual: iptr(11), Currency: "RUB",
		PricePerM2: sptr("225000.00"),
	}
	v2 := Version{
		ID: "v2", SourceID: 1, Avitoid: "1021192411", ListingID: listing.ID,
		VersionMonth: dateUTC(2026, 9), ObservedAt: ts(t, "2026-09-10T10:00:00Z"),
		Price: sptr("18000000.00"), AreaM2: sptr("80.00"), Rooms: iptr(3), Floor: iptr(4), FloorsTotal: iptr(5),
		Title: "3-к. квартира, 80,4 м², 4/5 эт.", Address: "Серпуховская ул., 6",
		URL: "https://www.avito.ru/new", Region: "Санкт-Петербург", City: "Санкт-Петербург",
		PropertyType: "apartment", DealType: "sale", APIIsActual: iptr(11), Currency: "RUB",
		PricePerM2: sptr("225000.00"),
	}
	v3 := Version{
		ID: "v3", SourceID: 1, Avitoid: "1021192411", ListingID: listing.ID,
		VersionMonth: dateUTC(2026, 10), ObservedAt: ts(t, "2026-10-10T10:00:00Z"),
		Price: sptr("19500000.00"), AreaM2: sptr("80.00"), Rooms: iptr(3), Floor: iptr(4), FloorsTotal: iptr(5),
		Title: "3-к. квартира, 80,4 м², 4/5 эт.", Address: "Серпуховская ул., 6",
		URL: "https://www.avito.ru/new", Region: "Санкт-Петербург", City: "Санкт-Петербург",
		PropertyType: "apartment", DealType: "sale", APIIsActual: iptr(11), Currency: "RUB",
		PricePerM2: sptr("243750.00"),
	}
	latest := Version{
		ID: "v4", SourceID: 1, Avitoid: "1021192411", ListingID: listing.ID,
		VersionMonth: dateUTC(2026, 12), ObservedAt: ts(t, "2026-12-18T12:16:54Z"),
		SourceCreatedAt: timePtr(ts(t, "2026-12-18T11:08:00Z")), SourceUpdatedAt: timePtr(ts(t, "2026-12-18T11:08:00Z")),
		Price: sptr("20500000.00"), AreaM2: sptr("80.00"), Rooms: iptr(3), Floor: iptr(4), FloorsTotal: iptr(5),
		Title: "3-к. квартира, 80,4 м², 4/5 эт.", Address: "Серпуховская ул., 6",
		URL:    "https://www.avito.ru/sankt-peterburg/kvartiry/3-k._kvartira_804_m_45_et._8565442273",
		Region: "Санкт-Петербург", City: "Санкт-Петербург", Lat: fptr(59.9166), Lon: fptr(30.322327),
		PropertyType: "apartment", DealType: "sale", APIIsActual: iptr(11), Currency: "RUB",
		PricePerM2: sptr("256250.00"), Raw: []byte(sampleSPBRaw), RawSHA256: "abc",
	}

	chObsID := ObservationID(1, "1021192411", dateUTC(2026, 12))
	ch := &CHObservation{
		ObservationID: chObsID,
		ListingID:     "ads:1:1021192411",
		ObservedAt:    latest.ObservedAt,
		WallMaterial:  "Кирпичный",
		Condition:     "", // пусто в CH → должен сработать fallback из raw («Ремонт»)
		Attributes: map[string]string{
			"Тип дома":    "Кирпичный",
			"Площадь":     "80",
			"О квартире":  "map[Высота потолков:3.2 м]",
			"description": "дубль",
			"Тип объявления (параметр)": "Продам",
			"metro": "Технологический ин-т I",
		},
	}
	checks := []ActualCheck{{CheckedAt: ts(t, "2026-12-18T14:00:33Z"), IsActual: true}}
	cands := []DuplicateCandidate{{
		ListingID: "ads:4:777", SourceID: 4, Avitoid: "777", SourceCode: "cian",
		Title: "3-к. квартира, 80 м², 4/5 эт.", Price: sptr("20000000.00"), AreaM2: sptr("80.00"),
		Rooms: iptr(3), Floor: iptr(4), Address: "Серпуховская ул., 6",
		Lat: fptr(59.9167), Lon: fptr(30.3224), ObservedAt: ts(t, "2026-12-17T09:00:00Z"),
	}}
	return Input{
		RequestedID:       "ads:1:1021192411",
		ResolvedBy:        "listing_id",
		Listing:           listing,
		Latest:            latest,
		History:           []Version{v1, v2, v3, latest},
		ExtrasCount:       2,
		Checks:            checks,
		CH:                ch,
		CHRequested:       true,
		Duplicates:        cands,
		DuplicatesChecked: true,
		FetchedAt:         ts(t, "2026-12-18T15:00:00Z"),
		DataSources:       []string{"postgres:ads_listings", "postgres:ads_versions", "postgres:ads_actual_checks", "clickhouse:listings_history"},
	}
}

func timePtr(t time.Time) *time.Time { return &t }

func TestBuildFullCard(t *testing.T) {
	in := buildFixture(t)
	card := Build(in)

	o := card.Object
	if o.ListingID != "ads:1:1021192411" {
		t.Errorf("listing_id = %q", o.ListingID)
	}
	if o.ObservationID != "ads_38c00b79f2841664dca991529c9d510c" {
		t.Errorf("observation_id = %q", o.ObservationID)
	}
	if o.SourceCode != "ads:avito" {
		t.Errorf("source_code = %q", o.SourceCode)
	}
	if o.Title != "3-к. квартира, 80,4 м², 4/5 эт." || !strings.Contains(o.Description, "доме-памятнике") {
		t.Errorf("title/description = %q / %q", o.Title, o.Description)
	}
	if o.Price == nil || *o.Price != "20500000.00" || o.PricePerM2 == nil || *o.PricePerM2 != "256250.00" {
		t.Errorf("price/ppm = %v/%v", o.Price, o.PricePerM2)
	}
	if o.UnitPrice == nil || *o.UnitPrice != "256250.00" || o.PriceUnit != "RUB_PER_M2" {
		t.Errorf("unit = %v / %q", o.UnitPrice, o.PriceUnit)
	}
	if o.RentPeriod != "" {
		t.Errorf("rent_period for sale = %q", o.RentPeriod)
	}
	if o.Currency != "RUB" || o.PropertyType != "apartment" || o.DealType != "sale" || o.Category != "Квартиры" {
		t.Errorf("currency/type/deal/category = %q/%q/%q/%q", o.Currency, o.PropertyType, o.DealType, o.Category)
	}
	if o.Address != "Серпуховская ул., 6" || o.Region != "Санкт-Петербург" || o.City != "Санкт-Петербург" {
		t.Errorf("address/region/city = %q/%q/%q", o.Address, o.Region, o.City)
	}
	if o.Lat == nil || *o.Lat != 59.9166 || o.Lon == nil || *o.Lon != 30.322327 {
		t.Errorf("lat/lon = %v/%v", o.Lat, o.Lon)
	}
	if o.PublishedAt == nil || *o.PublishedAt != "2026-12-18T11:08:00Z" {
		t.Errorf("published_at = %v", o.PublishedAt)
	}
	if o.ObservedAt != "2026-12-18T12:16:54Z" || o.UpdatedAt != "2026-12-18T11:08:00Z" {
		t.Errorf("observed/updated = %q / %q", o.ObservedAt, o.UpdatedAt)
	}
	if o.IsActive == nil || !*o.IsActive || o.LastCheckedAt == nil || *o.LastCheckedAt != "2026-12-18T14:00:33Z" {
		t.Errorf("is_active/last_checked = %v / %v", o.IsActive, o.LastCheckedAt)
	}
	if o.Floor == nil || *o.Floor != 4 || o.FloorsTotal == nil || *o.FloorsTotal != 5 || o.Rooms == nil || *o.Rooms != 3 {
		t.Errorf("floor/floors/rooms = %v/%v/%v", o.Floor, o.FloorsTotal, o.Rooms)
	}
	if o.AreaM2 == nil || *o.AreaM2 != "80.00" {
		t.Errorf("area = %v", o.AreaM2)
	}
	if o.WallMaterial != "Кирпичный" {
		t.Errorf("wall_material = %q", o.WallMaterial)
	}
	// condition пуст в CH → fallback из raw.params2 «Ремонт».
	if o.Condition != "требует ремонта" {
		t.Errorf("condition = %q, want требует ремонта", o.Condition)
	}
	if len(o.Photos) != 2 || o.Photos[0] != "https://20.img.avito.st/image/1/1.aaa" {
		t.Errorf("photos = %#v", o.Photos)
	}
	if len(o.Attributes) == 0 || len(o.AdditionalParams) == 0 {
		t.Errorf("attributes/additional empty: %d/%d", len(o.Attributes), len(o.AdditionalParams))
	}
	// CH attr «Тип объявления (параметр)» добавлен, описание/мусор — нет.
	foundCH := false
	for _, a := range o.Attributes {
		if a.Key == "Тип объявления (параметр)" && a.Group == "CH" {
			foundCH = true
		}
		if a.Key == "description" || strings.HasPrefix(a.Value, "map[") {
			t.Errorf("unexpected attribute %q=%q", a.Key, a.Value)
		}
	}
	if !foundCH {
		t.Error("CH attribute Тип объявления (параметр) not included")
	}

	// Актуальность: проверка от 14:00:33 новее наблюдения 12:16:54 и
	// last_check_at в ads_listings пуст → подтверждено проверкой + warning.
	if card.Actuality.Status != "confirmed_active" || card.Actuality.Source != "ads_actual_checks" {
		t.Errorf("actuality status/source = %q/%q", card.Actuality.Status, card.Actuality.Source)
	}
	if card.Actuality.IsActive == nil || !*card.Actuality.IsActive {
		t.Error("actuality.is_active must be true")
	}
	if len(card.Actuality.Checks) != 1 || !card.Actuality.Checks[0].IsActual {
		t.Errorf("actuality.checks = %#v", card.Actuality.Checks)
	}
	if card.Actuality.LastCheckedAt == nil || *card.Actuality.LastCheckedAt != "2026-12-18T14:00:33Z" {
		t.Errorf("actuality.last_checked_at = %v", card.Actuality.LastCheckedAt)
	}
	if !strings.Contains(card.Actuality.Note, "подтверждена проверкой") {
		t.Errorf("actuality note = %q", card.Actuality.Note)
	}

	// История: 4 версии по возрастанию; observation_id вычислены.
	if len(card.History) != 4 {
		t.Fatalf("history len = %d", len(card.History))
	}
	if card.History[0].ObservedAt != "2026-06-10T10:00:00Z" || card.History[3].ObservedAt != "2026-12-18T12:16:54Z" {
		t.Errorf("history order = %q ... %q", card.History[0].ObservedAt, card.History[3].ObservedAt)
	}
	if card.History[0].ObservationID == "" || card.History[3].ObservationID != "ads_38c00b79f2841664dca991529c9d510c" {
		t.Errorf("history obs ids = %q ... %q", card.History[0].ObservationID, card.History[3].ObservationID)
	}
	if card.History[0].IsActive == nil || !*card.History[0].IsActive || card.History[0].Price == nil || *card.History[0].Price != "18000000.00" {
		t.Errorf("history[0] = %+v", card.History[0])
	}
	if card.History[0].Title != "2-к. квартира, 80 м², 3/5 эт." || card.History[0].SourceURL != "https://www.avito.ru/old" {
		t.Errorf("history[0] title/url = %q/%q", card.History[0].Title, card.History[0].SourceURL)
	}

	// История цены: подряд идущие одинаковые 18 000 000 схлопнуты → 3 точки.
	if len(card.PriceHistory) != 3 {
		t.Fatalf("price_history len = %d, want 3: %#v", len(card.PriceHistory), card.PriceHistory)
	}
	wantPrices := []string{"18000000.00", "19500000.00", "20500000.00"}
	for i, wp := range wantPrices {
		if card.PriceHistory[i].Price == nil || *card.PriceHistory[i].Price != wp {
			t.Errorf("price_history[%d].price = %v, want %s", i, card.PriceHistory[i].Price, wp)
		}
		if _, err := time.Parse(time.RFC3339, card.PriceHistory[i].Date); err != nil {
			t.Errorf("price_history[%d].date = %q: %v", i, card.PriceHistory[i].Date, err)
		}
	}
	if card.Meta.PriceStats == nil || card.Meta.PriceStats.Changes != 2 || card.Meta.PriceStats.Ups != 2 || card.Meta.PriceStats.Cuts != 0 {
		t.Errorf("price_stats = %+v", card.Meta.PriceStats)
	}
	if card.Meta.PriceStats.MinPrice == nil || *card.Meta.PriceStats.MinPrice != "18000000.00" || card.Meta.PriceStats.MaxPrice == nil || *card.Meta.PriceStats.MaxPrice != "20500000.00" {
		t.Errorf("price_stats min/max = %v/%v", card.Meta.PriceStats.MinPrice, card.Meta.PriceStats.MaxPrice)
	}

	// Изменения характеристик: цена, комнаты, этаж, адрес, заголовок.
	chg := map[string]Change{}
	for _, c := range card.Changes {
		if _, exists := chg[c.Field]; !exists {
			chg[c.Field] = c
		}
	}
	for _, f := range []string{"price", "rooms", "floor", "address", "title"} {
		if _, ok := chg[f]; !ok {
			t.Errorf("changes: нет поля %q; есть %v", f, changesFields(card.Changes))
		}
	}
	if c := chg["price"]; c.From == nil || *c.From != "18000000.00" || c.To == nil || *c.To != "19500000.00" || c.ObservedAt != "2026-10-10T10:00:00Z" {
		t.Errorf("price change = %+v", c)
	}
	if c := chg["rooms"]; c.From == nil || *c.From != "2" || c.To == nil || *c.To != "3" || c.ObservedAt != "2026-09-10T10:00:00Z" {
		t.Errorf("rooms change = %+v", c)
	}
	if c := chg["address"]; c.From == nil || !strings.HasPrefix(*c.From, "Санкт-Петербург") || c.To == nil || *c.To != "Серпуховская ул., 6" {
		t.Errorf("address change = %+v", c)
	}

	// Дубли: кандидат с тем же адресом/площадью/комнатами/этажом.
	if len(card.Duplicates) != 1 {
		t.Fatalf("duplicates = %#v", card.Duplicates)
	}
	d := card.Duplicates[0]
	if d.ListingID != "ads:4:777" || d.SourceCode != "ads:cian" || d.DistanceM == nil || *d.DistanceM <= 0 {
		t.Errorf("duplicate = %+v", d)
	}
	if !strings.Contains(d.Reason, "совпадает нормализованный адрес") || !strings.Contains(d.Reason, "другой источник") {
		t.Errorf("duplicate reason = %q", d.Reason)
	}
	if d.Score <= 0 || d.Score > 1 {
		t.Errorf("duplicate score = %v", d.Score)
	}

	// Мета.
	if card.Meta.VersionsCount != 4 || card.Meta.FirstObservedAt == nil || *card.Meta.FirstObservedAt != "2026-06-10T10:00:00Z" {
		t.Errorf("meta versions/first = %d/%v", card.Meta.VersionsCount, card.Meta.FirstObservedAt)
	}
	if card.Meta.LastObservedAt == nil || *card.Meta.LastObservedAt != "2026-12-18T12:16:54Z" {
		t.Errorf("meta last_observed_at = %v", card.Meta.LastObservedAt)
	}
	if card.Meta.FetchedAt != "2026-12-18T15:00:00Z" || card.Meta.RequestedID != "ads:1:1021192411" || card.Meta.ResolvedBy != "listing_id" {
		t.Errorf("meta fetched/requested/resolved = %q/%q/%q", card.Meta.FetchedAt, card.Meta.RequestedID, card.Meta.ResolvedBy)
	}
	if card.Meta.PhotoPolicy == "" || !strings.Contains(card.Meta.Disclaimer, "продажу") {
		t.Errorf("meta policies empty")
	}
	hasWarning := func(substr string) bool {
		for _, w := range card.Meta.Warnings {
			if strings.Contains(w, substr) {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"ads_version_extras", "last_check_at"} {
		if !hasWarning(want) {
			t.Errorf("warnings: нет %q: %v", want, card.Meta.Warnings)
		}
	}
	for _, unwanted := range []string{"Фотографии отсутствуют", "Координаты не указаны", "только одна версия", "Параметры объекта отсутствуют"} {
		if hasWarning(unwanted) {
			t.Errorf("warnings: неожиданное %q: %v", unwanted, card.Meta.Warnings)
		}
	}
	hasSource := func(s string) bool {
		for _, x := range card.Meta.DataSources {
			if x == s {
				return true
			}
		}
		return false
	}
	for _, s := range []string{"postgres:ads_listings", "postgres:ads_versions", "postgres:ads_actual_checks", "clickhouse:listings_history", "postgres:ads_version_extras"} {
		if !hasSource(s) {
			t.Errorf("data_sources: нет %q (%v)", s, card.Meta.DataSources)
		}
	}
}

func changesFields(chs []Change) []string {
	out := make([]string, 0, len(chs))
	for _, c := range chs {
		out = append(out, c.Field)
	}
	return out
}

func TestBuildCardJSONNoContactsAndArrays(t *testing.T) {
	card := Build(buildFixture(t))
	b, err := json.Marshal(card)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)
	for _, bad := range []string{"phone", "Phone", "person_type", "count_ads_same_phone", "contact", "999 123", "79991234567"} {
		if strings.Contains(s, bad) {
			t.Errorf("JSON contains forbidden contact fragment %q", bad)
		}
	}
	if !strings.Contains(s, "[телефон скрыт]") {
		t.Error("JSON must contain masked phone placeholder from params")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"object", "history", "price_history", "changes", "actuality", "duplicates", "meta"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("JSON missing top-level %q", key)
		}
	}
	// Пустые массивы должны быть [], а не null.
	var hist []any
	if err := json.Unmarshal(raw["history"], &hist); err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw["object"], &obj); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"photos", "attributes", "additional_params"} {
		if strings.TrimSpace(string(obj[k])) == "null" {
			t.Errorf("object.%s = null, want []", k)
		}
	}
	var act map[string]json.RawMessage
	if err := json.Unmarshal(raw["actuality"], &act); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(act["checks"])) == "null" {
		t.Error("actuality.checks = null, want []")
	}
}

func TestBuildMinimalCardWarnings(t *testing.T) {
	now := ts(t, "2026-12-18T15:00:00Z")
	listing := Listing{ID: "id-1", SourceID: 1, SourceCode: "avito", Avitoid: "1"}
	latest := Version{
		ID: "v1", SourceID: 1, Avitoid: "1", VersionMonth: dateUTC(2026, 12),
		ObservedAt: now, PropertyType: "apartment", DealType: "sale", Currency: "RUB",
	}
	card := Build(Input{
		RequestedID: "ads:1:1", ResolvedBy: "listing_id",
		Listing: listing, Latest: latest, History: nil, FetchedAt: now,
	})
	if len(card.History) != 1 || card.History[0].ObservationID == "" {
		t.Errorf("history fallback to latest failed: %#v", card.History)
	}
	if len(card.PriceHistory) != 0 || len(card.Changes) != 0 || len(card.Duplicates) != 0 {
		t.Errorf("expected empty price/changes/duplicates, got %d/%d/%d", len(card.PriceHistory), len(card.Changes), len(card.Duplicates))
	}
	if card.Object.Photos == nil || len(card.Object.Photos) != 0 || card.Object.Attributes == nil || card.Object.AdditionalParams == nil {
		t.Error("empty arrays must be non-nil slices")
	}
	if card.Object.Category != "Квартиры" {
		t.Errorf("category fallback = %q", card.Object.Category)
	}
	if card.Actuality.Status != "unknown" || card.Actuality.IsActive != nil || card.Actuality.Source != "none" {
		t.Errorf("actuality = %+v", card.Actuality)
	}
	if card.Actuality.Checks == nil || len(card.Actuality.Checks) != 0 {
		t.Errorf("actuality.checks = %#v", card.Actuality.Checks)
	}
	joined := strings.Join(card.Meta.Warnings, " | ")
	for _, want := range []string{
		"Фотографии отсутствуют", "Координаты не указаны", "только одна версия",
		"Описание отсутствует", "Параметры объекта отсутствуют", "Актуальность неизвестна",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings missing %q: %s", want, joined)
		}
	}
	if card.Meta.DataSources == nil || len(card.Meta.DataSources) == 0 {
		t.Error("data_sources must be non-empty")
	}
	// CH не запрашивался — предупреждения о CH быть не должно.
	if strings.Contains(joined, "ClickHouse") || strings.Contains(joined, "CH-") {
		t.Errorf("PG-only card must not warn about CH: %s", joined)
	}
	if card.Meta.PriceStats != nil {
		t.Errorf("price_stats must be nil when no prices: %+v", card.Meta.PriceStats)
	}
}

func TestBuildSingleVersionButDifferentCH(t *testing.T) {
	// Одна версия + CH-обогащение: CH-предупреждения нет, wall/condition из CH.
	now := ts(t, "2026-12-18T15:00:00Z")
	latest := Version{
		ID: "v1", SourceID: 1, Avitoid: "1", VersionMonth: dateUTC(2026, 12),
		ObservedAt: now, Price: sptr("100.00"), AreaM2: sptr("10.00"), APIIsActual: iptr(11),
		PropertyType: "apartment", DealType: "sale", Currency: "RUB",
		Raw: []byte(`{"title":"t","description":"d","address":"a","params":{"Тип дома":"Панельный"},"coords":{"lat":"1","lng":"2"}}`),
	}
	card := Build(Input{
		Listing: Listing{ID: "L", SourceID: 1, SourceCode: "avito", Avitoid: "1", IsActual: bptr(true)},
		Latest:  latest, History: []Version{latest}, FetchedAt: now, CHRequested: true,
		CH: &CHObservation{WallMaterial: "Монолит", Attributes: map[string]string{"Тип дома": "Панельный", "Этаж": "9"}},
	})
	if card.Object.WallMaterial != "Монолит" {
		t.Errorf("wall = %q, want CH value Монолит", card.Object.WallMaterial)
	}
	joined := strings.Join(card.Meta.Warnings, " | ")
	if strings.Contains(joined, "ClickHouse") {
		t.Errorf("unexpected CH warning when CH row present: %s", joined)
	}
}

func TestBuildActuality(t *testing.T) {
	tObs := ts(t, "2026-12-18T12:16:54Z")
	tCheck := ts(t, "2026-12-18T14:00:33Z")
	tOld := ts(t, "2026-12-10T10:00:00Z")

	cases := []struct {
		name           string
		listing        Listing
		latest         Version
		checks         []ActualCheck
		wantStatus     string
		wantSource     string
		wantActive     *bool
		wantLastCheck  *time.Time
		wantWarningSub string
		wantNoteSub    string
	}{
		{
			name:       "api flag only",
			listing:    Listing{IsActual: bptr(true)},
			latest:     Version{ObservedAt: tObs, APIIsActual: iptr(11)},
			wantStatus: "api_flag_active", wantSource: "ads_listings", wantActive: bptr(true),
			wantNoteSub: "не проводилась",
		},
		{
			name:       "api flag false",
			listing:    Listing{IsActual: bptr(false)},
			latest:     Version{ObservedAt: tObs, APIIsActual: iptr(11)},
			wantStatus: "api_flag_inactive", wantSource: "ads_listings", wantActive: bptr(false),
			wantNoteSub: "не проводилась",
		},
		{
			name:       "version api flag fallback",
			listing:    Listing{},
			latest:     Version{ObservedAt: tObs, APIIsActual: iptr(0)},
			wantStatus: "api_flag_inactive", wantSource: "ads_versions", wantActive: bptr(false),
			wantNoteSub: "api_is_actual",
		},
		{
			name:       "linked check inactive",
			listing:    Listing{IsActual: bptr(false), LastCheckAt: &tCheck},
			latest:     Version{ObservedAt: tObs, APIIsActual: iptr(11)},
			checks:     []ActualCheck{{CheckedAt: tCheck, IsActual: false}},
			wantStatus: "confirmed_inactive", wantSource: "ads_actual_checks", wantActive: bptr(false),
			wantLastCheck: &tCheck, wantNoteSub: "подтверждена проверкой",
		},
		{
			name:       "unlinked newer check",
			listing:    Listing{IsActual: bptr(true)},
			latest:     Version{ObservedAt: tObs, APIIsActual: iptr(11)},
			checks:     []ActualCheck{{CheckedAt: tOld, IsActual: false}, {CheckedAt: tCheck, IsActual: true}},
			wantStatus: "confirmed_active", wantSource: "ads_actual_checks", wantActive: bptr(true),
			wantLastCheck: &tCheck, wantWarningSub: "last_check_at не обновлён", wantNoteSub: "source_id+avitoid",
		},
		{
			name:       "stale unlinked check ignored for status",
			listing:    Listing{IsActual: bptr(true)},
			latest:     Version{ObservedAt: tObs, APIIsActual: iptr(11)},
			checks:     []ActualCheck{{CheckedAt: tOld, IsActual: false}},
			wantStatus: "api_flag_active", wantSource: "ads_listings", wantActive: bptr(true),
			wantLastCheck: &tOld, wantNoteSub: "старше последнего наблюдения",
		},
		{
			name:       "unknown",
			listing:    Listing{},
			latest:     Version{ObservedAt: tObs},
			wantStatus: "unknown", wantSource: "none", wantActive: nil,
			wantNoteSub: "Актуальность неизвестна",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, last, warns := buildActuality(c.listing, c.latest, c.checks)
			if a.Status != c.wantStatus || a.Source != c.wantSource {
				t.Errorf("status/source = %q/%q, want %q/%q", a.Status, a.Source, c.wantStatus, c.wantSource)
			}
			if (a.IsActive == nil) != (c.wantActive == nil) || (a.IsActive != nil && *a.IsActive != *c.wantActive) {
				t.Errorf("is_active = %v, want %v", a.IsActive, c.wantActive)
			}
			if (last == nil) != (c.wantLastCheck == nil) || (last != nil && !last.Equal(*c.wantLastCheck)) {
				t.Errorf("lastChecked = %v, want %v", last, c.wantLastCheck)
			}
			if !strings.Contains(a.Note, c.wantNoteSub) {
				t.Errorf("note = %q, must contain %q", a.Note, c.wantNoteSub)
			}
			joined := strings.Join(warns, " | ")
			if c.wantWarningSub != "" && !strings.Contains(joined, c.wantWarningSub) {
				t.Errorf("warnings = %v, must contain %q", warns, c.wantWarningSub)
			}
			if a.Checks == nil {
				t.Error("checks must be non-nil")
			}
			// Проверки отсортированы по убыванию времени.
			for i := 1; i < len(a.Checks); i++ {
				if a.Checks[i-1].CheckedAt < a.Checks[i].CheckedAt {
					t.Errorf("checks not sorted desc: %v", a.Checks)
				}
			}
		})
	}
}

func TestUnitPriceAndRentPeriod(t *testing.T) {
	cases := []struct {
		name       string
		deal, pt   string
		rent       string
		price      *string
		area       *string
		ppm        *string
		wantUnit   *string
		wantCode   string
		wantPPM    *string
		wantPeriod string
	}{
		{
			name: "sale apartment", deal: "sale", pt: "apartment",
			price: sptr("20500000.00"), area: sptr("80.00"), ppm: nil,
			wantUnit: sptr("256250.00"), wantCode: "RUB_PER_M2", wantPPM: sptr("256250.00"),
		},
		{
			name: "sale land per sotka", deal: "sale", pt: "land",
			price: sptr("300000.00"), area: sptr("600.00"), ppm: sptr("500.00"),
			wantUnit: sptr("50000.00"), wantCode: "RUB_PER_SOTKA", wantPPM: sptr("500.00"),
		},
		{
			name: "rent daily", deal: "rent", pt: "apartment", rent: "daily",
			price: sptr("3000.00"), area: sptr("50.00"), ppm: sptr("60.00"),
			wantUnit: sptr("3000.00"), wantCode: "RUB_PER_DAY", wantPPM: sptr("60.00"), wantPeriod: "daily",
		},
		{
			name: "rent long", deal: "rent", pt: "apartment", rent: "long",
			price: sptr("50000.00"), area: sptr("50.00"), ppm: sptr("1000.00"),
			wantUnit: sptr("50000.00"), wantCode: "RUB_PER_MONTH", wantPPM: sptr("1000.00"), wantPeriod: "long",
		},
		{
			name: "rent unknown period", deal: "rent", pt: "apartment", rent: "unknown",
			price: sptr("50000.00"), area: sptr("50.00"), ppm: sptr("1000.00"),
			wantUnit: nil, wantCode: "", wantPPM: sptr("1000.00"), wantPeriod: "unknown",
		},
		{
			name: "sale no area", deal: "sale", pt: "apartment",
			price: sptr("1000000.00"), area: nil, ppm: nil,
			wantUnit: nil, wantCode: "RUB_PER_M2", wantPPM: nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			unit, code, ppm := deriveUnitPrice(c.deal, c.pt, c.rent, c.price, c.area, c.ppm)
			if (unit == nil) != (c.wantUnit == nil) || (unit != nil && *unit != *c.wantUnit) {
				t.Errorf("unit = %v, want %v", deref(unit), deref(c.wantUnit))
			}
			if code != c.wantCode {
				t.Errorf("code = %q, want %q", code, c.wantCode)
			}
			if (ppm == nil) != (c.wantPPM == nil) || (ppm != nil && *ppm != *c.wantPPM) {
				t.Errorf("ppm = %v, want %v", deref(ppm), deref(c.wantPPM))
			}
		})
	}

	periodCases := []struct {
		deal, rentAttr string
		want           string
	}{
		{"rent", "Посуточно", "daily"},
		{"rent", "На длительный срок", "long"},
		{"rent", "не указан", "unknown"},
		{"rent", "", "unknown"},
		{"sale", "Посуточно", ""},
	}
	for _, c := range periodCases {
		lookup := map[string]string{}
		if c.rentAttr != "" {
			lookup["срок аренды"] = c.rentAttr
		}
		if got := deriveRentPeriod(c.deal, lookup); got != c.want {
			t.Errorf("deriveRentPeriod(%q,%q) = %q, want %q", c.deal, c.rentAttr, got, c.want)
		}
	}

	// Срок аренды из raw.params2 тоже распознаётся (Посутoчно → daily).
	raw := parseRaw([]byte(`{"params":{"Срок аренды":"Посуточно"},"params2":{"О квартире":{"Срок аренды":"На длительный срок"}}}`))
	if got := deriveRentPeriod("rent", raw.lookup); got != "daily" {
		t.Errorf("raw rent period = %q, want daily (params приоритетнее)", got)
	}

	// Фолбэк по price_metric: у старых версий Avito «Срок аренды» в params нет.
	for metric, want := range map[string]string{
		"₽ за сутки":  "daily",
		"₽ в месяц":   "long",
		"₽ за месяц":  "long",
		"₽ / мес.":    "long",
		"":            "",
		"₽ за объект": "",
	} {
		if got := rentPeriodFromMetric(metric); got != want {
			t.Errorf("rentPeriodFromMetric(%q) = %q, want %q", metric, got, want)
		}
	}
}

func TestBuildRentPeriodFromPriceMetric(t *testing.T) {
	now := ts(t, "2026-12-18T15:00:00Z")
	latest := Version{
		ID: "v1", SourceID: 1, Avitoid: "1", VersionMonth: dateUTC(2026, 12), ObservedAt: now,
		Price: sptr("2000.00"), AreaM2: sptr("50.00"), PriceMetric: "₽ за сутки",
		PropertyType: "apartment", DealType: "rent", Currency: "RUB", APIIsActual: iptr(11),
		Raw: []byte(`{"title":"t","description":"d","address":"a","params":{"Площадь":"50","Количество комнат":"1"}}`),
	}
	card := Build(Input{
		Listing: Listing{ID: "L", SourceID: 1, SourceCode: "avito", Avitoid: "1", IsActual: bptr(true)},
		Latest:  latest, History: []Version{latest}, FetchedAt: now,
	})
	if card.Object.RentPeriod != "daily" {
		t.Errorf("rent_period = %q, want daily (price_metric)", card.Object.RentPeriod)
	}
	if card.Object.PriceUnit != "RUB_PER_DAY" || card.Object.UnitPrice == nil || *card.Object.UnitPrice != "2000.00" {
		t.Errorf("unit = %v / %q, want 2000.00 / RUB_PER_DAY", card.Object.UnitPrice, card.Object.PriceUnit)
	}
}

func TestPriceStatsCutsAndHistory(t *testing.T) {
	t0 := ts(t, "2026-01-01T00:00:00Z")
	mk := func(id string, day int, price string) Version {
		return Version{ID: id, ObservedAt: t0.AddDate(0, 0, day), Price: sptr(price), Currency: "RUB", AreaM2: sptr("50.00")}
	}
	vs := []Version{
		mk("v1", 0, "1000.00"),
		mk("v2", 10, "900.00"),
		mk("v3", 20, "1100.00"),
		mk("v4", 30, "880.00"),
		mk("v5", 40, "880.00"),
	}
	ps := buildPriceStats(vs)
	if ps == nil {
		t.Fatal("price stats nil")
	}
	if ps.Changes != 3 || ps.Cuts != 2 || ps.Ups != 1 || ps.MaxCutPct != 20 {
		t.Errorf("stats = %+v", ps)
	}
	if ps.MinPrice == nil || *ps.MinPrice != "880.00" || ps.MaxPrice == nil || *ps.MaxPrice != "1100.00" {
		t.Errorf("min/max = %v/%v", deref(ps.MinPrice), deref(ps.MaxPrice))
	}
	ph := buildPriceHistory(vs)
	if len(ph) != 4 {
		t.Errorf("price history len = %d: %#v", len(ph), ph)
	}
	// Смена валюты при той же цене — тоже изменение.
	vs2 := []Version{
		{ID: "a", ObservedAt: t0, Price: sptr("100.00"), Currency: "RUB"},
		{ID: "b", ObservedAt: t0.Add(time.Hour), Price: sptr("100.00"), Currency: "USD"},
	}
	if ph2 := buildPriceHistory(vs2); len(ph2) != 2 {
		t.Errorf("currency change should add price point: %#v", ph2)
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func TestBuildBatchItem(t *testing.T) {
	pub := ts(t, "2026-12-18T11:08:00Z")
	obs := ts(t, "2026-12-18T12:16:54Z")
	row := BatchRow{
		SourceID: 1, Avitoid: "8565442273", SourceCode: "avito",
		Title: "3-к. квартира, 80,4 м², 4/5 эт.", Price: sptr("20500000.00"), PricePerM2: sptr("256250.00"),
		AreaM2: sptr("80.00"), Rooms: iptr(3), Floor: iptr(4),
		Address: "Серпуховская ул., 6", Region: "Санкт-Петербург", City: "Санкт-Петербург",
		Lat: fptr(59.9166), Lon: fptr(30.322327),
		SourceURL: "https://www.avito.ru/x", PublishedAt: &pub, ObservedAt: obs,
		IsActual: bptr(true), APIIsActual: iptr(11),
		MainPhoto: sptr("https://20.img.avito.st/image/1/1.aaa"), PhotoCount: 13,
		PropertyType: "apartment", DealType: "sale",
	}
	it := BuildBatchItem(row)
	if it.ListingID != "ads:1:8565442273" || it.SourceCode != "ads:avito" {
		t.Errorf("identity = %q / %q", it.ListingID, it.SourceCode)
	}
	if it.Price == nil || *it.Price != "20500000.00" || it.PhotoCount != 13 || it.MainPhoto == nil || *it.MainPhoto != "https://20.img.avito.st/image/1/1.aaa" {
		t.Errorf("item = %+v", it)
	}
	if it.PublishedAt == nil || *it.PublishedAt != "2026-12-18T11:08:00Z" || it.ObservedAt != "2026-12-18T12:16:54Z" {
		t.Errorf("times = %v / %q", it.PublishedAt, it.ObservedAt)
	}
	if it.IsActive == nil || !*it.IsActive {
		t.Error("is_active must be true from ads_listings.is_actual")
	}

	// is_active fallback из api_is_actual, если ads_listings.is_actual пуст.
	row2 := row
	row2.IsActual = nil
	row2.APIIsActual = iptr(11)
	row2.MainPhoto = sptr("javascript:alert(1)")
	row2.SourceCode = ""
	it2 := BuildBatchItem(row2)
	if it2.IsActive == nil || !*it2.IsActive {
		t.Error("is_active fallback from api_is_actual failed")
	}
	if it2.MainPhoto != nil {
		t.Errorf("javascript: main_photo must be filtered: %q", *it2.MainPhoto)
	}
	if it2.SourceCode != "ads:source_1" {
		t.Errorf("source code fallback = %q", it2.SourceCode)
	}

	// api_is_actual=0 → false; пустые оба → nil.
	row3 := row
	row3.IsActual = nil
	row3.APIIsActual = iptr(0)
	if it3 := BuildBatchItem(row3); it3.IsActive == nil || *it3.IsActive {
		t.Error("api_is_actual=0 => is_active=false")
	}
	row4 := row
	row4.IsActual = nil
	row4.APIIsActual = nil
	if it4 := BuildBatchItem(row4); it4.IsActive != nil {
		t.Error("both flags nil => is_active=nil")
	}
}

func TestAPIKeyMapping(t *testing.T) {
	for _, tc := range []struct {
		in   *int
		want *bool
	}{
		{nil, nil}, {iptr(1), bptr(true)}, {iptr(11), bptr(true)}, {iptr(0), bptr(false)}, {iptr(2), bptr(false)},
	} {
		got := apiIsActualBool(tc.in)
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("apiIsActualBool(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
