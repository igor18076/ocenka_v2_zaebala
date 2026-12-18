// Package objectcard — сборка карточки объекта недвижимости из локальных
// данных Market: PostgreSQL (ads_listings / ads_versions / ads_actual_checks)
// и точечных чтений ClickHouse (listings_history). Пакет не обращается к
// внешним API и не скачивает фотографии: изображения передаются только URL.
//
// Здесь живут доменные типы и чистые функции (разбор raw, история, изменения,
// эвристика дублей, форматирование DTO), чтобы их можно было тестировать без
// БД. Доступ к БД — в pgstore/object_card.go и chstore/object_card.go,
// HTTP-оркестрация — в api/object_card.go.
package objectcard

import "time"

// PhotoPolicy и Disclaimer попадают в meta каждой карточки.
const (
	PhotoPolicy = "Только ссылки на изображения источника (raw.images[].imgurl); " +
		"сервис не скачивает, не проксирует и не кэширует файлы. " +
		"Доступность и права на изображения определяются источником."
	Disclaimer = "Данные собраны из локальной базы объявлений и носят справочный характер. " +
		"Исчезновение объявления из выдачи, отсутствие проверки актуальности или флаг is_active " +
		"не означают продажу или снятие объекта с публикации; цена и характеристики могли измениться. " +
		"Карточка не является отчётом об оценке."
)

// Listing — строка ads_listings (+ код источника из ads_sources).
type Listing struct {
	ID                string
	SourceID          int
	SourceCode        string // код из ads_sources, например "avito"
	Avitoid           string
	FirstSeenAt       time.Time
	LastSeenAt        time.Time
	LastCheckAt       *time.Time
	IsActual          *bool
	CurrentVersionID  *string
	CurrentObservedAt *time.Time
	UpdatedAt         time.Time
	// ExtrasCount — число внутримесячных снимков в ads_version_extras (тот же
	// запрос, что и listing: коррелированный count по индексу).
	ExtrasCount int
}

// Version — каноническая версия объявления из PostgreSQL ads_versions.
// Raw заполняется только для последней версии (история читается без raw,
// чтобы не тянуть тяжёлые JSONB по всем месяцам).
type Version struct {
	ID                   string
	SourceID             int
	Avitoid              string
	ListingID            string
	VersionMonth         time.Time
	ObservedAt           time.Time
	SourceCreatedAt      *time.Time
	SourceUpdatedAt      *time.Time
	CategoryID           *int
	Cat1ID               *int
	Cat2ID               *int
	PropertyType         string
	DealType             string
	PriceKind            string
	Price                *string
	Currency             string
	PriceMetric          string
	PricePerM2           *string
	AreaM2               *string
	Rooms                *int
	Floor                *int
	FloorsTotal          *int
	YearBuilt            *int
	Title                string
	Description          string
	URL                  string
	Region               string
	City                 string
	District             string
	Address              string
	Metro                string
	Lat                  *float64
	Lon                  *float64
	APIIsActual          *int
	QualityScore         int
	QualityFlags         []string
	Raw                  []byte
	RawSHA256            string
	NormalizationVersion int
}

// ActualCheck — строка ads_actual_checks (результат проверки актуальности).
type ActualCheck struct {
	CheckedAt time.Time
	IsActual  bool
	APITime   string
}

// CHObservation — точечная строка ClickHouse listings_history (FINAL) для
// одного observation_id. Используется для нормализованных wall_material /
// condition / attributes и как источник observation_id при входе по нему.
type CHObservation struct {
	ObservationID string
	ListingID     string
	ObservedAt    time.Time
	PublishedAt   *time.Time
	SourceCode    string
	SourceURL     string
	PropertyType  string
	DealType      string
	Price         *string
	Currency      string
	PricePerM2    *string
	AreaM2        *string
	Rooms         *int
	Floor         *int
	FloorsTotal   *int
	YearBuilt     *int
	WallMaterial  string
	Condition     string
	IsActive      bool
	QualityFlags  []string
	Description   string
	Attributes    map[string]string
	Address       string
	RegionCode    string
	City          string
	District      string
	Lat           *float64
	Lon           *float64
}

// DuplicateCandidate — кандидат в потенциальные дубли из PG (ads_listings +
// текущая версия ads_versions), уже отфильтрованный по городу/типу/сделке и
// диапазону площади.
type DuplicateCandidate struct {
	ListingID  string
	SourceID   int
	Avitoid    string
	SourceCode string
	Title      string
	Price      *string
	AreaM2     *string
	Rooms      *int
	Floor      *int
	Address    string
	Lat        *float64
	Lon        *float64
	ObservedAt time.Time
	IsActual   *bool
}

// BatchRow — строка для краткой карточки (POST /internal/v1/objects/batch).
type BatchRow struct {
	SourceID     int
	Avitoid      string
	SourceCode   string
	Title        string
	Price        *string
	PricePerM2   *string
	AreaM2       *string
	Rooms        *int
	Floor        *int
	Address      string
	Region       string
	City         string
	District     string
	Lat          *float64
	Lon          *float64
	SourceURL    string
	PublishedAt  *time.Time
	ObservedAt   time.Time
	IsActual     *bool
	APIIsActual  *int
	MainPhoto    *string
	PhotoCount   int
	PropertyType string
	DealType     string
}

// ---- JSON DTO карточки ----

// Card — ответ GET /internal/v1/objects/{id}.
type Card struct {
	Object       Object        `json:"object"`
	History      []HistoryItem `json:"history"`
	PriceHistory []PricePoint  `json:"price_history"`
	Changes      []Change      `json:"changes"`
	Actuality    Actuality     `json:"actuality"`
	Duplicates   []Duplicate   `json:"duplicates"`
	Meta         Meta          `json:"meta"`
}

// Attribute — человекочитаемый параметр объекта.
type Attribute struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Group string `json:"group,omitempty"`
}

// Param — пара ключ-значение полного списка параметров.
type Param struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Object — основная часть карточки (последняя версия объявления).
type Object struct {
	ListingID        string      `json:"listing_id"`
	ObservationID    string      `json:"observation_id"`
	SourceCode       string      `json:"source_code"`
	SourceURL        string      `json:"source_url"`
	Title            string      `json:"title"`
	Description      string      `json:"description"`
	Price            *string     `json:"price"`
	PricePerM2       *string     `json:"price_per_m2"`
	UnitPrice        *string     `json:"unit_price"`
	PriceUnit        string      `json:"price_unit"`
	Currency         string      `json:"currency"`
	PropertyType     string      `json:"property_type"`
	DealType         string      `json:"deal_type"`
	RentPeriod       string      `json:"rent_period"`
	Category         string      `json:"category"`
	Address          string      `json:"address"`
	Region           string      `json:"region"`
	City             string      `json:"city"`
	District         string      `json:"district"`
	Lat              *float64    `json:"lat"`
	Lon              *float64    `json:"lon"`
	PublishedAt      *string     `json:"published_at"`
	ObservedAt       string      `json:"observed_at"`
	UpdatedAt        string      `json:"updated_at"`
	IsActive         *bool       `json:"is_active"`
	LastCheckedAt    *string     `json:"last_checked_at"`
	Floor            *int        `json:"floor"`
	FloorsTotal      *int        `json:"floors_total"`
	Rooms            *int        `json:"rooms"`
	AreaM2           *string     `json:"area_m2"`
	YearBuilt        *int        `json:"year_built"`
	WallMaterial     string      `json:"wall_material"`
	Condition        string      `json:"condition"`
	Photos           []string    `json:"photos"`
	Attributes       []Attribute `json:"attributes"`
	AdditionalParams []Param     `json:"additional_params"`
}

// HistoryItem — версия объявления в истории.
type HistoryItem struct {
	ObservationID string  `json:"observation_id"`
	ObservedAt    string  `json:"observed_at"`
	Price         *string `json:"price"`
	AreaM2        *string `json:"area_m2"`
	Rooms         *int    `json:"rooms"`
	Floor         *int    `json:"floor"`
	Title         string  `json:"title"`
	Address       string  `json:"address"`
	IsActive      *bool   `json:"is_active"`
	SourceURL     string  `json:"source_url"`
}

// PricePoint — точка истории цены (только изменения, подряд идущие дубли
// одинаковой цены схлопнуты).
type PricePoint struct {
	Date       string  `json:"date"`
	Price      *string `json:"price"`
	PricePerM2 *string `json:"price_per_m2"`
}

// Change — изменение характеристики между соседними версиями.
// Числовые значения передаются строками (как и остальные Decimal-поля Market).
type Change struct {
	Field      string  `json:"field"`
	From       *string `json:"from"`
	To         *string `json:"to"`
	ObservedAt string  `json:"observed_at"`
}

// Actuality — актуальность объявления и история проверок.
type Actuality struct {
	IsActive      *bool       `json:"is_active"`
	Status        string      `json:"status"`
	LastCheckedAt *string     `json:"last_checked_at"`
	Source        string      `json:"source"`
	Note          string      `json:"note"`
	Checks        []CheckItem `json:"checks"`
}

// CheckItem — одна проверка актуальности.
type CheckItem struct {
	CheckedAt string `json:"checked_at"`
	IsActual  bool   `json:"is_actual"`
}

// Duplicate — потенциальный дубль объявления (эвристика, не подтверждение).
type Duplicate struct {
	ListingID  string   `json:"listing_id"`
	Title      string   `json:"title"`
	Price      *string  `json:"price"`
	AreaM2     *string  `json:"area_m2"`
	Rooms      *int     `json:"rooms"`
	Address    string   `json:"address"`
	SourceCode string   `json:"source_code"`
	DistanceM  *float64 `json:"distance_m"`
	Reason     string   `json:"reason"`
	Score      float64  `json:"score"`
}

// Meta — служебные поля карточки.
type Meta struct {
	FetchedAt       string      `json:"fetched_at"`
	DataSources     []string    `json:"data_sources"`
	Warnings        []string    `json:"warnings"`
	PhotoPolicy     string      `json:"photo_policy"`
	Disclaimer      string      `json:"disclaimer"`
	FirstObservedAt *string     `json:"first_observed_at"`
	LastObservedAt  *string     `json:"last_observed_at"`
	VersionsCount   int         `json:"versions_count"`
	RequestedID     string      `json:"requested_id"`
	ResolvedBy      string      `json:"resolved_by"`
	PriceStats      *PriceStats `json:"price_stats,omitempty"`
}

// BatchRequest — тело POST /internal/v1/objects/batch.
type BatchRequest struct {
	IDs   []string `json:"ids"`
	Limit int      `json:"limit,omitempty"`
}

// BatchResponse — ответ POST /internal/v1/objects/batch.
type BatchResponse struct {
	Items       []BatchItem `json:"items"`
	Missing     []string    `json:"missing"`
	Truncated   bool        `json:"truncated,omitempty"`
	Unprocessed []string    `json:"unprocessed,omitempty"`
}

// BatchItem — краткая карточка для таблицы поиска.
type BatchItem struct {
	ListingID    string   `json:"listing_id"`
	Title        string   `json:"title"`
	Price        *string  `json:"price"`
	PricePerM2   *string  `json:"price_per_m2"`
	AreaM2       *string  `json:"area_m2"`
	Rooms        *int     `json:"rooms"`
	Floor        *int     `json:"floor"`
	Address      string   `json:"address"`
	Region       string   `json:"region"`
	City         string   `json:"city"`
	District     string   `json:"district"`
	Lat          *float64 `json:"lat"`
	Lon          *float64 `json:"lon"`
	SourceCode   string   `json:"source_code"`
	SourceURL    string   `json:"source_url"`
	PublishedAt  *string  `json:"published_at"`
	ObservedAt   string   `json:"observed_at"`
	IsActive     *bool    `json:"is_active"`
	MainPhoto    *string  `json:"main_photo"`
	PhotoCount   int      `json:"photo_count"`
	PropertyType string   `json:"property_type"`
	DealType     string   `json:"deal_type"`
}

// Input — всё, что нужно чистой сборке карточки (собирается API-слоем).
type Input struct {
	RequestedID string
	ResolvedBy  string
	Listing     Listing
	Latest      Version
	History     []Version
	ExtrasCount int
	Checks      []ActualCheck
	CH          *CHObservation
	// CHRequested — клиент запросил CH-обогащение (include_ch=1); CH=nil при
	// этом означает, что обогащение не получено (причина — в warnings от API).
	CHRequested         bool
	Duplicates          []DuplicateCandidate
	DuplicatesChecked   bool
	DuplicateSkipReason string
	FetchedAt           time.Time
	Warnings            []string
	DataSources         []string
}
