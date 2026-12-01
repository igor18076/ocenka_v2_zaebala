package normalize

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/geo"
	"ocenka/services/market/internal/identity"
)

// Версия нормализации входит в observation_id: изменение правил нормализации
// создаёт новые наблюдения (явный replay), а не перезаписывает историю.
const (
	// NormalizationVersion — текущая версия правил нормализации.
	NormalizationVersion = 2
	// SchemaVersionDefault — версия схемы адаптера по умолчанию.
	SchemaVersionDefault = 1
)

// RowError — ошибка строки, отправляемой в quarantine.
type RowError struct {
	Code   string `json:"code"`
	Field  string `json:"field,omitempty"`
	Detail string `json:"detail"`
}

// GeoPlace — результат геообогащения по справочнику.
type GeoPlace struct {
	RegionID   uint32
	RegionCode string
	RegionName string
	CityID     uint32
	CityName   string
}

// GeoResolver — справочник территорий (PostGIS + кэш).
type GeoResolver interface {
	Resolve(regionRaw, regionCodeRaw, cityRaw string) GeoPlace
	Reverse(lat, lon float64) (GeoPlace, bool)
}

// Config — параметры нормализации одной партии.
type Config struct {
	Scope           domain.Scope
	Domain          string
	SourceCode      string
	SchemaVersion   int
	BatchID         uuid.UUID
	Now             time.Time
	Columns         map[string]string // каноническое поле → заголовок в файле
	DefaultCurrency string
	Geo             GeoResolver
	AttributesMax   int
	DescriptionMax  int
}

// Result — нормализованное наблюдение и (возможно) причина отказа.
type Result struct {
	Observation *domain.Observation
	Errors      []RowError
	Warnings    []string
}

func (r Result) Failed() bool { return len(r.Errors) > 0 }

// Normalize превращает строку файла в наблюдение. Ошибки в полях идентичности
// (external_id, observed_at) и в деньгах/площади фатальны — строка уходит в
// quarantine, а не сохраняется с догадкой. Необязательные поля, которые не
// удалось разобрать, отбрасываются с quality-флагом.
func Normalize(fields map[string]string, cfg Config) Result {
	now := cfg.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if cfg.AttributesMax <= 0 {
		cfg.AttributesMax = 64
	}
	if cfg.DescriptionMax <= 0 {
		cfg.DescriptionMax = 4000
	}
	var res Result

	get := func(canonical string) string {
		// План колонок строится один раз на партию (canonical → заголовок
		// файла), поэтому на строку приходится не более двух обращений к map.
		if cfg.Columns != nil {
			if header, ok := cfg.Columns[canonical]; ok {
				return strings.TrimSpace(fields[header])
			}
		}
		return strings.TrimSpace(fields[canonical])
	}

	externalID := strings.TrimSpace(get(FieldExternalID))
	if externalID == "" {
		res.Errors = append(res.Errors, RowError{Code: "missing_external_id", Field: FieldExternalID,
			Detail: "external listing id is required for stable identity"})
		return res
	}
	if len(externalID) > 200 {
		res.Errors = append(res.Errors, RowError{Code: "external_id_too_long", Field: FieldExternalID,
			Detail: "external id exceeds 200 chars"})
		return res
	}

	observedRaw := get(FieldObservedAt)
	observedAt, err := ParseObservedAt(observedRaw)
	if err != nil {
		code := "observed_at_invalid"
		if observedRaw == "" {
			code = "observed_at_missing"
		}
		res.Errors = append(res.Errors, RowError{Code: code, Field: FieldObservedAt, Detail: err.Error()})
		return res
	}
	if observedAt.After(now.Add(30 * 24 * time.Hour)) {
		res.Errors = append(res.Errors, RowError{Code: "observed_at_too_far_future", Field: FieldObservedAt,
			Detail: "observed_at is more than 30 days in the future"})
		return res
	}

	var flags []string
	if observedAt.After(now) {
		flags = append(flags, "observed_at_future")
	}

	// --- деньги ---
	var price *decimal.Decimal
	var pricePerM2 *decimal.Decimal
	priceRaw := get(FieldPrice)
	currencyRaw := get(FieldCurrency)
	currency := ""
	priceKind := NormalizePriceKind(get(FieldPriceKind))
	if priceRaw != "" {
		parsed, codeFromValue, perr := ParseMoney(priceRaw)
		if perr != nil {
			ve, ok := perr.(*ValueError)
			if !ok {
				res.Errors = append(res.Errors, RowError{Code: "invalid_price", Field: FieldPrice, Detail: perr.Error()})
				return res
			}
			res.Errors = append(res.Errors, RowError{Code: ve.Code, Field: FieldPrice, Detail: ve.Detail})
			return res
		}
		if codeFromValue != "" {
			currency = codeFromValue
		}
		val := parsed
		price = &val
	}
	if currencyRaw != "" {
		norm, cerr := NormalizeCurrency(currencyRaw)
		if cerr != nil {
			res.Errors = append(res.Errors, RowError{Code: "currency_unknown", Field: FieldCurrency,
				Detail: "unsupported currency " + currencyRaw})
			return res
		}
		if currency != "" && norm != "" && currency != norm {
			res.Errors = append(res.Errors, RowError{Code: "currency_conflict", Field: FieldCurrency,
				Detail: "currency field conflicts with currency marker in price"})
			return res
		}
		if norm != "" {
			currency = norm
		}
	}
	if price != nil && currency == "" {
		// Источник не указал валюту. Для рынка РФ базовой валютой считаем RUB,
		// но это фиксируется флагом, чтобы не выдать допущение за факт.
		currency = cfg.DefaultCurrency
		if currency == "" {
			currency = "RUB"
		}
		flags = append(flags, "currency_assumed:"+currency)
	}

	// --- площадь ---
	var areaM2 *decimal.Decimal
	areaUnit := ""
	if areaRaw := get(FieldArea); areaRaw != "" {
		parsed, unit, aerr := ParseArea(areaRaw, get(FieldAreaUnit))
		if aerr != nil {
			ve, ok := aerr.(*ValueError)
			if !ok {
				res.Errors = append(res.Errors, RowError{Code: "invalid_area", Field: FieldArea, Detail: aerr.Error()})
				return res
			}
			res.Errors = append(res.Errors, RowError{Code: ve.Code, Field: FieldArea, Detail: ve.Detail})
			return res
		}
		areaM2 = &parsed
		areaUnit = unit
		if unit != "m2" {
			flags = append(flags, "area_converted_from:"+unit)
		}
	}
	if price != nil && areaM2 != nil && !areaM2.IsZero() {
		v := price.Div(*areaM2).Round(2)
		pricePerM2 = &v
		flags = append(flags, "price_per_m2_derived")
	}

	// --- координаты ---
	var lat, lon *float64
	latRaw := get(FieldLat)
	lonRaw := get(FieldLon)
	if (latRaw == "") != (lonRaw == "") {
		res.Errors = append(res.Errors, RowError{Code: "coordinate_incomplete", Field: FieldLat,
			Detail: "latitude and longitude must be provided together"})
		return res
	}
	var h3cell uint64
	if latRaw != "" {
		latV, lerr := ParseCoordinate(latRaw, true)
		if lerr != nil {
			res.Errors = append(res.Errors, RowError{Code: "coordinate_invalid", Field: FieldLat, Detail: lerr.Error()})
			return res
		}
		lonV, lerr := ParseCoordinate(lonRaw, false)
		if lerr != nil {
			res.Errors = append(res.Errors, RowError{Code: "coordinate_invalid", Field: FieldLon, Detail: lerr.Error()})
			return res
		}
		if verr := geo.Validate(latV, lonV); verr != nil {
			if geo.LooksSwapped(latV, lonV) {
				latV, lonV = lonV, latV
				flags = append(flags, "coordinate_swapped")
			} else {
				res.Errors = append(res.Errors, RowError{Code: "coordinate_invalid", Field: FieldLat,
					Detail: "coordinates out of range"})
				return res
			}
		}
		if latV == 0 && lonV == 0 {
			flags = append(flags, "coordinate_null_island")
		}
		cell, cerr := geo.Cell(latV, lonV)
		if cerr != nil {
			res.Errors = append(res.Errors, RowError{Code: "coordinate_invalid", Field: FieldLat, Detail: cerr.Error()})
			return res
		}
		hv, lv := latV, lonV
		lat, lon = &hv, &lv
		h3cell = cell
	}

	// --- прочие поля ---
	propertyType := NormalizePropertyType(get(FieldPropertyType))
	if propertyType == "unknown" || propertyType == "other" {
		flags = append(flags, "property_type_unconfirmed")
	}
	dealType := NormalizeDealType(get(FieldDealType))
	if dealType == "unknown" {
		flags = append(flags, "deal_type_unknown")
	}
	if priceKind == "" {
		flags = append(flags, "price_kind_unknown")
	}
	if price == nil {
		flags = append(flags, "missing_price")
	}
	if areaM2 == nil {
		flags = append(flags, "missing_area")
	}
	if lat == nil {
		flags = append(flags, "missing_coordinates")
	}

	regionRaw := NormalizeText(get(FieldRegion), 200)
	regionCode := strings.ToUpper(NormalizeText(get(FieldRegionCode), 32))
	cityRaw := NormalizeText(get(FieldCity), 200)
	district := NormalizeText(get(FieldDistrict), 200)
	address := NormalizeText(get(FieldAddress), 500)
	sourceURL := NormalizeText(get(FieldSourceURL), 2000)

	var place GeoPlace
	if cfg.Geo != nil {
		place = cfg.Geo.Resolve(regionRaw, regionCode, cityRaw)
		if place.RegionCode == "" && regionCode != "" {
			place.RegionCode = regionCode
		}
		if place.RegionName == "" && regionRaw != "" {
			place.RegionName = regionRaw
		}
		if place.CityName == "" && cityRaw != "" {
			place.CityName = cityRaw
		}
		if lat != nil && place.RegionID == 0 {
			if rev, ok := cfg.Geo.Reverse(*lat, *lon); ok {
				place = mergePlace(place, rev)
				flags = append(flags, "geo_reverse_geocoded")
			}
		}
	} else {
		place = GeoPlace{RegionCode: regionCode, RegionName: regionRaw, CityName: cityRaw}
	}
	if place.RegionID == 0 || place.CityID == 0 {
		flags = append(flags, "geo_unmatched")
	}

	ro := func(raw string, field string) *int {
		if raw == "" {
			return nil
		}
		v, err := ParseIntField(raw, field)
		if err != nil {
			flags = append(flags, "invalid_value:"+field)
			return nil
		}
		return &v
	}
	rooms := ro(get(FieldRooms), FieldRooms)
	if rooms != nil && (*rooms < 0 || *rooms > 100) {
		flags = append(flags, "invalid_value:"+FieldRooms)
		rooms = nil
	}
	floor := ro(get(FieldFloor), FieldFloor)
	floorsTotal := ro(get(FieldFloorsTotal), FieldFloorsTotal)
	yearBuilt := ro(get(FieldYearBuilt), FieldYearBuilt)
	if yearBuilt != nil && (*yearBuilt < 1600 || *yearBuilt > now.Year()+5) {
		flags = append(flags, "invalid_value:"+FieldYearBuilt)
		yearBuilt = nil
	}

	isActive := true
	switch normalizeKey(get(FieldListingStatus)) {
	case "removed", "снято", "снято с продажи", "архив", "archived", "неактивно", "inactive", "closed":
		isActive = false
		flags = append(flags, "listing_removed")
	case "", "active", "активно", "опубликовано", "published", "в продаже", "размещено":
	default:
		flags = append(flags, "listing_status_unrecognized")
	}

	attributes := map[string]string{}
	for header, v := range fields {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, known := MatchField(header); known {
			continue // описание и прочие канонические поля не дублируются в атрибутах
		}
		if len(attributes) >= cfg.AttributesMax {
			flags = append(flags, "attributes_truncated")
			break
		}
		if len(v) > 200 {
			v = v[:200]
		}
		attributes[NormalizeText(header, 60)] = v
	}

	description := NormalizeText(get(FieldDescription), cfg.DescriptionMax)

	schemaVersion := cfg.SchemaVersion
	if schemaVersion <= 0 {
		schemaVersion = SchemaVersionDefault
	}
	obsID := identity.ObservationID(cfg.Scope.Key, cfg.SourceCode, externalID, observedAt, schemaVersion, NormalizationVersion)
	listingID := identity.ListingID(cfg.Scope.Key, cfg.SourceCode, externalID)

	obs := &domain.Observation{
		ObservationID:        obsID,
		ListingID:            listingID,
		ScopeKey:             cfg.Scope.Key,
		ScopeKind:            cfg.Scope.Kind,
		TenantID:             cfg.Scope.TenantID,
		Domain:               cfg.Domain,
		SourceCode:           cfg.SourceCode,
		ExternalID:           externalID,
		SourceURL:            sourceURL,
		ObservedAt:           observedAt,
		BatchID:              cfg.BatchID,
		IngestedAt:           now.UTC(),
		SchemaVersion:        schemaVersion,
		NormalizationVersion: NormalizationVersion,
		RegionID:             place.RegionID,
		RegionCode:           strings.ToUpper(place.RegionCode),
		CityID:               place.CityID,
		City:                 place.CityName,
		District:             district,
		Address:              address,
		Lat:                  lat,
		Lon:                  lon,
		H3Cell:               h3cell,
		PropertyType:         propertyType,
		DealType:             dealType,
		PriceKind:            priceKind,
		Price:                price,
		Currency:             currency,
		PricePerM2:           pricePerM2,
		PricePerM2Derived:    pricePerM2 != nil,
		AreaM2:               areaM2,
		AreaUnit:             areaUnit,
		Rooms:                rooms,
		Floor:                floor,
		FloorsTotal:          floorsTotal,
		YearBuilt:            yearBuilt,
		WallMaterial:         NormalizeText(get(FieldWallMaterial), 100),
		Condition:            NormalizeText(get(FieldCondition), 100),
		Attributes:           attributes,
		IsActive:             isActive,
		Description:          description,
	}
	obs.QualityScore, obs.QualityFlags = Quality(obs, flags)
	obs.PayloadSHA256 = PayloadHash(obs)

	res.Observation = obs
	res.Warnings = flags
	return res
}

func mergePlace(base, rev GeoPlace) GeoPlace {
	if base.RegionID == 0 {
		base.RegionID = rev.RegionID
	}
	if base.RegionCode == "" {
		base.RegionCode = rev.RegionCode
	}
	if base.RegionName == "" {
		base.RegionName = rev.RegionName
	}
	if base.CityID == 0 {
		base.CityID = rev.CityID
	}
	if base.CityName == "" {
		base.CityName = rev.CityName
	}
	return base
}

// Quality считает полноту наблюдения (0..100) и стабильный набор флагов.
func Quality(o *domain.Observation, flags []string) (int, []string) {
	score := 0
	seen := map[string]struct{}{}
	add := func(f string) {
		if f == "" {
			return
		}
		if _, ok := seen[f]; ok {
			return
		}
		seen[f] = struct{}{}
		flags = append(flags, f)
	}
	if o.Price != nil {
		score += 30
	} else {
		add("missing_price")
	}
	if o.AreaM2 != nil {
		score += 25
	} else {
		add("missing_area")
	}
	if o.Lat != nil && o.Lon != nil {
		score += 15
	} else {
		add("missing_coordinates")
	}
	if o.RegionID != 0 || o.RegionCode != "" {
		score += 10
	} else {
		add("missing_region")
	}
	if o.CityID != 0 || o.City != "" {
		score += 10
	} else {
		add("missing_city")
	}
	if o.PropertyType != "unknown" && o.PropertyType != "other" {
		score += 10
	} else {
		add("property_type_unconfirmed")
	}
	sort.Strings(flags)
	return score, flags
}

// CanonicalPayload строит каноническое представление нормализованного
// наблюдения для payload_sha256. Отсутствующие поля кодируются как «∅», а не
// нулями, чтобы «нет данных» и «ноль» давали разные хеши.
func CanonicalPayload(o *domain.Observation) map[string]string {
	m := map[string]string{
		"observed_at":           identity.ObservedAtKey(o.ObservedAt),
		"source_code":           o.SourceCode,
		"external_id":           o.ExternalID,
		"scope_key":             o.ScopeKey,
		"domain":                o.Domain,
		"schema_version":        fmt.Sprintf("%d", o.SchemaVersion),
		"normalization_version": fmt.Sprintf("%d", o.NormalizationVersion),
		"property_type":         o.PropertyType,
		"deal_type":             o.DealType,
		"price_kind":            o.PriceKind,
		"currency":              o.Currency,
		"region_code":           o.RegionCode,
		"city":                  o.City,
		"district":              o.District,
		"address":               o.Address,
		"is_active":             fmt.Sprintf("%t", o.IsActive),
	}
	put := func(k string, v string) {
		if v == "" {
			v = "∅"
		}
		m[k] = v
	}
	if o.Price != nil {
		put("price", o.Price.StringFixed(2))
	} else {
		put("price", "")
	}
	if o.AreaM2 != nil {
		put("area_m2", o.AreaM2.StringFixed(2))
	} else {
		put("area_m2", "")
	}
	if o.PricePerM2 != nil {
		put("price_per_m2", o.PricePerM2.StringFixed(2))
	} else {
		put("price_per_m2", "")
	}
	if o.Lat != nil && o.Lon != nil {
		put("lat", fmt.Sprintf("%.7f", *o.Lat))
		put("lon", fmt.Sprintf("%.7f", *o.Lon))
	} else {
		put("lat", "")
		put("lon", "")
	}
	if o.Rooms != nil {
		put("rooms", fmt.Sprintf("%d", *o.Rooms))
	} else {
		put("rooms", "")
	}
	if o.Floor != nil {
		put("floor", fmt.Sprintf("%d", *o.Floor))
	} else {
		put("floor", "")
	}
	if o.FloorsTotal != nil {
		put("floors_total", fmt.Sprintf("%d", *o.FloorsTotal))
	} else {
		put("floors_total", "")
	}
	if o.YearBuilt != nil {
		put("year_built", fmt.Sprintf("%d", *o.YearBuilt))
	} else {
		put("year_built", "")
	}
	put("wall_material", o.WallMaterial)
	put("condition", o.Condition)
	keys := make([]string, 0, len(o.Attributes))
	for k := range o.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(o.Attributes[k])
		b.WriteByte(';')
	}
	m["attributes"] = b.String()
	return m
}

// PayloadHash считает хеш нормализованного payload.
func PayloadHash(o *domain.Observation) string {
	return identity.PayloadHash(CanonicalPayload(o))
}
