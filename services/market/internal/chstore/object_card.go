package chstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/shopspring/decimal"

	"ocenka/services/market/internal/objectcard"
)

// ErrObjectCardObservationNotFound — наблюдение не найдено в видимых scope.
var ErrObjectCardObservationNotFound = errors.New("object card: observation not found")

func decimalStringPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(2)
	return &s
}

func uint8IntPtr(v *uint8) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

func uint16IntPtr(v *uint16) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

// ObjectCardResolveObservation — быстрый (без FINAL) поиск listing_id по
// observation_id для входа карточки по observation_id / obs:<id>.
//
// Замеры 18.12.2026 (14,9 млн строк, 14,9 млн observation_id):
//   - listings_history FINAL по observation_id — 1,27–2,07 с (FINAL читает все
//     партиции/части, несмотря на primary key);
//   - listings_history без FINAL, ORDER BY observed_at DESC, ingested_at DESC
//     LIMIT 1 — ~35 мс: чтение останавливается на первой подходящей грануле.
//
// Для резолва listing_id достаточно одной строки: у всех версий одного
// observation_id listing_id одинаков. Полный CH-снимок (attributes и т.п.)
// читается отдельно и только при явном обогащении.
func (s *Store) ObjectCardResolveObservation(ctx context.Context, scopeKeys []string, observationID string) (string, error) {
	if len(scopeKeys) == 0 {
		return "", fmt.Errorf("object card resolve observation: scope is required")
	}
	if strings.TrimSpace(observationID) == "" {
		return "", fmt.Errorf("object card resolve observation: observation_id is required")
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(scopeKeys)), ",")
	args := make([]any, 0, len(scopeKeys)+1)
	for _, k := range scopeKeys {
		args = append(args, k)
	}
	args = append(args, observationID)
	query := fmt.Sprintf(`
		SELECT listing_id
		FROM market.listings_history
		WHERE scope_key IN (%s) AND observation_id = ?
		ORDER BY observed_at DESC, ingested_at DESC
		LIMIT 1`, placeholders)
	var listingID string
	if err := s.conn.QueryRow(ctx, query, args...).Scan(&listingID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrObjectCardObservationNotFound
		}
		return "", fmt.Errorf("object card resolve observation: %w", err)
	}
	return listingID, nil
}

// ObjectCardObservation — точечное чтение наблюдения из market.listings_history
// по (scope_key, observation_id) для необязательного CH-обогащения карточки
// (нормализованные wall_material / condition / attributes).
//
// ВАЖНО: без FINAL + ORDER BY observed_at DESC, ingested_at DESC LIMIT 1.
// Замеры: FINAL по observation_id — 1,27–2,07 с; без FINAL — ~35 мс.
// Дедупликация тем же правилом, что в GetObservation (последняя по observed_at
// и ingested_at строка). Вызывать только при include_ch=1 и с коротким
// таймаутом (в API — 150 мс).
func (s *Store) ObjectCardObservation(ctx context.Context, scopeKeys []string, observationID string) (objectcard.CHObservation, error) {
	var out objectcard.CHObservation
	if len(scopeKeys) == 0 {
		return out, fmt.Errorf("object card observation: scope is required")
	}
	if strings.TrimSpace(observationID) == "" {
		return out, fmt.Errorf("object card observation: observation_id is required")
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(scopeKeys)), ",")
	args := make([]any, 0, len(scopeKeys)+1)
	for _, k := range scopeKeys {
		args = append(args, k)
	}
	args = append(args, observationID)
	query := fmt.Sprintf(`
		SELECT observation_id, listing_id, observed_at, published_at, source_code, source_url,
		       property_type, deal_type,
		       price, replaceRegexpAll(toString(currency), '\\x00', '') AS currency,
		       price_per_m2, area_m2, rooms, floor, floors_total, year_built,
		       wall_material, condition, is_active, quality_flags, description,
		       attributes, address, region_code, city, district, lat, lon
		FROM market.listings_history
		WHERE scope_key IN (%s) AND observation_id = ?
		ORDER BY observed_at DESC, ingested_at DESC
		LIMIT 1`, placeholders)

	var (
		price       *decimal.Decimal
		pricePerM2  *decimal.Decimal
		area        *decimal.Decimal
		rooms       *uint8
		floor       *uint16
		floorsTotal *uint16
		yearBuilt   *uint16
		isActive    uint8
		lat, lon    *float64
	)
	err := s.conn.QueryRow(ctx, query, args...).Scan(
		&out.ObservationID, &out.ListingID, &out.ObservedAt, &out.PublishedAt,
		&out.SourceCode, &out.SourceURL,
		&out.PropertyType, &out.DealType,
		&price, &out.Currency,
		&pricePerM2, &area, &rooms, &floor, &floorsTotal, &yearBuilt,
		&out.WallMaterial, &out.Condition, &isActive, &out.QualityFlags, &out.Description,
		&out.Attributes, &out.Address, &out.RegionCode, &out.City, &out.District, &lat, &lon,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return objectcard.CHObservation{}, ErrObjectCardObservationNotFound
		}
		return objectcard.CHObservation{}, fmt.Errorf("object card observation: %w", err)
	}
	out.Price = decimalStringPtr(price)
	out.PricePerM2 = decimalStringPtr(pricePerM2)
	out.AreaM2 = decimalStringPtr(area)
	out.Rooms = uint8IntPtr(rooms)
	out.Floor = uint16IntPtr(floor)
	out.FloorsTotal = uint16IntPtr(floorsTotal)
	out.YearBuilt = uint16IntPtr(yearBuilt)
	out.IsActive = isActive == 1
	out.Lat, out.Lon = lat, lon
	if out.Attributes == nil {
		out.Attributes = map[string]string{}
	}
	out.ObservedAt = out.ObservedAt.UTC()
	if out.PublishedAt != nil {
		p := out.PublishedAt.UTC()
		out.PublishedAt = &p
	}
	return out, nil
}
