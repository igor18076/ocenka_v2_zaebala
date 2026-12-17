package ads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/services/market/internal/domain"
)

// UpsertResult — итог идемпотентной записи пачки версий.
type UpsertResult struct {
	New     int64
	Updated int64
	Skipped int64
}

// UpsertVersions идемпотентно пишет версии объявлений.
//
// Повторная загрузка того же объявления не создаёт дублей:
//   - ads_listings уникален по (source_id, avitoid);
//   - ads_versions уникален по (source_id, avitoid, version_month);
//   - идентичная версия (raw_sha256) пропускается;
//   - цена пишется в ads_price_history один раз на version_id.
func (s *Store) UpsertVersions(ctx context.Context, versions []*Normalized) (UpsertResult, error) {
	var res UpsertResult
	if len(versions) == 0 {
		return res, nil
	}
	const chunk = 200
	for start := 0; start < len(versions); start += chunk {
		end := start + chunk
		if end > len(versions) {
			end = len(versions)
		}
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return res, fmt.Errorf("ads upsert tx: %w", err)
		}
		var chunkRes UpsertResult
		for _, n := range versions[start:end] {
			r, err := upsertVersionTx(ctx, tx, n)
			if err != nil {
				_ = tx.Rollback(ctx)
				return res, err
			}
			chunkRes.New += r.New
			chunkRes.Updated += r.Updated
			chunkRes.Skipped += r.Skipped
		}
		if err := tx.Commit(ctx); err != nil {
			return res, fmt.Errorf("ads upsert commit: %w", err)
		}
		res.New += chunkRes.New
		res.Updated += chunkRes.Updated
		res.Skipped += chunkRes.Skipped
	}
	return res, nil
}

func upsertVersionTx(ctx context.Context, tx pgx.Tx, n *Normalized) (UpsertResult, error) {
	var res UpsertResult
	now := time.Now().UTC()

	var listingID uuid.UUID
	var newListing bool
	err := tx.QueryRow(ctx, `SELECT id FROM ads_listings WHERE source_id = $1 AND avitoid = $2`,
		n.SourceID, n.Avitoid).Scan(&listingID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		err = tx.QueryRow(ctx, `
			INSERT INTO ads_listings (source_id, avitoid, first_seen_at, last_seen_at)
			VALUES ($1, $2, $3, $3) RETURNING id`, n.SourceID, n.Avitoid, now).Scan(&listingID)
		if err != nil {
			return res, fmt.Errorf("ads listing insert: %w", err)
		}
		newListing = true
	case err != nil:
		return res, fmt.Errorf("ads listing select: %w", err)
	default:
		if _, err := tx.Exec(ctx, `UPDATE ads_listings SET last_seen_at = $2, updated_at = now() WHERE id = $1`, listingID, now); err != nil {
			return res, fmt.Errorf("ads listing touch: %w", err)
		}
	}

	var existingID uuid.UUID
	var existingHash string
	var existingNorm int
	var existingObserved time.Time
	err = tx.QueryRow(ctx, `
		SELECT id, raw_sha256, normalization_version, observed_at FROM ads_versions
		WHERE source_id = $1 AND avitoid = $2 AND version_month = $3`,
		n.SourceID, n.Avitoid, n.VersionMonth).Scan(&existingID, &existingHash, &existingNorm,
		&existingObserved)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		id, ierr := insertVersionTx(ctx, tx, listingID, n)
		if ierr != nil {
			return res, ierr
		}
		existingID = id
		if newListing {
			res.New++
		} else {
			res.Updated++
		}
	case err != nil:
		return res, fmt.Errorf("ads version select: %w", err)
	case existingHash != n.RawSHA256:
		// В API иногда встречается несколько версий одного объявления за один
		// месяц (разные time/содержимое). Канонической остаётся самая свежая;
		// остальные сохраняем в ads_version_extras, чтобы не терять данные API.
		switch {
		case n.ObservedAt.After(existingObserved):
			if aerr := archiveExistingVersionTx(ctx, tx, existingID); aerr != nil {
				return res, aerr
			}
			if uerr := updateVersionTx(ctx, tx, existingID, n); uerr != nil {
				return res, uerr
			}
			res.Updated++
		case n.ObservedAt.Before(existingObserved):
			if aerr := archiveIncomingVersionTx(ctx, tx, n); aerr != nil {
				return res, aerr
			}
			res.Updated++
		default:
			// Одинаковое время, разное содержимое: выбор канонической версии
			// детерминирован по raw_sha256, вторая запись уходит в extras.
			if n.RawSHA256 > existingHash {
				if aerr := archiveExistingVersionTx(ctx, tx, existingID); aerr != nil {
					return res, aerr
				}
				if uerr := updateVersionTx(ctx, tx, existingID, n); uerr != nil {
					return res, uerr
				}
			} else if aerr := archiveIncomingVersionTx(ctx, tx, n); aerr != nil {
				return res, aerr
			}
			res.Updated++
		}
	case existingNorm != n.NormalizationVersion:
		if uerr := updateVersionTx(ctx, tx, existingID, n); uerr != nil {
			return res, uerr
		}
		res.Updated++
	default:
		res.Skipped++
	}

	// История цен: запись добавляется только при новом/изменившемся прайсе.
	// Повторная загрузка того же объявления не плодит строки.
	if _, err := tx.Exec(ctx, `
		INSERT INTO ads_price_history (listing_id, version_id, price, price_per_m2, currency, observed_at)
		SELECT $1, $2, $3, $4, $5, $6
		WHERE NOT EXISTS (
			SELECT 1 FROM ads_price_history
			WHERE listing_id = $1 AND price IS NOT DISTINCT FROM $3 AND price_per_m2 IS NOT DISTINCT FROM $4
		)`,
		listingID, existingID, n.Price, n.PricePerM2, n.Currency, n.ObservedAt); err != nil {
		return res, fmt.Errorf("ads price history: %w", err)
	}

	// Текущая версия listing — самая свежая по observed_at.
	apiActual := any(nil)
	if n.APIIsActual != nil {
		apiActual = *n.APIIsActual == 1 || *n.APIIsActual == 11
	}
	if _, err := tx.Exec(ctx, `
		UPDATE ads_listings l
		SET current_version_id = $2, current_price = $3, current_price_per_m2 = $4,
			current_area_m2 = $5, current_region = $6, current_city = $7,
			current_property_type = $8, current_deal_type = $9, current_observed_at = $10,
			is_actual = CASE
				WHEN $11::boolean IS NULL THEN l.is_actual
				WHEN l.last_check_at IS NULL OR l.last_check_at <= $10 THEN $11::boolean
				ELSE l.is_actual END,
			updated_at = now()
		WHERE l.id = $1 AND (l.current_observed_at IS NULL OR $10 >= l.current_observed_at)`,
		listingID, existingID, n.Price, n.PricePerM2, n.AreaM2, n.Region, n.City,
		n.PropertyType, n.DealType, n.ObservedAt, apiActual); err != nil {
		return res, fmt.Errorf("ads listing current: %w", err)
	}
	return res, nil
}

// archiveExistingVersionTx сохраняет текущую каноническую версию в extras
// перед заменой более свежей записью API (или при равном времени).
func archiveExistingVersionTx(ctx context.Context, tx pgx.Tx, versionID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO ads_version_extras
			(source_id, avitoid, provider_id, version_month, observed_at, api_time,
			 raw_sha256, raw, quality_score, quality_flags)
		SELECT source_id, avitoid, provider_id, version_month, observed_at, api_time,
		       raw_sha256, raw, quality_score, quality_flags
		FROM ads_versions WHERE id = $1
		ON CONFLICT (source_id, avitoid, provider_id, observed_at, raw_sha256) DO NOTHING`,
		versionID); err != nil {
		return fmt.Errorf("ads archive existing version: %w", err)
	}
	return nil
}

// archiveIncomingVersionTx сохраняет версию API, которая не стала канонической
// (более старая, чем уже сохранённая за этот месяц, либо проигравшая tie-break).
func archiveIncomingVersionTx(ctx context.Context, tx pgx.Tx, n *Normalized) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO ads_version_extras
			(source_id, avitoid, provider_id, version_month, observed_at, api_time,
			 raw_sha256, raw, quality_score, quality_flags)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (source_id, avitoid, provider_id, observed_at, raw_sha256) DO NOTHING`,
		n.SourceID, n.Avitoid, n.ProviderID, n.VersionMonth, n.ObservedAt, n.APITime,
		n.RawSHA256, string(n.RawJSON), n.QualityScore, n.QualityFlags); err != nil {
		return fmt.Errorf("ads archive incoming version: %w", err)
	}
	return nil
}

// versionArgs — значения полей ads_versions в порядке, общем для INSERT/UPDATE.
//
// Для новых записей description и normalized JSONB не дублируются в PostgreSQL:
// полное сырьё (включая описание) хранится в raw, а нормализованные поля — в
// отдельных колонках. Это существенно снижает объём при полной выгрузке
// (сотни миллионов версий); старые строки сохраняют прежние значения.
func versionArgs(listingID uuid.UUID, n *Normalized) []any {
	return []any{
		listingID, n.SourceID, n.Avitoid, n.ProviderID, n.VersionMonth, n.ObservedAt, n.APITime,
		n.SourceCreatedAt, n.SourceUpdatedAt, n.CategoryID, n.Cat1ID, n.Cat2ID,
		n.PropertyType, n.DealType, n.PriceKind, n.Price, n.Currency, n.PriceMetric, n.PricePerM2, n.AreaM2,
		n.Rooms, n.Floor, n.FloorsTotal, n.YearBuilt, n.Title, "", n.URL,
		n.Region, n.City, n.District, n.Address, n.Metro, n.Lat, n.Lon, n.PersonTypeID, n.APIIsActual,
		string(n.RawJSON), "{}", n.RawSHA256, n.QualityScore, n.QualityFlags,
		n.NormalizationVersion,
	}
}

const versionInsertSQL = `
	INSERT INTO ads_versions
		(listing_id, source_id, avitoid, provider_id, version_month, observed_at, api_time,
		 source_created_at, source_updated_at, category_id, cat1_id, cat2_id,
		 property_type, deal_type, price_kind, price, currency, price_metric, price_per_m2, area_m2,
		 rooms, floor, floors_total, year_built, title, description, url,
		 region, city, district, address, metro, lat, lon, person_type_id, api_is_actual,
		 raw, normalized, raw_sha256, quality_score, quality_flags, normalization_version)
	VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,
		$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33,$34,$35,$36,$37,$38,$39,$40,$41,$42)
	RETURNING id`

const versionUpdateSQL = `
	UPDATE ads_versions SET
		provider_id = $2, observed_at = $3, api_time = $4, source_created_at = $5, source_updated_at = $6,
		category_id = $7, cat1_id = $8, cat2_id = $9, property_type = $10, deal_type = $11, price_kind = $12,
		price = $13, currency = $14, price_metric = $15, price_per_m2 = $16, area_m2 = $17,
		rooms = $18, floor = $19, floors_total = $20, year_built = $21, title = $22, description = $23,
		url = $24, region = $25, city = $26, district = $27, address = $28, metro = $29, lat = $30, lon = $31,
		person_type_id = $32, api_is_actual = $33, raw = $34, normalized = $35, raw_sha256 = $36,
		quality_score = $37, quality_flags = $38, normalization_version = $39, normalized_at = now(), updated_at = now()
	WHERE id = $1`

func insertVersionTx(ctx context.Context, tx pgx.Tx, listingID uuid.UUID, n *Normalized) (uuid.UUID, error) {
	var id uuid.UUID
	if err := tx.QueryRow(ctx, versionInsertSQL, versionArgs(listingID, n)...).Scan(&id); err != nil {
		return uuid.Nil, fmt.Errorf("ads version insert: %w", err)
	}
	return id, nil
}

func updateVersionTx(ctx context.Context, tx pgx.Tx, versionID uuid.UUID, n *Normalized) error {
	args := []any{
		versionID, n.ProviderID, n.ObservedAt, n.APITime, n.SourceCreatedAt, n.SourceUpdatedAt,
		n.CategoryID, n.Cat1ID, n.Cat2ID, n.PropertyType, n.DealType, n.PriceKind,
		n.Price, n.Currency, n.PriceMetric, n.PricePerM2, n.AreaM2,
		n.Rooms, n.Floor, n.FloorsTotal, n.YearBuilt, n.Title, "", n.URL,
		n.Region, n.City, n.District, n.Address, n.Metro, n.Lat, n.Lon,
		n.PersonTypeID, n.APIIsActual, string(n.RawJSON), "{}", n.RawSHA256,
		n.QualityScore, n.QualityFlags, n.NormalizationVersion,
	}
	if _, err := tx.Exec(ctx, versionUpdateSQL, args...); err != nil {
		return fmt.Errorf("ads version update: %w", err)
	}
	return nil
}

// Check — результат проверки актуальности одного объявления.
type Check struct {
	SourceID   int
	Avitoid    string
	ProviderID string
	IsActual   bool
	CheckedAt  time.Time
	APITime    string
	URL        string
	Raw        map[string]any
}

// UpsertChecks сохраняет результаты проверки актуальности. Отсутствие записи
// не трактуется как снятие объявления с публикации.
//
// Важно: проверка НЕ создаёт ads_listings для неизвестного объявления.
// Раньше checkfeed для sources 3/5/6 вставлял listing-заглушку, и если версия
// так и не приходила (источник не входит в историческую выгрузку или
// объявление вне категорий), оставался «осиротевший» listing без версий.
// Теперь проверка сохраняется с listing_id = NULL; привязка появится, если
// объявление позднее попадёт в импорт (сама проверка остаётся в истории).
func (s *Store) UpsertChecks(ctx context.Context, checks []Check) (int64, error) {
	if len(checks) == 0 {
		return 0, nil
	}
	var processed int64
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("ads checks tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, c := range checks {
		raw := c.Raw
		if raw == nil {
			raw = map[string]any{}
		}
		rawJSON, merr := json.Marshal(raw)
		if merr != nil {
			rawJSON = []byte("{}")
		}
		var listingID uuid.UUID
		var listingArg any
		var hasListing bool
		err := tx.QueryRow(ctx, `SELECT id FROM ads_listings WHERE source_id = $1 AND avitoid = $2`,
			c.SourceID, c.Avitoid).Scan(&listingID)
		switch {
		case err == nil:
			hasListing = true
			listingArg = listingID
		case errors.Is(err, pgx.ErrNoRows):
			// Неизвестное объявление: не создаём listing-заглушку (см. комментарий
			// к функции); сохраняем проверку с listing_id = NULL.
			listingArg = nil
		default:
			return processed, fmt.Errorf("ads check listing select: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO ads_actual_checks
				(source_id, avitoid, provider_id, is_actual, checked_at, api_time, url, listing_id, raw)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (source_id, avitoid, checked_at) DO NOTHING`,
			c.SourceID, c.Avitoid, c.ProviderID, c.IsActual, c.CheckedAt, c.APITime, c.URL, listingArg, rawJSON); err != nil {
			return processed, fmt.Errorf("ads check insert: %w", err)
		}
		if hasListing {
			if _, err := tx.Exec(ctx, `
				UPDATE ads_listings
				SET last_check_at = GREATEST(COALESCE(last_check_at, to_timestamp(0)), $2),
					is_actual = CASE
						WHEN $2 >= COALESCE(last_check_at, to_timestamp(0)) THEN $3
						ELSE is_actual END,
					updated_at = now()
				WHERE id = $1`, listingID, c.CheckedAt, c.IsActual); err != nil {
				return processed, fmt.Errorf("ads listing check update: %w", err)
			}
		}
		processed++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("ads checks commit: %w", err)
	}
	return processed, nil
}

// LoadParamDefs читает справочник параметров категории.
func (s *Store) LoadParamDefs(ctx context.Context, categoryID int) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT param_code, param_name FROM ads_param_defs WHERE category_id = $1`, categoryID)
	if err != nil {
		return nil, fmt.Errorf("ads param defs: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var code, name string
		if err := rows.Scan(&code, &name); err != nil {
			return nil, err
		}
		out[code] = name
	}
	return out, rows.Err()
}

// SaveParamDefs сохраняет справочник параметров категории.
func (s *Store) SaveParamDefs(ctx context.Context, categoryID int, defs map[string]string) error {
	if len(defs) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for code, name := range defs {
		if strings.TrimSpace(code) == "" || strings.TrimSpace(name) == "" {
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO ads_param_defs (category_id, param_code, param_name, updated_at)
			VALUES ($1, $2, $3, now())
			ON CONFLICT (category_id, param_code) DO UPDATE
			SET param_name = EXCLUDED.param_name, updated_at = now()`, categoryID, code, name); err != nil {
			return fmt.Errorf("ads param def save: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// ParamDefsAge возвращает возраст справочника категории (ok=false, если нет).
func (s *Store) ParamDefsAge(ctx context.Context, categoryID int) (time.Duration, bool, error) {
	var updated *time.Time
	err := s.pool.QueryRow(ctx, `SELECT max(updated_at) FROM ads_param_defs WHERE category_id = $1`, categoryID).Scan(&updated)
	if err != nil {
		return 0, false, err
	}
	if updated == nil {
		return 0, false, nil
	}
	return time.Since(*updated), true, nil
}

// dbBoolTrue helper (не используется в SQL, оставлен для читаемости).
var _ = domain.DealSale
