package objectcard

import (
	"strings"
	"testing"
	"time"
)

// sampleSPBRaw — сокращённый реальный raw версии 2026-12 объявления
// ads:1:8565442273 (Avito, Санкт-Петербург) + добавленные контактные ключи и
// вложенный gk_params (как у Яндекс.Недвижимости), чтобы проверить фильтрацию.
const sampleSPBRaw = `{
  "title": "3-к. квартира, 80,4 м², 4/5 эт.",
  "description": "Продаётся квартира в доме-памятнике.",
  "address": "Серпуховская ул., 6",
  "region": "Санкт-Петербург",
  "city": "Санкт-Петербург",
  "city1": "Санкт-Петербург",
  "metro": "Технологический ин-т I",
  "url": "https://www.avito.ru/sankt-peterburg/kvartiry/3-k._kvartira_804_m_45_et._8565442273",
  "cat1": "Недвижимость",
  "cat2": "Квартиры",
  "coords": {"lat": "59.9166", "lng": "30.322327"},
  "images": [
    {"imgurl": "https://20.img.avito.st/image/1/1.aaa"},
    {"imgurl": "https://30.img.avito.st/image/1/1.bbb"},
    {"imgurl": "https://20.img.avito.st/image/1/1.aaa"},
    {"imgurl": "javascript:alert(1)"},
    {"imgurl": "data:image/png;base64,AAAA"}
  ],
  "is_actual": 11,
  "time_source_created": "2026-12-18 14:08:00",
  "time_source_updated": "2026-12-18 14:08:00",
  "params": {
    "Этаж": "4",
    "Площадь": "80",
    "Тип дома": "Кирпичный",
    "Количество комнат": "3",
    "Телефон": "+7 999 123-45-67",
    "Комментарий": "звоните +7 999 123-45-67",
    "person": "Иван"
  },
  "params2": {
    "О доме": {"Тип дома": "кирпичный", "Год постройки": "1902"},
    "О квартире": {"Ремонт": "требует ремонта", "Этаж": "4 из 5", "Комментарий": "+79991234567"},
    "Телефон": "+79991234567"
  },
  "gk_params": {
    "title": "Свобода",
    "address": "Краснодар, ул. Семигорская",
    "description": "Длинное описание ЖК, не должно попасть в параметры",
    "images": [{"imgurl": "https://avatars.mds.yandex.net/get-verba/1/realty_large"}],
    "coords": {"lat": 45.07, "lon": 39.03},
    "source_id": 3
  },
  "param_12721": "10",
  "phone_protected": 1,
  "phone_region": "Санкт-Петербург",
  "count_ads_same_phone": 3187938,
  "person_type": "Частное лицо",
  "person_type_id": 1
}`

func TestParseRawSampleSPB(t *testing.T) {
	r := parseRaw([]byte(sampleSPBRaw))
	if !r.ok {
		t.Fatal("raw must parse")
	}
	if r.title != "3-к. квартира, 80,4 м², 4/5 эт." {
		t.Errorf("title = %q", r.title)
	}
	if r.address != "Серпуховская ул., 6" || r.city != "Санкт-Петербург" || r.metro != "Технологический ин-т I" {
		t.Errorf("address/city/metro = %q/%q/%q", r.address, r.city, r.metro)
	}
	if r.category != "Квартиры" {
		t.Errorf("category = %q", r.category)
	}
	if r.lat == nil || r.lon == nil || *r.lat != 59.9166 || *r.lon != 30.322327 {
		t.Errorf("coords = %v,%v", r.lat, r.lon)
	}
	if r.isActual == nil || *r.isActual != 11 {
		t.Errorf("isActual = %v", r.isActual)
	}
	if r.timeCreated == nil || r.timeCreated.Format(time.RFC3339) != "2026-12-18T11:08:00Z" {
		t.Errorf("timeCreated = %v", r.timeCreated)
	}

	// Фото: только http(s), порядок сохранён, дубли убраны.
	if len(r.photos) != 2 || r.photos[0] != "https://20.img.avito.st/image/1/1.aaa" || r.photos[1] != "https://30.img.avito.st/image/1/1.bbb" {
		t.Errorf("photos = %#v", r.photos)
	}

	attrs := BuildAttributes(r, map[string]string{
		"Тип дома":    "Кирпичный", // дубль raw — не добавлять
		"Площадь":     "80",
		"О квартире":  "map[Высота потолков:3.2 м Ремонт:требует ремонта]",
		"description": "дубль описания",
		"metro":       "Технологический ин-т I",
		"Тип объявления (параметр)": "Продам",
		"phone_region": "Санкт-Петербург", // контактный ключ — не отдавать
	})
	has := func(key, value, group string) bool {
		for _, a := range attrs {
			if a.Key == key && a.Value == value && a.Group == group {
				return true
			}
		}
		return false
	}
	if !has("Тип дома", "Кирпичный", "") {
		t.Error("attrs: нет Тип дома=Кирпичный из params")
	}
	if !has("Ремонт", "требует ремонта", "О квартире") {
		t.Error("attrs: нет Ремонт=требует ремонта группы О квартире")
	}
	if !has("Год постройки", "1902", "О доме") {
		t.Error("attrs: нет Год постройки из params2")
	}
	if !has("Название", "Свобода", "ЖК") || !has("Адрес", "Краснодар, ул. Семигорская", "ЖК") {
		t.Error("attrs: нет параметров ЖК из gk_params")
	}
	if !has("Тип объявления (параметр)", "Продам", "CH") || !has("metro", "Технологический ин-т I", "CH") {
		t.Error("attrs: нет полезных CH attributes")
	}
	if has("О квартире", "map[Высота потолков:3.2 м Ремонт:требует ремонта]", "CH") {
		t.Error("attrs: map[...]-мусор из CH не должен попадать")
	}
	if has("description", "дубль описания", "CH") {
		t.Error("attrs: description не должен дублироваться в attributes")
	}
	for _, a := range attrs {
		lk := strings.ToLower(a.Key)
		if strings.Contains(lk, "телефон") || strings.Contains(lk, "phone") || strings.Contains(lk, "person") {
			t.Errorf("attrs: контактный ключ %q не должен отдаваться", a.Key)
		}
		if strings.Contains(a.Value, "999 123") || strings.Contains(a.Value, "79991234567") {
			t.Errorf("attrs: телефон в значении %q не замаскирован: %q", a.Key, a.Value)
		}
	}
	if !has("Комментарий", "звоните [телефон скрыт]", "") {
		t.Errorf("attrs: телефон в params не замаскирован: %#v", attrs)
	}

	// additional_params: полный список, включая param_* и вложенные пути.
	params := BuildAdditionalParams(r, map[string]string{"metro": "Технологический ин-т I"})
	find := func(key string) (string, bool) {
		for _, p := range params {
			if p.Key == key {
				return p.Value, true
			}
		}
		return "", false
	}
	for _, want := range []struct{ key, val string }{
		{"Этаж", "4"},
		{"О доме / Тип дома", "кирпичный"},
		{"О квартире / Этаж", "4 из 5"},
		{"ЖК / Название", "Свобода"},
		{"param_12721", "10"},
		{"metro", "Технологический ин-т I"},
		{"Комментарий", "звоните [телефон скрыт]"},
		{"О квартире / Комментарий", "[телефон скрыт]"},
	} {
		got, ok := find(want.key)
		if !ok || got != want.val {
			t.Errorf("additional_params[%q] = %q (ok=%v), want %q", want.key, got, ok, want.val)
		}
	}
	for _, p := range params {
		lk := strings.ToLower(p.Key)
		if strings.Contains(lk, "phone") || strings.Contains(lk, "person") || strings.Contains(lk, "телефон") || strings.Contains(lk, "contact") {
			t.Errorf("additional_params: контактный ключ %q не должен отдаваться", p.Key)
		}
		if strings.Contains(p.Value, "999 123") || strings.Contains(p.Value, "79991234567") {
			t.Errorf("additional_params: телефон в значении %q не замаскирован: %q", p.Key, p.Value)
		}
	}
	if _, ok := find("Телефон"); ok {
		t.Error("additional_params: ключ Телефон не должен отдаваться")
	}
	if _, ok := find("ЖК / description"); ok {
		t.Error("additional_params: описание ЖК не должно попадать в additional_params")
	}
	if r.wallMaterial != "Кирпичный" {
		t.Errorf("wallMaterial = %q", r.wallMaterial)
	}
	if r.condition != "требует ремонта" {
		t.Errorf("condition = %q", r.condition)
	}
}

func TestParseRawPhotosShapes(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{
			name: "imgurl array",
			raw:  `{"images":[{"imgurl":"https://a/1.jpg"},{"imgurl":"https://a/2.jpg"}]}`,
			want: []string{"https://a/1.jpg", "https://a/2.jpg"},
		},
		{
			name: "url fallback and strings",
			raw:  `{"images":[{"url":"https://b/1.jpg"},"https://b/2.jpg",{"imgurl":""},{}]}`,
			want: []string{"https://b/1.jpg", "https://b/2.jpg"},
		},
		{
			name: "json string",
			raw:  `{"images":"[{\"imgurl\":\"https://c/1.jpg\"}]"}`,
			want: []string{"https://c/1.jpg"},
		},
		{
			name: "invalid schemes and duplicates",
			raw:  `{"images":[{"imgurl":"javascript:alert(1)"},{"imgurl":"ftp://x/1"},{"imgurl":"https://d/1.jpg"},{"imgurl":"https://d/1.jpg"}]}`,
			want: []string{"https://d/1.jpg"},
		},
		{
			name: "missing or null",
			raw:  `{"images":null}`,
			want: []string{},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := parseRaw([]byte(c.raw))
			if len(r.photos) != len(c.want) {
				t.Fatalf("photos = %#v, want %#v", r.photos, c.want)
			}
			for i := range c.want {
				if r.photos[i] != c.want[i] {
					t.Errorf("photos[%d] = %q, want %q", i, r.photos[i], c.want[i])
				}
			}
		})
	}
}

func TestParseRawEmptyAndBroken(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte("   "), []byte("not json"), []byte("{}")} {
		r := parseRaw(raw)
		if r.ok && len(raw) > 0 && string(raw) == "{}" {
			// {} — валидный JSON, но пустой объект: ok=true, значений нет.
		}
		if len(r.photos) != 0 || len(r.attrs) != 0 || len(r.additional) != 0 {
			t.Errorf("raw %q: expected empty parse, got photos=%v attrs=%v add=%v", raw, r.photos, r.attrs, r.additional)
		}
		if r.photos == nil || r.attrs == nil || r.additional == nil {
			t.Errorf("raw %q: slices must be non-nil", raw)
		}
	}
}

func TestObservationIDMatchesClickHouse(t *testing.T) {
	// Значения сверены с реальными строками market.listings_history (18.12.2026).
	cases := []struct {
		source int
		avit   string
		month  string
		want   string
	}{
		{1, "1021192411", "2022-10", "ads_0c7b0ddccfd5ef7ea204c95d66bf2618"},
		{1, "1021192411", "2023-06", "ads_bdd3a8f592807697d4510b5be73ea3df"},
		{1, "1021192411", "2024-10", "ads_bb82c55479f5dcfb37cbe8c4e532fd62"},
		{1, "8565442273", "2026-12", "ads_0bb953a716de92a8591cfa691db2cbb4"},
	}
	for _, c := range cases {
		tm, err := time.Parse("2006-01", c.month)
		if err != nil {
			t.Fatal(err)
		}
		if got := ObservationID(c.source, c.avit, tm); got != c.want {
			t.Errorf("ObservationID(%d,%s,%s) = %s, want %s", c.source, c.avit, c.month, got, c.want)
		}
	}
	if ObservationID(0, "x", time.Now()) != "" || ObservationID(1, "", time.Now()) != "" {
		t.Error("ObservationID must be empty for incomplete identity")
	}
}

func TestParseRef(t *testing.T) {
	cases := []struct {
		name    string
		id      string
		query   string
		kind    RefKind
		src     int
		av      string
		obs     string
		canon   string
		wantErr bool
	}{
		{name: "listing id", id: "ads:1:1021192411", kind: RefListing, src: 1, av: "1021192411", canon: "ads:1:1021192411"},
		{name: "listing id leading zero", id: "ads:01:abc_DEF-1.x", kind: RefListing, src: 1, av: "abc_DEF-1.x", canon: "ads:1:abc_DEF-1.x"},
		{name: "obs prefix", id: "obs:ads_0c7b0ddccfd5ef7ea204c95d66bf2618", kind: RefObservation, obs: "ads_0c7b0ddccfd5ef7ea204c95d66bf2618"},
		{name: "raw observation id", id: "ads_0bb953a716de92a8591cfa691db2cbb4", kind: RefObservation, obs: "ads_0bb953a716de92a8591cfa691db2cbb4"},
		{name: "sha256 hex", id: strings.Repeat("a", 64), kind: RefObservation, obs: strings.Repeat("a", 64)},
		{name: "query wins", id: "ads:1:1", query: "obs:ads_0bb953a716de92a8591cfa691db2cbb4", kind: RefObservation, obs: "ads_0bb953a716de92a8591cfa691db2cbb4"},
		{name: "query with underscore path", id: "_", query: "ads_0bb953a716de92a8591cfa691db2cbb4", kind: RefObservation, obs: "ads_0bb953a716de92a8591cfa691db2cbb4"},
		{name: "empty", id: "", wantErr: true},
		{name: "bad source", id: "ads:x:1", wantErr: true},
		{name: "zero source", id: "ads:0:1", wantErr: true},
		{name: "empty avitoid", id: "ads:1:", wantErr: true},
		{name: "bad avitoid", id: "ads:1:a b", wantErr: true},
		{name: "unknown format", id: "listing-1", wantErr: true},
		{name: "bad obs", id: "obs:a b", wantErr: true},
		{name: "obs too short", id: "obs:ab", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ref, err := ParseRef(c.id, c.query)
			if c.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", ref)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ref.Kind != c.kind {
				t.Errorf("kind = %q, want %q", ref.Kind, c.kind)
			}
			if c.kind == RefListing {
				if ref.SourceID != c.src || ref.Avitoid != c.av || ref.ListingID != c.canon {
					t.Errorf("listing ref = %+v", ref)
				}
			} else if ref.ObservationID != c.obs {
				t.Errorf("observation id = %q, want %q", ref.ObservationID, c.obs)
			}
		})
	}
}

func TestLookupDoesNotOverwriteFlatParams(t *testing.T) {
	r := parseRaw([]byte(`{
		"params": {"Тип дома": "Кирпичный", "Срок аренды": "На длительный срок"},
		"params2": {"О доме": {"Тип дома": "кирпичный"}, "О квартире": {"Срок аренды": "Посуточно"}}
	}`))
	// Плоские params приоритетнее вложенных params2.
	if r.wallMaterial != "Кирпичный" {
		t.Errorf("wallMaterial = %q, want Кирпичный", r.wallMaterial)
	}
	if got := deriveRentPeriod("rent", r.lookup); got != "long" {
		t.Errorf("rent period = %q, want long (из params, не params2)", got)
	}
}
