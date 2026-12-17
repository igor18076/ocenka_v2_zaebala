// Обработка команды comparables.search.requested.v1.
//
// Core публикует команду с параметрами объекта оценки, Market выполняет поиск
// по опубликованным наблюдениям (тот же каскад, что и /internal/v1/search) и
// публикует comparables.found.v1 с кандидатами и объяснимым score.
// Сообщение содержит только параметры поиска, не весь рынок.
package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"ocenka/libs/go/evt"
	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/search"
)

// comparablesSearchPayload — payload comparables.search.requested.v1
// (contracts/events/messages.v1.schema.json, ComparablesSearchRequested).
type comparablesSearchPayload struct {
	SearchID string `json:"search_id"`
	Asset    struct {
		Kind          string   `json:"kind"`
		AreaM2        string   `json:"area_m2"`
		RegionCode    string   `json:"region_code"`
		City          string   `json:"city"`
		Lat           *float64 `json:"lat"`
		Lon           *float64 `json:"lon"`
		ValuationDate string   `json:"valuation_date"`
		Rooms         *int     `json:"rooms"`
		Floor         *int     `json:"floor"`
		FloorsTotal   *int     `json:"floors_total"`
		YearBuilt     *int     `json:"year_built"`
		WallMaterial  string   `json:"wall_material"`
		Condition     string   `json:"condition"`
	} `json:"asset"`
	Filters struct {
		PriceMin *string `json:"price_min"`
		PriceMax *string `json:"price_max"`
		AreaMin  *string `json:"area_min"`
		AreaMax  *string `json:"area_max"`
		DealType *string `json:"deal_type"`
		RadiusM  *int    `json:"radius_m"`
		Limit    *int    `json:"limit"`
	} `json:"filters"`
	AllowFutureObservations bool `json:"allow_future_observations"`
}

// comparablesFoundPayload — payload comparables.found.v1.
type comparablesFoundPayload struct {
	SearchID       string             `json:"search_id"`
	WatermarkAt    string             `json:"watermark_at"`
	AlgorithmLevel string             `json:"algorithm_version"`
	Candidates     []candidatePayload `json:"candidates"`
}

type candidatePayload struct {
	ObservationID string          `json:"observation_id"`
	ListingID     string          `json:"listing_id"`
	Source        string          `json:"source"`
	SourceURL     string          `json:"source_url,omitempty"`
	ObservedAt    string          `json:"observed_at"`
	Price         *string         `json:"price,omitempty"`
	Currency      string          `json:"currency,omitempty"`
	PriceKind     string          `json:"price_kind,omitempty"`
	DealType      string          `json:"deal_type,omitempty"`
	AreaM2        *string         `json:"area_m2,omitempty"`
	PricePerM2    *string         `json:"price_per_m2,omitempty"`
	Address       string          `json:"address,omitempty"`
	DistanceM     *float64        `json:"distance_m,omitempty"`
	Score         float64         `json:"score"`
	Explanation   json.RawMessage `json:"explanation,omitempty"`
	// Характеристики объекта-аналога для автоматического подбора и проверки:
	// rooms/floor/floors_total/year_built/wall_material/condition + quality.
	Rooms        *int     `json:"rooms,omitempty"`
	Floor        *int     `json:"floor,omitempty"`
	FloorsTotal  *int     `json:"floors_total,omitempty"`
	YearBuilt    *int     `json:"year_built,omitempty"`
	WallMaterial string   `json:"wall_material,omitempty"`
	Condition    string   `json:"condition,omitempty"`
	QualityScore *int     `json:"quality_score,omitempty"`
	QualityFlags []string `json:"quality_flags,omitempty"`
}

func decPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.String()
	return &s
}

// handleComparablesSearch выполняет поиск и публикует результат.
func (c *Consumer) handleComparablesSearch(ctx context.Context, env evt.Envelope) error {
	if c.Search == nil {
		return fmt.Errorf("search service is not configured")
	}
	var payload comparablesSearchPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("decode comparables.search.requested payload: %w", err)
	}
	searchID, err := uuid.Parse(payload.SearchID)
	if err != nil {
		return fmt.Errorf("invalid search_id: %w", err)
	}
	tenantID, err := uuid.Parse(env.TenantID)
	if err != nil {
		return fmt.Errorf("message has no valid tenant_id: %w", err)
	}

	limit := 20
	if payload.Filters.Limit != nil && *payload.Filters.Limit > 0 {
		limit = *payload.Filters.Limit
	}
	if limit > 200 {
		limit = 200
	}

	req := search.Request{
		Domain:      "real_estate",
		Scope:       "all",
		Limit:       limit,
		AllowFuture: payload.AllowFutureObservations,
	}
	// Объект оценки: параметры ранжирования (а не фильтр).
	subject := &search.SubjectInput{
		Lat: payload.Asset.Lat,
		Lon: payload.Asset.Lon,
	}
	if payload.Asset.AreaM2 != "" {
		if d, err := decimal.NewFromString(payload.Asset.AreaM2); err == nil {
			subject.AreaM2 = &d
		}
	}
	if payload.Asset.Kind != "" {
		kind := payload.Asset.Kind
		subject.PropertyType = &kind
	}
	if payload.Asset.Rooms != nil {
		subject.Rooms = payload.Asset.Rooms
	}
	if payload.Filters.RadiusM != nil {
		r := *payload.Filters.RadiusM
		subject.RadiusM = &r
	}
	req.Subject = subject

	// Фильтры-кандидаты: тип, регион, город, диапазоны цены/площади.
	// Словарь core (asset.kind) отличается от нормализованного словаря рынка
	// (residential_house → house), поэтому тип приводится к каноническому виду.
	if kind := marketPropertyType(payload.Asset.Kind); kind != "" {
		req.Filters.PropertyType = &kind
	}
	// region_code в контракте — код территории. Core может передать
	// человекочитаемое название региона; такое значение не является кодом и
	// фильтром не применяется (иначе выдача всегда пустая).
	if isRegionCode(payload.Asset.RegionCode) {
		region := payload.Asset.RegionCode
		req.Filters.RegionCode = &region
	}
	if payload.Asset.City != "" {
		city := payload.Asset.City
		req.Filters.City = &city
	}
	// Тип сделки обязателен: без него в аналоги попадают аренда и продажа
	// одновременно (цена аренды в месяц искажает сравнительный подход).
	// Если фильтр не передан — по умолчанию sale (см. также core).
	dealType := "sale"
	if payload.Filters.DealType != nil && strings.TrimSpace(*payload.Filters.DealType) != "" {
		dealType = strings.TrimSpace(*payload.Filters.DealType)
	}
	req.Filters.DealType = &dealType
	if payload.Filters.PriceMin != nil {
		if d, err := decimal.NewFromString(*payload.Filters.PriceMin); err == nil {
			req.Filters.PriceMin = &d
		}
	}
	if payload.Filters.PriceMax != nil {
		if d, err := decimal.NewFromString(*payload.Filters.PriceMax); err == nil {
			req.Filters.PriceMax = &d
		}
	}
	if payload.Filters.AreaMin != nil {
		if d, err := decimal.NewFromString(*payload.Filters.AreaMin); err == nil {
			req.Filters.AreaMin = &d
		}
	}
	if payload.Filters.AreaMax != nil {
		if d, err := decimal.NewFromString(*payload.Filters.AreaMax); err == nil {
			req.Filters.AreaMax = &d
		}
	}
	// Дата оценки: по умолчанию не использовать будущие наблюдения.
	if !payload.AllowFutureObservations && payload.Asset.ValuationDate != "" {
		if t, err := time.Parse("2006-01-02", payload.Asset.ValuationDate); err == nil {
			asOf := t.AddDate(0, 0, 1).UTC() // включая весь день оценки
			req.Filters.AsOf = &asOf
		}
	}

	res, err := c.Search.Search(ctx, tenantID, nil, req)
	if err != nil {
		return fmt.Errorf("comparables search: %w", err)
	}

	found := comparablesFoundPayload{
		SearchID:       searchID.String(),
		WatermarkAt:    res.WatermarkAt.UTC().Format(time.RFC3339Nano),
		AlgorithmLevel: res.AlgorithmVer,
		Candidates:     make([]candidatePayload, 0, len(res.Items)),
	}
	for _, hit := range res.Items {
		found.Candidates = append(found.Candidates, candidateFromHit(hit.Observation, hit))
	}

	// Результат поиска — не доменное изменение, поэтому публикуем напрямую
	// (без outbox): повторная доставка команды безопасна, а core
	// дедуплицирует по message_id.
	if c.Pub == nil {
		return fmt.Errorf("publisher is not configured")
	}
	out, err := evt.New("comparables.found.v1", found,
		evt.WithTenant(tenantID),
		evt.WithCorrelation(uuidOrNil(env.CorrelationID), uuidOrNil(env.MessageID), ""),
	)
	if err != nil {
		return err
	}
	if env.ProjectID != "" {
		if pid, err := uuid.Parse(env.ProjectID); err == nil {
			var rev int64
			if env.ProjectRevision > 0 {
				rev = env.ProjectRevision
			}
			evt.WithProject(pid, rev)(&out)
		}
	}
	if env.JobID != "" {
		if jid, err := uuid.Parse(env.JobID); err == nil {
			evt.WithJob(jid)(&out)
		}
	}
	if err := c.Pub.Publish(ctx, evt.EventsExchange, "comparables.found.v1", out); err != nil {
		return fmt.Errorf("publish comparables.found: %w", err)
	}
	c.Log.Info("comparables search completed",
		"search_id", searchID, "candidates", len(found.Candidates), "algorithm", res.AlgorithmVer)
	return nil
}

// candidateFromHit преобразует наблюдение и результат ранжирования в
// кандидата события comparables.found.v1. Вынесено отдельно для unit-теста
// полноты характеристик (rooms/floor/...), которые нужны для автоматического
// подбора и проверки аналогов в Core.
func candidateFromHit(o domain.Observation, hit domain.SearchHit) candidatePayload {
	explanation, _ := json.Marshal(hit.Explanation)
	qualityScore := o.QualityScore
	var qualityFlags []string
	if len(o.QualityFlags) > 0 {
		qualityFlags = append([]string(nil), o.QualityFlags...)
	}
	return candidatePayload{
		ObservationID: o.ObservationID,
		ListingID:     o.ListingID,
		Source:        o.SourceCode,
		SourceURL:     o.SourceURL,
		ObservedAt:    o.ObservedAt.UTC().Format(time.RFC3339Nano),
		Price:         decPtr(o.Price),
		Currency:      o.Currency,
		PriceKind:     o.PriceKind,
		DealType:      o.DealType,
		AreaM2:        decPtr(o.AreaM2),
		PricePerM2:    decPtr(o.PricePerM2),
		Address:       o.Address,
		DistanceM:     hit.DistanceM,
		Score:         hit.Score,
		Explanation:   explanation,
		Rooms:         o.Rooms,
		Floor:         o.Floor,
		FloorsTotal:   o.FloorsTotal,
		YearBuilt:     o.YearBuilt,
		WallMaterial:  o.WallMaterial,
		Condition:     o.Condition,
		QualityScore:  &qualityScore,
		QualityFlags:  qualityFlags,
	}
}

func uuidOrNil(raw string) uuid.UUID {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil
	}
	return id
}

// marketPropertyType приводит тип объекта из контракта core к словарю рынка.
func marketPropertyType(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "residential_house", "house", "cottage", "townhouse":
		return "house"
	case "apartment", "flat":
		return "apartment"
	case "commercial", "office", "retail":
		return "commercial"
	case "land", "land_plot":
		return "land"
	case "":
		return ""
	default:
		return strings.ToLower(strings.TrimSpace(kind))
	}
}

// isRegionCode отличает код территории (например SYN-01, RU-MOW, 77) от
// названия региона («Московская область»), которое фильтром быть не может.
func isRegionCode(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 16 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == ':':
		default:
			return false
		}
	}
	return true
}
