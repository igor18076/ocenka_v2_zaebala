package ads

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/geo"
	"ocenka/services/market/internal/pgstore"
)

// mskLocation — московское время (UTC+3, без перехода на летнее время).
var mskLocation = time.FixedZone("MSK", 3*3600)

// Границы числовых полей, безопасные для PostgreSQL (numeric(14,2) для
// площади, numeric(18,2) для цены/₽/м²) и отсекающие явно битые значения.
// Пример из реальной выгрузки: ADS id 679988647 (Иркутская обл., земля)
// отдаёт «Площадь»: 380611141817931 — без guard страница падает с
// «numeric field overflow» и блокирует весь скан. Сырьё сохраняется, а
// подозрительное значение не попадает в числовые колонки и помечается флагом.
const (
	maxAreaM2   = 1_000_000_000.0       // 1 млрд м² (100 тыс. га); numeric(14,2) вмещает ~1e12
	maxPriceDec = 1_000_000_000_000_000 // 1e15; numeric(18,2) вмещает ~1e16
	maxPPMDec   = 1_000_000_000_000_000
)

// CurrentNormalizationVersion — версия правил нормализации. При изменении
// правил увеличивается; воркер переобрабатывает сохранённые raw-версии.
//
//	v3 — единицы площади земли: «сот.» → ×100, «га» → ×10000, «м²/кв.м» → ×1
//	     (по params2/заголовку/описанию, только при совпадении числа);
//	     нераспознанные остаются land_area_unit_unverified.
//	v4 — нормализация числа площади до 2 знаков перед поиском единицы:
//	     JSON-числа вида 24.600000000000001 не матчились с «24.6 сот.» в
//	     заголовке; v4 переобрабатывает только нераспознанные земельные v3
//	     (repair) и ещё не обработанные v2; успешные v3 не трогает.
//	v5 — ratio-эвристика для га/соток: «Участок 3 га» при area=300 (сотки)
//	     или area=30000 (м²) без совпадения числа; v5 добирает оставшиеся
//	     unverified v3/v4 и ещё не обработанные v2.
const CurrentNormalizationVersion = 5

// Normalized — результат нормализации одного объявления-версии.
type Normalized struct {
	NormalizationVersion int
	SourceID             int
	SourceCode           string
	Avitoid              string
	ProviderID           string
	VersionMonth         time.Time
	ObservedAt           time.Time
	APITime              string

	SourceCreatedAt *time.Time
	SourceUpdatedAt *time.Time

	CategoryID int
	Cat1ID     int
	Cat2ID     int

	PropertyType string
	Domain       string
	DealType     string
	PriceKind    string

	Price        *decimal.Decimal
	Currency     string
	PriceMetric  string
	PricePerM2   *decimal.Decimal
	AreaM2       *decimal.Decimal
	Rooms        *int
	Floor        *int
	FloorsTotal  *int
	YearBuilt    *int
	WallMaterial string
	Condition    string

	Title       string
	Description string
	URL         string

	Region   string
	City     string
	District string
	Address  string
	Metro    string
	Lat      *float64
	Lon      *float64
	H3Cell   uint64

	PersonTypeID *int
	APIIsActual  *int
	IsActive     bool

	Raw            map[string]any
	RawJSON        []byte
	RawSHA256      string
	Attributes     map[string]string
	Normalized     map[string]any
	NormalizedJSON []byte

	QualityScore int
	QualityFlags []string
}

// ListingID — стабильный идентификатор объявления (source_id + avitoid).
func (n *Normalized) ListingID() string {
	return fmt.Sprintf("ads:%d:%s", n.SourceID, n.Avitoid)
}

// ObservationID — стабильный идентификатор версии (месяц версии).
func (n *Normalized) ObservationID() string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("ads:%d:%s:%s", n.SourceID, n.Avitoid, n.VersionMonth.Format("2006-01"))))
	return "ads_" + hex.EncodeToString(sum[:16])
}

// Observation конвертирует нормализованную версию в наблюдение для ClickHouse.
func (n *Normalized) Observation(batchID uuid.UUID, now time.Time) *domain.Observation {
	scope := domain.SystemScope()
	regionCode := NormalizeRegionCode(n.Region)
	regionID := pgstore.GeoID(regionCode)
	cityID := pgstore.GeoID(strings.TrimSpace(n.City))
	o := &domain.Observation{
		ObservationID:        n.ObservationID(),
		ListingID:            n.ListingID(),
		ScopeKey:             scope.Key,
		ScopeKind:            scope.Kind,
		TenantID:             scope.TenantID,
		Domain:               n.Domain,
		SourceCode:           "ads:" + n.SourceCode,
		ExternalID:           n.Avitoid,
		SourceURL:            n.URL,
		ObservedAt:           n.ObservedAt,
		PublishedAt:          n.SourceCreatedAt,
		IngestedAt:           now,
		BatchID:              batchID,
		SchemaVersion:        1,
		NormalizationVersion: 1,
		PayloadSHA256:        n.RawSHA256,
		RegionID:             regionID,
		RegionCode:           regionCode,
		CityID:               cityID,
		City:                 n.City,
		District:             n.District,
		Address:              n.Address,
		Lat:                  n.Lat,
		Lon:                  n.Lon,
		H3Cell:               n.H3Cell,
		PropertyType:         n.PropertyType,
		DealType:             n.DealType,
		PriceKind:            n.PriceKind,
		Price:                n.Price,
		Currency:             n.Currency,
		PricePerM2:           n.PricePerM2,
		PricePerM2Derived:    n.PricePerM2 != nil,
		AreaM2:               n.AreaM2,
		AreaUnit:             "m2",
		Rooms:                n.Rooms,
		Floor:                n.Floor,
		FloorsTotal:          n.FloorsTotal,
		YearBuilt:            n.YearBuilt,
		WallMaterial:         n.WallMaterial,
		Condition:            n.Condition,
		Attributes:           n.Attributes,
		QualityScore:         n.QualityScore,
		QualityFlags:         n.QualityFlags,
		IsActive:             n.IsActive,
		Description:          n.Description,
	}
	if n.PropertyType == "land" {
		o.AreaUnit = "m2_unverified"
	}
	return o
}

// NormalizeRegionCode — код региона для фильтров поиска (верхний регистр).
func NormalizeRegionCode(region string) string {
	return strings.ToUpper(strings.TrimSpace(region))
}

// ParseAPITime разбирает время ADS API (московское, без зоны) в time.Time.
func ParseAPITime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, fmt.Errorf("empty time")
	}
	layouts := []string{
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
		time.RFC3339,
		"2006-01-02 15:04:05 -07:00",
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, raw, mskLocation); err == nil {
			return t.UTC(), nil
		}
		if layout == time.RFC3339 {
			if t, err := time.Parse(layout, raw); err == nil {
				return t.UTC(), nil
			}
			continue
		}
	}
	return time.Time{}, fmt.Errorf("unsupported time format: %q", raw)
}

// Normalize превращает сырой JSON объявления в нормализованную версию.
// defs — справочник параметров категории (код -> название), может быть nil.
func Normalize(raw json.RawMessage, defs map[string]string, now time.Time) (*Normalized, error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var src map[string]any
	if err := dec.Decode(&src); err != nil {
		return nil, fmt.Errorf("decode listing: %w", err)
	}
	if len(src) == 0 {
		return nil, fmt.Errorf("empty listing")
	}

	sourceID := asInt(src["source_id"])
	if sourceID <= 0 {
		sourceID = sourceIDByName(asString(src["source"]))
	}
	avitoid := strings.TrimSpace(asString(src["avitoid"]))
	if sourceID <= 0 || avitoid == "" {
		return nil, fmt.Errorf("listing has no source_id/avitoid identity")
	}
	apiTimeRaw := strings.TrimSpace(asString(src["time"]))
	observedAt, err := ParseAPITime(apiTimeRaw)
	if err != nil {
		return nil, fmt.Errorf("listing time: %w", err)
	}
	observedMSK := observedAt.In(mskLocation)
	versionMonth := time.Date(observedMSK.Year(), observedMSK.Month(), 1, 0, 0, 0, 0, time.UTC)

	n := &Normalized{
		NormalizationVersion: CurrentNormalizationVersion,
		SourceID:             sourceID,
		SourceCode:           sourceCodeByID(sourceID),
		Avitoid:              avitoid,
		ProviderID:           strings.TrimSpace(asString(src["id"])),
		VersionMonth:         versionMonth,
		ObservedAt:           observedAt,
		APITime:              apiTimeRaw,
		CategoryID:           asInt(src["cat2_id"]),
		Cat1ID:               asInt(src["cat1_id"]),
		Cat2ID:               asInt(src["cat2_id"]),
		PriceKind:            domain.PriceOffer,
		Currency:             "RUB",
		IsActive:             true,
		Raw:                  sanitizeRaw(src, 0),
		Attributes:           map[string]string{},
		QualityFlags:         []string{},
	}
	if n.CategoryID <= 0 {
		n.CategoryID = n.Cat1ID
	}
	if n.CategoryID <= 0 {
		n.CategoryID = asInt(src["category_id"])
	}

	if t, err := ParseAPITime(asString(src["time_source_created"])); err == nil {
		n.SourceCreatedAt = &t
	}
	if t, err := ParseAPITime(asString(src["time_source_updated"])); err == nil {
		n.SourceUpdatedAt = &t
	}

	n.Title = strings.TrimSpace(asString(src["title"]))
	n.Description = strings.TrimSpace(asString(src["description"]))
	n.URL = strings.TrimSpace(asString(src["url"]))
	n.Region = strings.TrimSpace(asString(src["region"]))
	n.City = strings.TrimSpace(firstNonEmpty(asString(src["city1"]), asString(src["city"])))
	n.District = strings.TrimSpace(asString(src["district_only"]))
	n.Address = strings.TrimSpace(asString(src["address"]))
	n.Metro = strings.TrimSpace(firstNonEmpty(asString(src["metro_only"]), asString(src["metro"])))
	n.PriceMetric = strings.TrimSpace(asString(src["price_metric"]))
	if pt := asInt(src["person_type_id"]); pt > 0 {
		n.PersonTypeID = &pt
	}
	if ia, ok := asIntOK(src["is_actual"]); ok {
		n.APIIsActual = &ia
	}

	// Категория → тип объекта и домен.
	n.Domain, n.PropertyType = categoryType(n.Cat1ID, n.Cat2ID, n.CategoryID)

	// Сделка: nedvigimost_type_id (1 Продам, 2 Сдам, 3 Куплю, 4 Сниму).
	dealID := asInt(src["nedvigimost_type_id"])
	if dealID == 0 {
		dealID = dealFromParams(src["params"])
	}
	switch dealID {
	case 1:
		n.DealType = domain.DealSale
		n.PriceKind = domain.PriceOffer
	case 2:
		n.DealType = domain.DealRent
		n.PriceKind = domain.PriceOffer
	case 3, 4:
		n.DealType = domain.DealUnknown
		n.PriceKind = "demand"
	default:
		n.DealType = domain.DealUnknown
		n.PriceKind = domain.PriceOffer
	}

	// Цена.
	price, priceErr, priceInvalid := parsingPrice(src["price"])
	if price != nil {
		if price.GreaterThan(decimal.NewFromInt(maxPriceDec)) {
			n.addFlag("price_out_of_range")
		} else {
			n.Price = price
		}
	} else if priceInvalid {
		n.addFlag("invalid_price")
	} else {
		n.addFlag("missing_price")
	}
	_ = priceErr

	// Параметры: роли и атрибуты.
	params, _ := src["params"].(map[string]any)
	roles := extractParamRoles(params, defs)
	n.Attributes = buildAttributes(params, defs, roles)
	// Фолбэк из заголовка: часть источников не отдаёт площадь/комнаты в params.
	if strings.TrimSpace(roles["area"]) == "" {
		if v, ok := titleArea(n.Title); ok {
			roles["area"] = v
			n.Attributes["Площадь (из заголовка)"] = v
			n.addFlag("area_from_title")
		}
	}
	if strings.TrimSpace(roles["rooms"]) == "" {
		if v, isStudio, ok := titleRooms(n.Title); ok {
			if isStudio {
				roles["rooms"] = "Студия"
				n.Attributes["studio"] = "true"
			} else {
				roles["rooms"] = strconv.Itoa(v)
			}
			n.addFlag("rooms_from_title")
		}
	}
	if p2, ok := src["params2"].(map[string]any); ok {
		for k, v := range p2 {
			if s := strings.TrimSpace(asString(v)); s != "" {
				n.Attributes[strings.TrimSpace(k)] = s
			}
		}
	}
	if n.Description != "" {
		n.Attributes["description"] = n.Description
	}
	if n.Metro != "" {
		n.Attributes["metro"] = n.Metro
	}

	// Площадь, комнаты, этажность.
	rawArea := strings.TrimSpace(roles["area"])
	if area, ok := parsePositive(rawArea); ok {
		if n.PropertyType == "land" {
			// ADS для земли часто отдаёт «Площадь» в сотках (params2: «13 сот.»),
			// а иногда в м²/га. Без пересчёта area_m2 и ₽/м² были бы в 100 раз
			// неверны. Конвертируем только при явной единице рядом с тем же
			// числом; иначе оставляем как есть и помечаем unverified.
			if factor, unit := detectLandAreaUnit(src, rawArea, n.Title, n.Description); factor > 0 {
				area *= factor
				n.Attributes["land_area_unit"] = unit
				n.addFlag("land_area_unit_converted")
			} else {
				n.addFlag("land_area_unit_unverified")
			}
		}
		if area > maxAreaM2 {
			n.addFlag("area_out_of_range")
		} else {
			n.AreaM2 = decimalPtr(area)
		}
	} else if rawArea != "" {
		n.addFlag("invalid_area")
	} else {
		n.addFlag("missing_area")
	}
	if rawRooms := strings.TrimSpace(roles["rooms"]); rawRooms != "" {
		switch strings.ToLower(rawRooms) {
		case "студия", "studio":
			zero := 0
			n.Rooms = &zero
			n.Attributes["studio"] = "true"
		default:
			if v, ok := parseIntRange(rawRooms, 1, 50); ok {
				n.Rooms = &v
			} else {
				n.addFlag("invalid_rooms")
			}
		}
	} else if n.PropertyType == "apartment" || n.PropertyType == "room" {
		n.addFlag("missing_rooms")
	}
	if v, ok := parseIntRange(roles["floor"], -5, 300); ok {
		n.Floor = &v
	}
	if v, ok := parseIntRange(roles["floors_total"], 1, 300); ok {
		n.FloorsTotal = &v
	}
	if v, ok := parseIntRange(roles["year_built"], 1500, 2100); ok {
		n.YearBuilt = &v
	}
	n.WallMaterial = strings.TrimSpace(roles["house_type"])
	n.Condition = strings.TrimSpace(roles["condition"])

	// Координаты.
	if coords, ok := src["coords"].(map[string]any); ok {
		if lat, latOK := asFloat(coords["lat"]); latOK {
			if lon, lonOK := asFloat(coords["lng"]); lonOK {
				if err := geo.Validate(lat, lon); err == nil {
					n.Lat = &lat
					n.Lon = &lon
					if cell, cerr := geo.Cell(lat, lon); cerr == nil {
						n.H3Cell = cell
					}
				} else {
					n.addFlag("invalid_coords")
				}
			}
		}
	}
	if n.Lat == nil || n.Lon == nil {
		n.addFlag("missing_coords")
	}
	if n.Region == "" {
		n.addFlag("missing_region")
	}
	if n.City == "" {
		n.addFlag("missing_city")
	}

	// Стоимость квадратного метра.
	if n.Price != nil && n.AreaM2 != nil && n.AreaM2.IsPositive() {
		ppm := n.Price.Div(*n.AreaM2).Round(2)
		if ppm.GreaterThan(decimal.NewFromInt(maxPPMDec)) {
			n.addFlag("price_per_m2_out_of_range")
		} else {
			n.PricePerM2 = &ppm
		}
	}
	// Аномалии (грубые пороги, только сигнал качества; данные не отбрасываются).
	n.detectAnomalies()

	if n.CategoryID == 0 && n.PropertyType == domain.PropertyUnknown {
		n.addFlag("missing_category")
	}
	if n.DealType == domain.DealUnknown {
		n.addFlag("unknown_deal")
	}
	n.QualityScore = qualityScore(n.QualityFlags)

	// Санитизированный raw и его хэш.
	rawJSON, err := json.Marshal(n.Raw)
	if err != nil {
		return nil, fmt.Errorf("marshal sanitized raw: %w", err)
	}
	sum := sha256.Sum256(rawJSON)
	n.RawJSON = rawJSON
	n.RawSHA256 = hex.EncodeToString(sum[:])

	// Нормализованная проекция для хранения/повторной обработки.
	n.Normalized = map[string]any{
		"normalization_version": CurrentNormalizationVersion,
		"version_month":         versionMonth.Format("2006-01"),
		"observed_at":           observedAt.Format(time.RFC3339),
		"category_id":           n.CategoryID,
		"property_type":         n.PropertyType,
		"deal_type":             n.DealType,
		"price":                 decimalString(n.Price),
		"price_per_m2":          decimalString(n.PricePerM2),
		"area_m2":               decimalString(n.AreaM2),
		"rooms":                 n.Rooms,
		"floor":                 n.Floor,
		"floors_total":          n.FloorsTotal,
		"year_built":            n.YearBuilt,
		"region":                n.Region,
		"city":                  n.City,
		"coords":                map[string]any{"lat": n.Lat, "lon": n.Lon},
		"attributes":            n.Attributes,
		"quality_score":         n.QualityScore,
		"quality_flags":         n.QualityFlags,
		"listing_id":            n.ListingID(),
		"observation_id":        n.ObservationID(),
	}
	if b, merr := json.Marshal(n.Normalized); merr == nil {
		n.NormalizedJSON = b
	}
	_ = now
	return n, nil
}

func (n *Normalized) addFlag(flag string) {
	for _, f := range n.QualityFlags {
		if f == flag {
			return
		}
	}
	n.QualityFlags = append(n.QualityFlags, flag)
}

func (n *Normalized) detectAnomalies() {
	if n.Price != nil {
		pf, _ := n.Price.Float64()
		switch n.DealType {
		case domain.DealSale:
			if pf < 50_000 || pf > 5_000_000_000 {
				n.addFlag("price_anomaly")
			}
		case domain.DealRent:
			if pf < 500 || pf > 50_000_000 {
				n.addFlag("price_anomaly")
			}
		}
	}
	if n.PricePerM2 != nil && n.PropertyType != "land" {
		ppm, _ := n.PricePerM2.Float64()
		switch n.DealType {
		case domain.DealSale:
			if ppm < 10_000 || ppm > 2_000_000 {
				n.addFlag("price_per_m2_anomaly")
			}
		case domain.DealRent:
			if ppm < 50 || ppm > 50_000 {
				n.addFlag("price_per_m2_anomaly")
			}
		}
	}
	if n.AreaM2 != nil {
		af, _ := n.AreaM2.Float64()
		switch n.PropertyType {
		case "apartment", "room", "house", "commercial", "garage":
			if af < 4 || af > 5_000 {
				n.addFlag("area_anomaly")
			}
		}
	}
	if n.Rooms != nil && *n.Rooms > 20 {
		n.addFlag("rooms_anomaly")
	}
}

var qualityPenalty = map[string]int{
	"invalid_price":             30,
	"missing_price":             30,
	"invalid_area":              20,
	"area_out_of_range":         20,
	"missing_area":              15,
	"area_anomaly":              15,
	"price_out_of_range":        30,
	"price_per_m2_out_of_range": 15,
	"price_anomaly":             15,
	"price_per_m2_anomaly":      15,
	"missing_coords":            10,
	"invalid_coords":            15,
	"missing_region":            10,
	"missing_city":              5,
	"missing_rooms":             5,
	"invalid_rooms":             10,
	"rooms_anomaly":             5,
	"missing_category":          10,
	"unknown_deal":              25,
	"land_area_unit_unverified": 5,
}

func qualityScore(flags []string) int {
	score := 100
	for _, f := range flags {
		if p, ok := qualityPenalty[f]; ok {
			score -= p
		}
	}
	if score < 0 {
		score = 0
	}
	return score
}

// --- helpers ---

var areaNumberTokenRE = regexp.MustCompile(`\d+(?:[.,]\d+)?`)

// areaNumberPattern строит regex для числа площади в том виде, как оно
// встречается в тексте: «49», «49.0», «49,0»; для дробных — «180.67».
func areaNumberPattern(raw string) string {
	token := areaNumberTokenRE.FindString(strings.TrimSpace(raw))
	if token == "" {
		return ""
	}
	// JSON-числа приходят как 24.600000000000001; площадь в БД/заголовках
	// обычно до 2 знаков. Нормализуем до 2 знаков, иначе «24.6 сот.» в
	// заголовке не матчится с длинной дробью из params.
	norm := token
	if f, err := strconv.ParseFloat(strings.ReplaceAll(token, ",", "."), 64); err == nil {
		s := strconv.FormatFloat(f, 'f', 2, 64)
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
		if s != "" {
			norm = s
		}
	}
	parts := strings.SplitN(strings.ReplaceAll(norm, ",", "."), ".", 2)
	whole := strings.TrimLeft(parts[0], "0")
	if whole == "" {
		whole = "0"
	}
	if len(parts) == 1 {
		return whole + `(?:[.,]0+)?`
	}
	frac := strings.TrimRight(parts[1], "0")
	if frac == "" {
		return whole + `(?:[.,]0+)?`
	}
	return whole + `[.,]` + frac + `0*`
}

// collectStringLeaves собирает строковые значения из params2 (вложенные
// объекты/массивы) в стабильном порядке.
func collectStringLeaves(v any, out *[]string, depth int) {
	if depth > 4 || v == nil {
		return
	}
	switch x := v.(type) {
	case string:
		if s := strings.TrimSpace(x); s != "" {
			*out = append(*out, s)
		}
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			collectStringLeaves(x[k], out, depth+1)
		}
	case []any:
		for _, item := range x {
			collectStringLeaves(item, out, depth+1)
		}
	}
}

// unitFromParams2Keys ищет единицу в ключах params2 вида «Площадь, сот.» /
// «Площадь, га» / «Площадь, м²». Это самый надёжный источник: значение
// «Площадь» = 425 при ключе «Площадь, сот.» означает 425 соток, даже если
// заголовок написан «4.25 га».
func unitFromParams2Keys(src map[string]any) (float64, string) {
	p2, ok := src["params2"]
	if !ok {
		return 0, ""
	}
	var keys []string
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > 4 || v == nil {
			return
		}
		switch x := v.(type) {
		case map[string]any:
			ks := make([]string, 0, len(x))
			for k := range x {
				ks = append(ks, k)
			}
			sort.Strings(ks)
			for _, k := range ks {
				keys = append(keys, k)
				walk(x[k], depth+1)
			}
		case []any:
			for _, item := range x {
				walk(item, depth+1)
			}
		}
	}
	walk(p2, 0)
	for _, k := range keys {
		lk := strings.ToLower(strings.TrimSpace(k))
		if !strings.Contains(lk, "площад") && !strings.Contains(lk, "area") {
			continue
		}
		switch {
		case strings.Contains(lk, "сот"):
			return 100, "sotka"
		case strings.Contains(lk, "га"):
			return 10000, "ha"
		case strings.Contains(lk, "м2") || strings.Contains(lk, "м²") || strings.Contains(lk, "кв"):
			return 1, "m2"
		}
	}
	return 0, ""
}

var (
	hectareMentionRE = regexp.MustCompile(`(?i)(?:^|[^0-9])(\d+(?:[.,]\d+)?)\s*(?:га|гектар[а-я]*)(?:[^а-я]|$)`)
	sotkaMentionRE   = regexp.MustCompile(`(?i)(?:^|[^0-9])(\d+(?:[.,]\d+)?)\s*сот(?:ок|ки|ка)?(?:[^а-я]|$)`)
)

func approxArea(area, expected float64) bool {
	if area <= 0 || expected <= 0 {
		return false
	}
	diff := math.Abs(area - expected)
	limit := math.Max(area, expected)
	return diff <= 0.02*limit+0.01
}

// landAreaFactorByRatio разбирает случаи, когда число в «Площади» и число в
// заголовке/описании относятся к разным единицам: «Участок 3 га» при area=300
// (сотки → ×100) или area=30000 (уже м² → ×1). Срабатывает только при
// совпадении соотношения с точностью ~2%; иначе 0 (остаётся unverified).
func landAreaFactorByRatio(area float64, src map[string]any, title, description string) (float64, string) {
	var candidates []string
	if p2, ok := src["params2"]; ok {
		collectStringLeaves(p2, &candidates, 0)
	}
	candidates = append(candidates, title, description)
	for _, text := range candidates {
		if text == "" {
			continue
		}
		for _, m := range hectareMentionRE.FindAllStringSubmatch(text, -1) {
			g, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", "."), 64)
			if err != nil || g <= 0 {
				continue
			}
			switch {
			case approxArea(area, g*100):
				return 100, "sotka"
			case approxArea(area, g*10000):
				return 1, "m2"
			case approxArea(area, g):
				return 10000, "ha"
			}
		}
		for _, m := range sotkaMentionRE.FindAllStringSubmatch(text, -1) {
			g, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", "."), 64)
			if err != nil || g <= 0 {
				continue
			}
			switch {
			case approxArea(area, g):
				return 100, "sotka"
			case approxArea(area, g*100):
				return 1, "m2"
			}
		}
	}
	return 0, ""
}

// detectLandAreaUnit ищет явную единицу площади: сначала в ключах params2
// («Площадь, сот.»), затем рядом с тем же числом в params2/заголовке/описании,
// затем по соотношению чисел (га/сотки, v5). Возвращает коэффициент перевода
// в м² и код единицы. 0 — не распознана.
func detectLandAreaUnit(src map[string]any, areaRaw, title, description string) (float64, string) {
	if factor, unit := unitFromParams2Keys(src); factor > 0 {
		return factor, unit
	}
	numPat := areaNumberPattern(areaRaw)
	if numPat == "" {
		return 0, ""
	}
	re, err := regexp.Compile(`(?i)(?:^|[^0-9])(` + numPat + `)\s*(сот(?:ок|ки|ка)?|га|гектар[а-я]*|м2|м²|кв\.?\s*м)(?:[^а-я]|$)`)
	if err != nil {
		return 0, ""
	}
	var candidates []string
	if p2, ok := src["params2"]; ok {
		collectStringLeaves(p2, &candidates, 0)
	}
	candidates = append(candidates, areaRaw, title, description)
	for _, text := range candidates {
		if text == "" {
			continue
		}
		m := re.FindStringSubmatch(text)
		if len(m) < 3 {
			continue
		}
		unit := strings.ToLower(strings.TrimSpace(m[2]))
		switch {
		case strings.HasPrefix(unit, "сот"):
			return 100, "sotka"
		case strings.HasPrefix(unit, "га") || strings.HasPrefix(unit, "гектар"):
			return 10000, "ha"
		case strings.HasPrefix(unit, "м2") || strings.HasPrefix(unit, "м²") || strings.HasPrefix(unit, "кв"):
			return 1, "m2"
		}
	}
	if area, ok := parsePositive(areaRaw); ok {
		if factor, unit := landAreaFactorByRatio(area, src, title, description); factor > 0 {
			return factor, unit
		}
	}
	return 0, ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func asString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		if x == math.Trunc(x) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprintf("%v", x)
	}
}

func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(x, " ", ""), ",", "."))
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	}
	return 0, false
}

func asInt(v any) int {
	if n, ok := asIntOK(v); ok {
		return n
	}
	return 0
}

func asIntOK(v any) (int, bool) {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return int(i), true
		}
		if f, err := x.Float64(); err == nil {
			return int(f), true
		}
	case float64:
		return int(x), true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		if i, err := strconv.Atoi(s); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int(f), true
		}
	}
	return 0, false
}

var (
	titleAreaRe    = regexp.MustCompile(`(\d+(?:[.,]\d+)?)\s*(?:м²|м2|кв\.?\s*м)`)
	titleRoomsKomn = regexp.MustCompile(`(?i)(\d+)\s*-?\s*комн`)
	titleRoomsK    = regexp.MustCompile(`(?i)(\d+)\s*-\s*к(?:\.|\s|$)`)
)

// titleArea вытаскивает площадь из заголовка вида «2-к. квартира, 54 м²».
func titleArea(title string) (string, bool) {
	m := titleAreaRe.FindStringSubmatch(title)
	if len(m) < 2 {
		return "", false
	}
	return strings.ReplaceAll(m[1], ",", "."), true
}

// titleRooms вытаскивает комнаты из заголовка; студия возвращается отдельно.
func titleRooms(title string) (int, bool, bool) {
	low := strings.ToLower(title)
	if strings.Contains(low, "студия") {
		return 0, true, true
	}
	for _, re := range []*regexp.Regexp{titleRoomsKomn, titleRoomsK} {
		m := re.FindStringSubmatch(title)
		if len(m) < 2 {
			continue
		}
		v, err := strconv.Atoi(m[1])
		if err == nil && v >= 1 && v <= 20 {
			return v, false, true
		}
	}
	return 0, false, false
}

func parsePositive(v string) (float64, bool) {
	s := strings.TrimSpace(strings.ReplaceAll(v, ",", "."))
	if s == "" {
		return 0, false
	}
	// Убираем возможные единицы измерения ("м2", "кв.м").
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(s, "м2"), "м²"))
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0, false
	}
	return f, true
}

func parseIntRange(v string, min, max int) (int, bool) {
	i, ok := asIntOK(strings.TrimSpace(v))
	if !ok || i < min || i > max {
		return 0, false
	}
	return i, true
}

func parsingPrice(v any) (*decimal.Decimal, error, bool) {
	s := strings.TrimSpace(asString(v))
	if s == "" {
		return nil, nil, false
	}
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "\u00a0", "")
	s = strings.ReplaceAll(s, ",", ".")
	if s == "" || s == "0" || s == "0.0" {
		return nil, nil, false
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return nil, err, true
	}
	if !d.IsPositive() {
		return nil, nil, true
	}
	return &d, nil, false
}

func decimalPtr(v float64) *decimal.Decimal {
	d := decimal.NewFromFloat(v).Round(2)
	return &d
}

func decimalString(d *decimal.Decimal) string {
	if d == nil {
		return ""
	}
	return d.String()
}

func sanitizeRaw(src map[string]any, depth int) map[string]any {
	if depth > 6 {
		return map[string]any{}
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		kl := strings.ToLower(strings.TrimSpace(k))
		switch kl {
		case "phone", "person", "contactname", "phone_operator":
			// Персональные/контактные данные не сохраняем.
			continue
		}
		switch x := v.(type) {
		case map[string]any:
			out[k] = sanitizeRaw(x, depth+1)
		default:
			out[k] = v
		}
	}
	return out
}

func sourceIDByName(name string) int {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "avito.ru", "avito":
		return 1
	case "realty.yandex.ru", "яндекс.недвижимость", "yandex":
		return 3
	case "cian.ru", "cian", "циан":
		return 4
	case "sob.ru", "sob":
		return 5
	case "youla.io", "youla", "юла":
		return 6
	case "moyareklama.ru", "moyareklama":
		return 10
	case "domclick.ru", "domclick":
		return 11
	}
	return 0
}

// sourceCodeByID — стабильные коды источников (совпадают с ads_sources).
func sourceCodeByID(id int) string {
	switch id {
	case 1:
		return "avito"
	case 3:
		return "yandex_realty"
	case 4:
		return "cian"
	case 5:
		return "sob"
	case 6:
		return "youla"
	case 10:
		return "moyareklama"
	case 11:
		return "domclick"
	}
	return fmt.Sprintf("source_%d", id)
}

func categoryType(cat1, cat2, effective int) (domainName, propertyType string) {
	if cat1 == 21 || cat1 == 22 || cat2 == 21 || cat2 == 22 {
		switch cat2 {
		case 22:
			return "vehicle", "car"
		default:
			return "vehicle", "vehicle"
		}
	}
	cid := cat2
	if cid <= 0 {
		cid = effective
	}
	switch cid {
	case 2:
		return "real_estate", domain.PropertyApartment
	case 3:
		return "real_estate", domain.PropertyRoom
	case 4:
		return "real_estate", domain.PropertyHouse
	case 5:
		return "real_estate", domain.PropertyLand
	case 6:
		return "real_estate", domain.PropertyGarage
	case 7:
		return "real_estate", domain.PropertyCommercial
	case 8:
		return "real_estate", domain.PropertyOther
	case 1:
		return "real_estate", domain.PropertyOther
	case 22:
		return "vehicle", "car"
	case 21:
		return "vehicle", "vehicle"
	}
	return "real_estate", domain.PropertyUnknown
}

func dealFromParams(rawParams any) int {
	params, ok := rawParams.(map[string]any)
	if !ok {
		return 0
	}
	check := func(v string) int {
		v = strings.ToLower(strings.TrimSpace(v))
		switch {
		case strings.Contains(v, "продам"), strings.Contains(v, "продажа"):
			return 1
		case strings.Contains(v, "сдам"), strings.Contains(v, "аренда"):
			return 2
		case strings.Contains(v, "куплю"):
			return 3
		case strings.Contains(v, "сниму"):
			return 4
		}
		return 0
	}
	// Сначала — известные ключи (коды и человекочитаемые названия).
	for key, raw := range params {
		kl := strings.ToLower(strings.TrimSpace(key))
		if kl == "тип объявления" || kl == "param_1943" || kl == "param_2517" {
			if d := check(asString(raw)); d > 0 {
				return d
			}
		}
	}
	// Фолбэк: значение «Тип объявления» могло прийти под другим ключом.
	for _, raw := range params {
		if d := check(asString(raw)); d > 0 {
			return d
		}
	}
	return 0
}

// staticParamRoles — известные коды параметров (квартиры/комнаты, продажа и
// аренда). Для остальных категорий роли определяются по названию из
// ads_param_defs (метод /main/apigetparams) или по имени из params2.
var staticParamRoles = map[string]string{
	"1945": "rooms", "2019": "rooms", "2085": "rooms", "2101": "rooms", "2545": "rooms",
	"2313": "area", "2515": "area", "2836": "area",
	"2113": "floor", "2315": "floor", "2636": "floor",
	"2213": "floors_total", "2415": "floors_total", "2736": "floors_total",
	"2009": "house_type", "2078": "house_type", "2567": "house_type",
	"1957":  "market_type",
	"12721": "kitchen_area", "12722": "living_area",
	"12723": "kitchen_area", "12724": "living_area",
	"1943": "deal", "2517": "deal",
}

func roleByName(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return ""
	}
	if strings.Contains(n, ", от") || strings.Contains(n, ", до") {
		return ""
	}
	switch {
	case strings.Contains(n, "количество комнат"):
		return "rooms"
	case strings.Contains(n, "площадь кухни"):
		return "kitchen_area"
	case strings.Contains(n, "жилая площадь"):
		return "living_area"
	case strings.Contains(n, "этажей в доме"):
		return "floors_total"
	case strings.Contains(n, "площадь"):
		return "area"
	case strings.Contains(n, "этаж"):
		return "floor"
	case strings.Contains(n, "тип дома"):
		return "house_type"
	case strings.Contains(n, "вид объекта"):
		return "market_type"
	case strings.Contains(n, "год постройки"):
		return "year_built"
	case strings.Contains(n, "материал"):
		return "house_type"
	case strings.Contains(n, "состояние"):
		return "condition"
	case strings.Contains(n, "тип объявления"):
		return "deal"
	}
	return ""
}

func codeFromParamKey(key string) string {
	k := strings.TrimSpace(key)
	k = strings.TrimPrefix(k, "param_")
	return k
}

// extractParamRoles выбирает по одному значению на роль.
func extractParamRoles(params map[string]any, defs map[string]string) map[string]string {
	out := map[string]string{}
	if len(params) == 0 {
		return out
	}
	codes := make([]string, 0, len(params))
	for k := range params {
		codes = append(codes, k)
	}
	sort.Strings(codes)
	for _, key := range codes {
		code := codeFromParamKey(key)
		role := staticParamRoles[code]
		name := ""
		if defs != nil {
			name = defs[code]
		}
		// Реальный ответ API может отдавать params с человекочитаемыми
		// ключами ("Площадь", "Количество комнат"), а не param_xxx.
		if name == "" && !strings.HasPrefix(strings.TrimSpace(key), "param_") {
			name = strings.TrimSpace(key)
		}
		if role == "" {
			role = roleByName(name)
		}
		if role == "" {
			role = roleByName(key)
		}
		if role == "" {
			continue
		}
		val := strings.TrimSpace(asString(params[key]))
		if val == "" {
			continue
		}
		if _, exists := out[role]; !exists {
			out[role] = val
		}
	}
	return out
}

func buildAttributes(params map[string]any, defs map[string]string, roles map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range params {
		val := strings.TrimSpace(asString(v))
		if val == "" {
			continue
		}
		code := codeFromParamKey(k)
		name := ""
		if defs != nil {
			name = strings.TrimSpace(defs[code])
		}
		if name == "" {
			if strings.HasPrefix(strings.TrimSpace(k), "param_") {
				name = "param_" + code
			} else {
				name = strings.TrimSpace(k)
			}
		}
		key := name
		if _, exists := out[key]; exists {
			key = name + " (" + code + ")"
		}
		out[key] = val
	}
	for role, val := range roles {
		if val == "" {
			continue
		}
		switch role {
		case "market_type":
			out["Вид объекта"] = val
		case "house_type":
			out["Тип дома"] = val
		case "deal":
			out["Тип объявления (параметр)"] = val
		case "condition":
			out["Состояние"] = val
		}
	}
	return out
}

// ExtractParamDefs извлекает из ответа /main/apigetparams пары код→название.
// Структура ответа может меняться, поэтому обход рекурсивный и терпимый к
// разным именам полей.
func ExtractParamDefs(data json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(data) == 0 {
		return out
	}
	var root any
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return out
	}
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > 12 {
			return
		}
		switch x := v.(type) {
		case []any:
			for _, item := range x {
				walk(item, depth+1)
			}
		case map[string]any:
			code := ""
			for _, k := range []string{"id", "param_id", "param", "code", "value"} {
				if raw, ok := x[k]; ok {
					s := strings.TrimSpace(asString(raw))
					s = strings.TrimPrefix(s, "param_")
					if s != "" {
						code = s
						break
					}
				}
			}
			name := ""
			for _, k := range []string{"name", "title", "label", "description"} {
				if raw, ok := x[k]; ok {
					if s := strings.TrimSpace(asString(raw)); s != "" {
						name = s
						break
					}
				}
			}
			if code != "" && name != "" {
				if _, exists := out[code]; !exists {
					out[code] = name
				}
			}
			for _, child := range x {
				walk(child, depth+1)
			}
		}
	}
	walk(root, 0)
	return out
}
