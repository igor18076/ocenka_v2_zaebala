package pgstore

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"ocenka/services/market/internal/objectcard"
)

// ObjectCardListing — строка ads_listings (+ ads_sources.code) для карточки.
func (s *Store) ObjectCardListing(ctx context.Context, sourceID int, avitoid string) (objectcard.Listing, error) {
	var l objectcard.Listing
	err := s.pool.QueryRow(ctx, `
		SELECT l.id::text, l.source_id, COALESCE(s.code, ''), l.avitoid,
		       l.first_seen_at, l.last_seen_at, l.last_check_at, l.is_actual,
		       l.current_version_id::text, l.current_observed_at, l.updated_at,
		       (SELECT count(*) FROM ads_version_extras e
		        WHERE e.source_id = l.source_id AND e.avitoid = l.avitoid)
		FROM ads_listings l
		LEFT JOIN ads_sources s ON s.source_id = l.source_id
		WHERE l.source_id = $1 AND l.avitoid = $2`,
		sourceID, avitoid).Scan(
		&l.ID, &l.SourceID, &l.SourceCode, &l.Avitoid,
		&l.FirstSeenAt, &l.LastSeenAt, &l.LastCheckAt, &l.IsActual,
		&l.CurrentVersionID, &l.CurrentObservedAt, &l.UpdatedAt, &l.ExtrasCount,
	)
	if err != nil {
		return objectcard.Listing{}, mapErr(err, "object card listing")
	}
	return l, nil
}

// Колонки полной версии (с raw — только для последней версии).
const objectCardVersionCols = `
	v.id::text, v.source_id, v.avitoid, v.listing_id::text,
	v.version_month, v.observed_at, v.source_created_at, v.source_updated_at,
	v.category_id, v.cat1_id, v.cat2_id, v.property_type, v.deal_type, v.price_kind,
	v.price::text, v.currency, v.price_metric, v.price_per_m2::text, v.area_m2::text,
	v.rooms, v.floor, v.floors_total, v.year_built,
	v.title, v.description, v.url, v.region, v.city, v.district, v.address, v.metro,
	v.lat, v.lon, v.api_is_actual, v.quality_score, v.quality_flags, v.raw, v.raw_sha256,
	v.normalization_version`

func scanObjectCardVersion(row interface{ Scan(dest ...any) error }) (objectcard.Version, error) {
	var v objectcard.Version
	err := row.Scan(
		&v.ID, &v.SourceID, &v.Avitoid, &v.ListingID,
		&v.VersionMonth, &v.ObservedAt, &v.SourceCreatedAt, &v.SourceUpdatedAt,
		&v.CategoryID, &v.Cat1ID, &v.Cat2ID, &v.PropertyType, &v.DealType, &v.PriceKind,
		&v.Price, &v.Currency, &v.PriceMetric, &v.PricePerM2, &v.AreaM2,
		&v.Rooms, &v.Floor, &v.FloorsTotal, &v.YearBuilt,
		&v.Title, &v.Description, &v.URL, &v.Region, &v.City, &v.District, &v.Address, &v.Metro,
		&v.Lat, &v.Lon, &v.APIIsActual, &v.QualityScore, &v.QualityFlags, &v.Raw, &v.RawSHA256,
		&v.NormalizationVersion,
	)
	if err != nil {
		return objectcard.Version{}, err
	}
	return v, nil
}

// ObjectCardVersion — конкретная версия по UUID (current_version_id).
func (s *Store) ObjectCardVersion(ctx context.Context, versionID string) (objectcard.Version, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+objectCardVersionCols+` FROM ads_versions v WHERE v.id = $1::uuid`, versionID)
	v, err := scanObjectCardVersion(row)
	if err != nil {
		return objectcard.Version{}, mapErr(err, "object card version")
	}
	return v, nil
}

// ObjectCardLatestVersion — последняя версия объявления по listing_id
// (фолбэк, если ads_listings.current_version_id пуст).
func (s *Store) ObjectCardLatestVersion(ctx context.Context, listingID string) (objectcard.Version, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+objectCardVersionCols+`
		FROM ads_versions v WHERE v.listing_id = $1::uuid
		ORDER BY v.observed_at DESC, v.version_month DESC
		LIMIT 1`, listingID)
	v, err := scanObjectCardVersion(row)
	if err != nil {
		return objectcard.Version{}, mapErr(err, "object card latest version")
	}
	return v, nil
}

// ObjectCardHistory — все канонические версии объявления (без raw/description,
// чтобы не тянуть тяжёлые JSONB по всем месяцам). Использует
// ads_versions_listing_idx; сортировка по observed_at ASC.
func (s *Store) ObjectCardHistory(ctx context.Context, listingID string) ([]objectcard.Version, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT v.id::text, v.source_id, v.avitoid, v.version_month, v.observed_at,
		       v.source_created_at, v.source_updated_at,
		       v.property_type, v.deal_type, v.price_kind, v.price::text, v.currency, v.price_metric,
		       v.price_per_m2::text, v.area_m2::text, v.rooms, v.floor, v.floors_total, v.year_built,
		       v.title, v.address, v.url, v.region, v.city, v.district, v.lat, v.lon,
		       v.api_is_actual, v.quality_score, v.quality_flags
		FROM ads_versions v
		WHERE v.listing_id = $1::uuid
		ORDER BY v.observed_at ASC, v.version_month ASC`, listingID)
	if err != nil {
		return nil, fmt.Errorf("object card history: %w", err)
	}
	defer rows.Close()
	out := make([]objectcard.Version, 0, 16)
	for rows.Next() {
		var v objectcard.Version
		if err := rows.Scan(
			&v.ID, &v.SourceID, &v.Avitoid, &v.VersionMonth, &v.ObservedAt,
			&v.SourceCreatedAt, &v.SourceUpdatedAt,
			&v.PropertyType, &v.DealType, &v.PriceKind, &v.Price, &v.Currency, &v.PriceMetric,
			&v.PricePerM2, &v.AreaM2, &v.Rooms, &v.Floor, &v.FloorsTotal, &v.YearBuilt,
			&v.Title, &v.Address, &v.URL, &v.Region, &v.City, &v.District, &v.Lat, &v.Lon,
			&v.APIIsActual, &v.QualityScore, &v.QualityFlags,
		); err != nil {
			return nil, fmt.Errorf("object card history scan: %w", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("object card history rows: %w", err)
	}
	return out, nil
}

// ObjectCardChecks — последние проверки актуальности по (source_id, avitoid).
// Ищем именно по source+avitoid, а не по ads_actual_checks.listing_id: большая
// часть проверок сохраняется с listing_id = NULL (объявление могло ещё не
// попасть в импорт), и такие проверки тоже должны попадать в карточку.
func (s *Store) ObjectCardChecks(ctx context.Context, sourceID int, avitoid string, limit int) ([]objectcard.ActualCheck, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `
		SELECT checked_at, is_actual, COALESCE(api_time, '')
		FROM ads_actual_checks
		WHERE source_id = $1 AND avitoid = $2
		ORDER BY checked_at DESC
		LIMIT $3`, sourceID, avitoid, limit)
	if err != nil {
		return nil, fmt.Errorf("object card actual checks: %w", err)
	}
	defer rows.Close()
	out := make([]objectcard.ActualCheck, 0, 8)
	for rows.Next() {
		var c objectcard.ActualCheck
		if err := rows.Scan(&c.CheckedAt, &c.IsActual, &c.APITime); err != nil {
			return nil, fmt.Errorf("object card actual checks scan: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("object card actual checks rows: %w", err)
	}
	return out, nil
}

// ObjectCardDuplicateQuery — параметры индексного предфильтра кандидатов в
// дубли (ads_listings_city_idx: city, property_type, deal_type, area).
type ObjectCardDuplicateQuery struct {
	ExcludeListingID string
	City             string
	PropertyType     string
	DealType         string
	AreaM2           float64
	ToleranceM2      float64
	TargetPrice      *string // для ранжирования exact-area кандидатов по близости цены
	ExactLimit       int     // сколько кандидатов с ровно той же площадью (сортировка по |price-target|)
	NearLimit        int     // сколько ближайших по площади ниже и выше (по отдельности)
	ExactScanLimit   int     // сколько exact-area строк прочитать до сортировки по цене (защита от 4000+ строк)
}

// ObjectCardDuplicateCandidates возвращает ограниченный набор кандидатов для
// эвристики дублей.
//
// Почему так (замеры 18.12.2026, 14,7 млн версий, backfill на HDD):
//   - ORDER BY abs(area - target) LIMIT 80 по всему окну ±10% читал 1 651
//     строку (Усть-Илимск) и на холодном кэше доходил до 1,7 с;
//   - просто два ближайших LIMIT 40+40 — 0,9 мс прогрето, но при >40
//     объявлениях с ровно той же площадью (Усть-Илимск, 79 м²: 79 записей)
//     выдавал произвольные 40 и мог пропустить дубль по адресу;
//   - точная площадь (= target) — индексное равенство: у квартир 36–79 строк,
//     сортировка по близости цены выбирает релевантные, плюс ближайшие
//     площади ниже/выше из окна ±10%.
//
// Точная площадь бывает очень массовой: Домодедово 600 м² (земля) — 4272
// объявления, Севастополь 800 м² — 1792. Сортировка всех их по цене читала
// тысячи строк и не укладывалась в 150 мс. Поэтому exact-ветка сначала берёт
// ограниченную выборку по индексу (ExactScanLimit=40, без сортировки), затем
// сортирует её по близости цены и оставляет ExactLimit=8. На Усть-Илимске
// (79 м²) эта выборка даёт 8 дублей по адресу «Карла Маркса, 59».
//
// Итог: ≤16 кандидатов (8 exact из выборки 40 + 4 ниже + 4 выше). Замер на
// 20 свежих объявлениях (random IO при backfill): exact24+near8 — p50 138 мс /
// p95 231 мс (10/20 >150 мс); exact8+near4 — p50 0–1 мс / p95 1–9 мс
// (0/20 >150 мс). Итоговая карточка на 20 свежих объявлениях: p50 39 мс /
// p95 138 мс, дубли-таймаут 1/20. В API жёсткий таймаут 150 мс: при
// превышении duplicates=[] + warning. Точный адрес, координаты, комнаты,
// этаж и цена считаются в Go (objectcard.RankDuplicates).
func (s *Store) ObjectCardDuplicateCandidates(ctx context.Context, q ObjectCardDuplicateQuery) ([]objectcard.DuplicateCandidate, error) {
	if q.AreaM2 <= 0 {
		return nil, nil
	}
	if q.ToleranceM2 <= 0 {
		q.ToleranceM2 = math.Max(3, q.AreaM2*0.10)
	}
	if q.ExactLimit <= 0 || q.ExactLimit > 60 {
		q.ExactLimit = 8
	}
	if q.NearLimit < 0 || q.NearLimit > 20 {
		q.NearLimit = 4
	}
	if q.ExactScanLimit <= 0 || q.ExactScanLimit > 100 {
		q.ExactScanLimit = 40
	}
	if q.ExactScanLimit < q.ExactLimit {
		q.ExactScanLimit = q.ExactLimit
	}
	lo := q.AreaM2 - q.ToleranceM2
	if lo < 0 {
		lo = 0
	}
	hi := q.AreaM2 + q.ToleranceM2
	loS := strconv.FormatFloat(lo, 'f', 2, 64)
	hiS := strconv.FormatFloat(hi, 'f', 2, 64)
	areaS := strconv.FormatFloat(q.AreaM2, 'f', 2, 64)
	var priceArg any
	if q.TargetPrice != nil && strings.TrimSpace(*q.TargetPrice) != "" {
		priceArg = strings.TrimSpace(*q.TargetPrice)
	}

	rows, err := s.pool.Query(ctx, `
		WITH cand AS (
			(SELECT l.id, l.source_id, l.avitoid, l.current_version_id, l.is_actual
			 FROM (
			   SELECT l2.id, l2.source_id, l2.avitoid, l2.current_version_id, l2.is_actual, l2.current_price
			   FROM ads_listings l2
			   WHERE l2.current_city = $1
			     AND l2.current_property_type = $2
			     AND l2.current_deal_type = $3
			     AND l2.current_area_m2 = $4::numeric
			     AND l2.id <> $6::uuid
			   LIMIT $11
			 ) l
			 ORDER BY abs(COALESCE(l.current_price, $9::numeric) - $9::numeric) NULLS LAST, l.id
			 LIMIT $7)
			UNION ALL
			(SELECT l.id, l.source_id, l.avitoid, l.current_version_id, l.is_actual
			 FROM ads_listings l
			 WHERE l.current_city = $1
			   AND l.current_property_type = $2
			   AND l.current_deal_type = $3
			   AND l.current_area_m2 < $4::numeric
			   AND l.current_area_m2 >= $5::numeric
			   AND l.id <> $6::uuid
			 ORDER BY l.current_area_m2 DESC
			 LIMIT $10)
			UNION ALL
			(SELECT l.id, l.source_id, l.avitoid, l.current_version_id, l.is_actual
			 FROM ads_listings l
			 WHERE l.current_city = $1
			   AND l.current_property_type = $2
			   AND l.current_deal_type = $3
			   AND l.current_area_m2 > $4::numeric
			   AND l.current_area_m2 <= $8::numeric
			   AND l.id <> $6::uuid
			 ORDER BY l.current_area_m2 ASC
			 LIMIT $10)
		)
		SELECT cand.id::text, cand.source_id, cand.avitoid, COALESCE(s.code, ''),
		       v.title, v.price::text, v.area_m2::text, v.rooms, v.floor, v.address,
		       v.lat, v.lon, v.observed_at, cand.is_actual
		FROM cand
		JOIN ads_sources s ON s.source_id = cand.source_id
		JOIN ads_versions v ON v.id = cand.current_version_id`,
		q.City, q.PropertyType, q.DealType, areaS, loS, q.ExcludeListingID, q.ExactLimit, hiS, priceArg, q.NearLimit, q.ExactScanLimit)
	if err != nil {
		return nil, fmt.Errorf("object card duplicate candidates: %w", err)
	}
	defer rows.Close()
	out := make([]objectcard.DuplicateCandidate, 0, q.ExactLimit+2*q.NearLimit)
	seen := map[string]struct{}{}
	for rows.Next() {
		var c objectcard.DuplicateCandidate
		if err := rows.Scan(
			&c.ListingID, &c.SourceID, &c.Avitoid, &c.SourceCode,
			&c.Title, &c.Price, &c.AreaM2, &c.Rooms, &c.Floor, &c.Address,
			&c.Lat, &c.Lon, &c.ObservedAt, &c.IsActual,
		); err != nil {
			return nil, fmt.Errorf("object card duplicate candidates scan: %w", err)
		}
		if _, dup := seen[c.ListingID]; dup {
			continue
		}
		seen[c.ListingID] = struct{}{}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("object card duplicate candidates rows: %w", err)
	}
	return out, nil
}

// ObjectCardRef — пара source_id + avitoid для батча.
type ObjectCardRef struct {
	SourceID int
	Avitoid  string
}

// ObjectCardBatch — краткие данные для батча карточек (<=50 id): последняя
// версия (current_version_id), первая фотография и число фото из raw->images.
// Тяжёлые поля (description, полный raw, история) не читаются: raw
// детостится только ради images[0] и длины массива.
func (s *Store) ObjectCardBatch(ctx context.Context, refs []ObjectCardRef) ([]objectcard.BatchRow, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	srcs := make([]int32, len(refs))
	avs := make([]string, len(refs))
	for i, r := range refs {
		srcs[i] = int32(r.SourceID)
		avs[i] = r.Avitoid
	}
	rows, err := s.pool.Query(ctx, `
		SELECT l.source_id, l.avitoid, COALESCE(s.code, ''),
		       v.title, v.price::text, v.price_per_m2::text, v.area_m2::text,
		       v.rooms, v.floor, v.address, v.region, v.city, v.district,
		       v.lat, v.lon, v.url, v.source_created_at, v.observed_at,
		       l.is_actual, v.api_is_actual,
		       CASE WHEN jsonb_typeof(v.raw->'images') = 'array' THEN COALESCE(
		            NULLIF(v.raw->'images'->0->>'imgurl', ''),
		            NULLIF(v.raw->'images'->0->>'url', ''),
		            CASE WHEN jsonb_typeof(v.raw->'images'->0) = 'string'
		                 THEN NULLIF(v.raw->'images'->0 #>> '{}', '') END
		       ) END AS main_photo,
		       CASE WHEN jsonb_typeof(v.raw->'images') = 'array'
		            THEN jsonb_array_length(v.raw->'images') ELSE 0 END AS photo_count
		FROM unnest($1::int[], $2::text[]) WITH ORDINALITY AS q(source_id, avitoid, ord)
		JOIN ads_listings l ON l.source_id = q.source_id AND l.avitoid = q.avitoid
		LEFT JOIN ads_sources s ON s.source_id = l.source_id
		JOIN ads_versions v ON v.id = l.current_version_id
		ORDER BY q.ord`, srcs, avs)
	if err != nil {
		return nil, fmt.Errorf("object card batch: %w", err)
	}
	defer rows.Close()
	out := make([]objectcard.BatchRow, 0, len(refs))
	for rows.Next() {
		var b objectcard.BatchRow
		if err := rows.Scan(
			&b.SourceID, &b.Avitoid, &b.SourceCode,
			&b.Title, &b.Price, &b.PricePerM2, &b.AreaM2,
			&b.Rooms, &b.Floor, &b.Address, &b.Region, &b.City, &b.District,
			&b.Lat, &b.Lon, &b.SourceURL, &b.PublishedAt, &b.ObservedAt,
			&b.IsActual, &b.APIIsActual, &b.MainPhoto, &b.PhotoCount,
		); err != nil {
			return nil, fmt.Errorf("object card batch scan: %w", err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("object card batch rows: %w", err)
	}
	return out, nil
}
