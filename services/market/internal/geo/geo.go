// Package geo — геообработка рынка: валидация координат, H3-предфильтр,
// bounding box и точная проверка расстояния. PostGIS используется для
// справочных геометрий (регионы/города), а не для хранения наблюдений.
package geo

import (
	"fmt"
	"math"

	"github.com/uber/h3-go/v4"
)

// H3Resolution — разрешение ячеек H3 для наблюдений. 9-й уровень даёт ячейку
// порядка 0.1 км² в средних широтах: достаточно для предфильтра радиусов
// 100 м … 2 км без раздувания списка ячеек.
const H3Resolution = 9

// MaxRadiusM — верхняя граница радиуса поиска (allowlist).
const MaxRadiusM = 100000

// CoordinateError описывает причину отклонения координат.
type CoordinateError struct {
	Code   string
	Detail string
}

func (e *CoordinateError) Error() string { return e.Code + ": " + e.Detail }

// Validate проверяет диапазоны широты/долготы. Порядок lat/lon явно задан
// контрактом: сначала широта, затем долгота.
func Validate(lat, lon float64) error {
	if math.IsNaN(lat) || math.IsNaN(lon) || math.IsInf(lat, 0) || math.IsInf(lon, 0) {
		return &CoordinateError{Code: "coordinate_not_finite", Detail: "coordinates must be finite"}
	}
	if lat < -90 || lat > 90 {
		return &CoordinateError{Code: "coordinate_latitude_range", Detail: fmt.Sprintf("latitude %.6f out of [-90,90]", lat)}
	}
	if lon < -180 || lon > 180 {
		return &CoordinateError{Code: "coordinate_longitude_range", Detail: fmt.Sprintf("longitude %.6f out of [-180,180]", lon)}
	}
	// Точка (0,0) практически всегда означает «координаты отсутствуют», но
	// иногда это валидная точка в Атлантике. Не подменяем её молча: помечаем
	// quality-флагом на уровне нормализации (см. internal/normalize).
	return nil
}

// LooksSwapped эвристика для источников, где lon/lat перепутаны: широта вне
// диапазона, а долгота — внутри. Возвращает true, если обмен делает пару валидной.
func LooksSwapped(lat, lon float64) bool {
	if lat >= -90 && lat <= 90 {
		return false
	}
	if lon >= -90 && lon <= 90 && lat >= -180 && lat <= 180 {
		return true
	}
	return false
}

// Cell вычисляет H3-ячейку точки.
func Cell(lat, lon float64) (uint64, error) {
	c, err := h3.LatLngToCell(h3.LatLng{Lat: lat, Lng: lon}, H3Resolution)
	if err != nil {
		return 0, fmt.Errorf("h3 cell: %w", err)
	}
	return uint64(c), nil
}

// CellString форматирует ячейку как hex-строку H3 (для API/отладки).
func CellString(cell uint64) string {
	return h3.Cell(cell).String()
}

// ParseCell разбирает hex-строку H3.
func ParseCell(s string) (uint64, error) {
	c := h3.CellFromString(s)
	if !c.IsValid() {
		return 0, fmt.Errorf("invalid h3 cell %q", s)
	}
	return uint64(c), nil
}

// Disk возвращает H3-ячейки, покрывающие окрестность точки. k ограничен, чтобы
// запрос не превратился в произвольную выборку: при радиусе больше ~5 км
// используется только bounding box (см. SearchPlan).
func Disk(lat, lon float64, radiusM float64, maxCells int) ([]uint64, bool, error) {
	if radiusM <= 0 {
		cell, err := Cell(lat, lon)
		if err != nil {
			return nil, false, err
		}
		return []uint64{cell}, true, nil
	}
	// Средний диаметр ячейки 9-го уровня ≈ 0.35 км; берём с запасом.
	const avgCellDiameterM = 350.0
	k := int(math.Ceil(radiusM / (avgCellDiameterM * 1.2)))
	if k < 0 {
		k = 0
	}
	origin, err := h3.LatLngToCell(h3.LatLng{Lat: lat, Lng: lon}, H3Resolution)
	if err != nil {
		return nil, false, fmt.Errorf("h3 origin: %w", err)
	}
	count := 3*k*(k+1) + 1
	if maxCells <= 0 {
		maxCells = 512
	}
	if count > maxCells {
		return nil, false, nil
	}
	cells, err := h3.GridDisk(origin, k)
	if err != nil {
		return nil, false, fmt.Errorf("h3 grid disk: %w", err)
	}
	out := make([]uint64, 0, len(cells))
	for _, c := range cells {
		out = append(out, uint64(c))
	}
	return out, true, nil
}

// BBox — прямоугольник в градусах для предфильтра в ClickHouse.
type BBox struct {
	MinLat, MinLon, MaxLat, MaxLon float64
}

// BoundingBox строит bbox вокруг точки с радиусом (упрощённая сферическая
// модель). На полюсах и на антимеридиане результат консервативно расширяется;
// точная проверка расстояния выполняется после.
func BoundingBox(lat, lon, radiusM float64) BBox {
	const earthRadiusM = 6371008.8
	dLat := radiusM / earthRadiusM * 180 / math.Pi
	cosLat := math.Cos(lat * math.Pi / 180)
	if math.Abs(cosLat) < 1e-6 {
		cosLat = 1e-6
	}
	dLon := radiusM / (earthRadiusM * cosLat) * 180 / math.Pi
	b := BBox{
		MinLat: clamp(lat-dLat, -90, 90),
		MaxLat: clamp(lat+dLat, -90, 90),
		MinLon: lon - dLon,
		MaxLon: lon + dLon,
	}
	// Антимеридиан: расширяем до полного диапазона долготы, чтобы не терять
	// наблюдения. Точная проверка расстояния отфильтрует лишнее.
	if b.MinLon < -180 || b.MaxLon > 180 {
		b.MinLon, b.MaxLon = -180, 180
	}
	return b
}

// Contains проверяет попадание точки в bbox.
func (b BBox) Contains(lat, lon float64) bool {
	return lat >= b.MinLat && lat <= b.MaxLat && lon >= b.MinLon && lon <= b.MaxLon
}

// DistanceM — расстояние по большому кругу (haversine) в метрах.
func DistanceM(lat1, lon1, lat2, lon2 float64) float64 {
	const earthRadiusM = 6371008.8
	phi1 := lat1 * math.Pi / 180
	phi2 := lat2 * math.Pi / 180
	dPhi := (lat2 - lat1) * math.Pi / 180
	dLambda := (lon2 - lon1) * math.Pi / 180
	sinPhi := math.Sin(dPhi / 2)
	sinLambda := math.Sin(dLambda / 2)
	a := sinPhi*sinPhi + math.Cos(phi1)*math.Cos(phi2)*sinLambda*sinLambda
	if a > 1 {
		a = 1
	}
	return 2 * earthRadiusM * math.Asin(math.Sqrt(a))
}

// DistanceToSegmentM — приближённое расстояние от точки до отрезка [a,b] в
// метрах (локальная равнопромежуточная проекция). Используется для расстояния
// до линии/улицы при геообогащении, не для юридически значимых измерений.
func DistanceToSegmentM(lat, lon, aLat, aLon, bLat, bLon float64) float64 {
	const mPerDegLat = 111132.92
	cosLat := math.Cos(lat * math.Pi / 180)
	if math.Abs(cosLat) < 1e-6 {
		cosLat = 1e-6
	}
	mPerDegLon := 111412.84 * cosLat

	ax := (aLon - lon) * mPerDegLon
	ay := (aLat - lat) * mPerDegLat
	bx := (bLon - lon) * mPerDegLon
	by := (bLat - lat) * mPerDegLat
	dx := bx - ax
	dy := by - ay
	den := dx*dx + dy*dy
	if den == 0 {
		return math.Hypot(ax, ay)
	}
	t := -(ax*dx + ay*dy) / den
	t = clamp(t, 0, 1)
	px := ax + t*dx
	py := ay + t*dy
	return math.Hypot(px, py)
}

func clamp(v, min, max float64) float64 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}
