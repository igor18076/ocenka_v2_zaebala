package normalize

import (
	"strings"
)

// canonicalFields — allowlist канонических полей, которые понимает адаптер
// недвижимости. Всё остальное из файла сохраняется как атрибут (или описание).
const (
	FieldExternalID    = "external_id"
	FieldSourceURL     = "source_url"
	FieldObservedAt    = "observed_at"
	FieldPublishedAt   = "published_at"
	FieldPrice         = "price"
	FieldCurrency      = "currency"
	FieldPriceKind     = "price_kind"
	FieldDealType      = "deal_type"
	FieldPropertyType  = "property_type"
	FieldArea          = "area"
	FieldAreaUnit      = "area_unit"
	FieldRegion        = "region"
	FieldRegionCode    = "region_code"
	FieldCity          = "city"
	FieldDistrict      = "district"
	FieldAddress       = "address"
	FieldLat           = "lat"
	FieldLon           = "lon"
	FieldRooms         = "rooms"
	FieldFloor         = "floor"
	FieldFloorsTotal   = "floors_total"
	FieldYearBuilt     = "year_built"
	FieldWallMaterial  = "wall_material"
	FieldCondition     = "condition"
	FieldListingStatus = "listing_status"
	FieldDescription   = "description"
)

// canonicalFields — список для проверки конфигурации колонок.
var canonicalFields = []string{
	FieldExternalID, FieldSourceURL, FieldObservedAt, FieldPublishedAt,
	FieldPrice, FieldCurrency, FieldPriceKind, FieldDealType, FieldPropertyType,
	FieldArea, FieldAreaUnit, FieldRegion, FieldRegionCode, FieldCity, FieldDistrict,
	FieldAddress, FieldLat, FieldLon, FieldRooms, FieldFloor, FieldFloorsTotal,
	FieldYearBuilt, FieldWallMaterial, FieldCondition, FieldListingStatus, FieldDescription,
}

// IsCanonicalField сообщает, известно ли каноническое поле.
func IsCanonicalField(name string) bool {
	for _, f := range canonicalFields {
		if f == name {
			return true
		}
	}
	return false
}

// CanonicalFields возвращает копию списка канонических полей.
func CanonicalFields() []string {
	out := make([]string, len(canonicalFields))
	copy(out, canonicalFields)
	return out
}

// fieldAliases — синонимы заголовков файлов. Ключ — каноническое поле.
// Сравнение нечувствительно к регистру, «ё», пробелам и пунктуации.
var fieldAliases = map[string][]string{
	FieldExternalID: {"external_id", "externalid", "listing_id", "listingid", "id объявления",
		"id объявления (внешний)", "идентификатор", "ид", "id", "объявление id", "номер объявления",
		"код объявления", "внешний id", "external id"},
	FieldSourceURL: {"source_url", "sourceurl", "url", "ссылка", "ссылка на объявление", "link",
		"адрес объявления", "url объявления"},
	FieldObservedAt: {"observed_at", "observedat", "дата наблюдения", "дата", "date",
		"дата публикации", "published_at", "дата размещения", "дата снимка", "дата обновления"},
	FieldPublishedAt: {"published_at", "publishedat", "дата публикации", "дата размещения"},
	FieldPrice: {"price", "цена", "стоимость", "цена предложения", "стоимость объекта",
		"цена, руб", "цена руб", "price_rub", "asking_price", "цена продажи"},
	FieldCurrency:  {"currency", "валюта", "валюта цены", "currency_code"},
	FieldPriceKind: {"price_kind", "pricekind", "тип цены", "вид цены", "характер цены"},
	FieldDealType: {"deal_type", "dealtype", "тип сделки", "сделка", "вид сделки",
		"продажа/аренда", "операция"},
	FieldPropertyType: {"property_type", "propertytype", "тип", "тип объекта", "тип недвижимости",
		"категория", "object_type", "вид объекта"},
	FieldArea: {"area", "площадь", "общая площадь", "площадь общая", "area_m2", "area_sqm",
		"площадь м2", "площадь, м2", "метраж"},
	FieldAreaUnit:   {"area_unit", "areaunit", "единица площади", "ед изм площади"},
	FieldRegion:     {"region", "регион", "область", "край", "республика", "регион РФ", "subject"},
	FieldRegionCode: {"region_code", "regioncode", "код региона", "код субъекта", "region id"},
	FieldCity:       {"city", "город", "населенный пункт", "нас пункт", "city_name"},
	FieldDistrict:   {"district", "район", "округ", "муниципальный район", "district_name"},
	FieldAddress: {"address", "адрес", "адрес объекта", "location", "location_address",
		"местоположение"},
	FieldLat:   {"lat", "latitude", "широта", "latitude_deg", "y"},
	FieldLon:   {"lon", "lng", "longitude", "долгота", "longitude_deg", "x"},
	FieldRooms: {"rooms", "комнат", "комнатность", "количество комнат", "число комнат", "room_count"},
	FieldFloor: {"floor", "этаж", "этаж объекта", "floor_num"},
	FieldFloorsTotal: {"floors_total", "этажность", "количество этажей", "этажей в доме",
		"total_floors", "floors"},
	FieldYearBuilt:     {"year_built", "год постройки", "год", "year", "yearbuilt", "год ввода"},
	FieldWallMaterial:  {"wall_material", "материал стен", "стены", "стеновой материал", "material"},
	FieldCondition:     {"condition", "состояние", "состояние объекта", "отделка", "ремонт"},
	FieldListingStatus: {"listing_status", "status", "статус", "статус объявления", "состояние объявления"},
	FieldDescription:   {"description", "описание", "текст объявления", "комментарий", "notes"},
}

// normalizeKey приводит заголовок/значение к сравнимому виду: нижний регистр,
// ё→е, без пунктуации, одиночные пробелы.
func normalizeKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "ё", "е")
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r >= 'а' && r <= 'я':
			b.WriteRune(r)
			prevSpace = false
		case r == ' ' || r == '\t' || r == '_' || r == '-' || r == '.' || r == ',' || r == '/' ||
			r == '(' || r == ')' || r == '[' || r == ']' || r == ':' || r == '"' || r == '\'':
			if !prevSpace {
				b.WriteRune(' ')
				prevSpace = true
			}
		default:
			// прочие символы (№, %, °) игнорируем
		}
	}
	return strings.TrimSpace(b.String())
}

// aliasIndex — обратный индекс «нормализованный синоним → каноническое поле».
var aliasIndex = buildAliasIndex()

func buildAliasIndex() map[string]string {
	idx := make(map[string]string, 128)
	for field, aliases := range fieldAliases {
		idx[normalizeKey(field)] = field
		for _, a := range aliases {
			idx[normalizeKey(a)] = field
		}
	}
	return idx
}

// MatchField возвращает каноническое поле для заголовка файла.
func MatchField(header string) (string, bool) {
	field, ok := aliasIndex[normalizeKey(header)]
	return field, ok
}
