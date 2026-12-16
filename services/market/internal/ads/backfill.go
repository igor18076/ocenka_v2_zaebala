package ads

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"ocenka/services/market/internal/metrics"
)

// backfillPageLimit — максимальный размер страницы startid-выгрузки.
const backfillPageLimit = 1000

// BackfillPlanItem — элемент плана полной выгрузки: категория и (опционально)
// регион, сканируемые в порядке Priority.
type BackfillPlanItem struct {
	CategoryID int
	Region     string
	Priority   int
}

// BackfillScan — состояние полной выгрузки одной категории (в регионе) через
// startid.
type BackfillScan struct {
	CategoryID   int        `json:"category_id"`
	CategoryName string     `json:"category_name,omitempty"`
	Region       string     `json:"region,omitempty"`
	Priority     int        `json:"priority"`
	Status       string     `json:"status"`
	NextStartID  int64      `json:"next_start_id"`
	Pages        int64      `json:"pages"`
	RowsReceived int64      `json:"rows_received"`
	RowsNew      int64      `json:"rows_new"`
	RowsUpdated  int64      `json:"rows_updated"`
	RowsSkipped  int64      `json:"rows_skipped"`
	RowsRejected int64      `json:"rows_rejected"`
	LastError    string     `json:"last_error"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// EnsureBackfillScans создаёт/обновляет план полной выгрузки (идемпотентно).
// Приоритеты существующих строк обновляются, прогресс/курсор сохраняются.
func (s *Store) EnsureBackfillScans(ctx context.Context, plan []BackfillPlanItem) error {
	for _, it := range plan {
		if it.CategoryID <= 0 {
			continue
		}
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO ads_backfill_scans (category_id, region, priority)
			SELECT category_id, $2, $3 FROM ads_categories WHERE category_id = $1
			ON CONFLICT (category_id, region) DO UPDATE
			SET priority = EXCLUDED.priority, updated_at = now()`,
			it.CategoryID, it.Region, it.Priority); err != nil {
			return fmt.Errorf("ads ensure backfill scan %d/%q: %w", it.CategoryID, it.Region, err)
		}
	}
	return nil
}

// ClaimBackfillScan возвращает следующую задачу сканирования по priority:
// сначала приоритетный регион и категории в заданном порядке, затем общий
// проход по всем регионам. nil — все задачи done/failed.
func (s *Store) ClaimBackfillScan(ctx context.Context) (*BackfillScan, error) {
	var b BackfillScan
	var started, finished *time.Time
	err := s.pool.QueryRow(ctx, `
		WITH next AS (
			SELECT category_id, region FROM ads_backfill_scans
			WHERE status IN ('pending', 'running')
			ORDER BY priority, category_id, region
			LIMIT 1
		)
		UPDATE ads_backfill_scans s
		SET status = 'running', started_at = COALESCE(s.started_at, now()), updated_at = now()
		FROM next
		WHERE s.category_id = next.category_id AND s.region = next.region
		RETURNING s.category_id, s.region, s.priority, s.status, s.next_start_id, s.pages,
		          s.rows_received, s.rows_new, s.rows_updated, s.rows_skipped, s.rows_rejected,
		          s.last_error, s.started_at, s.finished_at, s.updated_at`).Scan(
		&b.CategoryID, &b.Region, &b.Priority, &b.Status, &b.NextStartID, &b.Pages, &b.RowsReceived,
		&b.RowsNew, &b.RowsUpdated, &b.RowsSkipped, &b.RowsRejected,
		&b.LastError, &started, &finished, &b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ads claim backfill scan: %w", err)
	}
	b.StartedAt = started
	b.FinishedAt = finished
	return &b, nil
}

// UpdateBackfillScan фиксирует обработанную страницу; done помечает задачу
// (категория+регион) завершённой. Счётчики накапливаются.
func (s *Store) UpdateBackfillScan(ctx context.Context, categoryID int, region string, nextStartID int64,
	received, newCount, updated, skipped, rejected int64, lastErr string, done bool) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE ads_backfill_scans SET
			next_start_id = $3,
			pages = pages + 1,
			rows_received = rows_received + $4,
			rows_new = rows_new + $5,
			rows_updated = rows_updated + $6,
			rows_skipped = rows_skipped + $7,
			rows_rejected = rows_rejected + $8,
			status = CASE WHEN $9 THEN 'done' ELSE 'running' END,
			last_error = $10,
			finished_at = CASE WHEN $9 THEN now() ELSE finished_at END,
			updated_at = now()
		WHERE category_id = $1 AND region = $2`,
		categoryID, region, nextStartID, received, newCount, updated, skipped, rejected, done, lastErr)
	if err != nil {
		return fmt.Errorf("ads update backfill scan %d/%q: %w", categoryID, region, err)
	}
	return nil
}

// SetBackfillError сохраняет текст ошибки страницы, не меняя курсор.
func (s *Store) SetBackfillError(ctx context.Context, categoryID int, region, errText string) error {
	if len(errText) > 500 {
		errText = errText[:500]
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE ads_backfill_scans SET last_error = $3, updated_at = now()
		WHERE category_id = $1 AND region = $2`, categoryID, region, errText)
	if err != nil {
		return fmt.Errorf("ads set backfill error %d/%q: %w", categoryID, region, err)
	}
	return nil
}

// FailBackfillScan помечает задачу failed (постоянная ошибка API/данных).
func (s *Store) FailBackfillScan(ctx context.Context, categoryID int, region, errText string) error {
	if len(errText) > 500 {
		errText = errText[:500]
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE ads_backfill_scans SET status = 'failed', last_error = $3,
			finished_at = now(), updated_at = now()
		WHERE category_id = $1 AND region = $2`, categoryID, region, errText)
	if err != nil {
		return fmt.Errorf("ads fail backfill scan %d/%q: %w", categoryID, region, err)
	}
	return nil
}

// BackfillScans возвращает план полной выгрузки в порядке priority.
func (s *Store) BackfillScans(ctx context.Context) ([]BackfillScan, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT s.category_id, COALESCE(c.name, ''), s.region, s.priority, s.status, s.next_start_id, s.pages,
		       s.rows_received, s.rows_new, s.rows_updated, s.rows_skipped, s.rows_rejected,
		       s.last_error, s.started_at, s.finished_at, s.updated_at
		FROM ads_backfill_scans s
		LEFT JOIN ads_categories c ON c.category_id = s.category_id
		ORDER BY s.priority, s.category_id, s.region`)
	if err != nil {
		return nil, fmt.Errorf("ads backfill scans: %w", err)
	}
	defer rows.Close()
	out := []BackfillScan{}
	for rows.Next() {
		var b BackfillScan
		var started, finished *time.Time
		if err := rows.Scan(&b.CategoryID, &b.CategoryName, &b.Region, &b.Priority, &b.Status, &b.NextStartID, &b.Pages,
			&b.RowsReceived, &b.RowsNew, &b.RowsUpdated, &b.RowsSkipped, &b.RowsRejected,
			&b.LastError, &started, &finished, &b.UpdatedAt); err != nil {
			return nil, err
		}
		b.StartedAt = started
		b.FinishedAt = finished
		out = append(out, b)
	}
	return out, rows.Err()
}

// maxProviderID возвращает максимальный числовой id объявления на странице.
func maxProviderID(rows []json.RawMessage) int64 {
	var max int64
	for _, raw := range rows {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			continue
		}
		s := strings.TrimSpace(asString(m["id"]))
		if s == "" {
			continue
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			continue
		}
		if n > max {
			max = n
		}
	}
	return max
}

// backfillNext вычисляет следующий startid и завершённость категории.
// Если страница заполнена (1000 строк), следующий запрос начинается с
// последнего id (lastID), чтобы повторно получить все версии граничного
// объявления: API сортирует по id, а у объявления может быть несколько
// месячных версий. Если страница неполная — выгрузка категории завершена.
func backfillNext(startID, lastID int64, received int) (next int64, done bool) {
	if received <= 0 {
		return startID, true
	}
	if lastID < startID {
		lastID = startID
	}
	if received < backfillPageLimit {
		return lastID + 1, true
	}
	next = lastID
	if next <= startID {
		// Защита от зацикливания, если API вернул 1000 строк с одним id.
		next = startID + 1
	}
	return next, false
}

// backfillPlan строит порядок полной выгрузки. Если задан приоритетный
// регион, сначала идут все категории в порядке BackfillCategoryOrder по этому
// региону, затем те же категории по всем регионам (общий проход). Иначе —
// один общий проход по категориям. Старый прогресс all-region строк
// (region=”) сохраняется, поэтому уже загруженные диапазоны не теряются.
func (w *Worker) backfillPlan() []BackfillPlanItem {
	cats := w.cfg.BackfillCategoryOrder
	if len(cats) == 0 {
		cats = w.cfg.BackfillCategories
	}
	if len(cats) == 0 {
		return nil
	}
	region := strings.TrimSpace(w.cfg.BackfillPriorityRegion)
	plan := make([]BackfillPlanItem, 0, len(cats)*2)
	if region != "" {
		for i, c := range cats {
			plan = append(plan, BackfillPlanItem{CategoryID: c, Region: region, Priority: i + 1})
		}
		for i, c := range cats {
			plan = append(plan, BackfillPlanItem{CategoryID: c, Region: "", Priority: 100 + i})
		}
		return plan
	}
	for i, c := range cats {
		plan = append(plan, BackfillPlanItem{CategoryID: c, Region: "", Priority: i + 1})
	}
	return plan
}

// backfillStep обрабатывает одну страницу полной выгрузки, если нет готовых
// интервалов (вызывается из tick после ClaimInterval). При ошибке курсор не
// сдвигается: страница будет повторена на следующем тике.
func (w *Worker) backfillStep(ctx context.Context) {
	if !w.cfg.BackfillEnabled || len(w.cfg.BackfillCategories) == 0 || ctx.Err() != nil {
		return
	}
	if paused, _, _ := w.store.Paused(ctx); paused {
		return
	}
	scan, err := w.store.ClaimBackfillScan(ctx)
	if err != nil {
		w.log.Warn("ads backfill claim failed", "error", err)
		return
	}
	if scan == nil {
		return
	}
	rows, err := w.client.ScanListings(ctx, scan.CategoryID, scan.Region, scan.NextStartID, backfillPageLimit)
	if err != nil {
		w.handleBackfillError(ctx, scan, err)
		return
	}
	received := len(rows)
	lastID := maxProviderID(rows)
	nextStart, done := backfillNext(scan.NextStartID, lastID, received)
	if received > 0 && lastID < scan.NextStartID {
		w.log.Warn("ads backfill page has no numeric id; advancing by one",
			"category_id", scan.CategoryID, "region", scan.Region, "start_id", scan.NextStartID)
	}

	defs, _ := w.store.LoadParamDefs(ctx, scan.CategoryID)
	now := time.Now()
	versions := make([]*Normalized, 0, len(rows))
	rejected := 0
	for _, raw := range rows {
		n, nerr := Normalize(raw, defs, now)
		if nerr != nil {
			rejected++
			continue
		}
		versions = append(versions, n)
	}
	if rejected > 0 {
		w.log.Warn("ads backfill rows rejected by normalization", "count", rejected,
			"category_id", scan.CategoryID, "region", scan.Region, "start_id", scan.NextStartID)
	}
	var res UpsertResult
	if len(versions) > 0 {
		res, err = w.store.UpsertVersions(ctx, versions)
		if err != nil {
			w.handleBackfillError(ctx, scan, err)
			return
		}
		metrics.ADSListingsNewTotal.Add(float64(res.New))
		metrics.ADSListingsUpdatedTotal.Add(float64(res.Updated))
		metrics.ADSListingsSkippedTotal.Add(float64(res.Skipped))
		if err := w.projectClickHouse(ctx, versions); err != nil {
			w.handleBackfillError(ctx, scan, fmt.Errorf("clickhouse projection: %w", err))
			return
		}
	}
	if err := w.store.UpdateBackfillScan(ctx, scan.CategoryID, scan.Region, nextStart,
		int64(received), res.New, res.Updated, res.Skipped, int64(rejected), "", done); err != nil {
		w.log.Error("ads backfill state update failed", "category_id", scan.CategoryID,
			"region", scan.Region, "error", err)
		return
	}
	pages := scan.Pages + 1
	if done || pages%20 == 0 {
		w.log.Info("ads backfill progress", "category_id", scan.CategoryID, "region", scan.Region,
			"priority", scan.Priority, "next_start_id", nextStart, "pages", pages,
			"rows_received", scan.RowsReceived+int64(received),
			"rows_new", scan.RowsNew+res.New, "done", done)
	}
}

// handleBackfillError обрабатывает ошибку страницы полной выгрузки аналогично
// интервалам: auth → пауза, постоянная 4xx → failed, остальное — повтор.
func (w *Worker) handleBackfillError(ctx context.Context, scan *BackfillScan, err error) {
	if ctx.Err() != nil {
		return
	}
	errText := err.Error()
	if IsAuthError(err) {
		reason := "auth: " + errText
		if perr := w.store.SetPaused(ctx, true, reason); perr != nil {
			w.log.Error("ads pause set failed", "error", perr)
		}
		metrics.ADSImportPaused.Set(1)
		w.log.Error("ads backfill paused due to authorization error", "reason", errText)
		return
	}
	if errors.Is(err, ErrPaused) {
		return
	}
	if isPermanentAPIError(err) {
		if ferr := w.store.FailBackfillScan(ctx, scan.CategoryID, scan.Region, errText); ferr != nil {
			w.log.Warn("ads backfill fail mark failed", "error", ferr)
		}
		w.log.Error("ads backfill category failed permanently", "category_id", scan.CategoryID,
			"region", scan.Region, "start_id", scan.NextStartID, "error", errText)
		return
	}
	if serr := w.store.SetBackfillError(ctx, scan.CategoryID, scan.Region, errText); serr != nil {
		w.log.Warn("ads backfill error save failed", "error", serr)
	}
	w.log.Warn("ads backfill page failed; will retry", "category_id", scan.CategoryID,
		"region", scan.Region, "start_id", scan.NextStartID, "error", errText)
}
