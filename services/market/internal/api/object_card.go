package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ocenka/libs/go/httpx"
	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/objectcard"
	"ocenka/services/market/internal/pgstore"
)

// cardCHTimeout — необязательное CH-обогащение (include_ch=1). Замеры
// 18.12.2026: listings_history FINAL по observation_id — 1,27–2,07 с (не
// используем); без FINAL, ORDER BY observed_at DESC, ingested_at DESC LIMIT 1 —
// ~35 мс. Таймаут 150 мс: при превышении карточка остаётся PG-only с пометкой.
const cardCHTimeout = 150 * time.Millisecond

// cardDuplicateTimeout — эвристика дублей ограничена по времени; при
// превышении карточка возвращается без дублей и с пометкой в warnings.
// Быстрый индексный запрос (два скана по 40 записей) прогрето ~1 мс;
// 150 мс — запас на холодный HDD/нагрузку backfill.
const cardDuplicateTimeout = 150 * time.Millisecond

// cardDuplicateExact / cardDuplicateNear — пул кандидатов в дубли:
// 8 с ровно той же площадью (по близости цены) + по 4 ближайших ниже/выше.
// Итого ≤16 version-PK lookups.
//
// Замер на 20 свежих объявлениях (in-container, random IO на HDD + backfill):
//   - 24+8+8 (≤40 lookups): p50 785 мс, p95 2730 мс, 14/20 дольше 150 мс;
//   - 8+4+4 (≤16 lookups): p50 1 мс, p95 9 мс, 0/20 дольше 150 мс.
//
// Поэтому пул уменьшен до 16: карточка не ждёт 150-мс таймаут на типичном
// холодном чтении; при редком превышении — duplicates=[] + warning.
const (
	cardDuplicateExact = 8
	cardDuplicateNear  = 4
	// cardDuplicateExactScan — сколько exact-area строк прочитать по индексу до
	// сортировки по цене. Защита от массовых площадей (Домодедово 600 м² — 4272
	// объявления): без ограничения сортировались все, и запрос не укладывался
	// в 150 мс. С 40 строками — выборка ограничена, а цена всё ещё ранжируется.
	cardDuplicateExactScan = 40
)

// parseBoolQuery разбирает булев query-флаг (include_ch=1|true|yes|on).
func parseBoolQuery(r *http.Request, name string) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get(name))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// handleGetObjectCard — GET /internal/v1/objects/{id}.
//
// id: listing_id `ads:<source_id>:<avitoid>`, `obs:<observation_id>` или сам
// observation_id (ads_<hex>/64 hex). Альтернатива — query `observation_id`.
// Ответ — полная карточка по локальным данным, без запросов к ADS API и без
// скачивания фотографий. По умолчанию карточка PG-only (raw + ads_versions +
// ads_actual_checks); CH-обогащение (нормализованные attributes, wall/condition
// из listings_history) включается только query-параметром include_ch=1.
func (a *API) handleGetObjectCard(w http.ResponseWriter, r *http.Request) {
	ref, err := objectcard.ParseRef(strings.TrimSpace(r.PathValue("id")), queryParam(r, "observation_id"))
	if err != nil {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_id",
			"id must be listing_id ads:<source>:<avitoid>, obs:<observation_id> or observation_id"))
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	includeCH := parseBoolQuery(r, "include_ch")

	var warnings []string
	sources := []string{"postgres:ads_listings", "postgres:ads_versions"}

	// Видимые scope нужны только для CH (резолв observation_id и опциональное
	// обогащение). ADS-данные лежат в scope=system и общие для арендаторов.
	// Для PG-only карточки по listing_id лишний запрос ScopeGrants не делаем.
	var (
		scopes       []string
		scopesLoaded bool
		scopeErr     error
	)
	loadScopes := func() ([]string, error) {
		if !scopesLoaded {
			scopes, scopeErr = a.Search.VisibleScopes(ctx, p.TenantID)
			scopesLoaded = true
		}
		return scopes, scopeErr
	}

	var listing objectcard.Listing

	switch ref.Kind {
	case objectcard.RefListing:
		l, lerr := a.PG.ObjectCardListing(ctx, ref.SourceID, ref.Avitoid)
		if lerr != nil {
			if errors.Is(lerr, pgstore.ErrNotFound) {
				httpx.WriteError(w, r, httpx.NotFound("not_found", "object not found: listing_id is unknown"))
				return
			}
			writeErr(w, r, lerr)
			return
		}
		listing = l
	case objectcard.RefObservation:
		scopes, scopeErr = loadScopes()
		if scopeErr != nil {
			writeErr(w, r, scopeErr)
			return
		}
		// Быстрый резолв observation_id -> listing_id: listings_history без
		// FINAL по первичному ключу (ORDER BY ... LIMIT 1), ~35 мс вместо
		// 1,27–2,07 с с FINAL.
		listingID, oerr := a.CH.ObjectCardResolveObservation(ctx, scopes, ref.ObservationID)
		if oerr != nil {
			if errors.Is(oerr, chstore.ErrObjectCardObservationNotFound) {
				httpx.WriteError(w, r, httpx.NotFound("not_found", "object not found: observation_id is unknown"))
				return
			}
			writeErr(w, r, oerr)
			return
		}
		src, av, _, ok := objectcard.ParseListingID(listingID)
		if !ok {
			httpx.WriteError(w, r, httpx.NotFound("not_found", "object not found: observation does not belong to an ADS listing"))
			return
		}
		l, lerr := a.PG.ObjectCardListing(ctx, src, av)
		if lerr != nil {
			if errors.Is(lerr, pgstore.ErrNotFound) {
				httpx.WriteError(w, r, httpx.NotFound("not_found", "object not found: ADS listing is not present in PostgreSQL"))
				return
			}
			writeErr(w, r, lerr)
			return
		}
		listing = l
		sources = append(sources, "clickhouse:listings_history")
	default:
		httpx.WriteError(w, r, httpx.BadRequest("invalid_id", "unsupported object id"))
		return
	}

	// --- последняя версия ---
	latest, err := a.objectCardLatest(ctx, listing)
	if err != nil {
		if errors.Is(err, pgstore.ErrNotFound) {
			httpx.WriteError(w, r, httpx.NotFound("not_found", "object has no versions"))
			return
		}
		writeErr(w, r, err)
		return
	}

	// --- история канонических версий (PG ads_versions по listing_id) ---
	history, err := a.PG.ObjectCardHistory(ctx, listing.ID)
	if err != nil {
		writeErr(w, r, err)
		return
	}

	// --- внутримесячные extras: счётчик пришёл вместе с ads_listings ---
	extras := listing.ExtrasCount
	if extras > 0 {
		sources = append(sources, "postgres:ads_version_extras")
	}

	// --- необязательное CH-обогащение (только include_ch=1) ---
	var latestCH *objectcard.CHObservation
	latestObsID := objectcard.ObservationID(listing.SourceID, listing.Avitoid, latest.VersionMonth)
	if includeCH {
		scopes, scopeErr = loadScopes()
		switch {
		case scopeErr != nil:
			warnings = append(warnings, "Не удалось определить видимые scope для ClickHouse: CH-обогащение недоступно.")
		case latestObsID == "":
			warnings = append(warnings, "CH-обогащение недоступно: не удалось вычислить observation_id последней версии.")
		default:
			chCtx, chCancel := context.WithTimeout(ctx, cardCHTimeout)
			obs, oerr := a.CH.ObjectCardObservation(chCtx, scopes, latestObsID)
			chCancel()
			switch {
			case oerr == nil:
				latestCH = &obs
				sources = append(sources, "clickhouse:listings_history")
			case errors.Is(oerr, chstore.ErrObjectCardObservationNotFound):
				warnings = append(warnings, "CH-обогащение (include_ch=1): строка listings_history для последнего наблюдения не найдена.")
			default:
				warnings = append(warnings, "CH-обогащение (include_ch=1) не уложилось в 150 мс или завершилось ошибкой.")
			}
		}
	}

	// --- проверки актуальности (по source_id+avitoid, включая непривязанные) ---
	checks, cerr := a.PG.ObjectCardChecks(ctx, listing.SourceID, listing.Avitoid, 20)
	if cerr != nil {
		checks = nil
		warnings = append(warnings, "История проверок актуальности (ads_actual_checks) недоступна: статус определён только по ads_listings.is_actual.")
	} else {
		sources = append(sources, "postgres:ads_actual_checks")
	}

	// --- эвристика потенциальных дублей (индексный предфильтр PG + scoring) ---
	candidates, duplicatesChecked, dupSkip := a.objectCardDuplicates(ctx, listing, latest)

	in := objectcard.Input{
		RequestedID:         ref.Raw,
		ResolvedBy:          string(ref.Kind),
		Listing:             listing,
		Latest:              latest,
		History:             history,
		ExtrasCount:         extras,
		Checks:              checks,
		CH:                  latestCH,
		CHRequested:         includeCH,
		Duplicates:          candidates,
		DuplicatesChecked:   duplicatesChecked,
		DuplicateSkipReason: dupSkip,
		FetchedAt:           time.Now().UTC(),
		Warnings:            warnings,
		DataSources:         sources,
	}
	card := objectcard.Build(in)
	httpx.JSON(w, http.StatusOK, card)
}

// objectCardLatest выбирает последнюю версию по current_version_id, а при его
// отсутствии/рассинхроне — по listing_id (ads_versions_listing_idx).
func (a *API) objectCardLatest(ctx context.Context, listing objectcard.Listing) (objectcard.Version, error) {
	if listing.CurrentVersionID != nil && *listing.CurrentVersionID != "" {
		v, err := a.PG.ObjectCardVersion(ctx, *listing.CurrentVersionID)
		if err == nil && (v.ListingID == "" || v.ListingID == listing.ID) {
			return v, nil
		}
		if err != nil && !errors.Is(err, pgstore.ErrNotFound) {
			return objectcard.Version{}, err
		}
	}
	return a.PG.ObjectCardLatestVersion(ctx, listing.ID)
}

// objectCardDuplicates запускает эвристику дублей с жёстким таймаутом. При
// отсутствии города/площади/типа или таймауте возвращает пустой список,
// checked=false и причину для warnings (карточка не деградирует).
func (a *API) objectCardDuplicates(ctx context.Context, listing objectcard.Listing, latest objectcard.Version) ([]objectcard.DuplicateCandidate, bool, string) {
	if strings.TrimSpace(latest.City) == "" {
		return nil, false, "Потенциальные дубли: не указан город — индексный предфильтр ads_listings_city_idx не выполнялся."
	}
	if strings.TrimSpace(latest.PropertyType) == "" || strings.TrimSpace(latest.DealType) == "" {
		return nil, false, "Потенциальные дубли: не указан тип объекта или сделки — эвристика не выполнялась."
	}
	area := 0.0
	if latest.AreaM2 != nil {
		if v, err := strconv.ParseFloat(strings.TrimSpace(*latest.AreaM2), 64); err == nil {
			area = v
		}
	}
	if area <= 0 {
		return nil, false, "Потенциальные дубли: не указана площадь — эвристика не выполнялась."
	}
	tol := math.Max(3, area*0.10)
	dctx, dcancel := context.WithTimeout(ctx, cardDuplicateTimeout)
	defer dcancel()
	cands, err := a.PG.ObjectCardDuplicateCandidates(dctx, pgstore.ObjectCardDuplicateQuery{
		ExcludeListingID: listing.ID,
		City:             latest.City,
		PropertyType:     latest.PropertyType,
		DealType:         latest.DealType,
		AreaM2:           area,
		ToleranceM2:      tol,
		TargetPrice:      latest.Price,
		ExactLimit:       cardDuplicateExact,
		NearLimit:        cardDuplicateNear,
		ExactScanLimit:   cardDuplicateExactScan,
	})
	if err != nil {
		return nil, false, "Потенциальные дубли: индексный запрос кандидатов не уложился в лимит 150 мс или завершился ошибкой — список пуст."
	}
	return cands, true, ""
}

// handleObjectCardBatch — POST /internal/v1/objects/batch.
//
// Тело: {"ids": ["ads:1:...", ...], "limit": 50}. Возвращает краткие карточки
// для таблицы поиска: последняя версия из PG, main_photo/photo_count из
// raw->images, без description, истории и дублей. Неизвестные/невалидные id
// попадают в missing; при ids > limit обрабатываются первые limit, остальные —
// в unprocessed (+ truncated=true).
func (a *API) handleObjectCardBatch(w http.ResponseWriter, r *http.Request) {
	var body objectcard.BatchRequest
	if err := decodeJSON(w, r, 1<<20, &body); err != nil {
		writeErr(w, r, err)
		return
	}
	limit := body.Limit
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > 50 {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_limit", "limit must be between 1 and 50"))
		return
	}

	ids := make([]string, 0, len(body.IDs))
	seenID := map[string]struct{}{}
	for _, raw := range body.IDs {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if _, ok := seenID[s]; ok {
			continue
		}
		seenID[s] = struct{}{}
		ids = append(ids, s)
	}
	if len(ids) == 0 {
		httpx.WriteError(w, r, httpx.BadRequest("ids_required", "ids must contain at least one listing_id"))
		return
	}

	truncated := false
	var unprocessed []string
	if len(ids) > limit {
		truncated = true
		unprocessed = append(unprocessed, ids[limit:]...)
		ids = ids[:limit]
	}

	type requested struct {
		original  string
		canonical string
	}
	reqs := make([]requested, 0, len(ids))
	refs := make([]pgstore.ObjectCardRef, 0, len(ids))
	missing := make([]string, 0)
	seenCanonical := map[string]struct{}{}
	for _, raw := range ids {
		src, av, canonical, ok := objectcard.ParseListingID(raw)
		if !ok {
			missing = append(missing, raw)
			continue
		}
		if _, dup := seenCanonical[canonical]; dup {
			continue
		}
		seenCanonical[canonical] = struct{}{}
		reqs = append(reqs, requested{original: raw, canonical: canonical})
		refs = append(refs, pgstore.ObjectCardRef{SourceID: src, Avitoid: av})
	}

	ctx, cancel := a.queryContext(r)
	defer cancel()
	rows, err := a.PG.ObjectCardBatch(ctx, refs)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	byListing := make(map[string]objectcard.BatchRow, len(rows))
	for _, row := range rows {
		byListing[fmt.Sprintf("ads:%d:%s", row.SourceID, row.Avitoid)] = row
	}
	items := make([]objectcard.BatchItem, 0, len(rows))
	for _, rq := range reqs {
		row, ok := byListing[rq.canonical]
		if !ok {
			missing = append(missing, rq.original)
			continue
		}
		items = append(items, objectcard.BuildBatchItem(row))
	}
	resp := objectcard.BatchResponse{Items: items, Missing: missing}
	if truncated {
		resp.Truncated = true
		resp.Unprocessed = unprocessed
	}
	httpx.JSON(w, http.StatusOK, resp)
}
