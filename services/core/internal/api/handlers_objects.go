package api

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
	"ocenka/services/core/internal/store"
)

// ------------------------------------------------------- карточка объекта

func coreNum(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case string:
		var f float64
		if _, err := fmt.Sscanf(strings.ReplaceAll(strings.TrimSpace(x), ",", "."), "%g", &f); err == nil {
			return f, true
		}
	}
	return 0, false
}

func coreHaversine(lat1, lon1, lat2, lon2 float64) float64 {
	const R = 6371000.0
	rad := func(d float64) float64 { return d * math.Pi / 180 }
	dLat := rad(lat2 - lat1)
	dLon := rad(lon2 - lon1)
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(rad(lat1))*math.Cos(rad(lat2))*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * R * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

func analogForObject(items []store.Comparable, observationID, listingID string) *store.Comparable {
	for i := range items {
		c := &items[i]
		if observationID != "" && c.ObservationID != nil && *c.ObservationID == observationID {
			return c
		}
		if listingID != "" {
			if lid, ok := c.Snapshot["listing_id"].(string); ok && lid == listingID {
				return c
			}
		}
	}
	return nil
}

func analogBrief(c *store.Comparable) map[string]any {
	if c == nil {
		return nil
	}
	out := map[string]any{
		"id": c.ID, "status": c.Status, "selection_reason": c.SelectionReason,
		"created_at": c.CreatedAt,
	}
	if c.Score != nil {
		out["score"] = *c.Score
	}
	if c.Rank != nil {
		out["rank"] = *c.Rank
	}
	if c.ApprovedAt != nil {
		out["approved_at"] = *c.ApprovedAt
	}
	return out
}

// handleProjectObject — GET /projects/{id}/objects/{object_id}: карточка
// объекта из market + проектный контекст (статус аналога, расстояние до
// объекта оценки, ревизия проекта). Только чтение.
func (s *Server) handleProjectObject(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	objectID := strings.TrimSpace(r.PathValue("object_id"))
	if objectID == "" {
		s.fail(w, r, httpx.BadRequest("invalid_object_id", "Не указан идентификатор объекта"))
		return
	}
	var card map[string]any
	if err := s.market.GetJSON(r.Context(), p, "/internal/v1/objects/"+url.PathEscape(objectID), r.URL.Query(), &card); err != nil {
		s.fail(w, r, err)
		return
	}
	revision, assetLat, assetLon, gerr := s.store.ProjectAssetGeom(r.Context(), p, projectID)
	if gerr != nil {
		s.fail(w, r, gerr)
		return
	}
	card["project"] = map[string]any{"id": projectID, "revision": revision}
	// Проектный контекст: статус аналога и расстояние до объекта оценки.
	items, lerr := s.store.ListComparables(r.Context(), p, projectID, store.RequestMeta{})
	if lerr == nil {
		observationID, listingID := "", ""
		if obj, ok := card["object"].(map[string]any); ok {
			observationID, _ = obj["observation_id"].(string)
			listingID, _ = obj["listing_id"].(string)
		}
		analog := analogForObject(items, observationID, listingID)
		if analog != nil {
			card["analog"] = analogBrief(analog)
		} else {
			card["analog"] = nil
		}
		if assetLat != nil && assetLon != nil {
			if obj, ok := card["object"].(map[string]any); ok {
				if lat, ok1 := coreNum(obj["lat"]); ok1 {
					if lon, ok2 := coreNum(obj["lon"]); ok2 {
						card["distance_m"] = math.Round(coreHaversine(*assetLat, *assetLon, lat, lon)*10) / 10
					}
				}
			}
		}
	} else {
		card["analog"] = nil
	}
	respond(w, http.StatusOK, card)
}

// handleProjectObjectsBatch — POST /projects/{id}/objects/batch: краткие
// данные для карточек/таблицы поиска + статус рассмотрения в проекте.
func (s *Server) handleProjectObjectsBatch(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		IDs   []string `json:"ids"`
		Limit int      `json:"limit,omitempty"`
	}
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(in.IDs) == 0 {
		respond(w, http.StatusOK, map[string]any{"items": []any{}, "missing": []string{}})
		return
	}
	var out map[string]any
	if err := s.market.PostJSON(r.Context(), p, "/internal/v1/objects/batch",
		map[string]any{"ids": in.IDs, "limit": in.Limit}, &out); err != nil {
		s.fail(w, r, err)
		return
	}
	items, _ := out["items"].([]any)
	if comps, lerr := s.store.ListComparables(r.Context(), p, projectID, store.RequestMeta{}); lerr == nil {
		byListing := map[string]*store.Comparable{}
		byObs := map[string]*store.Comparable{}
		for i := range comps {
			c := &comps[i]
			if lid, ok := c.Snapshot["listing_id"].(string); ok && lid != "" {
				byListing[lid] = c
			}
			if c.ObservationID != nil && *c.ObservationID != "" {
				byObs[*c.ObservationID] = c
			}
		}
		for _, raw := range items {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			lid, _ := item["listing_id"].(string)
			obs, _ := item["observation_id"].(string)
			var analog *store.Comparable
			if c := byListing[lid]; c != nil {
				analog = c
			} else if obs != "" {
				analog = byObs[obs]
			}
			if analog != nil {
				item["analog_status"] = analog.Status
				item["analog_id"] = analog.ID
			}
			if _, ok := item["observation_id"]; !ok {
				item["observation_id"] = ""
			}
		}
	}
	respond(w, http.StatusOK, out)
}

// handleCreateComparableFromObject — POST /projects/{id}/comparables/from-object:
// добавляет объект из локальной базы в аналоги проекта (proposed), формируя
// снимок из карточки market (не доверяя снимку от клиента).
func (s *Server) handleCreateComparableFromObject(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		ListingID        string `json:"listing_id"`
		ObservationID    string `json:"observation_id"`
		SelectionReason  string `json:"selection_reason"`
		ExpectedRevision *int   `json:"expected_revision,omitempty"`
	}
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rev, err := ifMatchRevision(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rev != nil {
		in.ExpectedRevision = rev
	}
	ref := strings.TrimSpace(in.ListingID)
	if ref == "" && in.ObservationID != "" {
		ref = "obs:" + in.ObservationID
	}
	if ref == "" {
		s.fail(w, r, httpx.Unprocessable("object_required", "Укажите listing_id или observation_id",
			[]httpx.FieldError{{Field: "listing_id", Code: "required", Message: "Нужен идентификатор объекта"}}))
		return
	}
	var card map[string]any
	if err := s.market.GetJSON(r.Context(), p, "/internal/v1/objects/"+url.PathEscape(ref), nil, &card); err != nil {
		s.fail(w, r, err)
		return
	}
	obj, ok := card["object"].(map[string]any)
	if !ok || len(obj) == 0 {
		s.fail(w, r, httpx.New(http.StatusBadGateway, "upstream_invalid_response", "market вернул карточку без объекта"))
		return
	}
	observationID, _ := obj["observation_id"].(string)
	if observationID == "" {
		observationID = in.ObservationID
	}
	listingID, _ := obj["listing_id"].(string)
	if listingID == "" {
		listingID = in.ListingID
	}
	if observationID == "" {
		s.fail(w, r, httpx.Unprocessable("observation_missing", "В карточке объекта нет observation_id — добавление невозможно", nil))
		return
	}
	// Снимок для расчёта/сравнения: только проверенные поля карточки.
	keys := []string{
		"listing_id", "observation_id", "source_code", "source_url", "title",
		"price", "price_per_m2", "currency", "area_m2", "deal_type", "property_type",
		"category", "address", "region", "city", "district", "lat", "lon",
		"rooms", "floor", "floors_total", "year_built", "wall_material", "condition",
		"published_at", "observed_at", "is_active", "unit_price", "price_unit",
	}
	snapshot := map[string]any{
		"source":     "market",
		"added_from": "object_card",
	}
	for _, k := range keys {
		if v, ok := obj[k]; ok && v != nil {
			snapshot[k] = v
		}
	}
	if src, _ := obj["source_code"].(string); src != "" {
		snapshot["source"] = src
	}
	if photos, ok := obj["photos"].([]any); ok && len(photos) > 0 {
		if first, ok := photos[0].(string); ok {
			snapshot["main_photo"] = first
		}
	}
	reason := strings.TrimSpace(in.SelectionReason)
	if reason == "" {
		reason = "Выбран оценщиком из локальной базы объявлений"
	}
	source, _ := snapshot["source"].(string)
	comp, err := s.store.CreateComparable(r.Context(), p, projectID, domain.ComparableCreateInput{
		ObservationID: observationID, SelectionReason: reason, Snapshot: snapshot,
		ExpectedRevision: in.ExpectedRevision,
	}, meta)
	if err != nil {
		s.failRevisionAware(w, r, err, in.ExpectedRevision != nil)
		return
	}
	// source_url/observed_at уже извлечены store.CreateComparable из snapshot.
	_ = source
	respond(w, http.StatusCreated, comp)
}

var _ = time.RFC3339
var _ = uuid.Nil
