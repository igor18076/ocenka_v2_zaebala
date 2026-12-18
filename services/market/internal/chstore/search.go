package chstore

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/geo"
)

// FilterBuilder собирает параметризованное WHERE-условие для истории.
//
// Правила (ТЗ §4.3.4):
//   - scope всегда обязателен и берётся из проверенного контекста;
//   - domain обязателен;
//   - дата: по умолчанию исключаются наблюдения позже as_of (дата оценки);
//     отступление — только явный allow_future;
//   - снимок данных фиксируется ingested_at <= snapshot, чтобы keyset-страницы
//     не «плыли» при параллельном импорте;
//   - все значения передаются параметрами, имена колонок — только из allowlist.
type FilterBuilder struct {
	conds []string
	args  []any
}

// Add добавляет условие с параметрами.
func (b *FilterBuilder) Add(cond string, args ...any) {
	b.conds = append(b.conds, cond)
	b.args = append(b.args, args...)
}

// AddIn добавляет col IN (?, ?, …).
func (b *FilterBuilder) AddIn(column string, values []string) {
	if len(values) == 0 {
		b.Add("0")
		return
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(values)), ",")
	args := make([]any, len(values))
	for i, v := range values {
		args[i] = v
	}
	b.Add(column+" IN ("+placeholders+")", args...)
}

// Where возвращает SQL-условие (без WHERE) и аргументы.
func (b *FilterBuilder) Where() (string, []any) {
	if len(b.conds) == 0 {
		return "1", nil
	}
	return strings.Join(b.conds, " AND "), b.args
}

// anomalyFlags — подмножество quality_flags, которое считается аномалией
// значения (а не просто признаком неполноты/конвертации). Совпадает с
// семантикой analytics v2 (price/area/rooms аномалии и выход за диапазон).
var anomalyFlags = []string{
	"price_anomaly", "price_per_m2_anomaly", "area_anomaly", "area_out_of_range",
	"invalid_area", "invalid_rooms", "rooms_anomaly",
}

// areaValidSQL — площадь присутствует, положительна и не помечена аномальной.
const areaValidSQL = `(area_m2 IS NOT NULL AND area_m2 > 0 AND NOT hasAny(quality_flags, ['area_anomaly', 'invalid_area', 'area_out_of_range']))`

// marketSegmentSQL — сегмент новостройка/вторичка по тем же правилам, что
// analytics v2 (chstore.v2DerivedSQL): attributes['Вид объекта'] + признаки
// новостройки (срок сдачи / ЖК). Для нежилых типов — not_applicable.
const marketSegmentSQL = `multiIf(property_type IN ('apartment', 'house', 'room'), if(attributes['Вид объекта'] = 'Новостройка', 'new', if(attributes['Вид объекта'] = 'Вторичка', 'secondary', if(attributes['Срок сдачи'] != '' OR attributes['Название ЖК'] != '', 'new', 'unknown'))), 'not_applicable')`

// attrNumberSQL возвращает SQL-выражение «положительное число из
// строкового атрибута»: запятая → точка, прочие символы отбрасываются.
// Пустое/нечисловое/нулевое значение → NULL (0 в данных означает «не задано»).
// Ключ атрибута — константа из кода, не пользовательский ввод.
func attrNumberSQL(key string) string {
	return fmt.Sprintf(`toFloat64OrNull(replaceAll(replaceRegexpAll(attributes['%s'], '[^0-9.,]', ''), ',', '.'))`, key)
}

func anomalyListSQL() string {
	quoted := make([]string, len(anomalyFlags))
	for i, f := range anomalyFlags {
		quoted[i] = "'" + f + "'"
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// BuildFilter строит общее условие поиска/аналитики/экспорта. Условия
// применяются к строкам market.listings_history (без FINAL; дедупликация и
// проверка актуальной версии — в SearchCandidates / analytics-запросах).
func BuildFilter(req domain.SearchRequest) (*FilterBuilder, error) {
	if len(req.ScopeKeys) == 0 {
		return nil, fmt.Errorf("scope is required")
	}
	if req.Domain == "" {
		return nil, fmt.Errorf("domain is required")
	}
	b := &FilterBuilder{}
	b.AddIn("scope_key", req.ScopeKeys)
	b.Add("domain = ?", req.Domain)

	snapshot := req.SnapshotIngestedAt
	if snapshot.IsZero() {
		snapshot = time.Now().UTC()
	}
	b.Add("ingested_at <= ?", snapshot.UTC())

	asOf := snapshot
	if req.Filters.AsOf != nil {
		asOf = req.Filters.AsOf.UTC()
	}
	if !req.AllowFuture {
		b.Add("observed_at <= ?", asOf)
	}
	if req.Filters.ObservedTo != nil {
		to := req.Filters.ObservedTo.UTC()
		if !req.AllowFuture && to.After(asOf) {
			to = asOf
		}
		b.Add("observed_at <= ?", to)
	}
	if req.Filters.ObservedFrom != nil {
		b.Add("observed_at >= ?", req.Filters.ObservedFrom.UTC())
	}
	// Дата публикации: в отличие от observed_at не обрезается as_of — это
	// свойство объявления; фильтр по дате оценки к ней не применяется.
	if req.Filters.PublishedFrom != nil {
		b.Add("published_at >= ?", req.Filters.PublishedFrom.UTC())
	}
	if req.Filters.PublishedTo != nil {
		b.Add("published_at <= ?", req.Filters.PublishedTo.UTC())
	}
	if req.Filters.RegionCode != "" {
		b.Add("upper(region_code) = ?", strings.ToUpper(req.Filters.RegionCode))
	}
	if req.Filters.City != "" {
		// Регистронезависимое сравнение: в данных «Иркутск», пользователь
		// может прислать «иркутск». upper() в ClickHouse не работает с
		// кириллицей — используем lowerUTF8.
		b.Add("lowerUTF8(city) = lowerUTF8(?)", req.Filters.City)
	}
	if req.Filters.District != "" {
		b.Add("positionCaseInsensitiveUTF8(district, ?) > 0", req.Filters.District)
	}
	// В данных нет отдельной колонки street: адрес хранится одной строкой
	// (address), поэтому street и address — один и тот же подстрочный фильтр.
	if req.Filters.Address != "" {
		b.Add("positionCaseInsensitiveUTF8(address, ?) > 0", req.Filters.Address)
	}
	if req.Filters.Metro != "" {
		// attributes['metro']: в Москве/СПб — станция метро, в Иркутске
		// источник кладёт туда район города (см. ANALOG_SEARCH.md).
		b.Add("positionCaseInsensitiveUTF8(attributes['metro'], ?) > 0", req.Filters.Metro)
	}
	if req.Filters.PropertyType != "" {
		b.Add("property_type = ?", req.Filters.PropertyType)
	}
	if req.Filters.DealType != "" {
		b.Add("deal_type = ?", req.Filters.DealType)
	}
	if req.Filters.PriceKind != "" {
		b.Add("price_kind = ?", req.Filters.PriceKind)
	}
	if req.Filters.SourceCode != "" {
		b.Add("source_code = ?", req.Filters.SourceCode)
	}
	if req.Filters.Currency != "" {
		b.Add("currency = ?", currencyOrXXX(req.Filters.Currency))
	}
	if req.Filters.PriceMin != nil {
		b.Add("price >= ?", *req.Filters.PriceMin)
	}
	if req.Filters.PriceMax != nil {
		b.Add("price <= ?", *req.Filters.PriceMax)
	}
	if req.Filters.PricePerM2Min != nil {
		b.Add("price_per_m2 >= ?", *req.Filters.PricePerM2Min)
	}
	if req.Filters.PricePerM2Max != nil {
		b.Add("price_per_m2 <= ?", *req.Filters.PricePerM2Max)
	}
	if req.Filters.AreaMin != nil {
		b.Add("area_m2 >= ?", *req.Filters.AreaMin)
	}
	if req.Filters.AreaMax != nil {
		b.Add("area_m2 <= ?", *req.Filters.AreaMax)
	}
	if req.Filters.AreaLivingMin != nil || req.Filters.AreaLivingMax != nil {
		expr := attrNumberSQL("Жилая площадь")
		b.Add(expr+" > 0")
		if req.Filters.AreaLivingMin != nil {
			b.Add(expr+" >= ?", req.Filters.AreaLivingMin.InexactFloat64())
		}
		if req.Filters.AreaLivingMax != nil {
			b.Add(expr+" <= ?", req.Filters.AreaLivingMax.InexactFloat64())
		}
	}
	if req.Filters.AreaKitchenMin != nil || req.Filters.AreaKitchenMax != nil {
		expr := attrNumberSQL("Площадь кухни")
		b.Add(expr+" > 0")
		if req.Filters.AreaKitchenMin != nil {
			b.Add(expr+" >= ?", req.Filters.AreaKitchenMin.InexactFloat64())
		}
		if req.Filters.AreaKitchenMax != nil {
			b.Add(expr+" <= ?", req.Filters.AreaKitchenMax.InexactFloat64())
		}
	}
	if req.Filters.RoomsMin != nil {
		b.Add("rooms >= ?", *req.Filters.RoomsMin)
	}
	if req.Filters.RoomsMax != nil {
		b.Add("rooms <= ?", *req.Filters.RoomsMax)
	}
	if req.Filters.FloorMin != nil {
		b.Add("floor >= ?", *req.Filters.FloorMin)
	}
	if req.Filters.FloorMax != nil {
		b.Add("floor <= ?", *req.Filters.FloorMax)
	}
	if req.Filters.FloorsTotalMin != nil {
		b.Add("floors_total >= ?", *req.Filters.FloorsTotalMin)
	}
	if req.Filters.FloorsTotalMax != nil {
		b.Add("floors_total <= ?", *req.Filters.FloorsTotalMax)
	}
	if req.Filters.WallMaterial != "" {
		// wall_material и attributes['Тип дома'] в данных совпадают (0
		// расхождений на 14.8M строк), поэтому house_type — тот же фильтр.
		b.Add("lowerUTF8(wall_material) = lowerUTF8(?)", req.Filters.WallMaterial)
	}
	if req.Filters.MarketSegment != "" {
		b.Add("("+marketSegmentSQL+") = ?", req.Filters.MarketSegment)
	}
	if req.Filters.HasPriceChange != nil && *req.Filters.HasPriceChange {
		b.Add("listing_id IN (SELECT listing_id FROM market.listing_lifecycle WHERE scope_key IN ("+placeholders(len(req.ScopeKeys))+") AND domain = ? AND price_changes > 0)",
			append(scopeArgs(req.ScopeKeys), req.Domain)...)
	}
	if req.Filters.HasPriceCut != nil && *req.Filters.HasPriceCut {
		b.Add("listing_id IN (SELECT listing_id FROM market.listing_lifecycle WHERE scope_key IN ("+placeholders(len(req.ScopeKeys))+") AND domain = ? AND price_cuts > 0)",
			append(scopeArgs(req.ScopeKeys), req.Domain)...)
	}
	// first/last observed — по текущей витрине listing_lifecycle (одна строка
	// на объявление, пересобирается из всей истории; не time-travel: при
	// as_of/периоде это НЕ «первое/последнее наблюдение на дату оценки»).
	lcConds := make([]string, 0, 6)
	var lcArgs []any
	if req.Filters.FirstObservedFrom != nil {
		lcConds = append(lcConds, "first_observed_at >= ?")
		lcArgs = append(lcArgs, req.Filters.FirstObservedFrom.UTC())
	}
	if req.Filters.FirstObservedTo != nil {
		lcConds = append(lcConds, "first_observed_at <= ?")
		lcArgs = append(lcArgs, req.Filters.FirstObservedTo.UTC())
	}
	if req.Filters.LastObservedFrom != nil {
		lcConds = append(lcConds, "last_observed_at >= ?")
		lcArgs = append(lcArgs, req.Filters.LastObservedFrom.UTC())
	}
	if req.Filters.LastObservedTo != nil {
		lcConds = append(lcConds, "last_observed_at <= ?")
		lcArgs = append(lcArgs, req.Filters.LastObservedTo.UTC())
	}
	if len(lcConds) > 0 {
		args := append(scopeArgs(req.ScopeKeys), req.Domain)
		args = append(args, lcArgs...)
		b.Add("listing_id IN (SELECT listing_id FROM market.listing_lifecycle WHERE scope_key IN ("+
			placeholders(len(req.ScopeKeys))+") AND domain = ? AND "+strings.Join(lcConds, " AND ")+")", args...)
	}
	if req.Filters.OnlyActive != nil && *req.Filters.OnlyActive {
		// Честно: в текущем срезе is_active = 1 у ВСЕХ строк истории (см.
		// ANALOG_SEARCH.md); условие оставлено для совместимости контракта.
		b.Add("is_active = 1")
	}
	if req.Filters.HasCoords != nil {
		if *req.Filters.HasCoords {
			b.Add("lat IS NOT NULL AND lon IS NOT NULL")
		} else {
			b.Add("(lat IS NULL OR lon IS NULL)")
		}
	}
	if req.Filters.AreaValid != nil {
		if *req.Filters.AreaValid {
			b.Add(areaValidSQL)
		} else {
			b.Add("NOT " + areaValidSQL)
		}
	}
	if req.Filters.QualityMin != nil {
		b.Add("quality_score >= ?", *req.Filters.QualityMin)
	}
	if req.Filters.HasAnomalies != nil {
		if *req.Filters.HasAnomalies {
			b.Add("hasAny(quality_flags, " + anomalyListSQL() + ")")
		} else {
			b.Add("NOT hasAny(quality_flags, " + anomalyListSQL() + ")")
		}
	}
	if req.Filters.LatMin != nil && req.Filters.LatMax != nil && req.Filters.LonMin != nil && req.Filters.LonMax != nil {
		b.Add("lat >= ? AND lat <= ? AND lon >= ? AND lon <= ?",
			*req.Filters.LatMin, *req.Filters.LatMax, *req.Filters.LonMin, *req.Filters.LonMax)
	}
	if req.Filters.Lat != nil && req.Filters.Lon != nil {
		lat, lon := *req.Filters.Lat, *req.Filters.Lon
		// Предфильтр H3 (если радиус разумен и ячеек немного) + bbox.
		if req.Filters.RadiusM > 0 {
			cells, ok, err := geo.Disk(lat, lon, float64(req.Filters.RadiusM), 256)
			if err != nil {
				return nil, err
			}
			if ok && len(cells) > 0 {
				ph := strings.TrimSuffix(strings.Repeat("?,", len(cells)), ",")
				args := make([]any, len(cells))
				for i, c := range cells {
					args[i] = c
				}
				b.Add("h3_cell IN ("+ph+")", args...)
			}
			box := geo.BoundingBox(lat, lon, float64(req.Filters.RadiusM))
			b.Add("lat >= ? AND lat <= ? AND lon >= ? AND lon <= ?",
				box.MinLat, box.MaxLat, box.MinLon, box.MaxLon)
		} else {
			// Без радиуса — только точное совпадение ячейки H3 9-го уровня.
			cell, err := geo.Cell(lat, lon)
			if err != nil {
				return nil, err
			}
			b.Add("h3_cell = ?", cell)
		}
	}
	return b, nil
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func scopeArgs(keys []string) []any {
	out := make([]any, len(keys))
	for i, k := range keys {
		out[i] = k
	}
	return out
}

const searchColumns = `
	observation_id, listing_id, scope_key, scope_kind, tenant_id, domain, source_code,
	external_id, source_url, observed_at, published_at, ingested_at, batch_id,
	toInt32(schema_version) AS schema_version, toInt32(normalization_version) AS normalization_version, payload_sha256,
	region_id, region_code, city_id, city, district, address, lat, lon, h3_cell,
	property_type, deal_type, price_kind, price, currency, price_per_m2,
	price_per_m2_derived, area_m2, area_unit, rooms, floor, floors_total, year_built,
	wall_material, condition, quality_score, quality_flags, is_active`

type rowScanner interface {
	Scan(dest ...any) error
}

// scanObservation читает строку searchColumns (+ attributes, если withAttrs,
// + description, если withDescription).
func scanObservation(sc rowScanner, withAttrs, withDescription bool) (domain.Observation, error) {
	var (
		o            domain.Observation
		price        *decimal.Decimal
		pricePerM2   *decimal.Decimal
		area         *decimal.Decimal
		lat, lon     *float64
		rooms        *uint8
		floor        *uint16
		floorsTotal  *uint16
		yearBuilt    *uint16
		derived      uint8
		isActive     uint8
		qualityScore uint8
		schemaVer    int32
		normVer      int32
		flags        []string
		attrs        map[string]string
		description  string
	)
	dest := []any{
		&o.ObservationID, &o.ListingID, &o.ScopeKey, &o.ScopeKind, &o.TenantID, &o.Domain,
		&o.SourceCode, &o.ExternalID, &o.SourceURL, &o.ObservedAt, &o.PublishedAt, &o.IngestedAt,
		&o.BatchID, &schemaVer, &normVer, &o.PayloadSHA256,
		&o.RegionID, &o.RegionCode, &o.CityID, &o.City, &o.District, &o.Address, &lat, &lon, &o.H3Cell,
		&o.PropertyType, &o.DealType, &o.PriceKind, &price, &o.Currency, &pricePerM2,
		&derived, &area, &o.AreaUnit, &rooms, &floor, &floorsTotal, &yearBuilt,
		&o.WallMaterial, &o.Condition, &qualityScore, &flags, &isActive,
	}
	if withAttrs || withDescription {
		dest = append(dest, &attrs)
	}
	if withDescription {
		dest = append(dest, &description)
	}
	if err := sc.Scan(dest...); err != nil {
		return domain.Observation{}, err
	}
	o.Price = price
	o.PricePerM2 = pricePerM2
	o.AreaM2 = area
	o.Lat = lat
	o.Lon = lon
	o.PricePerM2Derived = derived == 1
	o.QualityScore = int(qualityScore)
	o.QualityFlags = flags
	o.IsActive = isActive == 1
	if rooms != nil {
		v := int(*rooms)
		o.Rooms = &v
	}
	if floor != nil {
		v := int(*floor)
		o.Floor = &v
	}
	if floorsTotal != nil {
		v := int(*floorsTotal)
		o.FloorsTotal = &v
	}
	if yearBuilt != nil {
		v := int(*yearBuilt)
		o.YearBuilt = &v
	}
	o.Attributes = attrs
	o.Description = description
	o.ObservedAt = o.ObservedAt.UTC()
	o.IngestedAt = o.IngestedAt.UTC()
	if o.PublishedAt != nil {
		p := o.PublishedAt.UTC()
		o.PublishedAt = &p
	}
	return o, nil
}

// SearchCandidates возвращает ограниченный набор кандидатов для ранжирования в
// Go. Порядок кандидатов фиксирован (observed_at DESC) — итоговый порядок
// определяет детерминированный score/выбранный sort. LIMIT не даёт выгрузить
// рынок в приложение.
//
// Поиск двухфазный и БЕЗ FINAL (замерено на 14.7M, 18.12.2026):
//
//	key query с FINAL: 5.66 с → без FINAL: 0.45 с;
//	detail query 2000 id с FINAL: 4.59 с → без FINAL + LIMIT 1 BY: 0.70–0.90 с.
//
// FINAL на listings_history — главная статья расходов: он сливает все версии
// по (scope_key, observation_id) до фильтрации. Без FINAL дедупликация
// выполняется здесь:
//  1. ключи: SELECT observation_id, listing_id ... WHERE <фильтры>
//     ORDER BY observed_at DESC, ingested_at DESC, observation_id DESC
//     LIMIT candidateLimit*10. Первое вхождение observation_id — самая свежая
//     версия (max ingested_at), первое вхождение listing_id — самая свежая
//     версия объявления; остальные пропускаются;
//  2. детали: по отобранным id берётся последняя версия каждого
//     observation_id (ORDER BY observation_id, ingested_at DESC,
//     observed_at DESC LIMIT 1 BY observation_id), после чего к ней повторно
//     применяются ВСЕ фильтры (внешний WHERE поверх подзапроса). Это
//     гарантирует, что старая строка, случайно прошедшая фильтр, не вернёт
//     объект, чья актуальная версия фильтру уже не соответствует.
//
// Отличие от FINAL-семантики: raw-строки повторно загруженных наблюдений
// (≈0.7% строк в срезе «Москва, квартиры, sale»: 9443 raw vs 8386 FINAL)
// участвуют в отборе ключей, но detail возвращает последнюю версию, а
// внешний WHERE её проверяет; на уникальные объявления это влияет в пределах
// 0.03% (8004 raw vs 8002 FINAL). total считается по raw-строкам
// (uniqExact(listing_id)) — расхождение задокументировано в ANALOG_SEARCH.md.
//
// Кандидаты дедуплицируются не только по observation_id, но и по listing_id:
// у объявления может быть несколько месячных версий, и в выборку попадает
// только самая свежая. История версий остаётся доступной через
// HistoryForListing. Ключей читаем с запасом (searchKeyScanFactor), потому
// что старые версии тех же объявлений занимают место в top-N.
//
// Оптимизация total: ключевой запрос читается до конца (LIMIT keyLimit). Если
// он вернул меньше keyLimit строк (KeysExhaustive), то KeyListings — точное
// число уникальных объявлений, и Search может не делать отдельный count-запрос
// (для «Иркутск, квартиры sale, расширенные фильтры» это экономит ~1.4 с).
func (s *Store) SearchCandidates(ctx context.Context, req domain.SearchRequest, candidateLimit int) (CandidateSet, error) {
	if candidateLimit <= 0 {
		candidateLimit = 2000
	}
	fb, err := BuildFilter(req)
	if err != nil {
		return CandidateSet{}, err
	}
	where, args := fb.Where()

	// Шаг 1: ключи. Без FINAL один observation_id может встретиться
	// несколько раз (повторная загрузка), а у listing_id — несколько
	// месячных версий в top-N. Дедупликация идёт по (observation_id) и
	// (listing_id): остаётся самая свежая версия объявления.
	const searchKeyScanFactor = 10
	keyLimit := candidateLimit * searchKeyScanFactor
	keyQuery := fmt.Sprintf(`SELECT observation_id, listing_id, observed_at, ingested_at FROM market.listings_history
		WHERE %s ORDER BY observed_at DESC, ingested_at DESC, observation_id DESC LIMIT %d`,
		where, keyLimit)
	keys, err := s.conn.Query(ctx, keyQuery, args...)
	if err != nil {
		return CandidateSet{}, fmt.Errorf("search candidate keys: %w", err)
	}
	ids := make([]string, 0, candidateLimit)
	seen := make(map[string]struct{}, candidateLimit)
	seenListings := make(map[string]struct{}, candidateLimit)
	keysScanned := 0
	for keys.Next() {
		var id, listingID string
		var observedAt, ingestedAt time.Time
		if err := keys.Scan(&id, &listingID, &observedAt, &ingestedAt); err != nil {
			keys.Close()
			return CandidateSet{}, err
		}
		keysScanned++
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		if listingID != "" {
			if _, ok := seenListings[listingID]; ok {
				continue
			}
			seenListings[listingID] = struct{}{}
		}
		// Продолжаем читать ключи и после набора candidateLimit: так мы
		// узнаём полное число уникальных объявлений (KeyListings) без
		// отдельного count-запроса, когда keysScanned < keyLimit.
		if len(ids) < candidateLimit {
			ids = append(ids, id)
		}
	}
	keys.Close()
	if err := keys.Err(); err != nil {
		return CandidateSet{}, err
	}
	keysExhaustive := keysScanned < keyLimit
	keyListings := int64(len(seenListings))
	if len(ids) == 0 {
		return CandidateSet{KeysExhaustive: keysExhaustive, KeyListings: keyListings}, nil
	}

	// Шаг 2: детали по id. Порядок восстанавливаем по ids (IN не сохраняет его).
	//
	// Внутренний запрос: последняя версия каждого observation_id (max
	// ingested_at; при равенстве — max observed_at) — аналог FINAL.
	// Внешний запрос: те же предикаты BuildFilter, что и на шаге 1, но уже
	// к выбранной последней строке (защита от устаревшей строки, см. выше).
	// attributes нужны внешнему WHERE только при attribute-фильтрах (metro,
	// жилая/кухня, market_segment); без них не читаем attributes (экономия
	// ~0.2–0.3 с на 2000 строк).
	needAttrs := needsAttributes(req.Filters)
	attrCols := ""
	if needAttrs {
		attrCols = ", attributes"
	}
	idPlaceholders := placeholders(len(ids))
	detailArgs := make([]any, 0, len(ids)+len(req.ScopeKeys)+len(args))
	for _, id := range ids {
		detailArgs = append(detailArgs, id)
	}
	detailArgs = append(detailArgs, scopeArgs(req.ScopeKeys)...)
	inner := fmt.Sprintf(`SELECT %s%s FROM market.listings_history
		WHERE observation_id IN (%s) AND scope_key IN (%s)
		ORDER BY observation_id, ingested_at DESC, observed_at DESC LIMIT 1 BY observation_id`,
		searchColumns, attrCols, idPlaceholders, placeholders(len(req.ScopeKeys)))
	detailArgs = append(detailArgs, args...)
	detailQuery := fmt.Sprintf(`SELECT %s%s FROM (%s) WHERE %s`, searchColumns, attrCols, inner, where)
	rows, err := s.conn.Query(ctx, detailQuery, detailArgs...)
	if err != nil {
		return CandidateSet{}, fmt.Errorf("search candidate details: %w", err)
	}
	defer rows.Close()
	byID := make(map[string]domain.Observation, len(ids))
	for rows.Next() {
		o, err := scanObservation(rows, needAttrs, false)
		if err != nil {
			return CandidateSet{}, err
		}
		byID[o.ObservationID] = o
	}
	if err := rows.Err(); err != nil {
		return CandidateSet{}, err
	}
	out := make([]domain.Observation, 0, len(ids))
	for _, id := range ids {
		if o, ok := byID[id]; ok {
			out = append(out, o)
		}
	}
	// truncated: ключевой запрос упёрся в keyLimit или объявлений больше, чем
	// поместилось в candidateLimit. Отсев устаревших строк (len(out)<len(ids))
	// — корректное исключение, а не усечение.
	truncated := keysScanned >= keyLimit || int64(len(seenListings)) > int64(len(ids))
	return CandidateSet{
		Observations:   out,
		Truncated:      truncated,
		KeysExhaustive: keysExhaustive,
		KeyListings:    keyListings,
	}, nil
}

// CandidateSet — результат отбора кандидатов (см. SearchCandidates).
type CandidateSet struct {
	Observations []domain.Observation
	// Truncated — набор кандидатов неполон: ключевой запрос упёрся в keyLimit
	// или число объявлений превысило candidateLimit.
	Truncated bool
	// KeysExhaustive — ключевой запрос вернул все совпадающие строки
	// (keysScanned < keyLimit); KeyListings тогда — точное число объявлений.
	KeysExhaustive bool
	// KeyListings — уникальных listing_id среди просмотренных ключей (точно
	// при KeysExhaustive, иначе нижняя граница).
	KeyListings int64
}

// needsAttributes — нужны ли attributes в detail-запросе для повторной
// проверки фильтров (metro, жилая/кухня, market_segment). Для остальных
// фильтров attributes не читаются.
func needsAttributes(f domain.SearchFilter) bool {
	return f.Metro != "" || f.MarketSegment != "" ||
		f.AreaLivingMin != nil || f.AreaLivingMax != nil ||
		f.AreaKitchenMin != nil || f.AreaKitchenMax != nil
}

// SearchTotal — точное число уникальных объявлений (listing_id), проходящих
// фильтры. Без FINAL: 0.40 с (Москва, квартиры, sale), 0.63 с (Иркутская
// область), для 24-месячного окна 0.35–0.39 с. Семантика: объявление
// учитывается, если хотя бы одна его строка проходит фильтры. Расхождение с
// FINAL-семантикой (фильтр по последней версии наблюдения) — 0.03% (8004 vs
// 8002 для Москвы); для Иркутска 352935 = 352935.
func (s *Store) SearchTotal(ctx context.Context, req domain.SearchRequest) (int64, error) {
	fb, err := BuildFilter(req)
	if err != nil {
		return 0, err
	}
	where, args := fb.Where()
	query := fmt.Sprintf(`SELECT toInt64(uniqExact(listing_id)) FROM market.listings_history WHERE %s`, where)
	var total int64
	if err := s.conn.QueryRow(ctx, query, args...).Scan(&total); err != nil {
		return 0, fmt.Errorf("search total: %w", err)
	}
	return total, nil
}

// SearchMap — серверная агрегация для карты аналогов: H3-ячейки разрешения
// по zoom, только агрегаты (без выгрузки точек в браузер). Использует те же
// фильтры, что и поиск (BuildFilter), и тот же источник — listings_history
// без FINAL. Объявления дедуплицируются по listing_id: берётся самая свежая
// версия, прошедшая фильтры; метрики считаются по этой версии.
//
// Замеры (18.12.2026, read-only CH): Москва apt sale res 8 — 0.48 с + total
// 0.40 с; Иркутск apt sale res 8 — 1.16 с + total 0.64 с; Иркутск land sale —
// 0.93 с. Итого < 2 с на типичных фильтрах (цель < 3 с).
//
// zoom → resolution: <=5→4, 6–7→5, 8→6, 9→7, 10–11→8, >=12→9 (geoResolution,
// та же таблица, что analytics v2). zoom клампится в 4..13.
//
// total = число уникальных объявлений с валидными координатами, прошедших
// фильтры (равно сумме count по всем ячейкам); totalCells — число различных
// H3-ячеек (по всем, не только возвращённым). Медианы — описательные, по
// «сырым» price/price_per_m2 (без IQR-фильтра analytics v2), NULL-значения
// игнорируются; при отсутствии значений поле null.
func (s *Store) SearchMap(ctx context.Context, req domain.SearchRequest, zoom, limit int) (domain.MapAggregate, error) {
	if zoom <= 0 {
		zoom = 10
	}
	if zoom < 4 {
		zoom = 4
	}
	if zoom > 13 {
		zoom = 13
	}
	res := geoResolution(zoom)
	if limit <= 0 {
		limit = 500
	}
	if limit > 2000 {
		limit = 2000
	}
	out := domain.MapAggregate{Resolution: res, Cells: make([]domain.MapCell, 0, 64)}
	fb, err := BuildFilter(req)
	if err != nil {
		return out, err
	}
	where, args := fb.Where()
	// Карта показывает только точки с валидными координатами; (0,0) —
	// типичный признак отсутствия координат (см. normalize/geo).
	where += " AND lat IS NOT NULL AND lon IS NOT NULL AND abs(lat) <= 90 AND abs(lon) <= 180 AND NOT (lat = 0 AND lon = 0)"

	// Агрегация по H3: geoToH3 + h3ToGeo(центр). Внутренний подзапрос
	// дедуплицирует объявления по listing_id (самая свежая версия, прошедшая
	// фильтры), как и поиск. LIMIT limit+1 — чтобы отличить «ровно limit» от
	// «есть ещё».
	cellQuery := fmt.Sprintf(`
		SELECT geoToH3(assumeNotNull(lon), assumeNotNull(lat), %d) AS cell,
		       tupleElement(h3ToGeo(cell), 1) AS lon_c,
		       tupleElement(h3ToGeo(cell), 2) AS lat_c,
		       toInt64(count()) AS cnt,
		       quantileExactIf(0.5)(toFloat64(assumeNotNull(price)), price IS NOT NULL) AS med_price,
		       quantileExactIf(0.5)(toFloat64(assumeNotNull(price_per_m2)), price_per_m2 IS NOT NULL) AS med_ppm,
		       quantileExactIf(0.25)(toFloat64(assumeNotNull(price_per_m2)), price_per_m2 IS NOT NULL) AS p25_ppm,
		       quantileExactIf(0.75)(toFloat64(assumeNotNull(price_per_m2)), price_per_m2 IS NOT NULL) AS p75_ppm
		FROM (
			SELECT listing_id, lat, lon, price, price_per_m2
			FROM market.listings_history
			WHERE %s
			ORDER BY listing_id, observed_at DESC, ingested_at DESC
			LIMIT 1 BY listing_id
		)
		GROUP BY cell ORDER BY cnt DESC, cell ASC LIMIT %d`, res, where, limit+1)
	rows, err := s.conn.Query(ctx, cellQuery, args...)
	if err != nil {
		return out, fmt.Errorf("search map cells: %w", err)
	}
	for rows.Next() {
		var (
			cell                      uint64
			lonC, latC                float64
			cnt                       int64
			medPrice, medUnit         float64
			p25Unit, p75Unit          float64
		)
		if err := rows.Scan(&cell, &lonC, &latC, &cnt, &medPrice, &medUnit, &p25Unit, &p75Unit); err != nil {
			rows.Close()
			return out, err
		}
		out.Cells = append(out.Cells, domain.MapCell{
			Key:             strconv.FormatUint(cell, 10),
			Lat:             latC,
			Lon:             lonC,
			Count:           cnt,
			MedianPrice:     positivePtr(medPrice),
			MedianUnitPrice: positivePtr(medUnit),
			P25UnitPrice:    positivePtr(p25Unit),
			P75UnitPrice:    positivePtr(p75Unit),
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return out, err
	}
	rows.Close()

	// total и общее число ячеек — одним запросом (uniqExact по listing_id и по
	// H3-ячейке). Для Иркутска apt sale это +0.64 с.
	totalQuery := fmt.Sprintf(`SELECT toInt64(uniqExact(listing_id)),
		toInt64(uniqExact(geoToH3(assumeNotNull(lon), assumeNotNull(lat), %d)))
		FROM market.listings_history WHERE %s`, res, where)
	var total, totalCells int64
	if err := s.conn.QueryRow(ctx, totalQuery, args...).Scan(&total, &totalCells); err != nil {
		return out, fmt.Errorf("search map totals: %w", err)
	}
	if len(out.Cells) > limit {
		out.Cells = out.Cells[:limit]
	}
	out.Total = total
	out.TotalCells = int(totalCells)
	out.Truncated = totalCells > int64(len(out.Cells))
	if len(out.Cells) > 0 {
		b := &domain.MapBounds{MinLat: out.Cells[0].Lat, MaxLat: out.Cells[0].Lat, MinLon: out.Cells[0].Lon, MaxLon: out.Cells[0].Lon}
		for _, c := range out.Cells[1:] {
			if c.Lat < b.MinLat {
				b.MinLat = c.Lat
			}
			if c.Lat > b.MaxLat {
				b.MaxLat = c.Lat
			}
			if c.Lon < b.MinLon {
				b.MinLon = c.Lon
			}
			if c.Lon > b.MaxLon {
				b.MaxLon = c.Lon
			}
		}
		out.Bounds = b
	}
	return out, nil
}

// positivePtr возвращает указатель на положительное значение; NaN/0/отрицательные
// (результат quantileExactIf на пустом множестве) → nil.
func positivePtr(v float64) *float64 {
	if !(v > 0) {
		return nil
	}
	return &v
}

// GetObservation возвращает одно наблюдение в видимых scope.
func (s *Store) GetObservation(ctx context.Context, scopeKeys []string, observationID string) (domain.Observation, error) {
	if len(scopeKeys) == 0 {
		return domain.Observation{}, fmt.Errorf("scope is required")
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(scopeKeys)), ",")
	args := make([]any, 0, len(scopeKeys)+1)
	for _, k := range scopeKeys {
		args = append(args, k)
	}
	args = append(args, observationID)
	query := fmt.Sprintf(`SELECT %s, attributes, description FROM market.listings_history FINAL
		WHERE scope_key IN (%s) AND observation_id = ? ORDER BY observed_at DESC, ingested_at DESC LIMIT 1`, searchColumns, placeholders)
	row := s.conn.QueryRow(ctx, query, args...)
	o, err := scanObservation(row, true, true)
	if err != nil {
		return domain.Observation{}, fmt.Errorf("get observation: %w", err)
	}
	return o, nil
}

// HistoryForListing возвращает историю наблюдений объявления (история цен).
func (s *Store) HistoryForListing(ctx context.Context, scopeKeys []string, listingID string, limit int) ([]domain.Observation, error) {
	if len(scopeKeys) == 0 {
		return nil, fmt.Errorf("scope is required")
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(scopeKeys)), ",")
	args := make([]any, 0, len(scopeKeys)+1)
	for _, k := range scopeKeys {
		args = append(args, k)
	}
	args = append(args, listingID)
	query := fmt.Sprintf(`SELECT %s FROM market.listings_history FINAL
		WHERE scope_key IN (%s) AND listing_id = ? ORDER BY observed_at DESC LIMIT %d`,
		searchColumns, placeholders, limit)
	rows, err := s.conn.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing history: %w", err)
	}
	defer rows.Close()
	var out []domain.Observation
	for rows.Next() {
		o, err := scanObservation(rows, false, false)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// CountObservations — точный логический счётчик наблюдений (дедуплицированный
// FINAL) с теми же фильтрами. Используется для сверки и аналитики.
func (s *Store) CountObservations(ctx context.Context, req domain.SearchRequest) (int64, int64, error) {
	fb, err := BuildFilter(req)
	if err != nil {
		return 0, 0, err
	}
	where, args := fb.Where()
	query := fmt.Sprintf(`SELECT toInt64(count()) AS c, toInt64(uniqExact(listing_id)) AS u
		FROM market.listings_history FINAL WHERE %s`, where)
	var count, unique int64
	if err := s.conn.QueryRow(ctx, query, args...).Scan(&count, &unique); err != nil {
		return 0, 0, fmt.Errorf("count observations: %w", err)
	}
	return count, unique, nil
}

// ensure uuid import is used in this file's API surface.
var _ = uuid.Nil
