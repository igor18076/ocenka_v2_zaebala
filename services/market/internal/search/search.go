// Package search — каскад поиска аналогов: обязательные фильтры (scope,
// домен, география, дата) → типизированные характеристики → ограниченный набор
// кандидатов → детерминированный объяснимый score → cursor/keyset пагинация.
//
// В Go выгружается только ограниченное число кандидатов (по умолчанию 2000),
// а не миллионы строк: ранжирование выполняется над bounded-набором.
//
// Модель score — workflow-v1: категорийно-зависимые веса, 10 критериев,
// отсутствие данных не повышает score (см. ScoreObservation и
// docs/architecture/ANALOG_SEARCH.md). Score — мера близости к объекту
// оценки, а не доказательство пригодности аналога.
package search

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/config"
	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/geo"
	"ocenka/services/market/internal/metrics"
	"ocenka/services/market/internal/normalize"
	"ocenka/services/market/internal/pgstore"
)

// AlgorithmVersion — версия ранжирования. Меняется при изменении формулы
// score; старые снимки аналогов в Core не пересчитываются.
//
// workflow-v1 (18.12.2026): категорийно-зависимые веса, критерии geo, area,
// rooms, type, floor, year, building, condition, recency, completeness;
// отсутствие данных больше не перераспределяет вес на другие критерии.
const AlgorithmVersion = "workflow-v1"

const (
	// recencyHalfLife — полупериод давности даты публикации/наблюдения, дней:
	// value = exp(-ln2 * age / 180); через 180 дней value = 0.5.
	recencyHalfLife = 180.0
	// yearHalfLife — полупериод разницы лет постройки: value = 0.5 при |Δ|=15.
	yearHalfLife = 15.0
	// minRadiusM — нижняя граница радиуса для geo-компонента (иначе деление
	// на ноль/резкий рост при radius=0).
	minRadiusM = 250.0
	// MaxMapCells — максимум H3-ячеек в ответе карты.
	MaxMapCells = 2000
)

// Имена критериев (компонентов score). Порядок — порядок в Explanation.
var componentOrder = []string{
	"geo", "area", "rooms", "type", "floor", "year", "building",
	"condition", "recency", "completeness",
}

// weightProfiles — таблица весов по категориям property_type. Сумма весов
// каждого профиля = 1 (проверяется тестом TestWeightProfilesSumToOne).
// Профиль выбирается по типу объекта оценки (subject.property_type); если
// тип не задан/неизвестен — профиль "other". garage и parking используют
// общий профиль "garage".
//
// Обоснование: для квартиры важны комнаты/этаж/год; для дома — площадь,
// год и материал стен; для земли — площадь и география; для коммерции —
// площадь и география; для комнаты — комнатность и площадь.
var weightProfiles = map[string]map[string]float64{
	"apartment": {
		"geo": 0.22, "area": 0.16, "rooms": 0.12, "type": 0.08, "floor": 0.08,
		"year": 0.08, "building": 0.06, "condition": 0.06, "recency": 0.08, "completeness": 0.06,
	},
	"house": {
		"geo": 0.20, "area": 0.24, "rooms": 0.06, "type": 0.06, "floor": 0.04,
		"year": 0.10, "building": 0.10, "condition": 0.06, "recency": 0.06, "completeness": 0.08,
	},
	"land": {
		"geo": 0.30, "area": 0.32, "rooms": 0.00, "type": 0.08, "floor": 0.00,
		"year": 0.04, "building": 0.00, "condition": 0.02, "recency": 0.10, "completeness": 0.14,
	},
	"commercial": {
		"geo": 0.24, "area": 0.28, "rooms": 0.04, "type": 0.08, "floor": 0.08,
		"year": 0.06, "building": 0.06, "condition": 0.04, "recency": 0.06, "completeness": 0.06,
	},
	"room": {
		"geo": 0.24, "area": 0.14, "rooms": 0.16, "type": 0.08, "floor": 0.08,
		"year": 0.04, "building": 0.06, "condition": 0.06, "recency": 0.08, "completeness": 0.06,
	},
	"garage": {
		"geo": 0.30, "area": 0.30, "rooms": 0.00, "type": 0.12, "floor": 0.04,
		"year": 0.06, "building": 0.04, "condition": 0.04, "recency": 0.06, "completeness": 0.04,
	},
	"other": {
		"geo": 0.24, "area": 0.20, "rooms": 0.08, "type": 0.10, "floor": 0.08,
		"year": 0.08, "building": 0.06, "condition": 0.04, "recency": 0.06, "completeness": 0.06,
	},
}

// Cursor — keyset-курсор. Содержит снимок данных (snapshot), хеш фильтров и
// subject/весов, поэтому страницы не «плывут» при параллельном импорте и не
// смешиваются между разными запросами. Для каждого режима сортировки
// сохраняется ключ последнего элемента (score / observed_at / price / area /
// price_per_m2 / distance) и observation_id как tie-break.
type Cursor struct {
	Version    int      `json:"v"`
	FilterHash string   `json:"f"`
	SnapshotMS int64    `json:"s"`
	Sort       string   `json:"k"`
	Score      float64  `json:"a,omitempty"`
	ObservedMS int64    `json:"t,omitempty"`
	Price      string   `json:"pr,omitempty"`
	Area       string   `json:"ar,omitempty"`
	PricePerM2 string   `json:"p,omitempty"`
	DistanceM  *float64 `json:"d,omitempty"`
	ObsID      string   `json:"i"`
}

const cursorVersion = 2

// EncodeCursor сериализует курсор.
func EncodeCursor(c Cursor) string {
	c.Version = cursorVersion
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor разбирает курсор.
func DecodeCursor(raw string) (Cursor, error) {
	if raw == "" {
		return Cursor{}, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return Cursor{}, fmt.Errorf("cursor is not valid base64url: %w", err)
	}
	var c Cursor
	if err := json.Unmarshal(b, &c); err != nil {
		return Cursor{}, fmt.Errorf("cursor is not valid JSON: %w", err)
	}
	if c.Version != cursorVersion {
		return Cursor{}, fmt.Errorf("unsupported cursor version %d", c.Version)
	}
	return c, nil
}

// Service — поиск и аналитика.
type Service struct {
	cfg config.Config
	ch  *chstore.Store
	pg  *pgstore.Store
}

// New создаёт сервис поиска.
func New(cfg config.Config, ch *chstore.Store, pg *pgstore.Store) *Service {
	return &Service{cfg: cfg, ch: ch, pg: pg}
}

// Request — вход поиска из HTTP-слоя (после строгого JSON-декодирования).
type Request struct {
	Domain      string
	Scope       string
	Filters     Filters
	Subject     *SubjectInput
	Sort        []string
	Limit       int
	Cursor      string
	AllowFuture bool
	// Count — запросить точный total (отдельный count-запрос по истории).
	Count bool
	// Weights — переопределения весов критериев (имя критерия → вес);
	// нормализуются в профиле категории.
	Weights map[string]float64
}

// SubjectInput — параметры объекта оценки для ранжирования. Они не являются
// фильтрами: объект оценки не обязан удовлетворять своим же фильтрам.
type SubjectInput struct {
	Lat          *float64         `json:"lat,omitempty"`
	Lon          *float64         `json:"lon,omitempty"`
	AreaM2       *decimal.Decimal `json:"area_m2,omitempty"`
	PropertyType *string          `json:"property_type,omitempty"`
	RadiusM      *int             `json:"radius_m,omitempty"`
	Rooms        *int             `json:"rooms,omitempty"`
	Price        *decimal.Decimal `json:"price,omitempty"`
	Floor        *int             `json:"floor,omitempty"`
	FloorsTotal  *int             `json:"floors_total,omitempty"`
	YearBuilt    *int             `json:"year_built,omitempty"`
	WallMaterial *string          `json:"wall_material,omitempty"`
	Condition    *string          `json:"condition,omitempty"`
}

// Filters — allowlist фильтров. Nil-поля означают «не задано»; строки
// нормализуются, чтобы значения не попадали в SQL без проверки.
//
// ВАЖНО: поля и порядок Полей должны совпадать с api.searchFilters — в
// analytics_filters.go выполняется прямое преобразование search.Filters(body.Filters)
// (одинаковый набор полей). При добавлении поля добавьте его в оба места.
type Filters struct {
	PropertyType *string    `json:"property_type,omitempty"`
	DealType     *string    `json:"deal_type,omitempty"`
	RegionCode   *string    `json:"region_code,omitempty"`
	City         *string    `json:"city,omitempty"`
	District     *string    `json:"district,omitempty"`
	Address      *string    `json:"address,omitempty"`
	Street       *string    `json:"street,omitempty"`
	Metro        *string    `json:"metro,omitempty"`
	SourceCode   *string    `json:"source_code,omitempty"`
	Currency     *string    `json:"currency,omitempty"`
	ObservedFrom *time.Time `json:"observed_from,omitempty"`
	ObservedTo   *time.Time `json:"observed_to,omitempty"`
	AsOf         *time.Time `json:"as_of,omitempty"`

	PublishedFrom     *time.Time `json:"published_from,omitempty"`
	PublishedTo       *time.Time `json:"published_to,omitempty"`
	FirstObservedFrom *time.Time `json:"first_observed_from,omitempty"`
	FirstObservedTo   *time.Time `json:"first_observed_to,omitempty"`
	LastObservedFrom  *time.Time `json:"last_observed_from,omitempty"`
	LastObservedTo    *time.Time `json:"last_observed_to,omitempty"`

	PriceMin          *decimal.Decimal `json:"price_min,omitempty"`
	PriceMax          *decimal.Decimal `json:"price_max,omitempty"`
	PricePerM2Min     *decimal.Decimal `json:"price_per_m2_min,omitempty"`
	PricePerM2Max     *decimal.Decimal `json:"price_per_m2_max,omitempty"`
	PriceDeviationPct *float64         `json:"price_deviation_pct,omitempty"`
	AreaMin           *decimal.Decimal `json:"area_min,omitempty"`
	AreaMax           *decimal.Decimal `json:"area_max,omitempty"`
	AreaLivingMin     *decimal.Decimal `json:"area_living_min,omitempty"`
	AreaLivingMax     *decimal.Decimal `json:"area_living_max,omitempty"`
	AreaKitchenMin    *decimal.Decimal `json:"area_kitchen_min,omitempty"`
	AreaKitchenMax    *decimal.Decimal `json:"area_kitchen_max,omitempty"`
	RoomsMin          *int             `json:"rooms_min,omitempty"`
	RoomsMax          *int             `json:"rooms_max,omitempty"`
	FloorMin          *int             `json:"floor_min,omitempty"`
	FloorMax          *int             `json:"floor_max,omitempty"`
	FloorsTotalMin    *int             `json:"floors_total_min,omitempty"`
	FloorsTotalMax    *int             `json:"floors_total_max,omitempty"`
	WallMaterial      *string          `json:"wall_material,omitempty"`
	HouseType         *string          `json:"house_type,omitempty"`
	MarketSegment     *string          `json:"market_segment,omitempty"`
	HasPriceChange    *bool            `json:"has_price_change,omitempty"`
	HasPriceCut       *bool            `json:"has_price_cut,omitempty"`
	Lat               *float64         `json:"lat,omitempty"`
	Lon               *float64         `json:"lon,omitempty"`
	RadiusM           *int             `json:"radius_m,omitempty"`
	LatMin            *float64         `json:"lat_min,omitempty"`
	LatMax            *float64         `json:"lat_max,omitempty"`
	LonMin            *float64         `json:"lon_min,omitempty"`
	LonMax            *float64         `json:"lon_max,omitempty"`
	OnlyActive        *bool            `json:"only_active,omitempty"`
	HasCoords         *bool            `json:"has_coords,omitempty"`
	AreaValid         *bool            `json:"area_valid,omitempty"`
	QualityMin        *int             `json:"quality_min,omitempty"`
	HasAnomalies      *bool            `json:"has_anomalies,omitempty"`
	MinScore          *float64         `json:"min_score,omitempty"`
}

// Result — результат поиска.
type Result struct {
	Items             []domain.SearchHit
	NextCursor        string
	WatermarkAt       time.Time
	SnapshotAt        time.Time
	AlgorithmVer      string
	Truncated         bool
	Candidates        int
	Total             int64
	TotalIsLowerBound bool
	Path              string
	Slow              bool
}

// countResult — результат фонового count-запроса (см. Search).
type countResult struct {
	total int64
	err   error
}

// MapResult — результат серверной агрегации для карты.
type MapResult struct {
	Resolution   int
	Cells        []domain.MapCell
	Total        int64
	TotalCells   int
	Truncated    bool
	Bounds       *domain.MapBounds
	Limit        int
	SnapshotAt   time.Time
	WatermarkAt  time.Time
	AlgorithmVer string
	Path         string
	Slow         bool
}

var allowedSorts = map[string]struct{}{
	"relevance": {}, "score_desc": {},
	"observed_at_desc": {}, "observed_at_asc": {},
	"price_per_m2_asc": {}, "price_per_m2_desc": {},
	"price_asc": {}, "price_desc": {},
	"area_asc": {}, "area_desc": {},
	"distance_asc": {},
}

// allowedPropertyTypes — allowlist значений (после нормализации).
var allowedPropertyTypes = map[string]struct{}{
	"apartment": {}, "house": {}, "land": {}, "commercial": {}, "garage": {},
	"room": {}, "parking": {}, "other": {}, "unknown": {},
}

// allowedMarketSegments — нормализованные значения market_segment.
var allowedMarketSegments = map[string]struct{}{
	"new": {}, "secondary": {}, "unknown": {}, "not_applicable": {},
}

// Search выполняет поиск.
func (s *Service) Search(ctx context.Context, tenantID uuid.UUID, wantScopes []string, req Request) (Result, error) {
	start := time.Now()
	defer func() { metrics.QueryDuration.WithLabelValues("search").Observe(time.Since(start).Seconds()) }()

	scopeKeys, err := s.resolveScopes(ctx, tenantID, wantScopes, req.Scope)
	if err != nil {
		return Result{}, err
	}
	domainReq, err := s.buildRequest(req, scopeKeys)
	if err != nil {
		return Result{}, err
	}
	subject, err := buildSubject(req)
	if err != nil {
		return Result{}, err
	}

	cursor, err := DecodeCursor(req.Cursor)
	if err != nil {
		return Result{}, err
	}
	filterHash, err := hashFilters(domainReq, subject)
	if err != nil {
		return Result{}, err
	}
	if cursor.FilterHash != "" && cursor.FilterHash != filterHash {
		return Result{}, fmt.Errorf("cursor does not belong to this filter set")
	}
	if cursor.FilterHash != "" {
		// Снимок первой страницы фиксируется: новые импорты не меняют страницы.
		domainReq.SnapshotIngestedAt = time.UnixMilli(cursor.SnapshotMS).UTC()
	}
	if domainReq.SnapshotIngestedAt.IsZero() {
		domainReq.SnapshotIngestedAt = time.Now().UTC()
	}

	// count=true: отдельный count-запрос (uniqExact listing_id) запускаем
	// параллельно с отбором кандидатов. Если ключевой запрос окажется
	// исчерпывающим (cs.KeysExhaustive), total берётся из него, а результат
	// count не используется — на латентность это не влияет.
	var countCh chan countResult
	if req.Count && domainReq.Filters.MinScore == nil {
		countCh = make(chan countResult, 1)
		countReq := domainReq
		go func() {
			n, cerr := s.ch.SearchTotal(ctx, countReq)
			countCh <- countResult{total: n, err: cerr}
		}()
	}
	cs, err := s.ch.SearchCandidates(ctx, domainReq, s.candidateLimit())
	if err != nil {
		return Result{}, err
	}
	candidates := cs.Observations
	truncated := cs.Truncated
	metrics.QueryRowsRead.WithLabelValues("search").Add(float64(len(candidates)))

	hits := Rank(candidates, subject, domainReq.Filters.AsOf, domainReq.SnapshotIngestedAt)
	metrics.QueryRowsRead.WithLabelValues("rank").Add(float64(len(hits)))

	// min_score — пост-фильтр по итоговому score (0..1). Он не является
	// SQL-условием; total в этом случае — число прошедших кандидатов (нижняя
	// граница, если набор кандидатов усечён).
	if domainReq.Filters.MinScore != nil {
		ms := *domainReq.Filters.MinScore
		filtered := make([]domain.SearchHit, 0, len(hits))
		for i := range hits {
			if hits[i].Score >= ms {
				filtered = append(filtered, hits[i])
			}
		}
		hits = filtered
	}
	matched := len(hits)

	sortMode := sortModeOf(domainReq.Sort)
	sortHits(hits, sortMode)

	if cursor.ObsID != "" {
		hits = dropBeforeCursor(hits, sortMode, cursor)
	}
	limit := domainReq.Limit
	if limit <= 0 {
		limit = 50
	}
	next := ""
	if len(hits) > limit {
		hits = hits[:limit]
		last := hits[len(hits)-1]
		next = EncodeCursor(newCursor(filterHash, domainReq.SnapshotIngestedAt, sortMode, last))
	}

	// total:
	//   • min_score — число прошедших кандидатов (нижняя граница при truncated);
	//   • ключевой запрос исчерпывающий — точное число уникальных объявлений
	//     из KeyListings (отдельный count не нужен);
	//   • count=true — точный count по истории (uniqExact listing_id), уже
	//     выполненный параллельно;
	//   • иначе — candidates как нижняя граница.
	var total int64
	lowerBound := false
	switch {
	case domainReq.Filters.MinScore != nil:
		total = int64(matched)
		lowerBound = truncated
	case cs.KeysExhaustive:
		total = cs.KeyListings
		lowerBound = false
	case req.Count:
		cr := <-countCh
		if cr.err != nil {
			return Result{}, cr.err
		}
		total = cr.total
		lowerBound = false
	default:
		total = int64(len(candidates))
		lowerBound = true
	}

	watermark, err := s.pg.MaxWatermark(ctx, scopeKeys)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Items:             hits,
		NextCursor:        next,
		WatermarkAt:       watermark,
		SnapshotAt:        domainReq.SnapshotIngestedAt,
		AlgorithmVer:      AlgorithmVersion,
		Truncated:         truncated,
		Candidates:        len(candidates),
		Total:             total,
		TotalIsLowerBound: lowerBound,
		Path:              "history",
		Slow:              time.Since(start) > 2*time.Second,
	}, nil
}

// Map выполняет серверную агрегацию для карты аналогов по тем же фильтрам,
// что и Search: H3-ячейки (разрешение по zoom), count/медианы, total,
// total_cells, truncated. Требует географический скоуп (region/city/district/
// bbox/lat-lon), чтобы не сканировать всю историю без ограничений.
func (s *Service) Map(ctx context.Context, tenantID uuid.UUID, wantScopes []string, req Request, zoom, limit int) (MapResult, error) {
	start := time.Now()
	scopeKeys, err := s.resolveScopes(ctx, tenantID, wantScopes, req.Scope)
	if err != nil {
		return MapResult{}, err
	}
	mapReq := req
	mapReq.Sort = []string{"observed_at_desc"}
	mapReq.Limit = 1
	mapReq.Cursor = ""
	domainReq, err := s.buildRequest(mapReq, scopeKeys)
	if err != nil {
		return MapResult{}, err
	}
	if !hasGeoScope(domainReq.Filters) {
		return MapResult{}, fmt.Errorf("map is not available without a geographic scope (region_code, city, district, bbox or lat/lon)")
	}
	if limit <= 0 {
		limit = 500
	}
	if limit > MaxMapCells {
		return MapResult{}, fmt.Errorf("limit must be <= %d", MaxMapCells)
	}
	if domainReq.SnapshotIngestedAt.IsZero() {
		domainReq.SnapshotIngestedAt = time.Now().UTC()
	}
	agg, err := s.ch.SearchMap(ctx, domainReq, zoom, limit)
	if err != nil {
		return MapResult{}, err
	}
	watermark, err := s.pg.MaxWatermark(ctx, scopeKeys)
	if err != nil {
		return MapResult{}, err
	}
	return MapResult{
		Resolution:   agg.Resolution,
		Cells:        agg.Cells,
		Total:        agg.Total,
		TotalCells:   agg.TotalCells,
		Truncated:    agg.Truncated,
		Bounds:       agg.Bounds,
		Limit:        limit,
		SnapshotAt:   domainReq.SnapshotIngestedAt,
		WatermarkAt:  watermark,
		AlgorithmVer: AlgorithmVersion,
		Path:         "history",
		Slow:         time.Since(start) > 2*time.Second,
	}, nil
}

func hasGeoScope(f domain.SearchFilter) bool {
	return f.RegionCode != "" || f.City != "" || f.District != "" || (f.Lat != nil && f.Lon != nil) || f.LatMin != nil
}

func (s *Service) candidateLimit() int {
	if s.cfg.SearchCandidates > 0 {
		return s.cfg.SearchCandidates
	}
	return 2000
}

// resolveScopes вычисляет видимые scope из проверенного контекста и явного ACL.
func (s *Service) resolveScopes(ctx context.Context, tenantID uuid.UUID, wantScopes []string, selector string) ([]string, error) {
	grants, err := s.pg.ScopeGrants(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	licensed := make([]uuid.UUID, 0, len(grants))
	for _, key := range grants {
		sc, perr := domain.ParseScopeKey(key)
		if perr != nil {
			continue
		}
		if sc.Kind == domain.ScopeKindLicensed {
			licensed = append(licensed, sc.TenantID)
		}
	}
	all := domain.VisibleScopeKeys(tenantID, licensed)
	switch selector {
	case "system":
		return []string{domain.ScopeKindSystem}, nil
	case "tenant":
		tenantKey := domain.TenantScope(tenantID).Key
		for _, k := range all {
			if k == tenantKey {
				return []string{k}, nil
			}
		}
		return nil, fmt.Errorf("tenant scope is not available")
	case "", "all":
		// Если вызывающий сервис передал явный список scope (например, из
		// лицензии), он должен быть подмножеством вычисленного множества.
		if len(wantScopes) > 0 {
			allowed := make(map[string]struct{}, len(all))
			for _, k := range all {
				allowed[k] = struct{}{}
			}
			out := make([]string, 0, len(wantScopes))
			for _, k := range wantScopes {
				if _, ok := allowed[k]; !ok {
					return nil, fmt.Errorf("scope %q is not permitted for this tenant", k)
				}
				out = append(out, k)
			}
			if len(out) > 0 {
				return out, nil
			}
		}
		return all, nil
	default:
		return nil, fmt.Errorf("unsupported scope selector %q", selector)
	}
}

// strPtr возвращает указатель на непустую строку или nil.
func trimmed(s string) string { return strings.TrimSpace(s) }

func betweenInt(name string, v *int, lo, hi int) error {
	if v == nil {
		return nil
	}
	if *v < lo || *v > hi {
		return fmt.Errorf("%s must be between %d and %d", name, lo, hi)
	}
	return nil
}

func betweenDec(name string, v *decimal.Decimal, loInclusive bool) error {
	if v == nil {
		return nil
	}
	if v.IsNegative() || (!loInclusive && v.IsZero()) {
		if loInclusive {
			return fmt.Errorf("%s must be >= 0", name)
		}
		return fmt.Errorf("%s must be positive", name)
	}
	return nil
}

func decRange(nameMin, nameMax string, lo, hi *decimal.Decimal) error {
	if lo != nil && hi != nil && lo.GreaterThan(*hi) {
		return fmt.Errorf("%s must be <= %s", nameMin, nameMax)
	}
	return nil
}

func timeRange(nameFrom, nameTo string, from, to *time.Time) error {
	if from != nil && to != nil && from.After(*to) {
		return fmt.Errorf("%s must be <= %s", nameFrom, nameTo)
	}
	return nil
}

// buildRequest нормализует и валидирует фильтры.
func (s *Service) buildRequest(req Request, scopeKeys []string) (domain.SearchRequest, error) {
	if req.Domain == "" {
		return domain.SearchRequest{}, fmt.Errorf("domain is required")
	}
	switch req.Domain {
	case domain.DomainRealEstate, domain.DomainVehicle, domain.DomainEquipment, domain.DomainMachinery:
	default:
		return domain.SearchRequest{}, fmt.Errorf("unsupported domain %q", req.Domain)
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		return domain.SearchRequest{}, fmt.Errorf("limit must be <= 200")
	}
	for _, srt := range req.Sort {
		if _, ok := allowedSorts[srt]; !ok {
			return domain.SearchRequest{}, fmt.Errorf("unsupported sort %q", srt)
		}
	}
	sortList := append([]string{}, req.Sort...)
	if len(sortList) == 0 {
		sortList = []string{"relevance"}
	}
	mode := sortModeOf(sortList)
	if mode == "distance_asc" {
		hasCoords := (req.Subject != nil && req.Subject.Lat != nil && req.Subject.Lon != nil) ||
			(req.Filters.Lat != nil && req.Filters.Lon != nil)
		if !hasCoords {
			return domain.SearchRequest{}, fmt.Errorf("sort distance_asc is not available without subject coordinates (subject.lat/lon or filters.lat/lon)")
		}
	}
	// Веса: allowlist критериев, 0..100; после нормализации сумма > 0.
	if len(req.Weights) > 0 {
		for k, v := range req.Weights {
			if _, ok := weightProfiles["apartment"][k]; !ok {
				return domain.SearchRequest{}, fmt.Errorf("unsupported weight %q", k)
			}
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
				return domain.SearchRequest{}, fmt.Errorf("weight %q must be between 0 and 100", k)
			}
		}
		pt := ""
		if req.Subject != nil && req.Subject.PropertyType != nil {
			pt = normalize.NormalizePropertyType(*req.Subject.PropertyType)
		} else if req.Filters.PropertyType != nil {
			pt = normalize.NormalizePropertyType(*req.Filters.PropertyType)
		}
		_, base := profileFor(pt)
		if sumEffective(base, req.Weights) <= 0 {
			return domain.SearchRequest{}, fmt.Errorf("weights must have a positive sum")
		}
	}

	f := domain.SearchFilter{
		ObservedFrom: req.Filters.ObservedFrom,
		ObservedTo:   req.Filters.ObservedTo,
		AsOf:         req.Filters.AsOf,
		PriceMin:     req.Filters.PriceMin,
		PriceMax:     req.Filters.PriceMax,
		AreaMin:      req.Filters.AreaMin,
		AreaMax:      req.Filters.AreaMax,
		OnlyActive:   req.Filters.OnlyActive,
	}
	// --- строковые поля ---
	cleanStr := func(v *string, maxLen int, name string) (string, error) {
		if v == nil {
			return "", nil
		}
		s := strings.TrimSpace(*v)
		if len([]rune(s)) > maxLen {
			return "", fmt.Errorf("%s must be at most %d characters", name, maxLen)
		}
		return s, nil
	}
	var err error
	if f.PropertyType, err = cleanStr(req.Filters.PropertyType, 64, "property_type"); err != nil {
		return domain.SearchRequest{}, err
	}
	if f.PropertyType != "" {
		pt := normalize.NormalizePropertyType(f.PropertyType)
		if _, ok := allowedPropertyTypes[pt]; !ok {
			return domain.SearchRequest{}, fmt.Errorf("unsupported property_type %q", f.PropertyType)
		}
		// «other» допустим только как явное значение: неизвестный тип не должен
		// молча превращаться в фильтр «прочее».
		if pt == "other" {
			key := normalize.NameKey(f.PropertyType)
			if key != "other" && key != "другое" && key != "иное" {
				return domain.SearchRequest{}, fmt.Errorf("unsupported property_type %q", f.PropertyType)
			}
		}
		f.PropertyType = pt
	}
	if req.Filters.DealType != nil {
		raw := strings.ToLower(strings.TrimSpace(*req.Filters.DealType))
		switch raw {
		case "offer", "transaction":
			// Совместимость с контрактом core: deal_type там означает вид цены.
			f.PriceKind = normalize.NormalizePriceKind(raw)
		case "sale", "rent", "unknown":
			f.DealType = raw
		default:
			dt := normalize.NormalizeDealType(raw)
			if dt == "unknown" {
				return domain.SearchRequest{}, fmt.Errorf("unsupported deal_type %q", *req.Filters.DealType)
			}
			f.DealType = dt
		}
	}
	if f.RegionCode, err = cleanStr(req.Filters.RegionCode, 200, "region_code"); err != nil {
		return domain.SearchRequest{}, err
	}
	f.RegionCode = strings.ToUpper(f.RegionCode)
	if f.City, err = cleanStr(req.Filters.City, 200, "city"); err != nil {
		return domain.SearchRequest{}, err
	}
	if req.Filters.City != nil && f.City == "" {
		return domain.SearchRequest{}, fmt.Errorf("city must not be empty")
	}
	if f.District, err = cleanStr(req.Filters.District, 200, "district"); err != nil {
		return domain.SearchRequest{}, err
	}
	if f.Address, err = cleanStr(req.Filters.Address, 300, "address"); err != nil {
		return domain.SearchRequest{}, err
	}
	street, err := cleanStr(req.Filters.Street, 300, "street")
	if err != nil {
		return domain.SearchRequest{}, err
	}
	if street != "" {
		if f.Address != "" && !strings.EqualFold(f.Address, street) {
			return domain.SearchRequest{}, fmt.Errorf("street and address must be the same filter (street is an alias of address)")
		}
		f.Address = street
	}
	if f.Metro, err = cleanStr(req.Filters.Metro, 200, "metro"); err != nil {
		return domain.SearchRequest{}, err
	}
	if f.SourceCode, err = cleanStr(req.Filters.SourceCode, 200, "source_code"); err != nil {
		return domain.SearchRequest{}, err
	}
	if req.Filters.Currency != nil {
		cur, cerr := normalize.NormalizeCurrency(*req.Filters.Currency)
		if cerr != nil || cur == "" {
			return domain.SearchRequest{}, fmt.Errorf("unsupported currency %q", *req.Filters.Currency)
		}
		f.Currency = cur
	}
	// --- характеристики ---
	wall, err := cleanStr(req.Filters.WallMaterial, 200, "wall_material")
	if err != nil {
		return domain.SearchRequest{}, err
	}
	houseType, err := cleanStr(req.Filters.HouseType, 200, "house_type")
	if err != nil {
		return domain.SearchRequest{}, err
	}
	if houseType != "" {
		if wall != "" && !strings.EqualFold(wall, houseType) {
			return domain.SearchRequest{}, fmt.Errorf("wall_material and house_type must match (house_type is an alias of wall_material in the data)")
		}
		wall = houseType
	}
	f.WallMaterial = wall
	if req.Filters.MarketSegment != nil && strings.TrimSpace(*req.Filters.MarketSegment) != "" {
		raw := strings.ToLower(strings.TrimSpace(*req.Filters.MarketSegment))
		switch raw {
		case "new", "новостройка", "новостройки":
			f.MarketSegment = "new"
		case "secondary", "вторичка", "вторичное жилье":
			f.MarketSegment = "secondary"
		case "unknown", "неизвестно":
			f.MarketSegment = "unknown"
		case "not_applicable", "not-applicable", "н/д":
			f.MarketSegment = "not_applicable"
		default:
			return domain.SearchRequest{}, fmt.Errorf("unsupported market_segment %q", *req.Filters.MarketSegment)
		}
	}
	// --- время ---
	if err := timeRange("observed_from", "observed_to", f.ObservedFrom, f.ObservedTo); err != nil {
		return domain.SearchRequest{}, err
	}
	if err := timeRange("published_from", "published_to", req.Filters.PublishedFrom, req.Filters.PublishedTo); err != nil {
		return domain.SearchRequest{}, err
	}
	if err := timeRange("first_observed_from", "first_observed_to", req.Filters.FirstObservedFrom, req.Filters.FirstObservedTo); err != nil {
		return domain.SearchRequest{}, err
	}
	if err := timeRange("last_observed_from", "last_observed_to", req.Filters.LastObservedFrom, req.Filters.LastObservedTo); err != nil {
		return domain.SearchRequest{}, err
	}
	f.PublishedFrom, f.PublishedTo = req.Filters.PublishedFrom, req.Filters.PublishedTo
	f.FirstObservedFrom, f.FirstObservedTo = req.Filters.FirstObservedFrom, req.Filters.FirstObservedTo
	f.LastObservedFrom, f.LastObservedTo = req.Filters.LastObservedFrom, req.Filters.LastObservedTo

	// --- цена / площадь ---
	f.PricePerM2Min, f.PricePerM2Max = req.Filters.PricePerM2Min, req.Filters.PricePerM2Max
	if err := betweenDec("price_min", f.PriceMin, true); err != nil {
		return domain.SearchRequest{}, err
	}
	if err := betweenDec("price_max", f.PriceMax, true); err != nil {
		return domain.SearchRequest{}, err
	}
	if err := betweenDec("price_per_m2_min", f.PricePerM2Min, true); err != nil {
		return domain.SearchRequest{}, err
	}
	if err := betweenDec("price_per_m2_max", f.PricePerM2Max, true); err != nil {
		return domain.SearchRequest{}, err
	}
	if err := decRange("price_min", "price_max", f.PriceMin, f.PriceMax); err != nil {
		return domain.SearchRequest{}, err
	}
	if err := decRange("price_per_m2_min", "price_per_m2_max", f.PricePerM2Min, f.PricePerM2Max); err != nil {
		return domain.SearchRequest{}, err
	}
	// price_deviation_pct: ±% от опорной цены. Опорная цена — subject.price,
	// иначе середина price_min/price_max. Результат пересекается с явными
	// price_min/price_max и подставляется в них (в SQL идёт только диапазон).
	if req.Filters.PriceDeviationPct != nil {
		p := *req.Filters.PriceDeviationPct
		if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 100 {
			return domain.SearchRequest{}, fmt.Errorf("price_deviation_pct must be between 0 and 100")
		}
		var ref decimal.Decimal
		switch {
		case req.Subject != nil && req.Subject.Price != nil && req.Subject.Price.IsPositive():
			ref = *req.Subject.Price
		case f.PriceMin != nil && f.PriceMax != nil:
			ref = f.PriceMin.Add(*f.PriceMax).Div(decimal.NewFromInt(2))
		default:
			return domain.SearchRequest{}, fmt.Errorf("price_deviation_pct: subject.price or both price_min and price_max are required as the reference price")
		}
		pct := decimal.NewFromFloat(p).Div(decimal.NewFromInt(100))
		lower := ref.Mul(decimal.NewFromInt(1).Sub(pct))
		upper := ref.Mul(decimal.NewFromInt(1).Add(pct))
		if lower.IsNegative() {
			lower = decimal.Zero
		}
		if f.PriceMin == nil || lower.GreaterThan(*f.PriceMin) {
			v := lower.Round(2)
			f.PriceMin = &v
		}
		if f.PriceMax == nil || upper.LessThan(*f.PriceMax) {
			v := upper.Round(2)
			f.PriceMax = &v
		}
		if f.PriceMin.GreaterThan(*f.PriceMax) {
			return domain.SearchRequest{}, fmt.Errorf("invalid price_deviation_pct: resulting price range is empty")
		}
		f.PriceDeviationPct = &p
	}
	f.AreaLivingMin, f.AreaLivingMax = req.Filters.AreaLivingMin, req.Filters.AreaLivingMax
	f.AreaKitchenMin, f.AreaKitchenMax = req.Filters.AreaKitchenMin, req.Filters.AreaKitchenMax
	for _, c := range []struct {
		name string
		v    *decimal.Decimal
	}{
		{"area_min", f.AreaMin}, {"area_max", f.AreaMax},
		{"area_living_min", f.AreaLivingMin}, {"area_living_max", f.AreaLivingMax},
		{"area_kitchen_min", f.AreaKitchenMin}, {"area_kitchen_max", f.AreaKitchenMax},
	} {
		if err := betweenDec(c.name, c.v, true); err != nil {
			return domain.SearchRequest{}, err
		}
	}
	if err := decRange("area_min", "area_max", f.AreaMin, f.AreaMax); err != nil {
		return domain.SearchRequest{}, err
	}
	if err := decRange("area_living_min", "area_living_max", f.AreaLivingMin, f.AreaLivingMax); err != nil {
		return domain.SearchRequest{}, err
	}
	if err := decRange("area_kitchen_min", "area_kitchen_max", f.AreaKitchenMin, f.AreaKitchenMax); err != nil {
		return domain.SearchRequest{}, err
	}

	// --- комнаты / этаж / этажность ---
	f.RoomsMin, f.RoomsMax = req.Filters.RoomsMin, req.Filters.RoomsMax
	f.FloorMin, f.FloorMax = req.Filters.FloorMin, req.Filters.FloorMax
	f.FloorsTotalMin, f.FloorsTotalMax = req.Filters.FloorsTotalMin, req.Filters.FloorsTotalMax
	for _, c := range []struct {
		name   string
		v      *int
		lo, hi int
	}{
		{"rooms_min", f.RoomsMin, 0, 100}, {"rooms_max", f.RoomsMax, 0, 100},
		{"floor_min", f.FloorMin, 0, 500}, {"floor_max", f.FloorMax, 0, 500},
		{"floors_total_min", f.FloorsTotalMin, 0, 500}, {"floors_total_max", f.FloorsTotalMax, 0, 500},
	} {
		if err := betweenInt(c.name, c.v, c.lo, c.hi); err != nil {
			return domain.SearchRequest{}, err
		}
	}
	if f.RoomsMin != nil && f.RoomsMax != nil && *f.RoomsMin > *f.RoomsMax {
		return domain.SearchRequest{}, fmt.Errorf("rooms_min must be <= rooms_max")
	}
	if f.FloorMin != nil && f.FloorMax != nil && *f.FloorMin > *f.FloorMax {
		return domain.SearchRequest{}, fmt.Errorf("floor_min must be <= floor_max")
	}
	if f.FloorsTotalMin != nil && f.FloorsTotalMax != nil && *f.FloorsTotalMin > *f.FloorsTotalMax {
		return domain.SearchRequest{}, fmt.Errorf("floors_total_min must be <= floors_total_max")
	}
	f.HasPriceChange, f.HasPriceCut = req.Filters.HasPriceChange, req.Filters.HasPriceCut

	// --- география ---
	if req.Filters.Lat != nil || req.Filters.Lon != nil {
		if req.Filters.Lat == nil || req.Filters.Lon == nil {
			return domain.SearchRequest{}, fmt.Errorf("lat and lon must be provided together")
		}
		if err := geo.Validate(*req.Filters.Lat, *req.Filters.Lon); err != nil {
			return domain.SearchRequest{}, err
		}
		f.Lat, f.Lon = req.Filters.Lat, req.Filters.Lon
		radius := 0
		if req.Filters.RadiusM != nil {
			radius = *req.Filters.RadiusM
		}
		if radius < 0 || radius > geo.MaxRadiusM {
			return domain.SearchRequest{}, fmt.Errorf("radius_m must be between 0 and %d", geo.MaxRadiusM)
		}
		f.RadiusM = radius
	} else if req.Filters.RadiusM != nil {
		return domain.SearchRequest{}, fmt.Errorf("radius_m requires lat and lon")
	}
	// bbox: все четыре границы вместе; lat_min<=lat_max, lon_min<=lon_max.
	bboxCount := 0
	for _, p := range []*float64{req.Filters.LatMin, req.Filters.LatMax, req.Filters.LonMin, req.Filters.LonMax} {
		if p != nil {
			bboxCount++
		}
	}
	if bboxCount > 0 && bboxCount < 4 {
		return domain.SearchRequest{}, fmt.Errorf("bbox: lat_min, lat_max, lon_min and lon_max are required together")
	}
	if bboxCount == 4 {
		if err := geo.Validate(*req.Filters.LatMin, *req.Filters.LonMin); err != nil {
			return domain.SearchRequest{}, err
		}
		if err := geo.Validate(*req.Filters.LatMax, *req.Filters.LonMax); err != nil {
			return domain.SearchRequest{}, err
		}
		if *req.Filters.LatMin > *req.Filters.LatMax {
			return domain.SearchRequest{}, fmt.Errorf("lat_min must be <= lat_max")
		}
		if *req.Filters.LonMin > *req.Filters.LonMax {
			return domain.SearchRequest{}, fmt.Errorf("lon_min must be <= lon_max")
		}
		f.LatMin, f.LatMax, f.LonMin, f.LonMax = req.Filters.LatMin, req.Filters.LatMax, req.Filters.LonMin, req.Filters.LonMax
	}

	// --- прочее ---
	f.HasCoords, f.AreaValid, f.HasAnomalies = req.Filters.HasCoords, req.Filters.AreaValid, req.Filters.HasAnomalies
	if err := betweenInt("quality_min", req.Filters.QualityMin, 0, 100); err != nil {
		return domain.SearchRequest{}, err
	}
	f.QualityMin = req.Filters.QualityMin
	if req.Filters.MinScore != nil {
		ms := *req.Filters.MinScore
		if math.IsNaN(ms) || math.IsInf(ms, 0) || ms < 0 || ms > 1 {
			return domain.SearchRequest{}, fmt.Errorf("min_score must be between 0 and 1")
		}
		f.MinScore = &ms
	}

	return domain.SearchRequest{
		Domain:         req.Domain,
		ScopeKeys:      scopeKeys,
		Filters:        f,
		Sort:           sortList,
		Limit:          limit,
		CandidateLimit: s.candidateLimit(),
		AllowFuture:    req.AllowFuture,
	}, nil
}

// Subject — параметры объекта оценки для score.
type Subject struct {
	Lat, Lon     *float64
	AreaM2       *decimal.Decimal
	PropertyType string
	RadiusM      int
	// Rooms — комнатность объекта оценки (0 = студия); участвует в ранжировании,
	// если известно и у кандидата.
	Rooms *int
	// Дополнительные характеристики для критериев floor/year/building/condition.
	Price        *decimal.Decimal
	Floor        *int
	FloorsTotal  *int
	YearBuilt    *int
	WallMaterial string
	Condition    string
	// Weights — переопределения весов критериев (до нормализации).
	Weights map[string]float64
}

// buildSubject валидирует параметры объекта оценки. Если отдельный subject не
// передан, в качестве него используются геофильтры (типичный случай: поиск
// «вокруг точки» без известной площади) и property_type фильтра.
func buildSubject(req Request) (Subject, error) {
	var subj Subject
	if req.Subject != nil {
		if (req.Subject.Lat == nil) != (req.Subject.Lon == nil) {
			return Subject{}, fmt.Errorf("subject.lat and subject.lon must be provided together")
		}
		if req.Subject.Lat != nil {
			if err := geo.Validate(*req.Subject.Lat, *req.Subject.Lon); err != nil {
				return Subject{}, err
			}
			subj.Lat, subj.Lon = req.Subject.Lat, req.Subject.Lon
		}
		if req.Subject.AreaM2 != nil {
			if !req.Subject.AreaM2.IsPositive() {
				return Subject{}, fmt.Errorf("subject.area_m2 must be positive")
			}
			subj.AreaM2 = req.Subject.AreaM2
		}
		if req.Subject.Price != nil {
			if !req.Subject.Price.IsPositive() {
				return Subject{}, fmt.Errorf("subject.price must be positive")
			}
			subj.Price = req.Subject.Price
		}
		if req.Subject.PropertyType != nil && strings.TrimSpace(*req.Subject.PropertyType) != "" {
			pt := normalize.NormalizePropertyType(*req.Subject.PropertyType)
			if _, ok := allowedPropertyTypes[pt]; !ok {
				return Subject{}, fmt.Errorf("unsupported subject.property_type %q", *req.Subject.PropertyType)
			}
			if pt == "other" {
				key := normalize.NameKey(*req.Subject.PropertyType)
				if key != "other" && key != "другое" && key != "иное" {
					return Subject{}, fmt.Errorf("unsupported subject.property_type %q", *req.Subject.PropertyType)
				}
			}
			subj.PropertyType = pt
		}
		if req.Subject.Rooms != nil {
			if *req.Subject.Rooms < 0 || *req.Subject.Rooms > 100 {
				return Subject{}, fmt.Errorf("subject.rooms must be between 0 and 100")
			}
			subj.Rooms = req.Subject.Rooms
		}
		if req.Subject.RadiusM != nil {
			if *req.Subject.RadiusM < 0 || *req.Subject.RadiusM > geo.MaxRadiusM {
				return Subject{}, fmt.Errorf("subject.radius_m must be between 0 and %d", geo.MaxRadiusM)
			}
			subj.RadiusM = *req.Subject.RadiusM
		}
		if err := betweenInt("subject.floor", req.Subject.Floor, 0, 500); err != nil {
			return Subject{}, err
		}
		if err := betweenInt("subject.floors_total", req.Subject.FloorsTotal, 0, 500); err != nil {
			return Subject{}, err
		}
		if err := betweenInt("subject.year_built", req.Subject.YearBuilt, 1500, 2200); err != nil {
			return Subject{}, err
		}
		subj.Floor, subj.FloorsTotal, subj.YearBuilt = req.Subject.Floor, req.Subject.FloorsTotal, req.Subject.YearBuilt
		if req.Subject.WallMaterial != nil {
			w := strings.TrimSpace(*req.Subject.WallMaterial)
			if len([]rune(w)) > 200 {
				return Subject{}, fmt.Errorf("subject.wall_material must be at most 200 characters")
			}
			subj.WallMaterial = w
		}
		if req.Subject.Condition != nil {
			c := strings.TrimSpace(*req.Subject.Condition)
			if len([]rune(c)) > 200 {
				return Subject{}, fmt.Errorf("subject.condition must be at most 200 characters")
			}
			subj.Condition = c
		}
	}
	if subj.Lat == nil && req.Filters.Lat != nil && req.Filters.Lon != nil {
		subj.Lat, subj.Lon = req.Filters.Lat, req.Filters.Lon
		if req.Filters.RadiusM != nil {
			subj.RadiusM = *req.Filters.RadiusM
		}
	}
	if subj.PropertyType == "" && req.Filters.PropertyType != nil {
		subj.PropertyType = normalize.NormalizePropertyType(*req.Filters.PropertyType)
	}
	if subj.RadiusM <= 0 {
		subj.RadiusM = 1000
	}
	// Веса: allowlist критериев, 0..100; после нормализации в профиле сумма
	// должна быть положительной. Сами переопределения не нормализуются здесь —
	// это делает effectiveWeights в ScoreObservation.
	if len(req.Weights) > 0 {
		for k, v := range req.Weights {
			if _, ok := weightProfiles["apartment"][k]; !ok {
				return Subject{}, fmt.Errorf("unsupported weight %q", k)
			}
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
				return Subject{}, fmt.Errorf("weight %q must be between 0 and 100", k)
			}
		}
		profile, base := profileFor(subj.PropertyType)
		_ = profile
		if sumEffective(base, req.Weights) <= 0 {
			return Subject{}, fmt.Errorf("weights must have a positive sum")
		}
		subj.Weights = req.Weights
	}
	return subj, nil
}

// profileFor возвращает имя профиля весов и базовую таблицу весов для типа
// объекта. garage/parking → "garage"; пустой/неизвестный тип → "other".
func profileFor(propertyType string) (string, map[string]float64) {
	switch propertyType {
	case "apartment", "house", "land", "commercial", "room":
		return propertyType, weightProfiles[propertyType]
	case "garage", "parking":
		return "garage", weightProfiles["garage"]
	default:
		return "other", weightProfiles["other"]
	}
}

// sumEffective — сумма весов профиля с учётом переопределений (без
// нормализации) — используется для валидации «не все веса нулевые».
func sumEffective(base map[string]float64, overrides map[string]float64) float64 {
	sum := 0.0
	for _, name := range componentOrder {
		v := base[name]
		if ov, ok := overrides[name]; ok {
			v = ov
		}
		sum += v
	}
	return sum
}

// effectiveWeights применяет переопределения и нормализует сумму к 1.
func effectiveWeights(base map[string]float64, overrides map[string]float64) map[string]float64 {
	w := make(map[string]float64, len(componentOrder))
	sum := 0.0
	for _, name := range componentOrder {
		v := base[name]
		if ov, ok := overrides[name]; ok {
			v = ov
		}
		w[name] = v
		sum += v
	}
	if sum > 0 {
		for _, name := range componentOrder {
			w[name] /= sum
		}
	}
	return w
}

// Rank считает score и сортирует по убыванию score. Функция детерминирована:
// одинаковые входы и версия алгоритма дают одинаковый результат.
func Rank(candidates []domain.Observation, subject Subject, asOf *time.Time, snapshot time.Time) []domain.SearchHit {
	ref := snapshot
	if asOf != nil {
		ref = asOf.UTC()
	}
	hits := make([]domain.SearchHit, 0, len(candidates))
	for i := range candidates {
		hits = append(hits, ScoreObservation(&candidates[i], subject, ref))
	}
	return hits
}

// scorePart — значение одного критерия до упаковки в Explanation.
type scorePart struct {
	value     float64
	available bool
	detail    string
	distance  *float64
}

func unavailable(detail string) scorePart { return scorePart{detail: "нет данных: " + detail} }

// completenessFields — перечень характеристик, по которым считается полнота
// (доля заполненных). Набор зависит от категории: для земли не считаются
// комнаты/этаж/стены/состояние; для коммерции — комнаты.
func completenessFields(profile string) []string {
	switch profile {
	case "land":
		return []string{"price", "area", "coords", "published_at"}
	case "garage":
		return []string{"price", "area", "coords", "floor", "year_built", "wall_material", "condition", "published_at"}
	case "commercial":
		return []string{"price", "area", "coords", "floor", "floors_total", "year_built", "wall_material", "condition", "published_at"}
	default: // apartment, house, room, other
		return []string{"price", "area", "coords", "rooms", "floor", "floors_total", "year_built", "wall_material", "condition", "published_at"}
	}
}

func completenessKnown(name string, o *domain.Observation) bool {
	switch name {
	case "price":
		return o.Price != nil
	case "area":
		return o.AreaM2 != nil && o.AreaM2.IsPositive()
	case "coords":
		return o.Lat != nil && o.Lon != nil
	case "rooms":
		return o.Rooms != nil
	case "floor":
		return o.Floor != nil
	case "floors_total":
		return o.FloorsTotal != nil
	case "year_built":
		return o.YearBuilt != nil
	case "wall_material":
		return strings.TrimSpace(o.WallMaterial) != ""
	case "condition":
		return strings.TrimSpace(o.Condition) != ""
	case "published_at":
		return o.PublishedAt != nil && !o.PublishedAt.IsZero()
	}
	return false
}

func completenessName(name string) string {
	switch name {
	case "price":
		return "цена"
	case "area":
		return "площадь"
	case "coords":
		return "координаты"
	case "rooms":
		return "комнаты"
	case "floor":
		return "этаж"
	case "floors_total":
		return "этажность"
	case "year_built":
		return "год постройки"
	case "wall_material":
		return "материал стен"
	case "condition":
		return "состояние"
	case "published_at":
		return "дата публикации"
	}
	return name
}

// canonicalWall — канонизация названий материала стен для сравнения в score
// (фильтр wall_material при этом сравнивает точное значение без учёта
// регистра). В данных «Кирпич» и «Кирпичный», «Ж/б панели» и «Панельный» —
// один и тот же материал.
func canonicalWall(s string) string {
	k := strings.ToLower(strings.TrimSpace(s))
	k = strings.ReplaceAll(k, "ё", "е")
	k = strings.Join(strings.Fields(k), " ")
	switch k {
	case "кирпич":
		return "кирпичный"
	case "ж/б панели", "жб панели", "ж/б панель", "жб панель":
		return "панельный"
	}
	return k
}

// ScoreObservation вычисляет score и объяснение для одного наблюдения по
// модели workflow-v1.
//
// score = Σ weight_i × value_i (веса профиля категории, сумма = 1, после
// переопределений нормализуются). Критерий, неприменимый к категории
// (weight=0), возвращается в components с weight=0, available=false,
// detail «не применяется…». Критерий с weight>0, но без данных, получает
// value=0, available=false, detail «нет данных: …»; его вес НЕ
// перераспределяется на другие критерии — иначе аналог без данных получал бы
// преимущество перед аналогом с известным несовпадением. Coverage — сумма
// весов критериев с данными. Все входы детерминированы.
func ScoreObservation(o *domain.Observation, subject Subject, ref time.Time) domain.SearchHit {
	profile, baseWeights := profileFor(subject.PropertyType)
	weights := effectiveWeights(baseWeights, subject.Weights)

	parts := make(map[string]scorePart, len(componentOrder))
	// geo
	if subject.Lat != nil && subject.Lon != nil && o.Lat != nil && o.Lon != nil {
		d := geo.DistanceM(*subject.Lat, *subject.Lon, *o.Lat, *o.Lon)
		radius := float64(subject.RadiusM)
		if radius < minRadiusM {
			radius = minRadiusM
		}
		ratio := d / radius
		parts["geo"] = scorePart{
			value: 1.0 / (1.0 + ratio*ratio), available: true, distance: &d,
			detail: fmt.Sprintf("расстояние %.0f м (радиус %.0f м)", d, radius),
		}
	} else if subject.Lat == nil || subject.Lon == nil {
		parts["geo"] = unavailable("не заданы координаты объекта оценки")
	} else {
		parts["geo"] = unavailable("у аналога нет координат")
	}
	// area
	if subject.AreaM2 != nil && o.AreaM2 != nil && subject.AreaM2.IsPositive() && o.AreaM2.IsPositive() {
		delta := o.AreaM2.Sub(*subject.AreaM2).Abs()
		rel := delta.Div(*subject.AreaM2)
		parts["area"] = scorePart{
			value: 1.0 / (1.0 + rel.InexactFloat64()), available: true,
			detail: fmt.Sprintf("площадь %.2f м²; объект %.2f м²; |Δ|=%.2f м² (%.1f%%)",
				o.AreaM2.InexactFloat64(), subject.AreaM2.InexactFloat64(), delta.InexactFloat64(), rel.InexactFloat64()*100),
		}
	} else if subject.AreaM2 == nil {
		parts["area"] = unavailable("не задана площадь объекта оценки")
	} else {
		parts["area"] = unavailable("у аналога не указана площадь")
	}
	// rooms
	if subject.Rooms != nil && o.Rooms != nil {
		diff := *subject.Rooms - *o.Rooms
		if diff < 0 {
			diff = -diff
		}
		parts["rooms"] = scorePart{
			value: 1.0 / (1.0 + float64(diff)), available: true,
			detail: fmt.Sprintf("комнат: %d (объект %d, |Δ|=%d)", *o.Rooms, *subject.Rooms, diff),
		}
	} else if subject.Rooms == nil {
		parts["rooms"] = unavailable("не задано число комнат объекта оценки")
	} else {
		parts["rooms"] = unavailable("у аналога не указано число комнат")
	}
	// type
	if subject.PropertyType != "" && subject.PropertyType != "unknown" && o.PropertyType != "" {
		value := 0.0
		detail := "тип объекта отличается: " + o.PropertyType + " ≠ " + subject.PropertyType
		if o.PropertyType == subject.PropertyType {
			value = 1.0
			detail = "тип объекта совпадает: " + subject.PropertyType
		} else if sameGroup(o.PropertyType, subject.PropertyType) {
			value = 0.6
			detail = "та же группа объектов: " + o.PropertyType + " ~ " + subject.PropertyType
		}
		parts["type"] = scorePart{value: value, available: true, detail: detail}
	} else if subject.PropertyType == "" || subject.PropertyType == "unknown" {
		parts["type"] = unavailable("не задан тип объекта оценки")
	} else {
		parts["type"] = unavailable("у аналога не указан тип объекта")
	}
	// floor (этаж + этажность)
	{
		floorVals := make([]float64, 0, 2)
		details := make([]string, 0, 2)
		if subject.Floor != nil && o.Floor != nil {
			diff := *subject.Floor - *o.Floor
			if diff < 0 {
				diff = -diff
			}
			floorVals = append(floorVals, math.Exp(-float64(diff)/3.0))
			details = append(details, fmt.Sprintf("этаж %d (объект %d, |Δ|=%d)", *o.Floor, *subject.Floor, diff))
		}
		if subject.FloorsTotal != nil && o.FloorsTotal != nil {
			diff := *subject.FloorsTotal - *o.FloorsTotal
			if diff < 0 {
				diff = -diff
			}
			floorVals = append(floorVals, math.Exp(-float64(diff)/5.0))
			details = append(details, fmt.Sprintf("этажность %d (объект %d, |Δ|=%d)", *o.FloorsTotal, *subject.FloorsTotal, diff))
		}
		switch {
		case len(floorVals) > 0:
			sum := 0.0
			for _, v := range floorVals {
				sum += v
			}
			parts["floor"] = scorePart{value: sum / float64(len(floorVals)), available: true, detail: strings.Join(details, "; ")}
		case subject.Floor == nil && subject.FloorsTotal == nil:
			parts["floor"] = unavailable("не заданы этаж/этажность объекта оценки")
		default:
			parts["floor"] = unavailable("у аналога не указаны этаж/этажность")
		}
	}
	// year
	if subject.YearBuilt != nil && o.YearBuilt != nil {
		diff := *subject.YearBuilt - *o.YearBuilt
		if diff < 0 {
			diff = -diff
		}
		parts["year"] = scorePart{
			value: math.Exp(-math.Ln2 * float64(diff) / yearHalfLife), available: true,
			detail: fmt.Sprintf("год постройки %d (объект %d, |Δ|=%d лет; полупериод %.0f лет)", *o.YearBuilt, *subject.YearBuilt, diff, yearHalfLife),
		}
	} else if subject.YearBuilt == nil {
		parts["year"] = unavailable("не задан год постройки объекта оценки")
	} else {
		parts["year"] = unavailable("у аналога не указан год постройки")
	}
	// building (материал стен / тип дома)
	if subject.WallMaterial != "" && strings.TrimSpace(o.WallMaterial) != "" {
		same := canonicalWall(subject.WallMaterial) == canonicalWall(o.WallMaterial)
		value := 0.0
		detail := fmt.Sprintf("материал стен отличается: %s ≠ %s", o.WallMaterial, subject.WallMaterial)
		if same {
			value = 1.0
			detail = "материал стен совпадает: " + o.WallMaterial
		}
		parts["building"] = scorePart{value: value, available: true, detail: detail}
	} else if subject.WallMaterial == "" {
		parts["building"] = unavailable("не задан материал стен объекта оценки")
	} else {
		parts["building"] = unavailable("у аналога не указан материал стен")
	}
	// condition (состояние/ремонт)
	if subject.Condition != "" && strings.TrimSpace(o.Condition) != "" {
		same := strings.EqualFold(strings.TrimSpace(subject.Condition), strings.TrimSpace(o.Condition))
		value := 0.0
		detail := fmt.Sprintf("состояние отличается: %s ≠ %s", o.Condition, subject.Condition)
		if same {
			value = 1.0
			detail = "состояние совпадает: " + o.Condition
		}
		parts["condition"] = scorePart{value: value, available: true, detail: detail}
	} else if subject.Condition == "" {
		parts["condition"] = unavailable("не задано состояние объекта оценки")
	} else {
		parts["condition"] = unavailable("у аналога не указано состояние")
	}
	// recency: дата публикации, иначе дата наблюдения
	{
		basis := o.ObservedAt
		label := "наблюдение"
		if o.PublishedAt != nil && !o.PublishedAt.IsZero() {
			basis = *o.PublishedAt
			label = "публикация"
		}
		if !basis.IsZero() {
			ageDays := ref.Sub(basis).Hours() / 24
			if ageDays < 0 {
				ageDays = 0
			}
			parts["recency"] = scorePart{
				value: math.Exp(-math.Ln2 * ageDays / recencyHalfLife), available: true,
				detail: fmt.Sprintf("%s %.1f дн. назад (полупериод %.0f дн.)", label, ageDays, recencyHalfLife),
			}
		} else {
			parts["recency"] = unavailable("не указана дата публикации/наблюдения")
		}
	}
	// completeness: доля заполненных характеристик (набор зависит от категории)
	{
		fields := completenessFields(profile)
		known := make([]string, 0, len(fields))
		missing := make([]string, 0, len(fields))
		for _, name := range fields {
			if completenessKnown(name, o) {
				known = append(known, completenessName(name))
			} else {
				missing = append(missing, completenessName(name))
			}
		}
		detail := fmt.Sprintf("заполнено %d из %d характеристик", len(known), len(fields))
		if len(known) > 0 {
			detail += " (" + strings.Join(known, ", ") + ")"
		}
		if len(missing) > 0 {
			detail += "; нет: " + strings.Join(missing, ", ")
		}
		parts["completeness"] = scorePart{
			value: float64(len(known)) / float64(len(fields)), available: len(fields) > 0, detail: detail,
		}
	}

	// Сборка explanation. Веса нормализованы (сумма = 1), поэтому
	// totalWeight = 1; отсутствующие критерии остаются в знаменателе с value=0.
	expl := domain.Explanation{
		AlgorithmVersion: AlgorithmVersion,
		Profile:          profile,
		Weights:          make(map[string]float64, len(componentOrder)),
		Components:       make([]domain.ScoreComponent, 0, len(componentOrder)),
		GeoMode:          "unavailable",
		AreaMode:         "unavailable",
	}
	weighted := 0.0
	coverage := 0.0
	totalWeight := 0.0
	for _, name := range componentOrder {
		w := weights[name]
		expl.Weights[name] = round4(w)
		p, ok := parts[name]
		if w <= 0 {
			expl.Components = append(expl.Components, domain.ScoreComponent{
				Name: name, Weight: 0, Value: 0, Contribution: 0, Available: false,
				Detail: "не применяется для категории «" + profile + "»",
			})
			continue
		}
		totalWeight += w
		if !ok || !p.available {
			detail := p.detail
			if detail == "" {
				detail = "нет данных"
			}
			expl.Components = append(expl.Components, domain.ScoreComponent{
				Name: name, Weight: round4(w), Value: 0, Contribution: 0, Available: false, Detail: detail,
			})
			expl.Missing = append(expl.Missing, name)
			continue
		}
		contrib := round4(w * p.value)
		weighted += contrib
		coverage += w
		expl.Components = append(expl.Components, domain.ScoreComponent{
			Name: name, Weight: round4(w), Value: round4(p.value), Contribution: contrib,
			Available: true, Detail: p.detail, DistanceM: p.distance,
		})
		if name == "geo" {
			expl.GeoMode = "exact"
		}
		if name == "area" {
			expl.AreaMode = "exact"
		}
		if name == "rooms" {
			expl.RoomsMode = "exact"
		}
	}
	if expl.RoomsMode == "" {
		expl.RoomsMode = "unavailable"
	}
	score := 0.0
	if totalWeight > 0 {
		score = weighted / totalWeight
	}
	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}
	expl.Score = round4(score)
	expl.Coverage = round4(coverage)

	var distance *float64
	if p, ok := parts["geo"]; ok && p.available {
		distance = p.distance
	}
	return domain.SearchHit{
		Observation: *o,
		Score:       expl.Score,
		DistanceM:   distance,
		Explanation: expl,
	}
}

func sameGroup(a, b string) bool {
	group := func(t string) string {
		switch t {
		case "apartment", "house", "room":
			return "residential"
		case "land":
			return "land"
		case "commercial":
			return "commercial"
		case "garage", "parking":
			return "parking"
		default:
			return "other"
		}
	}
	return group(a) == group(b)
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

// sortModeOf возвращает режим сортировки (первый не-relevance элемент; для
// обратной совместимости массив sort допускает ["relevance", "<mode>"]).
// score_desc — алиас relevance.
func sortModeOf(sorts []string) string {
	if len(sorts) == 0 {
		return "relevance"
	}
	for _, s := range sorts {
		if s == "relevance" {
			continue
		}
		if s == "score_desc" {
			return "relevance"
		}
		return s
	}
	return "relevance"
}

// sortHits сортирует результаты детерминированно. Значения nil (нет цены,
// площади, расстояния) всегда в конце; tie-break — observation_id ASC.
func sortHits(hits []domain.SearchHit, mode string) {
	sort.SliceStable(hits, func(i, j int) bool {
		return compareHits(&hits[i], &hits[j], mode) < 0
	})
}

// compareHits — строгий детерминированный порядок: <0 — a раньше b.
func compareHits(a, b *domain.SearchHit, mode string) int {
	switch mode {
	case "observed_at_asc", "observed_at_desc":
		if !a.Observation.ObservedAt.Equal(b.Observation.ObservedAt) {
			asc := mode == "observed_at_asc"
			if a.Observation.ObservedAt.Before(b.Observation.ObservedAt) == asc {
				return -1
			}
			return 1
		}
	case "price_asc", "price_desc":
		if c := cmpNullableDec(a.Observation.Price, b.Observation.Price, mode == "price_asc"); c != 0 {
			return c
		}
	case "area_asc", "area_desc":
		if c := cmpNullableDec(a.Observation.AreaM2, b.Observation.AreaM2, mode == "area_asc"); c != 0 {
			return c
		}
	case "price_per_m2_asc", "price_per_m2_desc":
		av, aok := a.Observation.PricePerM2Value()
		bv, bok := b.Observation.PricePerM2Value()
		if aok != bok {
			if aok {
				return -1
			}
			return 1
		}
		if aok && !av.Equal(bv) {
			asc := mode == "price_per_m2_asc"
			if av.LessThan(bv) == asc {
				return -1
			}
			return 1
		}
	case "distance_asc":
		if c := cmpNullableFloat(a.DistanceM, b.DistanceM, true); c != 0 {
			return c
		}
	default: // relevance / score_desc
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		if !a.Observation.ObservedAt.Equal(b.Observation.ObservedAt) {
			if a.Observation.ObservedAt.After(b.Observation.ObservedAt) {
				return -1
			}
			return 1
		}
	}
	return strings.Compare(a.Observation.ObservationID, b.Observation.ObservationID)
}

// cmpNullableDec: nil всегда в конце (для asc и desc).
func cmpNullableDec(a, b *decimal.Decimal, asc bool) int {
	if a == nil || b == nil {
		if a == nil && b == nil {
			return 0
		}
		if a == nil {
			return 1
		}
		return -1
	}
	if a.Equal(*b) {
		return 0
	}
	if a.LessThan(*b) == asc {
		return -1
	}
	return 1
}

func cmpNullableFloat(a, b *float64, asc bool) int {
	if a == nil || b == nil {
		if a == nil && b == nil {
			return 0
		}
		if a == nil {
			return 1
		}
		return -1
	}
	if *a == *b {
		return 0
	}
	if (*a < *b) == asc {
		return -1
	}
	return 1
}

// newCursor сохраняет ключ последнего элемента страницы для keyset-пагинации.
func newCursor(filterHash string, snapshot time.Time, mode string, hit domain.SearchHit) Cursor {
	c := Cursor{
		FilterHash: filterHash,
		SnapshotMS: snapshot.UnixMilli(),
		Sort:       mode,
		Score:      hit.Score,
		ObservedMS: hit.Observation.ObservedAt.UnixMilli(),
		ObsID:      hit.Observation.ObservationID,
	}
	if hit.Observation.Price != nil {
		c.Price = hit.Observation.Price.StringFixed(2)
	}
	if hit.Observation.AreaM2 != nil {
		c.Area = hit.Observation.AreaM2.StringFixed(2)
	}
	if ppm, ok := hit.Observation.PricePerM2Value(); ok {
		c.PricePerM2 = ppm.StringFixed(2)
	}
	if hit.DistanceM != nil {
		d := *hit.DistanceM
		c.DistanceM = &d
	}
	return c
}

// dropBeforeCursor отбрасывает уже отданные элементы (keyset). Возвращает
// хвост начиная с первого элемента, который строго «после» курсора.
func dropBeforeCursor(hits []domain.SearchHit, mode string, c Cursor) []domain.SearchHit {
	for i := range hits {
		if cmpToCursor(hits[i], mode, c) > 0 {
			return hits[i:]
		}
	}
	return nil
}

// cmpToCursor сравнивает элемент с позицией курсора в том же порядке
// сортировки: >0 — элемент идёт после курсора, 0 — совпадает, <0 — раньше.
func cmpToCursor(h domain.SearchHit, mode string, c Cursor) int {
	obsT := time.UnixMilli(c.ObservedMS)
	switch mode {
	case "observed_at_asc", "observed_at_desc":
		if !h.Observation.ObservedAt.Equal(obsT) {
			asc := mode == "observed_at_asc"
			if h.Observation.ObservedAt.After(obsT) == asc {
				return 1
			}
			return -1
		}
		return strings.Compare(h.Observation.ObservationID, c.ObsID)
	case "price_asc", "price_desc":
		return cmpDecToCursor(h.Observation.Price, c.Price, c.ObsID, h.Observation.ObservationID, mode == "price_asc")
	case "area_asc", "area_desc":
		return cmpDecToCursor(h.Observation.AreaM2, c.Area, c.ObsID, h.Observation.ObservationID, mode == "area_asc")
	case "price_per_m2_asc", "price_per_m2_desc":
		hv, hok := h.Observation.PricePerM2Value()
		var hp *decimal.Decimal
		if hok {
			hp = &hv
		}
		return cmpDecToCursor(hp, c.PricePerM2, c.ObsID, h.Observation.ObservationID, mode == "price_per_m2_asc")
	case "distance_asc":
		return cmpFloatToCursor(h.DistanceM, c.DistanceM, c.ObsID, h.Observation.ObservationID)
	default: // relevance / score_desc
		if h.Score != c.Score {
			if h.Score < c.Score {
				return 1
			}
			return -1
		}
		if !h.Observation.ObservedAt.Equal(obsT) {
			if h.Observation.ObservedAt.Before(obsT) {
				return 1
			}
			return -1
		}
		return strings.Compare(h.Observation.ObservationID, c.ObsID)
	}
}

func cmpDecToCursor(hv *decimal.Decimal, cVal, cID, hID string, asc bool) int {
	if cVal == "" { // курсор в хвосте без значения
		if hv != nil {
			return -1
		}
		return strings.Compare(hID, cID)
	}
	if hv == nil {
		return 1
	}
	cv, err := decimal.NewFromString(cVal)
	if err != nil {
		return 0
	}
	if !hv.Equal(cv) {
		if hv.LessThan(cv) == asc {
			return -1
		}
		return 1
	}
	return strings.Compare(hID, cID)
}

func cmpFloatToCursor(hv, cv *float64, cID, hID string) int {
	if cv == nil {
		if hv != nil {
			return -1
		}
		return strings.Compare(hID, cID)
	}
	if hv == nil {
		return 1
	}
	if *hv < *cv {
		return -1
	}
	if *hv > *cv {
		return 1
	}
	return strings.Compare(hID, cID)
}

// VisibleScopes возвращает scope-ключи, видимые арендатору (system + tenant +
// лицензированные). Используется выдачей отдельного наблюдения и историей.
func (s *Service) VisibleScopes(ctx context.Context, tenantID uuid.UUID) ([]string, error) {
	return s.resolveScopes(ctx, tenantID, nil, "all")
}

// BuildAnalyticsRequest нормализует запрос аналитики тем же allowlist-кодом,
// что и поиск, и возвращает доменный запрос и видимые scope.
//
// Legacy-аналитика считается по listings_history FINAL. Attribute-фильтры
// (metro, area_living_*, area_kitchen_*, market_segment) под FINAL читают
// attributes по всей истории: 3.7–4.3 с в 24-месячном окне и 500 (лимит
// ресурсов/времени) без периода. Они поддерживаются поиском и картой, но не
// аналитикой — отклоняем явным 400, а не отдаём 500/молча игнорируем.
// min_score — пост-фильтр ранжирования, в аналитике неприменим.
func (s *Service) BuildAnalyticsRequest(ctx context.Context, tenantID uuid.UUID, req Request) (domain.AnalyticsRequest, []string, error) {
	scopeKeys, err := s.resolveScopes(ctx, tenantID, nil, req.Scope)
	if err != nil {
		return domain.AnalyticsRequest{}, nil, err
	}
	domainReq, err := s.buildRequest(req, scopeKeys)
	if err != nil {
		return domain.AnalyticsRequest{}, nil, err
	}
	if bad := analyticsUnsupportedFilters(domainReq.Filters); len(bad) > 0 {
		return domain.AnalyticsRequest{}, nil, fmt.Errorf(
			"unsupported for analytics filter(s): %s (use /search or /search/map)", strings.Join(bad, ", "))
	}
	return domain.AnalyticsRequest{
		Domain:             domainReq.Domain,
		ScopeKeys:          scopeKeys,
		Filters:            domainReq.Filters,
		QuantileMethod:     "", // метод по умолчанию определяет chstore (approximate); API может переопределить
		SnapshotIngestedAt: time.Now().UTC(),
	}, scopeKeys, nil
}

// analyticsUnsupportedFilters — фильтры поиска, которые legacy-аналитика
// (FINAL) не поддерживает: attribute-фильтры и min_score.
func analyticsUnsupportedFilters(f domain.SearchFilter) []string {
	var out []string
	if f.Metro != "" {
		out = append(out, "metro")
	}
	if f.MarketSegment != "" {
		out = append(out, "market_segment")
	}
	if f.AreaLivingMin != nil || f.AreaLivingMax != nil {
		out = append(out, "area_living_*")
	}
	if f.AreaKitchenMin != nil || f.AreaKitchenMax != nil {
		out = append(out, "area_kitchen_*")
	}
	if f.MinScore != nil {
		out = append(out, "min_score")
	}
	return out
}

// hashFilters считает стабильный хеш набора фильтров, сортировки, subject и
// весов (для проверки курсора). Subject и веса входят в хеш: при их изменении
// между страницами порядок/score изменились бы.
func hashFilters(req domain.SearchRequest, subject Subject) (string, error) {
	payload := map[string]any{
		"scope":   req.ScopeKeys,
		"domain":  req.Domain,
		"filters": req.Filters,
		"sort":    req.Sort,
		"future":  req.AllowFuture,
		"as_of":   req.Filters.AsOf,
		"subject": subject,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
