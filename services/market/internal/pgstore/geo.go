package pgstore

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"log/slog"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/normalize"
)

// GeoRecord — запись справочника территорий.
type GeoRecord struct {
	ID          uuid.UUID
	Level       string
	Code        string
	Name        string
	ParentID    *uuid.UUID
	CentroidLat *float64
	CentroidLon *float64
	IsSynthetic bool
}

// GeoID — стабильный числовой ключ группировки для ClickHouse.
//
// Это НЕ идентификатор в справочнике (там UUID): числовой ключ нужен только в
// ORDER BY/агрегатах ClickHouse и вычисляется из кода CRC32 (ненулевой).
// Авторитетным остаётся текстовый region_code/city. Коллизии CRC32 возможны и
// не опасны: они не объединяют данные разных регионов в выдаче, т.к. фильтры
// поиска используют код/название, а числовой ключ — только ключ сортировки.
func GeoID(code string) uint32 {
	if strings.TrimSpace(code) == "" {
		return 0
	}
	v := crc32.ChecksumIEEE([]byte(strings.ToUpper(strings.TrimSpace(code))))
	if v == 0 {
		v = 1
	}
	return v
}

// SeedSyntheticGeo импортирует синтетический справочник территорий (5 регионов
// и 10 городов). Данные помечены is_synthetic=true и НЕ являются реальным
// реестром: они нужны, чтобы PostGIS-операции (ST_Contains/ST_DWithin) и
// геообогащение работали в dev/E2E до подключения официального справочника.
func (s *Store) SeedSyntheticGeo(ctx context.Context) (int, error) {
	var existing int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM geo_reference WHERE is_synthetic`).Scan(&existing); err != nil {
		return 0, fmt.Errorf("count synthetic geo: %w", err)
	}
	if existing > 0 {
		return 0, nil
	}
	type citySeed struct {
		code     string
		name     string
		lat, lon float64
	}
	type regionSeed struct {
		code     string
		name     string
		lat, lon float64
		half     float64
		cities   []citySeed
	}
	seeds := []regionSeed{
		{"SYN-01", "Синтетический регион 1", 55.75, 37.62, 0.6, []citySeed{
			{"SYN-01-C1", "Синтетический город 1", 55.75, 37.62},
			{"SYN-01-C2", "Синтетический город 2", 55.95, 37.40},
		}},
		{"SYN-02", "Синтетический регион 2", 59.94, 30.31, 0.5, []citySeed{
			{"SYN-02-C1", "Синтетический город 3", 59.94, 30.31},
			{"SYN-02-C2", "Синтетический город 4", 60.05, 30.20},
		}},
		{"SYN-03", "Синтетический регион 3", 56.84, 60.65, 0.7, []citySeed{
			{"SYN-03-C1", "Синтетический город 5", 56.84, 60.65},
		}},
		{"SYN-04", "Синтетический регион 4", 55.03, 82.92, 0.8, []citySeed{
			{"SYN-04-C1", "Синтетический город 6", 55.03, 82.92},
			{"SYN-04-C2", "Синтетический город 7", 54.90, 83.10},
		}},
		{"SYN-05", "Синтетический регион 5", 48.48, 135.07, 0.9, []citySeed{
			{"SYN-05-C1", "Синтетический город 8", 48.48, 135.07},
			{"SYN-05-C2", "Синтетический город 9", 48.30, 135.30},
			{"SYN-05-C3", "Синтетический город 10", 48.70, 134.80},
		}},
	}
	meta, _ := json.Marshal(map[string]any{
		"note":      "synthetic reference geometry, not an official registry",
		"synthetic": true,
	})
	inserted := 0
	for _, r := range seeds {
		var regionID uuid.UUID
		err := s.pool.QueryRow(ctx, `
			INSERT INTO geo_reference (tenant_id, level, code, name, geom, centroid, is_synthetic, meta)
			VALUES ($1, 'region', $2, $3,
			        ST_Multi(ST_MakeEnvelope($4, $5, $6, $7, 4326)),
			        ST_SetSRID(ST_MakePoint($8, $9), 4326), true, $10)
			ON CONFLICT (level, code) DO UPDATE SET name = EXCLUDED.name
			RETURNING id`,
			domain.SystemTenantID, r.code, r.name,
			r.lon-r.half, r.lat-r.half, r.lon+r.half, r.lat+r.half,
			r.lon, r.lat, string(meta)).Scan(&regionID)
		if err != nil {
			return inserted, fmt.Errorf("seed region %s: %w", r.code, err)
		}
		inserted++
		for _, c := range r.cities {
			const half = 0.15
			if _, err := s.pool.Exec(ctx, `
				INSERT INTO geo_reference (tenant_id, level, code, name, parent_id, geom, centroid, is_synthetic, meta)
				VALUES ($1, 'city', $2, $3, $4,
				        ST_Multi(ST_MakeEnvelope($5, $6, $7, $8, 4326)),
				        ST_SetSRID(ST_MakePoint($9, $10), 4326), true, $11)
				ON CONFLICT (level, code) DO UPDATE SET name = EXCLUDED.name`,
				domain.SystemTenantID, c.code, c.name, regionID,
				c.lon-half, c.lat-half, c.lon+half, c.lat+half, c.lon, c.lat, string(meta)); err != nil {
				return inserted, fmt.Errorf("seed city %s: %w", c.code, err)
			}
			inserted++
		}
	}
	if s.log != nil {
		s.log.Info("synthetic geo reference seeded", "rows", inserted)
	}
	return inserted, nil
}

// GeoCount возвращает число записей справочника.
func (s *Store) GeoCount(ctx context.Context) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM geo_reference`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count geo reference: %w", err)
	}
	return n, nil
}

func (s *Store) loadGeoRecords(ctx context.Context) ([]GeoRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, level, code, name, parent_id,
		       CASE WHEN centroid IS NULL THEN NULL ELSE ST_Y(centroid) END,
		       CASE WHEN centroid IS NULL THEN NULL ELSE ST_X(centroid) END,
		       is_synthetic
		FROM geo_reference
		WHERE level IN ('region', 'city')
		ORDER BY level, code`)
	if err != nil {
		return nil, fmt.Errorf("load geo reference: %w", err)
	}
	defer rows.Close()
	var out []GeoRecord
	for rows.Next() {
		var r GeoRecord
		if err := rows.Scan(&r.ID, &r.Level, &r.Code, &r.Name, &r.ParentID,
			&r.CentroidLat, &r.CentroidLon, &r.IsSynthetic); err != nil {
			return nil, fmt.Errorf("scan geo reference: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GeoIndex — in-memory индекс справочника для геообогащения при импорте.
// Реализует normalize.GeoResolver.
type GeoIndex struct {
	store   *Store
	log     *slog.Logger
	mu      sync.RWMutex
	byCode  map[string]GeoRecord
	byUUID  map[uuid.UUID]GeoRecord
	regions map[string]GeoRecord
	cities  map[string]GeoRecord
	cityOf  map[string]GeoRecord // "регион|город" → город
	rev     map[string]GeoRecord // кэш обратного геокодирования
	revMax  int
}

// LoadGeoIndex строит индекс из PostgreSQL.
func (s *Store) LoadGeoIndex(ctx context.Context, log *slog.Logger) (*GeoIndex, error) {
	records, err := s.loadGeoRecords(ctx)
	if err != nil {
		return nil, err
	}
	idx := &GeoIndex{
		store:   s,
		log:     log,
		byCode:  make(map[string]GeoRecord, len(records)),
		byUUID:  make(map[uuid.UUID]GeoRecord, len(records)),
		regions: make(map[string]GeoRecord),
		cities:  make(map[string]GeoRecord),
		cityOf:  make(map[string]GeoRecord),
		rev:     make(map[string]GeoRecord),
		revMax:  200_000,
	}
	for _, r := range records {
		idx.byUUID[r.ID] = r
		idx.byCode[strings.ToUpper(r.Code)] = r
	}
	for _, r := range records {
		if r.Level == "region" {
			idx.regions[normalize.NameKey(r.Name)] = r
			idx.regions[normalize.NameKey(r.Code)] = r
			continue
		}
		idx.cities[normalize.NameKey(r.Name)] = r
		if r.ParentID != nil {
			if parent, ok := idx.byUUID[*r.ParentID]; ok {
				idx.cityOf[normalize.NameKey(parent.Name)+"|"+normalize.NameKey(r.Name)] = r
				idx.cityOf[normalize.NameKey(parent.Code)+"|"+normalize.NameKey(r.Name)] = r
			}
		}
	}
	return idx, nil
}

// Resolve находит регион и город по коду/названию.
func (idx *GeoIndex) Resolve(regionRaw, regionCodeRaw, cityRaw string) normalize.GeoPlace {
	var place normalize.GeoPlace
	var region GeoRecord
	var haveRegion bool
	if regionCodeRaw != "" {
		region, haveRegion = idx.byCode[strings.ToUpper(strings.TrimSpace(regionCodeRaw))]
		if haveRegion && region.Level != "region" {
			haveRegion = false
		}
	}
	if !haveRegion && regionRaw != "" {
		region, haveRegion = idx.regions[normalize.NameKey(regionRaw)]
	}
	if haveRegion {
		place.RegionID = GeoID(region.Code)
		place.RegionCode = region.Code
		place.RegionName = region.Name
	}
	if cityRaw != "" {
		var city GeoRecord
		var ok bool
		if haveRegion {
			city, ok = idx.cityOf[normalize.NameKey(region.Name)+"|"+normalize.NameKey(cityRaw)]
			if !ok {
				city, ok = idx.cityOf[normalize.NameKey(region.Code)+"|"+normalize.NameKey(cityRaw)]
			}
		}
		if !ok {
			city, ok = idx.cities[normalize.NameKey(cityRaw)]
		}
		if ok {
			place.CityID = GeoID(city.Code)
			place.CityName = city.Name
			if place.RegionID == 0 && city.ParentID != nil {
				if parent, ok := idx.byUUID[*city.ParentID]; ok {
					place.RegionID = GeoID(parent.Code)
					place.RegionCode = parent.Code
					place.RegionName = parent.Name
				}
			}
		}
	}
	return place
}

// Reverse выполняет обратное геокодирование через PostGIS (ST_Contains, затем
// ближайший центроид в пределах 100 км). Результат кэшируется по сетке ~100 м.
func (idx *GeoIndex) Reverse(lat, lon float64) (normalize.GeoPlace, bool) {
	if idx == nil || idx.store == nil {
		return normalize.GeoPlace{}, false
	}
	key := fmt.Sprintf("%.3f,%.3f", lat, lon)
	idx.mu.RLock()
	rec, ok := idx.rev[key]
	idx.mu.RUnlock()
	if ok {
		return idx.placeOf(rec), true
	}
	rec, ok = idx.store.reverseGeo(context.Background(), lat, lon)
	if !ok {
		return normalize.GeoPlace{}, false
	}
	idx.mu.Lock()
	if len(idx.rev) < idx.revMax {
		idx.rev[key] = rec
	}
	idx.mu.Unlock()
	return idx.placeOf(rec), true
}

func (idx *GeoIndex) placeOf(rec GeoRecord) normalize.GeoPlace {
	place := normalize.GeoPlace{RegionName: rec.Name}
	if rec.Level == "city" {
		place.CityID = GeoID(rec.Code)
		place.CityName = rec.Name
	}
	if rec.ParentID != nil {
		if parent, ok := idx.byUUID[*rec.ParentID]; ok {
			place.RegionID = GeoID(parent.Code)
			place.RegionCode = parent.Code
			place.RegionName = parent.Name
		}
	} else if rec.Level == "region" {
		place.RegionID = GeoID(rec.Code)
		place.RegionCode = rec.Code
	}
	return place
}

// reverseGeo — SQL-операция PostGIS для точки.
func (s *Store) reverseGeo(ctx context.Context, lat, lon float64) (GeoRecord, bool) {
	var rec GeoRecord
	err := s.pool.QueryRow(ctx, `
		SELECT id, level, code, name, parent_id
		FROM geo_reference
		WHERE level IN ('city', 'region') AND geom IS NOT NULL
		  AND ST_Contains(geom, ST_SetSRID(ST_MakePoint($2, $1), 4326))
		ORDER BY CASE level WHEN 'city' THEN 0 ELSE 1 END
		LIMIT 1`, lat, lon).Scan(&rec.ID, &rec.Level, &rec.Code, &rec.Name, &rec.ParentID)
	if err == nil {
		return rec, true
	}
	if err != pgx.ErrNoRows {
		return GeoRecord{}, false
	}
	var distance float64
	err = s.pool.QueryRow(ctx, `
		SELECT id, level, code, name, parent_id,
		       ST_Distance(centroid::geography, ST_SetSRID(ST_MakePoint($2, $1), 4326)::geography)
		FROM geo_reference
		WHERE level IN ('city', 'region') AND centroid IS NOT NULL
		ORDER BY centroid <-> ST_SetSRID(ST_MakePoint($2, $1), 4326)
		LIMIT 1`, lat, lon).Scan(&rec.ID, &rec.Level, &rec.Code, &rec.Name, &rec.ParentID, &distance)
	if err != nil {
		return GeoRecord{}, false
	}
	// Слишком далёкий справочник не приписываем точке.
	if distance > 100_000 {
		return GeoRecord{}, false
	}
	return rec, true
}

// GeoWithinResult — сущность справочника в радиусе.
type GeoWithinResult struct {
	Code     string  `json:"code"`
	Name     string  `json:"name"`
	Level    string  `json:"level"`
	Distance float64 `json:"distance_m"`
}

// GeoWithin выполняет ST_DWithin по справочным геометриям.
func (s *Store) GeoWithin(ctx context.Context, lat, lon, radiusM float64) ([]GeoWithinResult, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT code, name, level,
		       ST_Distance(geom::geography, ST_SetSRID(ST_MakePoint($2, $1), 4326)::geography) AS d
		FROM geo_reference
		WHERE geom IS NOT NULL AND level IN ('region', 'city')
		  AND ST_DWithin(geom::geography, ST_SetSRID(ST_MakePoint($2, $1), 4326)::geography, $3)
		ORDER BY d ASC, level
		LIMIT 50`, lat, lon, radiusM)
	if err != nil {
		return nil, fmt.Errorf("geo within: %w", err)
	}
	defer rows.Close()
	var out []GeoWithinResult
	for rows.Next() {
		var r GeoWithinResult
		if err := rows.Scan(&r.Code, &r.Name, &r.Level, &r.Distance); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// BBoxOfRegion — ограничивающий прямоугольник региона (предфильтр поиска).
func (s *Store) BBoxOfRegion(ctx context.Context, regionCode string) (minLat, minLon, maxLat, maxLon float64, ok bool, err error) {
	err = s.pool.QueryRow(ctx, `
		SELECT ST_YMin(Box3D(geom)), ST_XMin(Box3D(geom)), ST_YMax(Box3D(geom)), ST_XMax(Box3D(geom))
		FROM geo_reference WHERE level = 'region' AND code = $1`, regionCode).
		Scan(&minLat, &minLon, &maxLat, &maxLon)
	if err == pgx.ErrNoRows {
		return 0, 0, 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, 0, 0, false, fmt.Errorf("bbox of region: %w", err)
	}
	return minLat, minLon, maxLat, maxLon, true, nil
}

// VerifyGeoProbe проверяет PostGIS-функциональность (readyz/тесты).
func (s *Store) VerifyGeoProbe(ctx context.Context) error {
	var ok bool
	if err := s.pool.QueryRow(ctx,
		`SELECT ST_DWithin(ST_SetSRID(ST_MakePoint(37.62, 55.75), 4326)::geography,
		                   ST_SetSRID(ST_MakePoint(37.63, 55.75), 4326)::geography, 5000)`).Scan(&ok); err != nil {
		return fmt.Errorf("postgis probe: %w", err)
	}
	if !ok {
		return fmt.Errorf("postgis probe returned false")
	}
	return nil
}

var _ normalize.GeoResolver = (*GeoIndex)(nil)
