// Package search — каскад поиска аналогов: обязательные фильтры (scope,
// домен, география, дата) → типизированные характеристики → ограниченный набор
// кандидатов → детерминированный score с объяснением → cursor/keyset пагинация.
//
// В Go выгружается только ограниченное число кандидатов (по умолчанию 2000),
// а не сотни миллионов строк: ранжирование выполняется над bounded-набором.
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

// AlgorithmVersion — версия baseline-ранжирования. Меняется при изменении
// формулы score; старые снимки аналогов в Core не пересчитываются.
// baseline-v2 (17.12.2026): добавлен компонент rooms (совпадение комнатности
// объекта оценки и кандидата, когда оба значения известны).
const AlgorithmVersion = "baseline-v2"

// Веса baseline-ранжирования. Сумма нормируется по доступным компонентам:
// отсутствие координат, площади или комнатности не «обнуляет» score, а
// перераспределяет вес (и это явно указано в explanation).
const (
	WeightGeo       = 0.35
	WeightArea      = 0.25
	WeightType      = 0.20
	WeightRecency   = 0.20
	WeightRooms     = 0.12
	recencyHalfLife = 180.0 // дней
	minRadiusM      = 250.0
)

// Cursor — keyset-курсор. Содержит снимок данных (snapshot) и хеш фильтров,
// поэтому страницы не «плывут» при параллельном импорте и не смешиваются между
// разными запросами.
type Cursor struct {
	Version    int     `json:"v"`
	FilterHash string  `json:"f"`
	SnapshotMS int64   `json:"s"`
	Sort       string  `json:"k"`
	Score      float64 `json:"a,omitempty"`
	ObservedMS int64   `json:"t,omitempty"`
	PricePerM2 string  `json:"p,omitempty"`
	ObsID      string  `json:"i"`
}

// EncodeCursor сериализует курсор.
func EncodeCursor(c Cursor) string {
	c.Version = 1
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
	if c.Version != 1 {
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
}

// Filters — allowlist фильтров. Nil-поля означают «не задано»; строки
// нормализуются, чтобы значения не попадали в SQL без проверки.
type Filters struct {
	PropertyType *string          `json:"property_type,omitempty"`
	DealType     *string          `json:"deal_type,omitempty"`
	RegionCode   *string          `json:"region_code,omitempty"`
	City         *string          `json:"city,omitempty"`
	SourceCode   *string          `json:"source_code,omitempty"`
	Currency     *string          `json:"currency,omitempty"`
	ObservedFrom *time.Time       `json:"observed_from,omitempty"`
	ObservedTo   *time.Time       `json:"observed_to,omitempty"`
	AsOf         *time.Time       `json:"as_of,omitempty"`
	PriceMin     *decimal.Decimal `json:"price_min,omitempty"`
	PriceMax     *decimal.Decimal `json:"price_max,omitempty"`
	AreaMin      *decimal.Decimal `json:"area_min,omitempty"`
	AreaMax      *decimal.Decimal `json:"area_max,omitempty"`
	Lat          *float64         `json:"lat,omitempty"`
	Lon          *float64         `json:"lon,omitempty"`
	RadiusM      *int             `json:"radius_m,omitempty"`
	OnlyActive   *bool            `json:"only_active,omitempty"`
}

// Result — результат поиска.
type Result struct {
	Items        []domain.SearchHit
	NextCursor   string
	WatermarkAt  time.Time
	SnapshotAt   time.Time
	AlgorithmVer string
	Truncated    bool
	Candidates   int
}

var allowedSorts = map[string]struct{}{
	"observed_at_desc": {}, "observed_at_asc": {},
	"price_per_m2_asc": {}, "price_per_m2_desc": {},
}

// allowedPropertyTypes/DealTypes — allowlist значений (после нормализации).
var allowedPropertyTypes = map[string]struct{}{
	"apartment": {}, "house": {}, "land": {}, "commercial": {}, "garage": {},
	"room": {}, "parking": {}, "other": {}, "unknown": {},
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

	cursor, err := DecodeCursor(req.Cursor)
	if err != nil {
		return Result{}, err
	}
	filterHash, err := hashFilters(domainReq)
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

	subject, err := buildSubject(req)
	if err != nil {
		return Result{}, err
	}

	candidates, truncated, err := s.ch.SearchCandidates(ctx, domainReq, s.candidateLimit())
	if err != nil {
		return Result{}, err
	}
	metrics.QueryRowsRead.WithLabelValues("search").Add(float64(len(candidates)))

	hits := Rank(candidates, subject, domainReq.Filters.AsOf, domainReq.SnapshotIngestedAt)
	metrics.QueryRowsRead.WithLabelValues("rank").Add(float64(len(hits)))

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

	watermark, err := s.pg.MaxWatermark(ctx, scopeKeys)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Items:        hits,
		NextCursor:   next,
		WatermarkAt:  watermark,
		SnapshotAt:   domainReq.SnapshotIngestedAt,
		AlgorithmVer: AlgorithmVersion,
		Truncated:    truncated,
		Candidates:   len(candidates),
	}, nil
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

// BuildDomainRequest нормализует и валидирует фильтры.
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
	if req.Filters.PropertyType != nil {
		pt := normalize.NormalizePropertyType(*req.Filters.PropertyType)
		if _, ok := allowedPropertyTypes[pt]; !ok {
			return domain.SearchRequest{}, fmt.Errorf("unsupported property_type %q", *req.Filters.PropertyType)
		}
		// «other» допустим только как явное значение: неизвестный тип не должен
		// молча превращаться в фильтр «прочее».
		if pt == "other" {
			key := normalize.NameKey(*req.Filters.PropertyType)
			if key != "other" && key != "другое" && key != "иное" {
				return domain.SearchRequest{}, fmt.Errorf("unsupported property_type %q", *req.Filters.PropertyType)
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
	if req.Filters.RegionCode != nil {
		f.RegionCode = strings.ToUpper(strings.TrimSpace(*req.Filters.RegionCode))
	}
	if req.Filters.City != nil {
		f.City = strings.TrimSpace(*req.Filters.City)
		if f.City == "" {
			return domain.SearchRequest{}, fmt.Errorf("city must not be empty")
		}
	}
	if req.Filters.SourceCode != nil {
		f.SourceCode = strings.TrimSpace(*req.Filters.SourceCode)
	}
	if req.Filters.Currency != nil {
		cur, err := normalize.NormalizeCurrency(*req.Filters.Currency)
		if err != nil || cur == "" {
			return domain.SearchRequest{}, fmt.Errorf("unsupported currency %q", *req.Filters.Currency)
		}
		f.Currency = cur
	}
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
	}
	if f.PriceMin != nil && f.PriceMax != nil && f.PriceMin.GreaterThan(*f.PriceMax) {
		return domain.SearchRequest{}, fmt.Errorf("price_min must be <= price_max")
	}
	if f.AreaMin != nil && f.AreaMax != nil && f.AreaMin.GreaterThan(*f.AreaMax) {
		return domain.SearchRequest{}, fmt.Errorf("area_min must be <= area_max")
	}
	sortList := append([]string{}, req.Sort...)
	if len(sortList) == 0 {
		sortList = []string{"relevance"}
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
	// если известно и у кандидата (см. WeightRooms).
	Rooms *int
}

// buildSubject валидирует параметры объекта оценки. Если отдельный subject не
// передан, в качестве него используются геофильтры (типичный случай: поиск
// «вокруг точки» без известной площади).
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
		if req.Subject.PropertyType != nil {
			subj.PropertyType = normalize.NormalizePropertyType(*req.Subject.PropertyType)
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
	return subj, nil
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

// ScoreObservation вычисляет score и объяснение для одного наблюдения.
func ScoreObservation(o *domain.Observation, subject Subject, ref time.Time) domain.SearchHit {
	type component struct {
		name     string
		weight   float64
		value    float64
		detail   string
		distance *float64
	}
	components := make([]component, 0, 4)

	geoMode := "unavailable"
	var distance *float64
	if subject.Lat != nil && subject.Lon != nil && o.Lat != nil && o.Lon != nil {
		d := geo.DistanceM(*subject.Lat, *subject.Lon, *o.Lat, *o.Lon)
		distance = &d
		radius := float64(subject.RadiusM)
		if radius < minRadiusM {
			radius = minRadiusM
		}
		ratio := d / radius
		value := 1.0 / (1.0 + ratio*ratio)
		components = append(components, component{
			name: "distance", weight: WeightGeo, value: value,
			detail:   fmt.Sprintf("distance %.0f m, radius %.0f m", d, radius),
			distance: &d,
		})
		geoMode = "exact"
	}

	areaMode := "unavailable"
	if subject.AreaM2 != nil && o.AreaM2 != nil && subject.AreaM2.IsPositive() && o.AreaM2.IsPositive() {
		delta := o.AreaM2.Sub(*subject.AreaM2).Abs()
		rel := delta.Div(*subject.AreaM2)
		value := 1.0 / (1.0 + rel.InexactFloat64())
		components = append(components, component{
			name: "area", weight: WeightArea, value: value,
			detail: fmt.Sprintf("|Δ|=%.2f m², subject=%.2f m²", delta.InexactFloat64(), subject.AreaM2.InexactFloat64()),
		})
		areaMode = "exact"
	}

	roomsMode := ""
	if subject.Rooms != nil && o.Rooms != nil {
		diff := *subject.Rooms - *o.Rooms
		if diff < 0 {
			diff = -diff
		}
		value := 1.0 / (1.0 + float64(diff))
		components = append(components, component{
			name: "rooms", weight: WeightRooms, value: value,
			detail: fmt.Sprintf("subject=%d rooms, candidate=%d rooms, |Δ|=%d", *subject.Rooms, *o.Rooms, diff),
		})
		roomsMode = "exact"
	}

	if subject.PropertyType != "" && subject.PropertyType != "unknown" && o.PropertyType != "" {
		value := 0.0
		detail := "different property type"
		if o.PropertyType == subject.PropertyType {
			value = 1.0
			detail = "same property type"
		} else if sameGroup(o.PropertyType, subject.PropertyType) {
			value = 0.6
			detail = "same property group"
		}
		components = append(components, component{name: "type", weight: WeightType, value: value, detail: detail})
	}

	ageDays := ref.Sub(o.ObservedAt).Hours() / 24
	if ageDays < 0 {
		ageDays = 0
	}
	recency := math.Exp(-ageDays / recencyHalfLife)
	components = append(components, component{
		name: "recency", weight: WeightRecency, value: recency,
		detail: fmt.Sprintf("%.1f days before reference date", ageDays),
	})

	totalWeight := 0.0
	weighted := 0.0
	expl := domain.Explanation{AlgorithmVersion: AlgorithmVersion, GeoMode: geoMode, AreaMode: areaMode,
		RoomsMode:  roomsMode,
		Weights:    map[string]float64{"distance": WeightGeo, "area": WeightArea, "type": WeightType, "recency": WeightRecency, "rooms": WeightRooms},
		Components: make([]domain.ScoreComponent, 0, len(components))}
	for _, c := range components {
		totalWeight += c.weight
		contrib := c.weight * c.value
		weighted += contrib
		expl.Components = append(expl.Components, domain.ScoreComponent{
			Name: c.name, Weight: c.weight, Value: round4(c.value),
			Contribution: round4(contrib), Detail: c.detail, DistanceM: c.distance,
		})
	}
	score := 0.0
	if totalWeight > 0 {
		score = weighted / totalWeight
	}
	expl.Score = round4(score)
	return domain.SearchHit{
		Observation: *o,
		Score:       round4(score),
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

func sortModeOf(sorts []string) string {
	if len(sorts) == 0 {
		return "relevance"
	}
	for _, s := range sorts {
		if s != "relevance" {
			return s
		}
	}
	return "relevance"
}

// sortHits сортирует результаты детерминированно (tie-break — observation_id).
func sortHits(hits []domain.SearchHit, mode string) {
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := &hits[i], &hits[j]
		switch mode {
		case "observed_at_asc":
			if !a.Observation.ObservedAt.Equal(b.Observation.ObservedAt) {
				return a.Observation.ObservedAt.Before(b.Observation.ObservedAt)
			}
		case "observed_at_desc":
			if !a.Observation.ObservedAt.Equal(b.Observation.ObservedAt) {
				return a.Observation.ObservedAt.After(b.Observation.ObservedAt)
			}
		case "price_per_m2_asc", "price_per_m2_desc":
			av, aok := a.Observation.PricePerM2Value()
			bv, bok := b.Observation.PricePerM2Value()
			if aok != bok {
				return aok // записи без цены за м² всегда в конце
			}
			if aok && !av.Equal(bv) {
				if mode == "price_per_m2_asc" {
					return av.LessThan(bv)
				}
				return av.GreaterThan(bv)
			}
		default: // relevance
			if a.Score != b.Score {
				return a.Score > b.Score
			}
			if !a.Observation.ObservedAt.Equal(b.Observation.ObservedAt) {
				return a.Observation.ObservedAt.After(b.Observation.ObservedAt)
			}
		}
		return a.Observation.ObservationID < b.Observation.ObservationID
	})
}

func newCursor(filterHash string, snapshot time.Time, mode string, hit domain.SearchHit) Cursor {
	c := Cursor{
		FilterHash: filterHash,
		SnapshotMS: snapshot.UnixMilli(),
		Sort:       mode,
		Score:      hit.Score,
		ObservedMS: hit.Observation.ObservedAt.UnixMilli(),
		ObsID:      hit.Observation.ObservationID,
	}
	if ppm, ok := hit.Observation.PricePerM2Value(); ok {
		c.PricePerM2 = ppm.StringFixed(2)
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
	case "observed_at_asc":
		if h.Observation.ObservedAt.After(obsT) {
			return 1
		}
		if h.Observation.ObservedAt.Equal(obsT) {
			return strings.Compare(h.Observation.ObservationID, c.ObsID)
		}
		return -1
	case "observed_at_desc":
		if h.Observation.ObservedAt.Before(obsT) {
			return 1
		}
		if h.Observation.ObservedAt.Equal(obsT) {
			return strings.Compare(h.Observation.ObservationID, c.ObsID)
		}
		return -1
	case "price_per_m2_asc", "price_per_m2_desc":
		hv, hok := h.Observation.PricePerM2Value()
		if c.PricePerM2 == "" {
			// Курсор в хвосте без цены за м²: дальнейший порядок — по id.
			return strings.Compare(h.Observation.ObservationID, c.ObsID)
		}
		cv := mustDecimal(c.PricePerM2)
		if !hok {
			return 1 // записи без цены за м² всегда в конце
		}
		if !hv.Equal(cv) {
			if (mode == "price_per_m2_asc") == hv.GreaterThan(cv) {
				return 1
			}
			return -1
		}
		return strings.Compare(h.Observation.ObservationID, c.ObsID)
	default: // relevance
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

func mustDecimal(s string) decimal.Decimal {
	if s == "" {
		return decimal.Zero
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero
	}
	return d
}

// VisibleScopes возвращает scope-ключи, видимые арендатору (system + tenant +
// лицензированные). Используется выдачей отдельного наблюдения и историей.
func (s *Service) VisibleScopes(ctx context.Context, tenantID uuid.UUID) ([]string, error) {
	return s.resolveScopes(ctx, tenantID, nil, "all")
}

// BuildAnalyticsRequest нормализует запрос аналитики тем же allowlist-кодом,
// что и поиск, и возвращает доменный запрос и видимые scope.
func (s *Service) BuildAnalyticsRequest(ctx context.Context, tenantID uuid.UUID, req Request) (domain.AnalyticsRequest, []string, error) {
	scopeKeys, err := s.resolveScopes(ctx, tenantID, nil, req.Scope)
	if err != nil {
		return domain.AnalyticsRequest{}, nil, err
	}
	domainReq, err := s.buildRequest(req, scopeKeys)
	if err != nil {
		return domain.AnalyticsRequest{}, nil, err
	}
	return domain.AnalyticsRequest{
		Domain:             domainReq.Domain,
		ScopeKeys:          scopeKeys,
		Filters:            domainReq.Filters,
		QuantileMethod:     "", // метод по умолчанию определяет chstore (approximate); API может переопределить
		SnapshotIngestedAt: time.Now().UTC(),
	}, scopeKeys, nil
}

// hashFilters считает стабильный хеш набора фильтров (для проверки курсора).
func hashFilters(req domain.SearchRequest) (string, error) {
	payload := map[string]any{
		"scope":   req.ScopeKeys,
		"domain":  req.Domain,
		"filters": req.Filters,
		"sort":    req.Sort,
		"future":  req.AllowFuture,
		"as_of":   req.Filters.AsOf,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
