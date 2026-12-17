package chstore

import (
	"context"
	"fmt"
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

// BuildFilter строит общее условие поиска/аналитики/экспорта.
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
	if req.Filters.RegionCode != "" {
		b.Add("upper(region_code) = ?", strings.ToUpper(req.Filters.RegionCode))
	}
	if req.Filters.City != "" {
		b.Add("city = ?", req.Filters.City)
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
	if req.Filters.AreaMin != nil {
		b.Add("area_m2 >= ?", *req.Filters.AreaMin)
	}
	if req.Filters.AreaMax != nil {
		b.Add("area_m2 <= ?", *req.Filters.AreaMax)
	}
	if req.Filters.OnlyActive != nil && *req.Filters.OnlyActive {
		b.Add("is_active = 1")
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

func scanObservation(sc rowScanner, withDescription bool) (domain.Observation, error) {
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
	if withDescription {
		dest = append(dest, &attrs, &description)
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
// Go. Сортировка кандидатов фиксирована (observed_at DESC) — итоговый порядок
// определяет детерминированный score/выбранный sort. LIMIT не даёт выгрузить
// рынок в приложение.
//
// Поиск двухфазный:
//  1. узкий отбор только observation_id/listing_id (без FINAL и без широких
//     строковых колонок) — на 10M+ это десятки мегабайт вместо гигабайт: FINAL
//     с полным набором колонок упирался в лимит памяти;
//  2. чтение деталей по отобранным id (<= candidateLimit строк, FINAL здесь
//     дешёвый и не нужен вовсе: id уникален, дубли возможны только при
//     повторной загрузке и отсекаются дедупликацией на шаге 1).
//
// Кандидаты дедуплицируются не только по observation_id, но и по listing_id:
// у объявления может быть несколько месячных версий, и в выборку попадает
// только самая свежая (порядок observed_at DESC). История версий остаётся
// доступной через HistoryForListing; для подбора аналогов/поиска дубли одного
// объявления не нужны. Ключей читаем с запасом (searchKeyScanFactor), потому
// что старые версии тех же объявлений занимают место в top-N.
func (s *Store) SearchCandidates(ctx context.Context, req domain.SearchRequest, candidateLimit int) ([]domain.Observation, bool, error) {
	if candidateLimit <= 0 {
		candidateLimit = 2000
	}
	fb, err := BuildFilter(req)
	if err != nil {
		return nil, false, err
	}
	where, args := fb.Where()

	// Шаг 1: ключи. Берём с запасом: без FINAL один observation_id может
	// встретиться в нескольких партах, а у listing_id — несколько месячных
	// версий в top-N. Дедупликация идёт по (observation_id) и (listing_id):
	// остаётся самая свежая версия объявления.
	const searchKeyScanFactor = 10
	keyLimit := candidateLimit * searchKeyScanFactor
	// FINAL: после 0014/0015/0016 ключ сортировки не включает payload_sha256,
	// observed_at и регион/город/тип; партиции — по месяцу версии (МСК), ORDER BY
	// (scope_key, observation_id). Один observation_id = одна строка истории
	// (последняя по ingested_at), даже если инкремент изменил город/регион;
	// фильтры применяются к актуальной строке, detail не вернёт устаревшую.
	keyQuery := fmt.Sprintf(`SELECT observation_id, listing_id FROM market.listings_history FINAL
		WHERE %s ORDER BY observed_at DESC, observation_id DESC LIMIT %d`,
		where, keyLimit)
	keys, err := s.conn.Query(ctx, keyQuery, args...)
	if err != nil {
		return nil, false, fmt.Errorf("search candidate keys: %w", err)
	}
	ids := make([]string, 0, candidateLimit)
	seen := make(map[string]struct{}, candidateLimit)
	seenListings := make(map[string]struct{}, candidateLimit)
	keysScanned := 0
	for keys.Next() {
		var id, listingID string
		if err := keys.Scan(&id, &listingID); err != nil {
			keys.Close()
			return nil, false, err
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
		ids = append(ids, id)
		if len(ids) >= candidateLimit {
			break
		}
	}
	keys.Close()
	if err := keys.Err(); err != nil {
		return nil, false, err
	}
	if len(ids) == 0 {
		return nil, false, nil
	}

	// Шаг 2: детали по id. Порядок восстанавливаем по ids (IN не сохраняет его).
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	detailArgs := make([]any, len(ids))
	for i, id := range ids {
		detailArgs[i] = id
	}
	// Второй шаг обязан отсекаться теми же предикатами, что и первый, иначе
	// ClickHouse читает все партиции: поиск по region_code ограничивает выборку
	// ключей, а выборка деталей по observation_id без этих условий сканирует
	// всю историю (замерено: 168,5 млн строк и ~1,6 с на запрос).
	detailWhere := fmt.Sprintf("observation_id IN (%s)", placeholders)
	scopePlaceholders := strings.TrimSuffix(strings.Repeat("?,", len(req.ScopeKeys)), ",")
	detailWhere += " AND scope_key IN (" + scopePlaceholders + ")"
	for _, scope := range req.ScopeKeys {
		detailArgs = append(detailArgs, scope)
	}
	if req.Filters.RegionCode != "" {
		detailWhere += " AND upper(region_code) = ?"
		detailArgs = append(detailArgs, strings.ToUpper(req.Filters.RegionCode))
	}
	// FINAL + LIMIT 1 BY observation_id: даже если строки одного observation_id
	// ещё не слиты (разные парты), берём самую свежую по observed_at, затем
	// ingested_at — так же, как PG хранит каноническую версию месяца.
	detailQuery := fmt.Sprintf(`SELECT %s FROM market.listings_history FINAL
		WHERE %s ORDER BY observation_id, observed_at DESC, ingested_at DESC LIMIT 1 BY observation_id`,
		searchColumns, detailWhere)
	rows, err := s.conn.Query(ctx, detailQuery, detailArgs...)
	if err != nil {
		return nil, false, fmt.Errorf("search candidate details: %w", err)
	}
	defer rows.Close()
	byID := make(map[string]domain.Observation, len(ids))
	for rows.Next() {
		o, err := scanObservation(rows, false)
		if err != nil {
			return nil, false, err
		}
		byID[o.ObservationID] = o
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	out := make([]domain.Observation, 0, len(ids))
	for _, id := range ids {
		if o, ok := byID[id]; ok {
			out = append(out, o)
		}
	}
	truncated := len(out) >= candidateLimit || keysScanned >= keyLimit
	return out, truncated, nil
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
	o, err := scanObservation(row, true)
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
		o, err := scanObservation(rows, false)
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
