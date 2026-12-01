package chstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"ocenka/services/market/internal/domain"
)

// historyColumns — канонический список колонок истории наблюдений. Тот же
// список (плюс chunk_index) используется для staging: INSERT SELECT между ними
// не должен расходиться по порядку.
var historyColumns = []string{
	"observation_id", "listing_id", "scope_key", "scope_kind", "tenant_id", "domain",
	"source_code", "external_id", "source_url", "observed_at", "published_at", "ingested_at",
	"batch_id", "schema_version", "normalization_version", "payload_sha256",
	"region_id", "region_code", "city_id", "city", "district", "address", "lat", "lon", "h3_cell",
	"property_type", "deal_type", "price_kind", "price", "currency", "price_per_m2",
	"price_per_m2_derived", "area_m2", "area_unit", "rooms", "floor", "floors_total",
	"year_built", "wall_material", "condition", "attributes", "quality_score", "quality_flags",
	"is_active", "description",
}

// currencyOrXXX возвращает ISO-код ровно из 3 символов. XXX — «валюта не
// указана» по ISO 4217; пустая строка в FixedString(3) дала бы бинарные нули.
func currencyOrXXX(c string) string {
	c = strings.ToUpper(strings.TrimSpace(c))
	if len(c) != 3 {
		return "XXX"
	}
	return c
}

func nv[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func timeOrNil(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

// InsertStaging пишет нормализованные наблюдения партии в staging крупными
// пакетами. Один INSERT на строку не выполняется. Пакет ограничен и по числу
// строк (MARKET_CH_INSERT_BATCH_ROWS), и по оценке байт (32 MiB), чтобы широкие
// записи не приводили к слишком большим блокам.
func (s *Store) InsertStaging(ctx context.Context, batchID uuid.UUID, chunkIndex int, obs []domain.Observation, batchRows int) (int, error) {
	if len(obs) == 0 {
		return 0, nil
	}
	if batchRows <= 0 {
		batchRows = 10000
	}
	const maxBatchBytes = 32 << 20
	cols := append(append([]string{}, historyColumns...), "chunk_index")
	insertSQL := "INSERT INTO market.ingest_staging (" + strings.Join(cols, ", ") + ")"
	written := 0
	for start := 0; start < len(obs); {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		// Определяем границу пакета по строкам и байтам.
		end := start
		var bytesEstimate int64
		for end < len(obs) && end-start < batchRows {
			bytesEstimate += estimateRowBytes(&obs[end])
			end++
			if bytesEstimate >= maxBatchBytes {
				break
			}
		}
		batch, err := s.conn.PrepareBatch(ctx, insertSQL)
		if err != nil {
			return written, fmt.Errorf("prepare staging insert: %w", err)
		}
		for i := start; i < end; i++ {
			if err := batch.Append(stagingRow(&obs[i], chunkIndex)...); err != nil {
				_ = batch.Abort()
				return written, fmt.Errorf("append staging row: %w", err)
			}
		}
		if err := batch.Send(); err != nil {
			return written, fmt.Errorf("send staging batch: %w", err)
		}
		written += end - start
		start = end
	}
	return written, nil
}

// estimateRowBytes — грубая оценка размера строки для ограничения размера блока
// INSERT (не для sizing на диске).
func estimateRowBytes(o *domain.Observation) int64 {
	n := int64(256 + len(o.SourceURL) + len(o.Address) + len(o.District) + len(o.Description))
	for k, v := range o.Attributes {
		n += int64(len(k) + len(v))
	}
	return n
}

func stagingRow(o *domain.Observation, chunkIndex int) []any {
	return []any{
		o.ObservationID, o.ListingID, o.ScopeKey, o.ScopeKind, o.TenantID, o.Domain,
		o.SourceCode, o.ExternalID, o.SourceURL, o.ObservedAt.UTC(), timeOrNil(o.PublishedAt),
		o.IngestedAt.UTC(), o.BatchID, uint16(o.SchemaVersion), uint16(o.NormalizationVersion),
		o.PayloadSHA256,
		o.RegionID, o.RegionCode, o.CityID, o.City, o.District, o.Address,
		nv(o.Lat), nv(o.Lon), o.H3Cell,
		o.PropertyType, o.DealType, o.PriceKind,
		nv(o.Price), currencyOrXXX(o.Currency), nv(o.PricePerM2),
		boolToU8(o.PricePerM2Derived), nv(o.AreaM2), o.AreaUnit,
		nvU8(o.Rooms), nvU16(o.Floor), nvU16(o.FloorsTotal), nvU16(o.YearBuilt),
		o.WallMaterial, o.Condition, attributesOrEmpty(o.Attributes),
		uint8(o.QualityScore), flagsOrEmpty(o.QualityFlags), boolToU8(o.IsActive),
		o.Description,
		uint16(chunkIndex),
	}
}

func nvU8(p *int) any {
	if p == nil {
		return nil
	}
	if *p < 0 {
		return nil
	}
	if *p > 255 {
		return uint8(255)
	}
	return uint8(*p)
}

func nvU16(p *int) any {
	if p == nil {
		return nil
	}
	if *p < 0 {
		return nil
	}
	if *p > 65535 {
		return uint16(65535)
	}
	return uint16(*p)
}

func boolToU8(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

func attributesOrEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func flagsOrEmpty(f []string) []string {
	if f == nil {
		return []string{}
	}
	return f
}

// ExistingObservations возвращает уже опубликованные наблюдения по их id:
// observation_id → payload_sha256. Используется для дедупликации в пределах
// партии против ClickHouse и для обнаружения конфликтов идентичности.
//
// Точечные выборки идут по первичному ключу реестра (observation_id),
// порциями, чтобы не отправлять десятки тысяч параметров одним запросом.
func (s *Store) ExistingObservations(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	// Размер страницы большой осознанно: ids передаются ОДНИМ параметром-массивом.
	// Прежняя версия подставляла по `?` на каждый id — clickhouse-go связывает
	// аргументы по одному, и 98 тыс. ids превращались в ~180 с на партию
	// (измерено: 181 189 мс против 4-5 с самого запроса в ClickHouse).
	const pageSize = 20000
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	for start := 0; start < len(unique); start += pageSize {
		end := start + pageSize
		if end > len(unique) {
			end = len(unique)
		}
		part := unique[start:end]
		// Без FINAL: реестр — ReplacingMergeTree с ORDER BY observation_id, и
		// поиск по списку id читает только нужные гранулы. FINAL заставлял
		// ClickHouse сливать части и на десятках миллионов строк упирался в
		// лимит памяти сервера (code 241). Дубликаты в реестре возможны только
		// после сбоя публикации; map ниже оставляет последнюю версию, что для
		// дедупликации достаточно.
		query := "SELECT observation_id, payload_sha256 FROM market.observation_registry WHERE observation_id IN ?"
		rows, err := s.conn.Query(ctx, query, part)
		if err != nil {
			return nil, fmt.Errorf("lookup existing observations: %w", err)
		}
		for rows.Next() {
			var id, hash string
			if err := rows.Scan(&id, &hash); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = hash
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// StagingCount считает строки партии в staging (сверка перед публикацией).
func (s *Store) StagingCount(ctx context.Context, batchID uuid.UUID) (int64, error) {
	var n int64
	if err := s.conn.QueryRow(ctx,
		"SELECT toInt64(count()) FROM market.ingest_staging WHERE batch_id = ?", batchID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count staging: %w", err)
	}
	return n, nil
}

// StagingDistinctCount считает уникальные observation_id партии в staging.
// Разница с StagingCount — дубли внутри партии (например, файл содержит одно
// наблюдение дважды в разных chunk'ах).
func (s *Store) StagingDistinctCount(ctx context.Context, batchID uuid.UUID) (int64, error) {
	var n int64
	if err := s.conn.QueryRow(ctx,
		"SELECT toInt64(uniqExact(observation_id)) FROM market.ingest_staging WHERE batch_id = ?", batchID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count distinct staging: %w", err)
	}
	return n, nil
}

// HistoryDistinctCount — сколько уникальных наблюдений партии реально попало в
// историю (проверка фактической записи после publish).
func (s *Store) HistoryDistinctCount(ctx context.Context, batchID uuid.UUID) (int64, error) {
	var n int64
	if err := s.conn.QueryRow(ctx,
		"SELECT toInt64(uniqExact(observation_id)) FROM market.listings_history WHERE batch_id = ?", batchID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count history of batch: %w", err)
	}
	return n, nil
}

// DeleteStagingChunk удаляет строки chunk'а из staging и ждёт завершения
// mutation. Нужно при повторной обработке chunk'а после сбоя: иначе повторная
// вставка удвоила бы строки staging (и сверка счётчиков не сошлась бы).
func (s *Store) DeleteStagingChunk(ctx context.Context, batchID uuid.UUID, chunkIndex int) error {
	if err := s.conn.Exec(ctx,
		"ALTER TABLE market.ingest_staging DELETE WHERE batch_id = ? AND chunk_index = ?",
		batchID, uint16(chunkIndex)); err != nil {
		return fmt.Errorf("delete staging chunk: %w", err)
	}
	// Ожидание mutation ограничено: за это время удаление обычно завершается.
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := s.conn.Query(ctx, `
			SELECT toInt64(count()) FROM system.mutations
			WHERE database = currentDatabase() AND table = 'ingest_staging' AND NOT is_done`)
		if err != nil {
			return nil // диагностический запрос не должен ломать импорт
		}
		var pending int64
		if rows.Next() {
			if err := rows.Scan(&pending); err != nil {
				rows.Close()
				return nil
			}
		}
		rows.Close()
		if pending == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("staging delete mutation did not finish within 30s")
}

// PublishResult — итог публикации.
type PublishResult struct {
	Rows    int64
	Token   string
	Skipped bool
}

// PublishBatch переносит данные партии из staging в историю/реестр/current.
//
// Протокол публикации:
//  1. сверка staging-счётчика с ожидаемым (вызывающий проверяет принятые строки);
//  2. INSERT … SELECT в listings_history с insert_deduplication_token =
//     "publish:<batch>", поэтому повторный publish той же партии в пределах окна
//     дедупликации ClickHouse не создаёт дублей;
//  3. реестр идентичностей (ReplacingMergeTree → логическая уникальность);
//  4. current (ReplacingMergeTree(version) → последняя версия объявления).
//
// После успешного возврата вызывающий пишет watermark в PostgreSQL — это точка
// фиксации публикации. Физические дубли (если окно дедупликации истекло) не
// искажают логику: ReplacingMergeTree с payload_sha256 в ключе схлопывает
// идентичные наблюдения при чтении через FINAL, а уникальность observation_id
// гарантирует стабильная идентичность.
// PublishStages —已完成ные стадии публикации (передаются из PostgreSQL).
type PublishStages struct {
	History  bool
	Registry bool
	Current  bool
}

// PublishOptions управляет повторной публикацией: выполненные стадии
// пропускаются, а OnStage вызывается после каждой успешной вставки, чтобы
// оркестратор зафиксировал прогресс в PostgreSQL.
type PublishOptions struct {
	Stages  PublishStages
	OnStage func(stage string) error
}

func (s *Store) PublishBatch(ctx context.Context, batchID uuid.UUID, opts PublishOptions) (PublishResult, error) {
	rows, err := s.StagingCount(ctx, batchID)
	if err != nil {
		return PublishResult{}, err
	}
	if rows == 0 {
		return PublishResult{Rows: 0, Skipped: true}, nil
	}
	token := "publish:" + batchID.String()
	mark := func(stage string) error {
		if opts.OnStage == nil {
			return nil
		}
		return opts.OnStage(stage)
	}

	// Каждая вставка идемпотентна по insert_deduplication_token: повтор после
	// падения не создаёт вторых копий, даже если отметка стадии не успела
	// записаться в PostgreSQL.
	if !opts.Stages.History {
		cols := strings.Join(historyColumns, ", ")
		historyInsert := fmt.Sprintf(
			`INSERT INTO market.listings_history (%s) SELECT %s FROM market.ingest_staging WHERE batch_id = ? SETTINGS insert_deduplication_token = ?`,
			cols, cols)
		if err := s.conn.Exec(ctx, historyInsert, batchID, token); err != nil {
			return PublishResult{}, fmt.Errorf("publish history: %w", err)
		}
		if err := mark("history"); err != nil {
			return PublishResult{}, err
		}
	}

	if !opts.Stages.Registry {
		registryInsert := `
		INSERT INTO market.observation_registry
			(observation_id, scope_key, payload_sha256, listing_id, batch_id,
			 first_ingested_at, schema_version, normalization_version)
		SELECT observation_id, scope_key, payload_sha256, listing_id, batch_id,
		       ingested_at, schema_version, normalization_version
		FROM market.ingest_staging WHERE batch_id = ?
		SETTINGS insert_deduplication_token = ?`
		if err := s.conn.Exec(ctx, registryInsert, batchID, "registry:"+batchID.String()); err != nil {
			return PublishResult{}, fmt.Errorf("publish registry: %w", err)
		}
		if err := mark("registry"); err != nil {
			return PublishResult{}, err
		}
	}

	if !opts.Stages.Current {
		currentInsert := `
		INSERT INTO market.listings_current
			(listing_id, observation_id, scope_key, scope_kind, tenant_id, domain, source_code,
			 external_id, observed_at, version, price, currency, price_kind, deal_type,
			 price_per_m2, area_m2, property_type, region_id, region_code, city_id, city,
			 lat, lon, h3_cell, is_active, batch_id, ingested_at)
		SELECT listing_id, observation_id, scope_key, scope_kind, tenant_id, domain, source_code,
			 external_id, observed_at, toUnixTimestamp64Milli(observed_at), price, currency,
			 price_kind, deal_type, price_per_m2, area_m2, property_type, region_id, region_code,
			 city_id, city, lat, lon, h3_cell, is_active, batch_id, ingested_at
		FROM market.ingest_staging WHERE batch_id = ?
		SETTINGS insert_deduplication_token = ?`
		if err := s.conn.Exec(ctx, currentInsert, batchID, "current:"+batchID.String()); err != nil {
			return PublishResult{}, fmt.Errorf("publish current: %w", err)
		}
		if err := mark("current"); err != nil {
			return PublishResult{}, err
		}
	}

	return PublishResult{Rows: rows, Token: token}, nil
}

// PurgeStaging удаляет строки партии из staging. Используется ALTER DELETE, а
// не лёгкий DELETE: партия может занимать много месяцев-партиций, а mutation
// выполняется асинхронно и не блокирует публикацию. Ошибку очистки не считаем
// фатальной — данные уже опубликованы.
func (s *Store) PurgeStaging(ctx context.Context, batchID uuid.UUID) error {
	// mutations_sync=1: очистка должна завершиться до повторного прохода, иначе
	// staging ещё содержит строки прошлой попытки и сверка падает
	// («accepted=0 but staging has N distinct rows»).
	if err := s.conn.Exec(ctx,
		"ALTER TABLE market.ingest_staging DELETE WHERE batch_id = ? SETTINGS mutations_sync = 1", batchID); err != nil {
		return fmt.Errorf("purge staging: %w", err)
	}
	return nil
}

// PublishScopeWatermarkTime возвращает максимальный observed_at партии (для
// watermark по данным, а не по времени обработки).
func (s *Store) PublishScopeWatermarkTime(ctx context.Context, batchID uuid.UUID) (time.Time, bool, error) {
	var max time.Time
	if err := s.conn.QueryRow(ctx,
		"SELECT max(observed_at) FROM market.listings_history WHERE batch_id = ?", batchID).Scan(&max); err != nil {
		return time.Time{}, false, fmt.Errorf("watermark time: %w", err)
	}
	if max.IsZero() || max.Unix() <= 0 {
		return time.Time{}, false, nil
	}
	return max.UTC(), true, nil
}

// ActiveParts — число активных частей таблиц истории (наблюдаемость merge backlog).
func (s *Store) ActiveParts(ctx context.Context) (int64, error) {
	var n int64
	if err := s.conn.QueryRow(ctx, `
		SELECT toInt64(count()) FROM system.parts
		WHERE database = currentDatabase() AND table = 'listings_history' AND active`).Scan(&n); err != nil {
		return 0, fmt.Errorf("active parts: %w", err)
	}
	return n, nil
}

// TableSizes — размеры таблиц рынка на диске (для отчёта о sizing).
func (s *Store) TableSizes(ctx context.Context) (map[string]struct{ Rows, Bytes int64 }, error) {
	rows, err := s.conn.Query(ctx, `
		SELECT table, sum(rows) AS r, sum(bytes_on_disk) AS b
		FROM system.parts
		WHERE database = currentDatabase() AND active
		  AND table IN ('listings_history', 'listings_current', 'observation_registry',
		                'market_aggregates', 'ingest_staging')
		GROUP BY table`)
	if err != nil {
		return nil, fmt.Errorf("table sizes: %w", err)
	}
	defer rows.Close()
	out := map[string]struct{ Rows, Bytes int64 }{}
	for rows.Next() {
		var name string
		var r, b int64
		if err := rows.Scan(&name, &r, &b); err != nil {
			return nil, err
		}
		out[name] = struct{ Rows, Bytes int64 }{Rows: r, Bytes: b}
	}
	return out, rows.Err()
}

// RebuildAggregates пересобирает витрины за месяц для scope.
//
// Источник — дедуплицированный срез истории (FINAL) за месяц: повторная
// публикация того же наблюдения не увеличивает агрегат. Запись — новые строки
// с rebuilt_at; ReplacingMergeTree(rebuilt_at) при чтении берёт последнюю сборку
// группы.
func (s *Store) RebuildAggregates(ctx context.Context, scopeKey string, month time.Time) (int64, error) {
	monthStart := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	monthEnd := monthStart.AddDate(0, 1, 0)
	// price/price_per_m2 отфильтрованы по IS NOT NULL, поэтому assumeNotNull
	// безопасен и сохраняет не-Nullable тип состояния агрегата.
	// Пересборка месяца: ReplacingMergeTree(rebuilt_at) хранит несколько версий,
	// чтение с FINAL берёт последнюю. DDL/runtime-ALTER не нужен (у market_app
	// нет прав на ALTER, а users.xml read-only).
	// Явный список колонок обязателен: после ALTER ADD COLUMN новые колонки
	// оказались в конце таблицы (после rebuilt_at), и позиционный INSERT
	// записывал now64() в price_sum.
	query := `
		INSERT INTO market.market_aggregates
			(scope_key, domain, region_id, city_id, property_type, deal_type, price_kind,
			 currency, month, observations, listings, median_price, median_price_per_m2,
			 p25_price_per_m2, p75_price_per_m2, price_sum, ppm_sum, rebuilt_at)
		SELECT
			scope_key,
			domain,
			region_id,
			city_id,
			property_type,
			deal_type,
			price_kind,
			currency,
			toDate(?) AS month,
			toInt64(count()) AS observations,
			toInt64(uniqExact(listing_id)) AS listings,
			quantileTDigestState(0.5)(toFloat64(assumeNotNull(price))) AS median_price,
			quantileTDigestState(0.5)(toFloat64(assumeNotNull(price_per_m2))) AS median_price_per_m2,
			quantileTDigestState(0.25)(toFloat64(assumeNotNull(price_per_m2))) AS p25_price_per_m2,
			quantileTDigestState(0.75)(toFloat64(assumeNotNull(price_per_m2))) AS p75_price_per_m2,
			sum(toFloat64(assumeNotNull(price))) AS price_sum,
			sum(toFloat64(assumeNotNull(price_per_m2))) AS ppm_sum,
			now64(3) AS rebuilt_at
		FROM market.listings_history FINAL
		WHERE scope_key = ? AND observed_at >= ? AND observed_at < ?
		  AND price IS NOT NULL AND price_per_m2 IS NOT NULL
		GROUP BY scope_key, domain, region_id, city_id, property_type, deal_type, price_kind, currency`
	if err := s.conn.Exec(ctx, query, monthStart.Format("2006-01-02"), scopeKey, monthStart, monthEnd); err != nil {
		return 0, fmt.Errorf("rebuild aggregates: %w", err)
	}
	var affected int64
	_ = s.conn.QueryRow(ctx, `
		SELECT toInt64(count()) FROM market.market_aggregates FINAL
		WHERE scope_key = ? AND month = toDate(?)`, scopeKey, monthStart.Format("2006-01-02")).Scan(&affected)
	return affected, nil
}

// RebuildDimensions пересобирает срезы quality-измерений за месяц: стены,
// состояние, эпоха постройки и число комнат (legacy MKT-10). INSERT-only:
// ReplacingMergeTree(rebuilt_at) хранит версии, чтение берёт последнюю.
func (s *Store) RebuildDimensions(ctx context.Context, scopeKey string, month time.Time) (int64, error) {
	monthStart := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	monthEnd := monthStart.AddDate(0, 1, 0)

	// Явный список колонок: ALTER ADD COLUMN дописывает поля в конец, а
	// позиционный INSERT тогда пишет значения не туда (см. MARKET_BENCHMARK §17).
	query := `
		INSERT INTO market.market_dimensions
			(scope_key, domain, dimension, value, month, observations, ppm_sum,
			 median_price_per_m2, min_price_per_m2, max_price_per_m2, currency,
			 property_type, deal_type, rebuilt_at)
		SELECT scope_key, domain, dimension, value, toDate(?) AS month,
		       toInt64(count()) AS observations,
		       sum(toFloat64(assumeNotNull(price_per_m2))) AS ppm_sum,
		       quantileTDigestState(0.5)(toFloat64(assumeNotNull(price_per_m2))) AS median_price_per_m2,
		       minState(toFloat64(assumeNotNull(price_per_m2))) AS min_price_per_m2,
		       maxState(toFloat64(assumeNotNull(price_per_m2))) AS max_price_per_m2,
		       currency, property_type, deal_type,
		       now64(3) AS rebuilt_at
		FROM (
			SELECT scope_key, domain, 'walls' AS dimension,
			       if(wall_material = '', 'не указано', wall_material) AS value,
			       price_per_m2, property_type, deal_type, currency
			FROM market.listings_history FINAL
			WHERE scope_key = ? AND observed_at >= ? AND observed_at < ? AND price_per_m2 IS NOT NULL
			UNION ALL
			SELECT scope_key, domain, 'condition' AS dimension,
			       if(condition = '', 'не указано', condition) AS value,
			       price_per_m2, property_type, deal_type, currency
			FROM market.listings_history FINAL
			WHERE scope_key = ? AND observed_at >= ? AND observed_at < ? AND price_per_m2 IS NOT NULL
			UNION ALL
			SELECT scope_key, domain, 'era' AS dimension,
			       multiIf(year_built IS NULL, 'не указано',
			               year_built < 1940, 'до 1940',
			               year_built < 1970, '1940-1969',
			               year_built < 1991, '1970-1990',
			               year_built < 2011, '1991-2010',
			               'после 2010') AS value,
			       price_per_m2, property_type, deal_type, currency
			FROM market.listings_history FINAL
			WHERE scope_key = ? AND observed_at >= ? AND observed_at < ? AND price_per_m2 IS NOT NULL
			UNION ALL
			SELECT scope_key, domain, 'rooms' AS dimension,
			       if(rooms IS NULL, 'не указано', toString(rooms)) AS value,
			       price_per_m2, property_type, deal_type, currency
			FROM market.listings_history FINAL
			WHERE scope_key = ? AND observed_at >= ? AND observed_at < ? AND price_per_m2 IS NOT NULL
			UNION ALL
			SELECT scope_key, domain, 'price_band' AS dimension,
			       multiIf(price IS NULL, 'не указано',
			               price < 5000000, 'до 5 млн',
			               price < 10000000, '5–10 млн',
			               price < 20000000, '10–20 млн',
			               price < 50000000, '20–50 млн',
			               'свыше 50 млн') AS value,
			       price_per_m2, property_type, deal_type, currency
			FROM market.listings_history FINAL
			WHERE scope_key = ? AND observed_at >= ? AND observed_at < ? AND price_per_m2 IS NOT NULL
			UNION ALL
			SELECT scope_key, domain, 'area_band' AS dimension,
			       multiIf(area_m2 IS NULL, 'не указано',
			               area_m2 < 50, 'до 50 м²',
			               area_m2 < 100, '50–100 м²',
			               area_m2 < 200, '100–200 м²',
			               'свыше 200 м²') AS value,
			       price_per_m2, property_type, deal_type, currency
			FROM market.listings_history FINAL
			WHERE scope_key = ? AND observed_at >= ? AND observed_at < ? AND price_per_m2 IS NOT NULL
			UNION ALL
			SELECT scope_key, domain, 'district' AS dimension,
			       if(district = '', 'не указано', district) AS value,
			       price_per_m2, property_type, deal_type, currency
			FROM market.listings_history FINAL
			WHERE scope_key = ? AND observed_at >= ? AND observed_at < ? AND price_per_m2 IS NOT NULL
		)
		GROUP BY scope_key, domain, dimension, value, property_type, deal_type, currency`

	args := []any{monthStart.Format("2006-01-02")}
	for i := 0; i < 7; i++ {
		args = append(args, scopeKey, monthStart, monthEnd)
	}
	if err := s.conn.Exec(ctx, query, args...); err != nil {
		return 0, fmt.Errorf("rebuild dimensions: %w", err)
	}
	var affected int64
	_ = s.conn.QueryRow(ctx, `
		SELECT toInt64(count()) FROM market.market_dimensions FINAL
		WHERE scope_key = ? AND month = toDate(?)`, scopeKey, monthStart.Format("2006-01-02")).Scan(&affected)
	return affected, nil
}
