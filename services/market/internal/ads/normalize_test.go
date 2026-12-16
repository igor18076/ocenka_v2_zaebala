package ads

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNormalizeApartmentSale(t *testing.T) {
	raw := json.RawMessage(`{
		"id": 555000111,
		"avitoid": "1234567890",
		"source_id": 1,
		"source": "avito.ru",
		"time": "2026-12-15 12:00:00",
		"time_source_created": "2026-12-14 09:30:00",
		"url": "https://www.avito.ru/item/1234567890",
		"title": "2-к. квартира, 54 м², 5/12 эт.",
		"description": "Продаётся квартира",
		"price": 12500000,
		"price_metric": "₽",
		"nedvigimost_type_id": 1,
		"person_type_id": 1,
		"phone": "89990001122",
		"person": "Иван",
		"contactname": "Иван",
		"cat1_id": 1,
		"cat1": "Недвижимость",
		"cat2_id": 2,
		"cat2": "Квартиры",
		"region": "Москва",
		"city1": "Москва",
		"district_only": "Хамовники",
		"address": "ул. Тестовая, 1",
		"coords": {"lat": 55.7558, "lng": 37.6173},
		"is_actual": 11,
		"params": {
			"param_1945": "2",
			"param_1957": "Вторичка",
			"param_2009": "Кирпичный",
			"param_2113": "5",
			"param_2213": "12",
			"param_2313": "54.0",
			"param_12721": "10",
			"param_12722": "31"
		}
	}`)
	n, err := Normalize(raw, nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, 1, n.SourceID)
	require.Equal(t, "1234567890", n.Avitoid)
	require.Equal(t, "apartment", n.PropertyType)
	require.Equal(t, "sale", n.DealType)
	require.Equal(t, "offer", n.PriceKind)
	require.Equal(t, "Москва", n.Region)
	require.Equal(t, "RUB", n.Currency)
	require.NotNil(t, n.Price)
	require.Equal(t, "12500000", n.Price.String())
	require.NotNil(t, n.AreaM2)
	require.Equal(t, "54", n.AreaM2.StringFixed(0))
	require.NotNil(t, n.PricePerM2)
	require.Equal(t, "231481.48", n.PricePerM2.StringFixed(2))
	require.NotNil(t, n.Rooms)
	require.Equal(t, 2, *n.Rooms)
	require.NotNil(t, n.Floor)
	require.Equal(t, 5, *n.Floor)
	require.NotNil(t, n.FloorsTotal)
	require.Equal(t, 12, *n.FloorsTotal)
	require.NotNil(t, n.SourceCreatedAt)
	require.Equal(t, "2026-12-01", n.VersionMonth.Format("2006-01-02"), "версия определяется месяцем")
	require.Equal(t, time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), n.ObservedAt)
	require.NotNil(t, n.Lat)
	require.NotNil(t, n.Lon)
	// Персональные контактные данные не сохраняются.
	require.NotContains(t, n.Raw, "phone")
	require.NotContains(t, n.Raw, "person")
	require.NotContains(t, n.Raw, "contactname")
	require.NotContains(t, string(n.RawJSON), "89990001122")
	require.NotContains(t, n.Attributes, "Телефон")
	// Флаги качества: координаты/цена/площадь есть, сделка известна.
	require.NotContains(t, n.QualityFlags, "missing_price")
	require.NotContains(t, n.QualityFlags, "missing_area")
	require.NotContains(t, n.QualityFlags, "unknown_deal")
	require.NotContains(t, n.QualityFlags, "missing_coords")
	require.Greater(t, n.QualityScore, 70)
	// Идентификаторы детерминированы.
	require.Equal(t, "ads:1:1234567890", n.ListingID())
	require.Equal(t, n.ObservationID(), mustObservationID(t, raw))
}

func mustObservationID(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	n, err := Normalize(raw, nil, time.Now())
	require.NoError(t, err)
	return n.ObservationID()
}

func TestNormalizeIdentityChangesByMonthAndSource(t *testing.T) {
	base := `{"id":1,"avitoid":"42","source_id":4,"time":"%s","price":1000,"nedvigimost_type_id":2,"cat1_id":1,"cat2_id":2,"params":{"param_2515":"30"}}`
	n1, err := Normalize(json.RawMessage(strings.Replace(base, "%s", "2026-11-30 23:59:59", 1)), nil, time.Now())
	require.NoError(t, err)
	n2, err := Normalize(json.RawMessage(strings.Replace(base, "%s", "2026-12-01 00:00:00", 1)), nil, time.Now())
	require.NoError(t, err)
	require.NotEqual(t, n1.ObservationID(), n2.ObservationID(), "разные месячные версии")
	require.Equal(t, n1.ListingID(), n2.ListingID(), "одно объявление")
	require.Equal(t, "cian", n1.SourceCode)

	src2 := strings.Replace(base, `"source_id":4`, `"source_id":3`, 1)
	src2 = strings.Replace(src2, "%s", "2026-11-30 23:59:59", 1)
	n3, err := Normalize(json.RawMessage(src2), nil, time.Now())
	require.NoError(t, err)
	require.NotEqual(t, n1.ListingID(), n3.ListingID(), "идентичность включает source_id")
	require.Equal(t, "yandex_realty", n3.SourceCode)
}

func TestNormalizeRentStudioAndParamDictionary(t *testing.T) {
	raw := json.RawMessage(`{
		"id": 7, "avitoid": "777", "source_id": 4, "time": "2026-12-10 10:00:00",
		"price": "45000", "nedvigimost_type_id": 2, "cat1_id": 1, "cat2_id": 2,
		"region": "Санкт-Петербург", "city1": "Санкт-Петербург",
		"coords": {"lat": 59.93, "lng": 30.33},
		"params": {"param_2019": "Студия", "param_2515": "28,5", "param_2078": "Монолитный", "param_2315": "7", "param_2415": "16"}
	}`)
	defs := map[string]string{"2019": "Количество комнат", "2515": "Площадь", "2078": "Тип дома"}
	n, err := Normalize(raw, defs, time.Now())
	require.NoError(t, err)
	require.Equal(t, "rent", n.DealType)
	require.NotNil(t, n.Rooms)
	require.Equal(t, 0, *n.Rooms, "студия")
	require.Equal(t, "true", n.Attributes["studio"])
	require.NotNil(t, n.AreaM2)
	require.Equal(t, "28.5", n.AreaM2.String())
	require.NotNil(t, n.Floor)
	require.Equal(t, 7, *n.Floor)
	require.NotNil(t, n.FloorsTotal)
	require.Equal(t, 16, *n.FloorsTotal)
	require.Equal(t, "Монолитный", n.WallMaterial)
	require.NotNil(t, n.PricePerM2)
}

func TestNormalizeLandAreaUnits(t *testing.T) {
	base := `{
		"id": 700000001, "avitoid": "land-units-1", "source_id": 1,
		"time": "2026-12-10 10:00:00", "price": 1000000, "nedvigimost_type_id": 1,
		"cat1_id": 1, "cat2_id": 5, "region": "Иркутская область", "city1": "Иркутск",
		"coords": {"lat": 52.28, "lng": 104.28},
		"title": "Участок 49 сот.", "description": "",
		"params": {"Площадь": "49"},
		"params2": {"Об участке": {"Площадь": "49 сот."}}
	}`
	n, err := Normalize(json.RawMessage(base), nil, time.Now())
	require.NoError(t, err)
	require.NotNil(t, n.AreaM2)
	require.Equal(t, "4900", n.AreaM2.StringFixed(0), "49 соток = 4900 м²")
	require.NotNil(t, n.PricePerM2)
	require.Equal(t, "204.08", n.PricePerM2.StringFixed(2))
	require.Equal(t, "sotka", n.Attributes["land_area_unit"])
	require.Contains(t, n.QualityFlags, "land_area_unit_converted")
	require.NotContains(t, n.QualityFlags, "land_area_unit_unverified")

	ha := strings.Replace(base, `"title": "Участок 49 сот."`, `"title": "Участок 2 га"`, 1)
	ha = strings.Replace(ha, `"price": 1000000`, `"price": 2000000`, 1)
	ha = strings.Replace(ha, `"Площадь": "49"`, `"Площадь": "2"`, 1)
	ha = strings.Replace(ha, `"Площадь": "49 сот."`, `"Площадь": "2 га"`, 1)
	n, err = Normalize(json.RawMessage(ha), nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, "20000", n.AreaM2.StringFixed(0), "2 га = 20000 м²")
	require.Equal(t, "100.00", n.PricePerM2.StringFixed(2))
	require.Equal(t, "ha", n.Attributes["land_area_unit"])

	m2 := strings.Replace(base, `"title": "Участок 49 сот."`, `"title": "Участок 600 м²"`, 1)
	m2 = strings.Replace(m2, `"Площадь": "49"`, `"Площадь": "600"`, 1)
	m2 = strings.Replace(m2, `"params2": {"Об участке": {"Площадь": "49 сот."}}`, `"params2": {}`, 1)
	n, err = Normalize(json.RawMessage(m2), nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, "600", n.AreaM2.StringFixed(0))
	require.Equal(t, "1666.67", n.PricePerM2.StringFixed(2))
	require.Equal(t, "m2", n.Attributes["land_area_unit"])

	// Ключ params2 «Площадь, сот.» надёжнее заголовка «4.25 га»: площадь = 425
	// соток → 42 500 м² (а не 4.25 млн м² и не 425 м²).
	keyed := strings.Replace(base, `"title": "Участок 49 сот."`, `"title": "Участок 4.25 га (СНТ, ДНП)"`, 1)
	keyed = strings.Replace(keyed, `"price": 1000000`, `"price": 4200000`, 1)
	keyed = strings.Replace(keyed, `"Площадь": "49"`, `"Площадь": "425"`, 1)
	keyed = strings.Replace(keyed, `"params2": {"Об участке": {"Площадь": "49 сот."}}`, `"params2": {"Об объекте": {"Площадь, сот.": "425"}}`, 1)
	n, err = Normalize(json.RawMessage(keyed), nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, "42500", n.AreaM2.StringFixed(0))
	require.Equal(t, "sotka", n.Attributes["land_area_unit"])
	require.Equal(t, "98.82", n.PricePerM2.StringFixed(2))

	// JSON-число с длинной дробью (24.600000000000001) не должно мешать
	// распознать «24.6 сот.» в заголовке (v4): площадь 2460 м², а не 24.6.
	floaty := strings.Replace(base, `"title": "Участок 49 сот."`, `"title": "Участок, 24.6 сот.,"`, 1)
	floaty = strings.Replace(floaty, `"price": 1000000`, `"price": 700000`, 1)
	floaty = strings.Replace(floaty, `"Площадь": "49"`, `"Площадь": 24.600000000000001`, 1)
	floaty = strings.Replace(floaty, `"params2": {"Об участке": {"Площадь": "49 сот."}}`, `"params2": {}`, 1)
	n, err = Normalize(json.RawMessage(floaty), nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, "2460", n.AreaM2.StringFixed(0))
	require.Equal(t, "sotka", n.Attributes["land_area_unit"])
	require.Equal(t, "284.55", n.PricePerM2.StringFixed(2))
	require.Contains(t, n.QualityFlags, "land_area_unit_converted")
	require.NotContains(t, n.QualityFlags, "land_area_unit_unverified")

	// v5: заголовок «3 га», а «Площадь» = 300 (сотки) или 30000 (м²) —
	// число не совпадает, работает ratio-эвристика (3 га = 300 соток).
	ratio := strings.Replace(base, `"title": "Участок 49 сот."`, `"title": "Участок 3 га (промназначения)"`, 1)
	ratio = strings.Replace(ratio, `"price": 1000000`, `"price": 270000`, 1)
	ratio = strings.Replace(ratio, `"Площадь": "49"`, `"Площадь": "300"`, 1)
	ratio = strings.Replace(ratio, `"params2": {"Об участке": {"Площадь": "49 сот."}}`, `"params2": {}`, 1)
	n, err = Normalize(json.RawMessage(ratio), nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, "30000", n.AreaM2.StringFixed(0))
	require.Equal(t, "sotka", n.Attributes["land_area_unit"])
	require.Equal(t, "9.00", n.PricePerM2.StringFixed(2))
	require.Contains(t, n.QualityFlags, "land_area_unit_converted")

	ratioM2 := strings.Replace(ratio, `"title": "Участок 3 га (промназначения)"`, `"title": "Участок 3 га"`, 1)
	ratioM2 = strings.Replace(ratioM2, `"Площадь": "300"`, `"Площадь": "30000"`, 1)
	ratioM2 = strings.Replace(ratioM2, `"price": 270000`, `"price": 3000000`, 1)
	n, err = Normalize(json.RawMessage(ratioM2), nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, "30000", n.AreaM2.StringFixed(0), "уже м² — не домножаем")
	require.Equal(t, "m2", n.Attributes["land_area_unit"])
	require.Equal(t, "100.00", n.PricePerM2.StringFixed(2))

	ratioFraction := strings.Replace(ratio, `"title": "Участок 3 га (промназначения)"`, `"title": "Участок 7,2 га (СНТ, ДНП)"`, 1)
	ratioFraction = strings.Replace(ratioFraction, `"Площадь": "300"`, `"Площадь": "720"`, 1)
	ratioFraction = strings.Replace(ratioFraction, `"price": 270000`, `"price": 600000`, 1)
	n, err = Normalize(json.RawMessage(ratioFraction), nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, "72000", n.AreaM2.StringFixed(0))
	require.Equal(t, "8.33", n.PricePerM2.StringFixed(2))

	unknown := strings.Replace(base, `"title": "Участок 49 сот."`, `"title": "Участок"`, 1)
	unknown = strings.Replace(unknown, `"params2": {"Об участке": {"Площадь": "49 сот."}}`, `"params2": {}`, 1)
	n, err = Normalize(json.RawMessage(unknown), nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, "49", n.AreaM2.StringFixed(0), "без единицы площадь не домножается")
	require.Contains(t, n.QualityFlags, "land_area_unit_unverified")
	require.NotContains(t, n.QualityFlags, "land_area_unit_converted")
}

func TestNormalizeTransport(t *testing.T) {
	// Транспорт (cat1=21, cat2=22) храним в домене vehicle; поиск/аналитика
	// недвижимости фильтруют domain=real_estate и не смешиваются с ним.
	raw := json.RawMessage(`{
		"id": 670000001, "avitoid": "1234567890123456789", "source_id": 1,
		"time": "2026-12-10 10:00:00", "price": 2500000, "nedvigimost_type_id": 1,
		"cat1_id": 21, "cat2_id": 22, "region": "Иркутская область", "city1": "Иркутск",
		"title": "Toyota Camry 2.5 AT, 2022",
		"coords": {"lat": 52.28, "lng": 104.28},
		"params": {"Год выпуска": "2022", "Пробег": "45000"}
	}`)
	n, err := Normalize(raw, nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, "vehicle", n.Domain)
	require.Equal(t, "car", n.PropertyType)
	require.Equal(t, "sale", n.DealType)
	require.NotNil(t, n.Price)
	require.Equal(t, "2500000", n.Price.String())
	require.NotNil(t, n.Lat)
}

func TestNormalizeOutOfRangeAreaPricePPM(t *testing.T) {
	// Реальный кейс ADS id 679988647: «Площадь» 380611141817931 (соток)
	// раньше роняла вставку numeric(14,2) и блокировала страницу скана.
	base := `{
		"id": 679988647, "avitoid": "6040513040695792451", "source_id": 1,
		"time": "2026-03-15 20:48:13", "price": 550000, "nedvigimost_type_id": 1,
		"cat1_id": 1, "cat2_id": 5, "region": "Иркутская область", "city1": "Иркутск",
		"coords": {"lat": 52.28, "lng": 104.28},
		"params": {"Площадь": "380611141817931"}
	}`
	n, err := Normalize(json.RawMessage(base), nil, time.Now())
	require.NoError(t, err)
	require.Nil(t, n.AreaM2, "огромная площадь не должна попадать в numeric(14,2)")
	require.Nil(t, n.PricePerM2)
	require.Contains(t, n.QualityFlags, "area_out_of_range")
	require.NotNil(t, n.Price)
	require.Equal(t, "550000", n.Price.String())

	// Цена выше безопасного предела numeric(18,2) — не вставляем, помечаем.
	bigPrice := strings.Replace(base, `"price": 550000`, `"price": "10000000000000000000"`, 1)
	bigPrice = strings.Replace(bigPrice, `"Площадь": "380611141817931"`, `"Площадь": "100"`, 1)
	n, err = Normalize(json.RawMessage(bigPrice), nil, time.Now())
	require.NoError(t, err)
	require.Nil(t, n.Price)
	require.Nil(t, n.PricePerM2)
	require.Contains(t, n.QualityFlags, "price_out_of_range")

	// Аномальный ₽/м² (цена в пределах, площадь крошечная) — не вставляем.
	hugePPM := strings.Replace(base, `"price": 550000`, `"price": 900000000000000`, 1)
	hugePPM = strings.Replace(hugePPM, `"Площадь": "380611141817931"`, `"Площадь": "0.5"`, 1)
	n, err = Normalize(json.RawMessage(hugePPM), nil, time.Now())
	require.NoError(t, err)
	require.NotNil(t, n.Price)
	require.NotNil(t, n.AreaM2)
	require.Nil(t, n.PricePerM2)
	require.Contains(t, n.QualityFlags, "price_per_m2_out_of_range")
}

func TestNormalizeMissingAndInvalidData(t *testing.T) {
	raw := json.RawMessage(`{
		"id": 8, "avitoid": "888", "source_id": 5, "time": "2026-12-10 10:00:00",
		"price": 0, "nedvigimost_type_id": 3, "cat1_id": 1, "cat2_id": 4,
		"coords": {"lat": 999, "lng": 999}
	}`)
	n, err := Normalize(raw, nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, "house", n.PropertyType)
	require.Equal(t, "unknown", n.DealType, "куплю — не предложение")
	require.Equal(t, "demand", n.PriceKind)
	require.Nil(t, n.Price)
	require.Contains(t, n.QualityFlags, "missing_price")
	require.Contains(t, n.QualityFlags, "unknown_deal")
	require.Contains(t, n.QualityFlags, "missing_area")
	require.Contains(t, n.QualityFlags, "invalid_coords")
	require.Contains(t, n.QualityFlags, "missing_region")
	require.Less(t, n.QualityScore, 60)
	require.Nil(t, n.Lat)
	require.Nil(t, n.PricePerM2)
}

func TestNormalizePriceAnomaly(t *testing.T) {
	raw := json.RawMessage(`{
		"id": 9, "avitoid": "999", "source_id": 1, "time": "2026-12-10 10:00:00",
		"price": 40000, "nedvigimost_type_id": 1, "cat1_id": 1, "cat2_id": 2,
		"region": "Москва", "city1": "Москва", "coords": {"lat": 55.7, "lng": 37.6},
		"params": {"param_1945": "2", "param_2313": "54"}
	}`)
	n, err := Normalize(raw, nil, time.Now())
	require.NoError(t, err)
	require.Contains(t, n.QualityFlags, "price_per_m2_anomaly")
	require.Contains(t, n.QualityFlags, "price_anomaly")
}

func TestNormalizeRejectsBrokenRows(t *testing.T) {
	_, err := Normalize(json.RawMessage(`not json`), nil, time.Now())
	require.Error(t, err)
	_, err = Normalize(json.RawMessage(`{"source_id": 1, "time": "2026-12-10 10:00:00"}`), nil, time.Now())
	require.Error(t, err, "нет avitoid")
	_, err = Normalize(json.RawMessage(`{"source_id": 1, "avitoid": "1", "time": "bad"}`), nil, time.Now())
	require.Error(t, err)
}

func TestParseAPITime(t *testing.T) {
	ts, err := ParseAPITime("2026-12-15 12:00:00")
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), ts)
	ts2, err := ParseAPITime("2026-12-15T12:00:00+03:00")
	require.NoError(t, err)
	require.Equal(t, ts, ts2)
	_, err = ParseAPITime("")
	require.Error(t, err)
}

func TestExtractParamDefs(t *testing.T) {
	data := json.RawMessage(`{
		"data": [
			{"id": 1945, "name": "Количество комнат", "values": ["Студия", 2]},
			{"id": "param_2313", "title": "Площадь"},
			{"group": "x", "children": [{"param_id": 2009, "label": "Тип дома"}]},
			{"id": 1}
		]
	}`)
	defs := ExtractParamDefs(data)
	require.Equal(t, "Количество комнат", defs["1945"])
	require.Equal(t, "Площадь", defs["2313"])
	require.Equal(t, "Тип дома", defs["2009"])
	require.Len(t, defs, 3)
}

func TestEarliestAPITime(t *testing.T) {
	rows := []json.RawMessage{
		json.RawMessage(`{"time":"2026-12-15 10:05:00"}`),
		json.RawMessage(`{"time":"2026-12-15 10:00:00"}`),
		json.RawMessage(`{"time":"bad"}`),
	}
	got := earliestAPITime(rows)
	require.Equal(t, time.Date(2026, 12, 15, 7, 0, 0, 0, time.UTC), got)
}

func TestBatchForVersionsDeterministic(t *testing.T) {
	v1 := &Normalized{SourceID: 1, Avitoid: "1", VersionMonth: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), RawSHA256: "aaa"}
	v2 := &Normalized{SourceID: 1, Avitoid: "2", VersionMonth: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), RawSHA256: "bbb"}
	a := batchForVersions([]*Normalized{v1, v2})
	b := batchForVersions([]*Normalized{v2, v1})
	require.Equal(t, a, b, "порядок не влияет")
	v2.RawSHA256 = "ccc"
	c := batchForVersions([]*Normalized{v1, v2})
	require.NotEqual(t, a, c, "изменение содержимого меняет batch")
}

func TestNormalizeHumanReadableParams(t *testing.T) {
	// Фактический формат ответа API (например, cian): params с названиями.
	raw := json.RawMessage(`{
		"id": 690908334, "avitoid": "337805208", "source_id": 4, "type": "sale",
		"time": "2026-12-16 16:05:17", "price": 14200000, "cat1_id": 1, "cat2_id": 2,
		"title": "2-к кв. Самарская область, Самара Волжский просп., 45 (61.4 м²)",
		"city": "Самарская область, Самара", "city1": "Самара", "region": "Самарская область",
		"coords": {"lat": "53.210258", "lng": "50.120783"},
		"params": {
			"Тип объявления": "Продам",
			"Площадь": 61.4,
			"Количество комнат": 2,
			"Этаж": 5,
			"Этажей в доме": 12,
			"Тип дома": "Кирпичный",
			"Вид объекта": "Вторичка",
			"Площадь кухни": 9.5,
			"Жилая площадь": 37
		}
	}`)
	n, err := Normalize(raw, nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, "apartment", n.PropertyType)
	require.Equal(t, "sale", n.DealType)
	require.NotNil(t, n.AreaM2)
	require.Equal(t, "61.4", n.AreaM2.String())
	require.NotNil(t, n.Rooms)
	require.Equal(t, 2, *n.Rooms)
	require.NotNil(t, n.PricePerM2)
	require.NotNil(t, n.Floor)
	require.Equal(t, 5, *n.Floor)
	require.Equal(t, "Кирпичный", n.WallMaterial)
	require.Equal(t, "61.4", n.Attributes["Площадь"])
	require.Equal(t, "2", n.Attributes["Количество комнат"])
	require.Equal(t, "Самарская область", n.Region)
	require.Equal(t, "Самара", n.City)
	require.NotContains(t, n.QualityFlags, "missing_area")
	require.NotContains(t, n.QualityFlags, "missing_rooms")
	require.NotContains(t, n.QualityFlags, "unknown_deal")
}

func TestNormalizeTitleFallback(t *testing.T) {
	raw := json.RawMessage(`{
		"id": 10, "avitoid": "100", "source_id": 4, "time": "2026-12-16 10:00:00",
		"price": 9000000, "nedvigimost_type_id": 1, "cat1_id": 1, "cat2_id": 2,
		"region": "Москва", "city1": "Москва",
		"title": "Студия, 24.5 м², 3/9 эт.",
		"coords": {"lat": 55.7, "lng": 37.6}
	}`)
	n, err := Normalize(raw, nil, time.Now())
	require.NoError(t, err)
	require.NotNil(t, n.AreaM2)
	require.Equal(t, "24.5", n.AreaM2.String())
	require.Contains(t, n.QualityFlags, "area_from_title")
	require.NotNil(t, n.Rooms)
	require.Equal(t, 0, *n.Rooms)
	require.Equal(t, "true", n.Attributes["studio"])
	require.Contains(t, n.QualityFlags, "rooms_from_title")
}

func TestTitleParsers(t *testing.T) {
	v, ok := titleArea("2-к кв. ... (61.4 м²)")
	require.True(t, ok)
	require.Equal(t, "61.4", v)
	rooms, studio, ok := titleRooms("2-к кв. ...")
	require.True(t, ok)
	require.False(t, studio)
	require.Equal(t, 2, rooms)
	rooms, studio, ok = titleRooms("Студия, 24.5 м²")
	require.True(t, ok)
	require.True(t, studio)
	require.Equal(t, 0, rooms)
	_, ok = titleArea("Квартира без площади")
	require.False(t, ok)
}
