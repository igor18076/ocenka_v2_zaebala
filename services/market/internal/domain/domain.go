// Package domain содержит типы рынка Market Data Service: область видимости
// (scope), нормализованное наблюдение, партию импорта и перечисления.
//
// Модель разделяет:
//   - listing  — объявление (scope + source_code + external_id);
//   - observation — стабильный снимок объявления (listing + observed_at +
//     версия нормализации/схемы), см. internal/identity;
//   - asset    — физический объект (здесь не моделируется: связь объявлений с
//     объектом выполняет Core через comparable snapshot).
package domain

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Домены рынка (P0 — недвижимость, остальные — расширяемые адаптеры).
const (
	DomainRealEstate = "real_estate"
	DomainVehicle    = "vehicle"
	DomainEquipment  = "equipment"
	DomainMachinery  = "machinery"
)

// ScopeKind — вид области видимости рыночных данных.
const (
	ScopeKindSystem   = "system"
	ScopeKindTenant   = "tenant"
	ScopeKindLicensed = "licensed"
)

// SystemTenantID — зарезервированный tenant_id системного (общего) scope,
// по конвенции платформы (не NULL).
var SystemTenantID = uuid.MustParse("00000000-0000-0000-0000-000000000000")

// Scope — область видимости данных. Ключ строкой используется в ClickHouse и
// S3-путях, поэтому он стабилен и не зависит от UUID-форматирования.
type Scope struct {
	Key      string
	Kind     string
	TenantID uuid.UUID
}

// SystemScope — общий рынок, доступный всем арендаторам.
func SystemScope() Scope {
	return Scope{Key: ScopeKindSystem, Kind: ScopeKindSystem, TenantID: SystemTenantID}
}

// TenantScope — частный рынок арендатора.
func TenantScope(id uuid.UUID) Scope {
	return Scope{Key: "tenant:" + id.String(), Kind: ScopeKindTenant, TenantID: id}
}

// LicensedScope — рынок, лицензированный ограниченному кругу организаций.
func LicensedScope(id uuid.UUID) Scope {
	return Scope{Key: "licensed:" + id.String(), Kind: ScopeKindLicensed, TenantID: id}
}

// ParseScopeKey разбирает канонический ключ scope.
func ParseScopeKey(key string) (Scope, error) {
	switch {
	case key == ScopeKindSystem:
		return SystemScope(), nil
	case strings.HasPrefix(key, "tenant:"):
		id, err := uuid.Parse(strings.TrimPrefix(key, "tenant:"))
		if err != nil {
			return Scope{}, fmt.Errorf("invalid tenant scope key %q: %w", key, err)
		}
		return TenantScope(id), nil
	case strings.HasPrefix(key, "licensed:"):
		id, err := uuid.Parse(strings.TrimPrefix(key, "licensed:"))
		if err != nil {
			return Scope{}, fmt.Errorf("invalid licensed scope key %q: %w", key, err)
		}
		return LicensedScope(id), nil
	default:
		return Scope{}, fmt.Errorf("unknown scope key %q", key)
	}
}

// VisibleScopeKeys возвращает упорядоченный список scope, видимых арендатору:
// system + собственный tenant + лицензированные (явно выданные) области.
func VisibleScopeKeys(tenantID uuid.UUID, licensed []uuid.UUID) []string {
	keys := make([]string, 0, 2+len(licensed))
	keys = append(keys, ScopeKindSystem)
	if tenantID != uuid.Nil && tenantID != SystemTenantID {
		keys = append(keys, TenantScope(tenantID).Key)
	}
	seen := map[string]struct{}{}
	for _, k := range keys {
		seen[k] = struct{}{}
	}
	for _, id := range licensed {
		key := LicensedScope(id).Key
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	return keys
}

// DealType — характер сделки. Отдельно от PriceKind, потому что «аренда» и
// «предложение» — разные измерения и их нельзя смешивать.
const (
	DealSale      = "sale"
	DealRent      = "rent"
	DealUnknown   = "unknown"
	PriceOffer    = "offer"
	PriceActualTx = "transaction"
)

// PropertyType — нормализованный тип объекта недвижимости.
const (
	PropertyApartment  = "apartment"
	PropertyHouse      = "house"
	PropertyLand       = "land"
	PropertyCommercial = "commercial"
	PropertyGarage     = "garage"
	PropertyRoom       = "room"
	PropertyParking    = "parking"
	PropertyOther      = "other"
	PropertyUnknown    = "unknown"
)

// Observation — нормализованное наблюдение рынка. Отсутствующие значения
// хранятся как nil и никогда не подменяются нулями.
type Observation struct {
	ObservationID string
	ListingID     string

	ScopeKey  string
	ScopeKind string
	TenantID  uuid.UUID

	Domain     string
	SourceCode string
	ExternalID string
	SourceURL  string

	ObservedAt  time.Time
	PublishedAt *time.Time
	IngestedAt  time.Time

	BatchID              uuid.UUID
	SchemaVersion        int
	NormalizationVersion int
	PayloadSHA256        string

	RegionID   uint32
	RegionCode string
	CityID     uint32
	City       string
	District   string
	Address    string

	Lat    *float64
	Lon    *float64
	H3Cell uint64 // H3 resolution 9; 0 = координаты отсутствуют

	PropertyType string
	DealType     string
	PriceKind    string

	Price             *decimal.Decimal
	Currency          string
	PricePerM2        *decimal.Decimal
	PricePerM2Derived bool

	AreaM2   *decimal.Decimal
	AreaUnit string

	Rooms        *int
	Floor        *int
	FloorsTotal  *int
	YearBuilt    *int
	WallMaterial string
	Condition    string

	Attributes map[string]string

	QualityScore int
	QualityFlags []string
	IsActive     bool

	Description string
}

// GeoPoint возвращает координаты, если они заданы и валидны.
func (o *Observation) GeoPoint() (lat, lon float64, ok bool) {
	if o.Lat == nil || o.Lon == nil {
		return 0, 0, false
	}
	return *o.Lat, *o.Lon, true
}

// PricePerM2Value возвращает цену за м²: сохранённую или вычисленную.
func (o *Observation) PricePerM2Value() (decimal.Decimal, bool) {
	if o.PricePerM2 != nil {
		return *o.PricePerM2, true
	}
	if o.Price == nil || o.AreaM2 == nil || o.AreaM2.IsZero() {
		return decimal.Zero, false
	}
	return o.Price.Div(*o.AreaM2).Round(2), true
}

// BatchStatus — состояние партии импорта (см. contracts/openapi/core.v1.yaml).
const (
	BatchQueued      = "queued"
	BatchRunning     = "running"
	BatchNormalizing = "normalizing"
	BatchWriting     = "writing"
	BatchPublished   = "published"
	BatchFailed      = "failed"
	BatchCancelled   = "cancelled"
	BatchQuarantined = "quarantined"
)

// IsTerminal сообщает, завершена ли партия.
func IsTerminal(status string) bool {
	switch status {
	case BatchPublished, BatchFailed, BatchCancelled:
		return true
	}
	return false
}

// ImportBatch — метаданные партии (полный массив наблюдений живёт в
// ClickHouse, не в PostgreSQL).
type ImportBatch struct {
	ID             uuid.UUID
	TenantID       uuid.UUID
	ScopeKey       string
	ScopeKind      string
	SourceID       uuid.UUID
	SourceCode     string
	Domain         string
	ObjectRef      string
	SchemaVersion  int
	AdapterVersion int
	Status         string
	IdempotencyKey string
	DryRun         bool
	RawBucket      string
	RawKey         string
	RawSHA256      string
	RawBytes       int64
	Format         string
	Encoding       string
	Delimiter      string
	RowsRead       int64
	RowsAccepted   int64
	RowsRejected   int64
	RowsDuplicate  int64
	RowsUpdated    int64
	ErrorSummary   map[string]any
	WatermarkAt    *time.Time
	LeaseOwner     string
	LeaseEpoch     int64
	LeaseExpiresAt *time.Time
	ErrorCode      string
	ErrorDetail    string
	CreatedAt      time.Time
	StartedAt      *time.Time
	FinishedAt     *time.Time
}

// SourceConfig — конфигурация источника и разбора файла.
type SourceConfig struct {
	SourceID    uuid.UUID
	Code        string
	Name        string
	Kind        string // csv | jsonl | parquet | api
	Domain      string
	Scope       string // system | tenant
	TenantID    uuid.UUID
	Delimiter   string
	Encoding    string // utf-8 | windows-1251
	Columns     map[string]string
	SkipRows    int
	HasHeader   bool
	LicenseNote string
}

// ChunkManifest — манифест записанного Parquet-чанка.
type ChunkManifest struct {
	ID            uuid.UUID
	BatchID       uuid.UUID
	TenantID      uuid.UUID
	Kind          string
	ChunkIndex    int
	Key           string
	SHA256        string
	Rows          int64
	Bytes         int64
	MinObservedAt time.Time
	MaxObservedAt time.Time
	ScopeKey      string
	Meta          map[string]any
	CreatedAt     time.Time
}

// Watermark — опубликованный срез данных по scope.
type Watermark struct {
	ScopeKey     string
	BatchID      uuid.UUID
	WatermarkAt  time.Time
	PublishedAt  time.Time
	ManifestID   uuid.UUID
	RowsAccepted int64
}

// SearchFilter — разрешённые (allowlist) фильтры поиска и аналитики. Любые
// другие поля запроса отклоняются на уровне API. Все поля — только из данных,
// реально присутствующих в market.listings_history (см. ANALOG_SEARCH.md).
//
// Поля, которых нет в данных (year_built, condition, repair, purpose,
// communications, has_photos, person_type, статусы проекта), сознательно НЕ
// добавлены: фильтр, который всегда возвращает пустую выборку, вводил бы в
// заблуждение.
type SearchFilter struct {
	PropertyType string
	DealType     string // sale|rent (нормализованный) либо offer|transaction (совместимость с core)
	PriceKind    string
	RegionCode   string
	City         string
	District     string
	Address      string // подстрока адреса; street — алиас (в данных только address)
	Metro        string
	SourceCode   string
	Currency     string

	// Временные границы. Published* — по дате публикации объявления,
	// Observed* — по дате наблюдения (снимка), AsOf — дата оценки.
	// First/LastObserved* — по текущей витрине listing_lifecycle (см. chstore).
	ObservedFrom      *time.Time
	ObservedTo        *time.Time
	AsOf              *time.Time
	PublishedFrom     *time.Time
	PublishedTo       *time.Time
	FirstObservedFrom *time.Time
	FirstObservedTo   *time.Time
	LastObservedFrom  *time.Time
	LastObservedTo    *time.Time

	PriceMin       *decimal.Decimal
	PriceMax       *decimal.Decimal
	PricePerM2Min  *decimal.Decimal
	PricePerM2Max  *decimal.Decimal
	// PriceDeviationPct — ±% от опорной цены (subject.price, иначе середина
	// price_min/price_max). В SQL подставляется уже пересечением PriceMin/Max
	// (см. search.buildRequest), поле хранится для прозрачности/хеша курсора.
	PriceDeviationPct *float64
	AreaMin           *decimal.Decimal
	AreaMax           *decimal.Decimal
	AreaLivingMin     *decimal.Decimal
	AreaLivingMax     *decimal.Decimal
	AreaKitchenMin    *decimal.Decimal
	AreaKitchenMax    *decimal.Decimal

	RoomsMin       *int
	RoomsMax       *int
	FloorMin       *int
	FloorMax       *int
	FloorsTotalMin *int
	FloorsTotalMax *int
	WallMaterial   string // = attributes['Тип дома'] в данных; house_type — алиас
	MarketSegment  string // new|secondary|unknown|not_applicable (выводится из attributes)
	HasPriceChange *bool
	HasPriceCut    *bool

	Lat     *float64
	Lon     *float64
	RadiusM int
	LatMin  *float64
	LatMax  *float64
	LonMin  *float64
	LonMax  *float64

	OnlyActive   *bool
	HasCoords    *bool
	AreaValid    *bool
	QualityMin   *int
	HasAnomalies *bool

	// MinScore — пост-фильтр по итоговому score (0..1), не SQL-условие.
	MinScore *float64
}

// SearchRequest — запрос поиска (после проверки ACL).
type SearchRequest struct {
	Domain         string
	ScopeSelector  string // system | tenant | all (по умолчанию all)
	ScopeKeys      []string
	Filters        SearchFilter
	Sort           []string
	Limit          int
	Cursor         string
	CandidateLimit int
	AllowFuture    bool

	// SnapshotIngestedAt фиксирует срез данных для keyset-пагинации.
	SnapshotIngestedAt time.Time
}

// ScoreComponent — вклад одного признака в score. Компонент присутствует в
// Explanation всегда (даже если данных нет): Available=false, Value=0,
// Contribution=0, Detail содержит «нет данных» или «не применяется».
type ScoreComponent struct {
	Name         string   `json:"name"`
	Weight       float64  `json:"weight"`
	Value        float64  `json:"value"`
	Contribution float64  `json:"contribution"`
	Available    bool     `json:"available"`
	Detail       string   `json:"detail,omitempty"`
	DistanceM    *float64 `json:"distance_m,omitempty"`
}

// Explanation — объяснимое категорийно-зависимое ранжирование workflow-v1.
//
// Формула: score = Σ weight_i × value_i по критериям, где weight_i — доля
// критерия в профиле категории (сумма весов = 1 после нормализации), value_i ∈
// [0,1] — близость. Отсутствующий критерий получает value=0, Available=false и
// НЕ перераспределяет свой вес на другие критерии: иначе аналог без данных
// ранжировался бы выше аналога с известным несовпадением. Coverage — сумма
// весов критериев с данными (0..1); Missing — имена критериев без данных.
type Explanation struct {
	AlgorithmVersion string             `json:"algorithm_version"`
	Score            float64            `json:"score"`
	Profile          string             `json:"profile"`  // профиль весов: apartment|house|land|commercial|room|garage|other
	Coverage         float64            `json:"coverage"` // доля веса критериев с данными, 0..1
	Weights          map[string]float64 `json:"weights"`
	Components       []ScoreComponent   `json:"components"`
	GeoMode          string             `json:"geo_mode"`             // exact | unavailable
	AreaMode         string             `json:"area_mode"`            // exact | unavailable
	RoomsMode        string             `json:"rooms_mode,omitempty"` // exact | unavailable
	Missing          []string           `json:"missing,omitempty"`    // критерии без данных
}

// MapCell — серверный агрегат H3-ячейки для карты аналогов.
type MapCell struct {
	Key             string   `json:"key"` // H3 index (decimal string)
	Lat             float64  `json:"lat"` // центр ячейки
	Lon             float64  `json:"lon"` // центр ячейки
	Count           int64    `json:"count"`
	MedianPrice     *float64 `json:"median_price"`
	MedianUnitPrice *float64 `json:"median_unit_price"`
	P25UnitPrice    *float64 `json:"p25_unit_price"`
	P75UnitPrice    *float64 `json:"p75_unit_price"`
}

// MapBounds — границы возвращённых ячеек (по их центрам).
type MapBounds struct {
	MinLat float64 `json:"min_lat"`
	MaxLat float64 `json:"max_lat"`
	MinLon float64 `json:"min_lon"`
	MaxLon float64 `json:"max_lon"`
}

// MapAggregate — результат серверной агрегации для карты аналогов (chstore).
type MapAggregate struct {
	Resolution int
	Cells      []MapCell
	Total      int64
	TotalCells int
	Truncated  bool
	Bounds     *MapBounds
}

// SearchHit — одно найденное наблюдение с оценкой.
type SearchHit struct {
	Observation Observation
	Score       float64
	DistanceM   *float64
	Explanation Explanation
}

// SearchResult — страница результатов.
type SearchResult struct {
	Items           []SearchHit
	NextCursor      string
	WatermarkAt     time.Time
	SnapshotAt      time.Time
	AlgorithmVer    string
	Truncated       bool
	TotalCandidates int
}

// AnalyticsFilters — те же allowlist-фильтры аналитики.
type AnalyticsFilter = SearchFilter

// AnalyticsRequest — запрос аналитики.
type AnalyticsRequest struct {
	Domain             string
	ScopeKeys          []string
	Filters            AnalyticsFilter
	Metrics            []string
	QuantileMethod     string // exact | approximate
	SnapshotIngestedAt time.Time
}

// AnalyticsResult — агрегаты; при пустой выборке все значения nil, empty=true.
type AnalyticsResult struct {
	Count          int64
	UniqueListings int64
	MedianPrice    *decimal.Decimal
	MedianPPM      *decimal.Decimal
	P25            *decimal.Decimal
	P75            *decimal.Decimal
	QuantileMethod string
	Currency       string
	Currencies     map[string]int64
	Period         *Period
	WatermarkAt    time.Time
	SnapshotAt     time.Time
	Empty          bool
	Method         string
	TotalPrice     *decimal.Decimal
}

// Period — фактический период выборки.
type Period struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// DatasetExport — версионированный ML-датасет (Parquet + манифест).
type DatasetExport struct {
	ID                   uuid.UUID
	TenantID             uuid.UUID
	ScopeKeys            []string
	Domain               string
	RequestedBy          uuid.UUID
	Status               string
	Filters              map[string]any
	Cutoff               *time.Time
	FeatureSchemaVersion int
	SchemaJSON           map[string]any
	Rows                 int64
	Bytes                int64
	Key                  string
	SHA256               string
	ManifestKey          string
	ManifestSHA256       string
	ErrorCode            string
	ErrorDetail          string
	CreatedAt            time.Time
	FinishedAt           *time.Time
}

// DatasetStatuses.
const (
	DatasetQueued  = "queued"
	DatasetRunning = "running"
	DatasetReady   = "ready"
	DatasetFailed  = "failed"
)

// RowsPerSecond вычисляет скорость импорта (для метрик/ответа).
func RowsPerSecond(rows int64, d time.Duration) float64 {
	if d <= 0 || rows <= 0 {
		return 0
	}
	return float64(rows) / d.Seconds()
}

// FormatInt безопасно форматирует int64.
func FormatInt(v int64) string { return strconv.FormatInt(v, 10) }
