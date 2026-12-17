package ads

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/metrics"
)

// Worker — фоновый обработчик ADS-импорта внутри Market Service.
type Worker struct {
	cfg     Config
	log     *slog.Logger
	store   *Store
	client  *Client
	ch      *chstore.Store
	limiter *Limiter

	nextParamsAt      time.Time
	nextMetricsAt     time.Time
	nextMaintenanceAt time.Time
	nextDuplicatesAt  time.Time
	nextRenormalizeAt time.Time
	nextAggregatesAt  time.Time
	defsCache         map[int]map[string]string
}

// NewWorker создаёт воркер и подключает журнал запросов.
func NewWorker(cfg Config, log *slog.Logger, store *Store, client *Client, ch *chstore.Store) *Worker {
	w := &Worker{
		cfg:     cfg,
		log:     log,
		store:   store,
		client:  client,
		ch:      ch,
		limiter: client.limiter,
	}
	client.SetAttemptHook(func(m RequestMeta) {
		metrics.ADSApiRequestsTotal.WithLabelValues(m.Method, m.Outcome).Inc()
		metrics.ADSApiRequestDuration.WithLabelValues(m.Method).Observe(m.Duration.Seconds())
		if m.Outcome == "ok" {
			metrics.ADSLastSuccessTimestamp.Set(float64(time.Now().Unix()))
		}
		lctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		store.LogRequest(lctx, m)
	})
	return w
}

// Start запускает фоновый цикл. Остановка — отмена ctx.
func (w *Worker) Start(ctx context.Context) {
	go w.run(ctx)
}

func (w *Worker) run(ctx context.Context) {
	if err := w.limiter.Ensure(ctx); err != nil {
		w.log.Error("ads limiter init failed", "error", err)
	}
	if n, err := w.store.ResetRunning(ctx); err != nil {
		w.log.Warn("ads reset running intervals failed", "error", err)
	} else if n > 0 {
		w.log.Info("ads running intervals returned to queue after restart", "count", n)
	}
	plan := w.backfillPlan()
	if w.cfg.BackfillEnabled && len(plan) > 0 {
		if err := w.store.EnsureBackfillScans(ctx, plan); err != nil {
			w.log.Warn("ads backfill init failed", "error", err)
		} else {
			if w.cfg.BackfillExpectedRows > 0 {
				if err := w.store.SetState(ctx, "backfill_expected_rows",
					strconv.FormatInt(w.cfg.BackfillExpectedRows, 10)); err != nil {
					w.log.Warn("ads backfill expected rows save failed", "error", err)
				}
			}
			w.log.Info("ads full backfill enabled (startid)", "plan_items", len(plan),
				"priority_region", w.cfg.BackfillPriorityRegion,
				"category_order", w.cfg.BackfillCategoryOrder,
				"expected_rows", w.cfg.BackfillExpectedRows)
			w.updateBackfillUpper(ctx)
		}
	}
	w.log.Info("ads worker started", "categories", w.cfg.Categories, "sources", w.cfg.SplitSources,
		"min_interval_seconds", int(w.cfg.MinInterval/time.Second), "checkfeed", w.cfg.CheckfeedEnabled)
	ticker := time.NewTicker(w.cfg.PollInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		w.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) tick(ctx context.Context) {
	if err := w.store.Heartbeat(ctx); err != nil {
		w.log.Warn("ads heartbeat failed", "error", err)
	}
	paused, _, err := w.store.Paused(ctx)
	if err != nil {
		w.log.Warn("ads read pause state failed", "error", err)
		return
	}
	if paused {
		metrics.ADSImportPaused.Set(1)
		w.updateMetrics(ctx)
		return
	}
	metrics.ADSImportPaused.Set(0)

	w.refreshParams(ctx)
	w.schedule(ctx)

	iv, err := w.store.ClaimInterval(ctx)
	if err != nil {
		w.log.Error("ads claim interval failed", "error", err)
	} else if iv != nil {
		w.processInterval(ctx, iv)
	} else {
		// Свободный слот rate limiter: используем для полной выгрузки истории
		// (startid), не отнимая приоритет у инкрементальной загрузки/checkfeed.
		w.backfillStep(ctx)
	}
	// Фоновая переобработка сохранённых raw после изменения правил
	// нормализации (без повторных запросов к API).
	w.renormalizeIfNeeded(ctx)

	now := time.Now()
	if now.After(w.nextMetricsAt) {
		w.updateMetrics(ctx)
		w.nextMetricsAt = now.Add(30 * time.Second)
	}
	if now.After(w.nextMaintenanceAt) {
		w.maintenance(ctx)
		w.nextMaintenanceAt = now.Add(5 * time.Minute)
	}
}

// refreshParams обновляет справочники параметров категорий (метод
// /main/apigetparams), чтобы нормализация не зависела от жёстких кодов.
func (w *Worker) refreshParams(ctx context.Context) {
	if time.Now().Before(w.nextParamsAt) {
		return
	}
	authErr := false
	for _, categoryID := range w.cfg.Categories {
		if ctx.Err() != nil {
			return
		}
		age, ok, err := w.store.ParamDefsAge(ctx, categoryID)
		if err == nil && ok && age < w.cfg.ParamsRefresh {
			continue
		}
		data, err := w.client.GetParams(ctx, categoryID)
		if err != nil {
			if IsAuthError(err) {
				authErr = true
				reason := "auth: " + err.Error()
				if perr := w.store.SetPaused(ctx, true, reason); perr != nil {
					w.log.Error("ads pause set failed", "error", perr)
				}
				metrics.ADSImportPaused.Set(1)
				w.log.Error("ads import paused due to authorization error", "reason", err.Error())
				break
			}
			w.log.Warn("ads params fetch failed", "category_id", categoryID, "error", err)
			continue
		}
		defs := ExtractParamDefs(data)
		if len(defs) == 0 {
			w.log.Warn("ads params response has no recognizable parameters", "category_id", categoryID)
			continue
		}
		if err := w.store.SaveParamDefs(ctx, categoryID, defs); err != nil {
			w.log.Warn("ads params save failed", "category_id", categoryID, "error", err)
		}
	}
	if authErr || !time.Now().Before(w.nextParamsAt) {
		if !authErr {
			w.nextParamsAt = time.Now().Add(w.cfg.ParamsRefresh)
		}
	}
	if authErr {
		w.nextParamsAt = time.Time{}
	}
}

func (w *Worker) schedule(ctx context.Context) {
	now := time.Now()
	nowMSK := now.In(mskLocation)

	// --- инкрементальная загрузка ---
	if len(w.cfg.Categories) > 0 {
		if active, err := w.store.ActiveJob(ctx, "incremental", 0); err != nil {
			w.log.Warn("ads active incremental job check failed", "error", err)
		} else if active == nil {
			last, _ := w.store.LastJob(ctx, "incremental", 0)
			due := last == nil || now.Sub(last.CreatedAt) >= w.cfg.IncrementalInterval
			if due {
				windowEnd := nowMSK.Add(-31 * time.Minute).UTC()
				from := windowEnd.Add(-w.cfg.IncrementalInitialLookback)
				if cursor, ok, err := w.store.GetCursor(ctx, "incremental"); err == nil && ok {
					from = cursor.Add(-w.cfg.IncrementalOverlap)
				}
				if windowEnd.After(from) {
					job, err := w.store.CreateJob(ctx, "incremental", from, windowEnd,
						w.cfg.Categories, nil, "", map[string]any{"schedule": "auto"})
					if err != nil {
						w.log.Warn("ads incremental job create failed", "error", err)
					} else {
						w.log.Info("ads incremental job queued", "job_id", job.ID,
							"from", rfc3339(from), "to", rfc3339(windowEnd))
					}
				}
			}
		}
	}

	// --- проверка актуальности ---
	if w.cfg.CheckfeedEnabled {
		windowEnd := nowMSK.Add(-5 * time.Minute).UTC()
		for _, sourceID := range w.cfg.CheckfeedSources {
			if ctx.Err() != nil {
				return
			}
			if active, err := w.store.ActiveJob(ctx, "checkfeed", sourceID); err != nil {
				w.log.Warn("ads active checkfeed job check failed", "source_id", sourceID, "error", err)
				continue
			} else if active != nil {
				continue
			}
			last, _ := w.store.LastJob(ctx, "checkfeed", sourceID)
			due := last == nil || now.Sub(last.CreatedAt) >= w.cfg.CheckfeedInterval
			if !due {
				continue
			}
			key := fmt.Sprintf("checkfeed:%d", sourceID)
			from := windowEnd.Add(-w.cfg.CheckfeedInitialLookback)
			if cursor, ok, err := w.store.GetCursor(ctx, key); err == nil && ok {
				from = cursor.Add(-w.cfg.CheckfeedOverlap)
			}
			if !windowEnd.After(from) {
				continue
			}
			job, err := w.store.CreateJob(ctx, "checkfeed", from, windowEnd, nil, []int{sourceID}, "",
				map[string]any{"schedule": "auto", "source_id": sourceID})
			if err != nil {
				w.log.Warn("ads checkfeed job create failed", "source_id", sourceID, "error", err)
			} else {
				w.log.Info("ads checkfeed job queued", "job_id", job.ID, "source_id", sourceID)
			}
		}
	}
}

func (w *Worker) processInterval(ctx context.Context, iv *Interval) {
	if ctx.Err() != nil {
		return
	}
	if paused, _, _ := w.store.Paused(ctx); paused {
		if err := w.store.ReleaseInterval(ctx, iv.ID); err != nil {
			w.log.Warn("ads release interval failed", "error", err)
		}
		return
	}
	var rows []json.RawMessage
	var err error
	switch iv.Kind {
	case "checkfeed":
		src := intOrZero(iv.SourceID)
		rows, err = w.client.CheckFeed(ctx, CheckQuery{SourceID: src, From: iv.DateFrom, To: iv.DateTo, Limit: 1000})
	default:
		rows, err = w.client.Listings(ctx, ListingsQuery{
			CategoryID: intOrZero(iv.CategoryID), SourceID: intOrZero(iv.SourceID),
			Region: iv.Region, From: iv.DateFrom, To: iv.DateTo, Limit: 1000,
		})
	}
	if err != nil {
		w.handleError(ctx, iv, err)
		w.afterInterval(ctx, iv)
		return
	}
	if iv.Kind == "checkfeed" {
		w.handleCheckRows(ctx, iv, rows)
	} else {
		w.handleListingRows(ctx, iv, rows)
	}
	w.afterInterval(ctx, iv)
}

func (w *Worker) handleError(ctx context.Context, iv *Interval, err error) {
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
		w.log.Error("ads import paused due to authorization error", "reason", errText)
		// Не расходуем попытку: после возобновления интервал повторится.
		if rerr := w.store.MarkRetry(ctx, iv.ID, 0, errText, time.Now().Add(5*time.Minute)); rerr != nil {
			w.log.Warn("ads interval retry mark failed", "error", rerr)
		}
		return
	}
	if errors.Is(err, ErrPaused) {
		_ = w.store.ReleaseInterval(ctx, iv.ID)
		return
	}
	if isPermanentAPIError(err) {
		if ferr := w.store.MarkFailed(ctx, iv.ID, iv.Attempts, errText); ferr != nil {
			w.log.Warn("ads interval fail mark failed", "error", ferr)
		}
		w.log.Error("ads interval failed permanently", "interval_id", iv.ID, "error", errText)
		return
	}
	if iv.Attempts >= w.cfg.MaxAttempts {
		if ferr := w.store.MarkFailed(ctx, iv.ID, iv.Attempts, errText); ferr != nil {
			w.log.Warn("ads interval fail mark failed", "error", ferr)
		}
		w.log.Error("ads interval failed: attempts exhausted", "interval_id", iv.ID,
			"attempts", iv.Attempts, "error", errText)
		return
	}
	delay := retryDelay(iv.Attempts)
	if rerr := w.store.MarkRetry(ctx, iv.ID, iv.Attempts, errText, time.Now().Add(delay)); rerr != nil {
		w.log.Warn("ads interval retry mark failed", "error", rerr)
	}
	w.log.Warn("ads interval scheduled for retry", "interval_id", iv.ID, "attempt", iv.Attempts,
		"in", delay.String(), "error", errText)
}

func isPermanentAPIError(err error) bool {
	var ae *APIError
	if !errors.As(err, &ae) {
		return false
	}
	if ae.Auth || ae.Code == 429 {
		return false
	}
	return ae.HTTPStatus >= 400 && ae.HTTPStatus < 500
}

func retryDelay(attempt int) time.Duration {
	d := 30 * time.Second
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= 30*time.Minute {
			return 30 * time.Minute
		}
	}
	return d
}

func (w *Worker) handleListingRows(ctx context.Context, iv *Interval, rows []json.RawMessage) {
	if len(rows) == 0 {
		if err := w.store.MarkDone(ctx, iv.ID, 0, 0, 0, 0); err != nil {
			w.log.Warn("ads interval done mark failed", "error", err)
		}
		return
	}
	var defs map[string]string
	if iv.CategoryID != nil && *iv.CategoryID > 0 {
		if d, err := w.store.LoadParamDefs(ctx, *iv.CategoryID); err == nil {
			defs = d
		}
	}
	now := time.Now()
	versions := make([]*Normalized, 0, len(rows))
	rejected := 0
	for _, raw := range rows {
		n, err := Normalize(raw, defs, now)
		if err != nil {
			rejected++
			continue
		}
		versions = append(versions, n)
	}
	if rejected > 0 {
		w.log.Warn("ads rows rejected by normalization", "count", rejected, "interval_id", iv.ID)
	}
	if len(versions) == 0 {
		if ferr := w.store.MarkFailed(ctx, iv.ID, iv.Attempts,
			fmt.Sprintf("не удалось нормализовать %d строк объявлений", rejected)); ferr != nil {
			w.log.Warn("ads interval fail mark failed", "error", ferr)
		}
		return
	}
	res, err := w.store.UpsertVersions(ctx, versions)
	if err != nil {
		w.handleError(ctx, iv, err)
		return
	}
	metrics.ADSListingsNewTotal.Add(float64(res.New))
	metrics.ADSListingsUpdatedTotal.Add(float64(res.Updated))
	metrics.ADSListingsSkippedTotal.Add(float64(res.Skipped))
	if err := w.projectClickHouse(ctx, versions); err != nil {
		w.handleError(ctx, iv, fmt.Errorf("clickhouse projection: %w", err))
		return
	}
	w.finishInterval(ctx, iv, len(rows), earliestAPITime(rows), res.New, res.Updated, res.Skipped, "")
}

func (w *Worker) handleCheckRows(ctx context.Context, iv *Interval, rows []json.RawMessage) {
	if len(rows) == 0 {
		if err := w.store.MarkDone(ctx, iv.ID, 0, 0, 0, 0); err != nil {
			w.log.Warn("ads interval done mark failed", "error", err)
		}
		return
	}
	checks := make([]Check, 0, len(rows))
	for _, raw := range rows {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			continue
		}
		sourceID := asInt(m["source_id"])
		avitoid := strings.TrimSpace(asString(m["avitoid"]))
		timeRaw := strings.TrimSpace(asString(m["time"]))
		if sourceID <= 0 || avitoid == "" {
			continue
		}
		checkedAt, err := ParseAPITime(timeRaw)
		if err != nil {
			continue
		}
		checks = append(checks, Check{
			SourceID: sourceID, Avitoid: avitoid, ProviderID: asString(m["id"]),
			IsActual: asInt(m["is_actual"]) == 1, CheckedAt: checkedAt, APITime: timeRaw,
			URL: strings.TrimSpace(asString(m["url"])), Raw: sanitizeRaw(m, 0),
		})
	}
	if len(checks) == 0 {
		if ferr := w.store.MarkFailed(ctx, iv.ID, iv.Attempts, "не удалось разобрать элементы фида проверок"); ferr != nil {
			w.log.Warn("ads interval fail mark failed", "error", ferr)
		}
		return
	}
	if _, err := w.store.UpsertChecks(ctx, checks); err != nil {
		w.handleError(ctx, iv, err)
		return
	}
	w.finishInterval(ctx, iv, len(rows), earliestAPITime(rows), 0, 0, 0, "")
}

// finishInterval завершает полученный ответ: done, разбиение по времени или
// по измерению, либо incomplete (полноту обеспечить нельзя).
func (w *Worker) finishInterval(ctx context.Context, iv *Interval, received int, earliest time.Time, rowsNew, rowsUpdated, rowsSkipped int64, _ string) {
	if received < 1000 {
		if err := w.store.MarkDone(ctx, iv.ID, int64(received), rowsNew, rowsUpdated, rowsSkipped); err != nil {
			w.log.Warn("ads interval done mark failed", "error", err)
		}
		return
	}
	if earliest.IsZero() {
		earliest = iv.DateFrom
	}
	if earliest.After(iv.DateFrom) {
		if err := w.store.SplitIntervalTime(ctx, iv, earliest, int64(received), rowsNew, rowsUpdated, rowsSkipped); err != nil {
			w.log.Error("ads split by time failed", "interval_id", iv.ID, "error", err)
			w.handleError(ctx, iv, err)
		}
		return
	}
	// 1000 строк попали на одну секунду (границу интервала): делим по измерению.
	switch {
	case iv.Kind == "checkfeed":
		if err := w.store.MarkIncomplete(ctx, iv.ID, iv.Attempts,
			"1000+ строк проверок на одной секунде; полноту обеспечить нельзя"); err != nil {
			w.log.Warn("ads interval incomplete mark failed", "error", err)
		}
	case iv.SourceID == nil:
		if err := w.store.SplitIntervalSources(ctx, iv, w.cfg.SplitSources); err != nil {
			w.log.Error("ads split by source failed", "interval_id", iv.ID, "error", err)
			w.handleError(ctx, iv, err)
		}
	case iv.CategoryID == nil || *iv.CategoryID == 1:
		if err := w.store.SplitIntervalCategories(ctx, iv, w.cfg.Categories); err != nil {
			w.log.Error("ads split by category failed", "interval_id", iv.ID, "error", err)
			w.handleError(ctx, iv, err)
		}
	default:
		if err := w.store.MarkIncomplete(ctx, iv.ID, iv.Attempts,
			fmt.Sprintf("1000+ строк на одной секунде (source=%d, category=%d); полноту обеспечить нельзя",
				intOrZero(iv.SourceID), intOrZero(iv.CategoryID))); err != nil {
			w.log.Warn("ads interval incomplete mark failed", "error", err)
		}
	}
}

func (w *Worker) afterInterval(ctx context.Context, iv *Interval) {
	if iv.JobID == nil {
		return
	}
	job, err := w.store.RefreshJob(ctx, *iv.JobID)
	if err != nil {
		w.log.Warn("ads job refresh failed", "error", err)
		return
	}
	if job == nil {
		return
	}
	switch job.Status {
	case "done":
		switch job.Kind {
		case "incremental":
			if err := w.store.SetCursor(ctx, "incremental", job.DateTo); err != nil {
				w.log.Warn("ads incremental cursor update failed", "error", err)
			}
		case "checkfeed":
			if src := jobSourceID(job); src > 0 {
				if err := w.store.SetCursor(ctx, fmt.Sprintf("checkfeed:%d", src), job.DateTo); err != nil {
					w.log.Warn("ads checkfeed cursor update failed", "error", err)
				}
			}
		}
		w.log.Info("ads job done", "job_id", job.ID, "kind", job.Kind,
			"rows_loaded", job.RowsLoaded, "rows_new", job.RowsNew, "rows_updated", job.RowsUpdated,
			"rows_skipped", job.RowsSkipped)
	case "failed":
		w.log.Warn("ads job failed", "job_id", job.ID, "kind", job.Kind, "error", job.Error)
	}
}

func theJobSourceID(j *Job) int { return jobSourceID(j) }

func jobSourceID(j *Job) int {
	if j == nil || len(j.Params) == 0 {
		return 0
	}
	var p struct {
		SourceID int `json:"source_id"`
	}
	if err := json.Unmarshal(j.Params, &p); err != nil {
		return 0
	}
	return p.SourceID
}

func earliestAPITime(rows []json.RawMessage) time.Time {
	var earliest time.Time
	found := false
	for _, raw := range rows {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			continue
		}
		t, err := ParseAPITime(asString(m["time"]))
		if err != nil {
			continue
		}
		if !found || t.Before(earliest) {
			earliest = t
			found = true
		}
	}
	if !found {
		return time.Time{}
	}
	return earliest
}

func intOrZero(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// projectClickHouse проецирует нормализованные версии в ClickHouse для
// поиска/аналитики/оценки. Идентификаторы детерминированы, поэтому повторная
// загрузка не создаёт логических дублей.
func (w *Worker) projectClickHouse(ctx context.Context, versions []*Normalized) error {
	if !w.cfg.ProjectCH || w.ch == nil {
		return nil
	}
	sorted := append([]*Normalized(nil), versions...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ObservationID() < sorted[j].ObservationID() })
	batchID := batchForVersions(sorted)
	now := time.Now().UTC()
	obs := make([]domain.Observation, 0, len(sorted))
	for _, n := range sorted {
		obs = append(obs, *n.Observation(batchID, now))
	}
	if _, err := w.ch.InsertStaging(ctx, batchID, 0, obs, 10000); err != nil {
		return fmt.Errorf("staging insert: %w", err)
	}
	if _, err := w.ch.PublishBatch(ctx, batchID, chstore.PublishOptions{}); err != nil {
		return fmt.Errorf("publish batch: %w", err)
	}
	if err := w.ch.PurgeStaging(ctx, batchID); err != nil {
		w.log.Warn("ads staging purge failed", "error", err)
	}
	return nil
}

func batchForVersions(versions []*Normalized) uuid.UUID {
	h := sha256.New()
	_, _ = h.Write([]byte(fmt.Sprintf("normalization:%d\n", CurrentNormalizationVersion)))
	parts := make([]string, 0, len(versions))
	for _, n := range versions {
		parts = append(parts, n.ObservationID()+"|"+n.RawSHA256)
	}
	sort.Strings(parts)
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte("\n"))
	}
	sum := h.Sum(nil)
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(hex.EncodeToString(sum)))
}

// renormalizeIfNeeded переобрабатывает версии, нормализованные старой версией
// правил. Сырые данные уже сохранены, запросы к API не выполняются.
func (w *Worker) renormalizeIfNeeded(ctx context.Context) {
	if time.Now().Before(w.nextRenormalizeAt) {
		return
	}
	n, more, err := w.renormalizeBatch(ctx, 500)
	if err != nil {
		if ctx.Err() == nil {
			w.log.Warn("ads renormalization batch failed", "error", err)
		}
		w.nextRenormalizeAt = time.Now().Add(5 * time.Minute)
		return
	}
	if n > 0 {
		w.log.Info("ads versions renormalized", "count", n, "normalization_version", CurrentNormalizationVersion)
	}
	if more {
		w.nextRenormalizeAt = time.Now().Add(2 * time.Second)
	} else {
		w.nextRenormalizeAt = time.Now().Add(10 * time.Minute)
	}
}

func (w *Worker) renormalizeBatch(ctx context.Context, limit int) (int, bool, error) {
	if limit <= 0 {
		limit = 500
	}
	// v3/v4/v5 меняют только единицы площади земли (сотки/га → м²), разбор
	// числа площади и ratio-эвристику га/соток; остальные правила не изменились.
	// Чтобы не перепроецировать в ClickHouse лишние версии во время полной
	// выгрузки:
	//  - земля до v3 (v2) → текущая версия (v5);
	//  - земля v3/v4 с unverified → repair до v5 (v4 фиксит длинные JSON-числа,
	//    v5 — «3 га» при area=300/30000);
	//  - успешные converted v3/v4 и уже обработанные v5 не трогаем;
	//  - прочие категории — только совсем старые (<2).
	// Запрос разбит на три селективные ветки (UNION ALL): при 210 млн строк
	// исходный OR с normalization_version < 5 заставлял планировщик сканировать
	// всю таблицу (на 6,8 млн — 10+ минут параллельного seq scan, блокируя
	// backfill). Ветки используют ads_versions_normalization_idx и дают 0 строк,
	// когда repair завершён (land pending=0).
	// Для v3/v4 unverified остаётся явный IN (3,4): v5-строки с флагом
	// unverified не требуют repair.
	qctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	rows, err := w.store.Pool().Query(qctx, `
		SELECT id, listing_id, category_id, raw::text FROM (
			SELECT id, listing_id, category_id, raw::text
			FROM ads_versions
			WHERE category_id = 5 AND normalization_version < 3
			UNION ALL
			SELECT id, listing_id, category_id, raw::text
			FROM ads_versions
			WHERE category_id = 5 AND normalization_version IN (3, 4)
			  AND 'land_area_unit_unverified' = ANY(quality_flags)
			UNION ALL
			SELECT id, listing_id, category_id, raw::text
			FROM ads_versions
			WHERE category_id IS DISTINCT FROM 5 AND normalization_version < 2
		) q ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return 0, false, fmt.Errorf("select outdated versions: %w", err)
	}
	type item struct {
		id, listingID uuid.UUID
		categoryID    *int
		raw           string
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.listingID, &it.categoryID, &it.raw); err != nil {
			rows.Close()
			return 0, false, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, false, err
	}
	if len(items) == 0 {
		return 0, false, nil
	}
	now := time.Now()
	type upd struct {
		id, listingID uuid.UUID
		n             *Normalized
	}
	var updates []upd
	for _, it := range items {
		var defs map[string]string
		if it.categoryID != nil {
			if cached, ok := w.defsCache[*it.categoryID]; ok {
				defs = cached
			} else {
				loaded, lerr := w.store.LoadParamDefs(ctx, *it.categoryID)
				if lerr == nil {
					defs = loaded
					if w.defsCache == nil {
						w.defsCache = map[int]map[string]string{}
					}
					w.defsCache[*it.categoryID] = loaded
				}
			}
		}
		n, nerr := Normalize(json.RawMessage(it.raw), defs, now)
		if nerr != nil {
			w.log.Warn("ads renormalization skipped invalid raw", "version_id", it.id, "error", nerr)
			continue
		}
		updates = append(updates, upd{id: it.id, listingID: it.listingID, n: n})
	}
	if len(updates) == 0 {
		return 0, false, nil
	}
	versions := make([]*Normalized, 0, len(updates))
	for _, u := range updates {
		versions = append(versions, u.n)
	}
	if err := w.projectClickHouse(ctx, versions); err != nil {
		return 0, false, fmt.Errorf("clickhouse re-projection: %w", err)
	}
	tx, err := w.store.Pool().Begin(ctx)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, u := range updates {
		if err := updateVersionTx(ctx, tx, u.id, u.n); err != nil {
			return 0, false, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE ads_price_history SET price_per_m2 = $2
			WHERE version_id = $1 AND price IS NOT DISTINCT FROM $3`,
			u.id, u.n.PricePerM2, u.n.Price); err != nil {
			return 0, false, fmt.Errorf("update price history: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE ads_listings l
			SET current_price = v.price, current_price_per_m2 = v.price_per_m2, current_area_m2 = v.area_m2,
				current_region = v.region, current_city = v.city, current_property_type = v.property_type,
				current_deal_type = v.deal_type, updated_at = now()
			FROM ads_versions v
			WHERE l.id = $1 AND v.id = $2 AND l.current_version_id = $2`,
			u.listingID, u.id); err != nil {
			return 0, false, fmt.Errorf("update listing current: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, false, err
	}
	return len(updates), len(items) >= limit, nil
}

func (w *Worker) updateMetrics(ctx context.Context) {
	m, err := w.store.MetricsSnapshot(ctx)
	if err != nil {
		w.log.Warn("ads metrics snapshot failed", "error", err)
		return
	}
	metrics.ADSListingsTotal.Set(float64(m.Listings))
	metrics.ADSQueuePending.Set(float64(m.Pending))
	metrics.ADSQueueFailed.Set(float64(m.Failed + m.Incomplete))
	if m.Requests24h > 0 {
		metrics.ADSSuccessRate24h.Set(float64(m.OK24h) / float64(m.Requests24h) * 100)
	} else {
		metrics.ADSSuccessRate24h.Set(0)
	}
	if m.LastSuccess != nil {
		metrics.ADSLastSuccessTimestamp.Set(float64(m.LastSuccess.Unix()))
	}
	if m.HistTotal > 0 {
		metrics.ADSHistoryProgress.Set(float64(m.HistDone) / float64(m.HistTotal) * 100)
	}
	scans, scanErr := w.store.BackfillScans(ctx)
	if scanErr == nil && len(scans) > 0 {
		var done, failed int
		var pages, rows int64
		active := false
		for _, sc := range scans {
			pages += sc.Pages
			rows += sc.RowsReceived
			switch sc.Status {
			case "done":
				done++
			case "failed":
				failed++
			case "pending", "running":
				active = true
			}
		}
		metrics.ADSBackfillActive.Set(0)
		if active {
			metrics.ADSBackfillActive.Set(1)
		}
		metrics.ADSBackfillPages.Set(float64(pages))
		metrics.ADSBackfillRowsReceived.Set(float64(rows))
		metrics.ADSBackfillCategoriesDone.Set(float64(done))
		metrics.ADSBackfillCategoriesTotal.Set(float64(len(scans)))
		metrics.ADSBackfillFailed.Set(float64(failed))
		var expected int64
		if raw, _ := w.store.GetState(ctx, "backfill_expected_rows"); raw != "" {
			_, _ = fmt.Sscanf(raw, "%d", &expected)
		}
		if expected > 0 {
			pct := float64(rows) / float64(expected) * 100
			if done == len(scans) {
				pct = 100
			} else if pct > 99.9 {
				pct = 99.9
			}
			metrics.ADSBackfillProgress.Set(pct)
		}
	} else if scanErr == nil {
		metrics.ADSBackfillActive.Set(0)
		metrics.ADSBackfillCategoriesTotal.Set(0)
		metrics.ADSBackfillFailed.Set(0)
	}
	if iv, err := w.limiter.Interval(ctx); err == nil {
		metrics.ADSRateLimitInterval.Set(iv.Seconds())
	}
	if m.Paused {
		metrics.ADSImportPaused.Set(1)
	}
}

// updateBackfillUpper фиксирует верхнюю границу id для прогресса полной
// выгрузки (по максимальному provider_id известных версий). Оценка
// приблизительная: id растут вместе с новыми объявлениями.
func (w *Worker) updateBackfillUpper(ctx context.Context) {
	if !w.cfg.BackfillEnabled {
		return
	}
	qctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var maxID int64
	if err := w.store.Pool().QueryRow(qctx, `
		SELECT COALESCE(MAX(provider_id::numeric), 0)::bigint
		FROM ads_versions WHERE provider_id ~ '^[0-9]+$'`).Scan(&maxID); err != nil {
		w.log.Warn("ads backfill upper id query failed", "error", err)
		return
	}
	if maxID > 0 {
		if err := w.store.SetState(ctx, "backfill_upper_id", strconv.FormatInt(maxID+1000, 10)); err != nil {
			w.log.Warn("ads backfill upper id save failed", "error", err)
		}
	}
}

func (w *Worker) maintenance(ctx context.Context) {
	w.updateBackfillUpper(ctx)
	if time.Now().After(w.nextDuplicatesAt) {
		dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		n, err := w.store.CountDuplicateCandidates(dctx)
		cancel()
		if err != nil {
			w.log.Warn("ads duplicate candidates count failed", "error", err)
		} else {
			_ = w.store.SetState(ctx, "duplicate_candidates", strconv.FormatInt(n, 10))
		}
		w.nextDuplicatesAt = time.Now().Add(15 * time.Minute)
	}
	if w.cfg.RequestLogRetention > 0 {
		if err := w.store.PruneRequestLog(ctx, w.cfg.RequestLogRetention); err != nil {
			w.log.Warn("ads request log prune failed", "error", err)
		}
	}
	if time.Now().After(w.nextAggregatesAt) {
		w.rebuildAnalytics(ctx)
		w.nextAggregatesAt = time.Now().Add(15 * time.Minute)
	}
}

// rebuildAnalytics пересобирает месячные агрегаты и срезы для scope=system,
// чтобы существующие экраны аналитики (цена за м², динамика, распределения)
// видели реальные ADS-данные. Пересборка идёт не чаще раза в 15 минут.
func (w *Worker) rebuildAnalytics(ctx context.Context) {
	if w.ch == nil {
		return
	}
	months, err := w.store.ADSMonths(ctx)
	if err != nil {
		w.log.Warn("ads months query failed", "error", err)
		return
	}
	if len(months) == 0 {
		return
	}
	// Пока идёт полная выгрузка истории, пересобираем только свежие месяцы:
	// старые месяцы догружаются миллионами строк, а их агрегаты нужны после
	// завершения (тогда пересоберутся все месяцы). Это защищает от постоянной
	// тяжёлой пересборки 50+ месяцев на каждом шаге выгрузки.
	if w.cfg.BackfillEnabled {
		if active, err := w.store.BackfillActive(ctx); err == nil && active {
			cutoff := time.Date(time.Now().UTC().Year(), time.Now().UTC().Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
			filtered := months[:0]
			for _, m := range months {
				if !m.Before(cutoff) {
					filtered = append(filtered, m)
				}
			}
			months = filtered
			if len(months) == 0 {
				return
			}
		}
	}
	var aggRows, dimRows int64
	for _, month := range months {
		if ctx.Err() != nil {
			return
		}
		// На финальном объёме (210 млн строк, 51 месяц) пересборка одного
		// месяца на HDD может занимать минуты: 2-минутного таймаута мало,
		// иначе месяцы будут падать по таймауту на каждом 15-минутном цикле.
		rctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		started := time.Now()
		n, err := w.ch.RebuildAggregates(rctx, "system", month)
		if err != nil {
			w.log.Warn("ads aggregates rebuild failed", "month", month.Format("2006-01"), "error", err, "took", time.Since(started).Round(time.Millisecond))
			cancel()
			continue
		}
		aggRows += n
		d, err := w.ch.RebuildDimensions(rctx, "system", month)
		if err != nil {
			w.log.Warn("ads dimensions rebuild failed", "month", month.Format("2006-01"), "error", err, "took", time.Since(started).Round(time.Millisecond))
		} else {
			dimRows += d
		}
		w.log.Info("ads analytics month rebuilt", "month", month.Format("2006-01"), "aggregate_rows", n, "dimension_rows", d, "took", time.Since(started).Round(time.Millisecond))
		cancel()
	}
	w.log.Info("ads analytics rebuilt", "months", len(months), "aggregate_rows", aggRows, "dimension_rows", dimRows)
}
