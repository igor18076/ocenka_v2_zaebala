package ads

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// JobDTO — задание для административной панели.
type JobDTO struct {
	ID              string  `json:"id"`
	Kind            string  `json:"kind"`
	Status          string  `json:"status"`
	DateFrom        string  `json:"date_from"`
	DateTo          string  `json:"date_to"`
	Categories      []int   `json:"categories"`
	Sources         []int   `json:"sources"`
	Region          string  `json:"region"`
	IntervalsTotal  int     `json:"intervals_total"`
	IntervalsDone   int     `json:"intervals_done"`
	IntervalsFailed int     `json:"intervals_failed"`
	RowsLoaded      int64   `json:"rows_loaded"`
	RowsNew         int64   `json:"rows_new"`
	RowsUpdated     int64   `json:"rows_updated"`
	RowsSkipped     int64   `json:"rows_skipped"`
	Error           string  `json:"error"`
	CreatedAt       string  `json:"created_at"`
	StartedAt       *string `json:"started_at"`
	FinishedAt      *string `json:"finished_at"`
}

func jobDTO(j *Job) JobDTO {
	dto := JobDTO{
		ID: j.ID.String(), Kind: j.Kind, Status: j.Status,
		DateFrom: rfc3339(j.DateFrom), DateTo: rfc3339(j.DateTo),
		Categories: j.Categories, Sources: j.Sources, Region: j.Region,
		IntervalsTotal: j.IntervalsTotal, IntervalsDone: j.IntervalsDone, IntervalsFailed: j.IntervalsFailed,
		RowsLoaded: j.RowsLoaded, RowsNew: j.RowsNew, RowsUpdated: j.RowsUpdated, RowsSkipped: j.RowsSkipped,
		Error: j.Error, CreatedAt: rfc3339(j.CreatedAt),
	}
	if j.StartedAt != nil {
		s := rfc3339(*j.StartedAt)
		dto.StartedAt = &s
	}
	if j.FinishedAt != nil {
		s := rfc3339(*j.FinishedAt)
		dto.FinishedAt = &s
	}
	if dto.Categories == nil {
		dto.Categories = []int{}
	}
	if dto.Sources == nil {
		dto.Sources = []int{}
	}
	return dto
}

func rfc3339(t time.Time) string {
	t = t.UTC()
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func rfc3339Ptr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := rfc3339(*t)
	return &s
}

// ImportStatus — состояние импорта и API.
type ImportStatus struct {
	Status            string  `json:"status"`
	Active            bool    `json:"active"`
	Paused            bool    `json:"paused"`
	PauseReason       string  `json:"pause_reason"`
	IntervalSeconds   float64 `json:"interval_seconds"`
	Requests24h       int64   `json:"requests_24h"`
	SuccessRate24h    float64 `json:"success_rate_24h"`
	LastSuccessAt     *string `json:"last_success_at"`
	LastAttemptAt     *string `json:"last_attempt_at"`
	LastOutcome       string  `json:"last_outcome"`
	LastError         string  `json:"last_error"`
	WorkerHeartbeatAt *string `json:"worker_heartbeat_at"`
}

// SourceStats — статистика по источнику.
type SourceStats struct {
	SourceID int    `json:"source_id"`
	Code     string `json:"code"`
	Name     string `json:"name"`
	Listings int64  `json:"listings"`
	Added24h int64  `json:"added_24h"`
	Versions int64  `json:"versions"`
}

// CategoryStats — статистика по категории.
type CategoryStats struct {
	CategoryID int    `json:"category_id"`
	Name       string `json:"name"`
	Listings   int64  `json:"listings"`
}

// ListingsStats — общие счётчики объявлений.
type ListingsStats struct {
	Total         int64           `json:"total"`
	Added24h      int64           `json:"added_24h"`
	VersionsTotal int64           `json:"versions_total"`
	BySource      []SourceStats   `json:"by_source"`
	ByCategory    []CategoryStats `json:"by_category"`
}

// HistoricalStats — прогресс исторической загрузки.
type HistoricalStats struct {
	JobID            *string      `json:"job_id"`
	Status           string       `json:"status"`
	ProcessedPercent float64      `json:"processed_percent"`
	IntervalsTotal   int          `json:"intervals_total"`
	IntervalsDone    int          `json:"intervals_done"`
	IntervalsFailed  int          `json:"intervals_failed"`
	IntervalsPending int          `json:"intervals_pending"`
	RowsLoaded       int64        `json:"rows_loaded"`
	RowsNew          int64        `json:"rows_new"`
	RowsUpdated      int64        `json:"rows_updated"`
	RowsSkipped      int64        `json:"rows_skipped"`
	DateFrom         *string      `json:"date_from"`
	DateTo           *string      `json:"date_to"`
	Chart7d          []ChartPoint `json:"chart_7d"`
}

// ChartPoint — точка графика загрузки по дням.
type ChartPoint struct {
	Date string `json:"date"`
	Rows int64  `json:"rows"`
}

// QueueStatus — очередь интервалов.
type QueueStatus struct {
	Pending    int64 `json:"pending"`
	Running    int64 `json:"running"`
	Failed     int64 `json:"failed"`
	Incomplete int64 `json:"incomplete"`
	Done       int64 `json:"done"`
}

// ErrorItem — запись об ошибке импорта.
type ErrorItem struct {
	TS      string `json:"ts"`
	Source  string `json:"source"`
	Method  string `json:"method"`
	Outcome string `json:"outcome"`
	Message string `json:"message"`
	Code    int    `json:"code"`
}

// QualityStats — качество данных.
type QualityStats struct {
	VersionsTotal       int64 `json:"versions_total"`
	MissingPrice        int64 `json:"missing_price"`
	MissingArea         int64 `json:"missing_area"`
	MissingCoords       int64 `json:"missing_coords"`
	Anomalies           int64 `json:"anomalies"`
	UnknownDeal         int64 `json:"unknown_deal"`
	LowQuality          int64 `json:"low_quality"`
	DuplicateCandidates int64 `json:"duplicate_candidates"`
}

// ActualityStats — актуальность объявлений.
type ActualityStats struct {
	Checked   int64 `json:"checked"`
	Actual    int64 `json:"actual"`
	Inactive  int64 `json:"inactive"`
	Unchecked int64 `json:"unchecked"`
}

// CategoryRef — категория для формы запуска.
type CategoryRef struct {
	CategoryID   int    `json:"category_id"`
	Name         string `json:"name"`
	Domain       string `json:"domain"`
	PropertyType string `json:"property_type"`
}

// BackfillStats — состояние полной выгрузки всех версий через startid.
type BackfillStats struct {
	Enabled             bool           `json:"enabled"`
	Status              string         `json:"status"`
	CategoriesTotal     int            `json:"categories_total"`
	CategoriesDone      int            `json:"categories_done"`
	CategoriesFailed    int            `json:"categories_failed"`
	CurrentCategoryID   int            `json:"current_category_id,omitempty"`
	CurrentCategoryName string         `json:"current_category_name,omitempty"`
	CurrentRegion       string         `json:"current_region,omitempty"`
	NextStartID         int64          `json:"next_start_id,omitempty"`
	UpperID             int64          `json:"upper_id,omitempty"`
	ExpectedRows        int64          `json:"expected_rows,omitempty"`
	ProgressPercent     float64        `json:"progress_percent"`
	Pages               int64          `json:"pages"`
	RowsReceived        int64          `json:"rows_received"`
	RowsNew             int64          `json:"rows_new"`
	RowsUpdated         int64          `json:"rows_updated"`
	RowsSkipped         int64          `json:"rows_skipped"`
	RowsRejected        int64          `json:"rows_rejected"`
	Scans               []BackfillScan `json:"scans"`
}

// Overview — ответ административной панели импорта.
type Overview struct {
	GeneratedAt         string          `json:"generated_at"`
	Import              ImportStatus    `json:"import"`
	Listings            ListingsStats   `json:"listings"`
	Historical          HistoricalStats `json:"historical"`
	Backfill            BackfillStats   `json:"backfill"`
	Queue               QueueStatus     `json:"queue"`
	Jobs                []JobDTO        `json:"jobs"`
	Errors              []ErrorItem     `json:"errors"`
	Quality             QualityStats    `json:"quality"`
	Actuality           ActualityStats  `json:"actuality"`
	Categories          []CategoryRef   `json:"categories"`
	Regions             []string        `json:"regions"`
	NormalizationActive bool            `json:"normalization_active"`
	DatabaseAvailable   bool            `json:"database_available"`
}

// Overview собирает сводку для административной панели.
func (s *Store) Overview(ctx context.Context, interval time.Duration) (*Overview, error) {
	now := time.Now().UTC()
	ov := &Overview{
		GeneratedAt:       rfc3339(now),
		DatabaseAvailable: true,
		Categories:        []CategoryRef{},
		Regions:           []string{},
		Jobs:              []JobDTO{},
		Errors:            []ErrorItem{},
		Historical: HistoricalStats{
			Chart7d: []ChartPoint{},
		},
		Listings: ListingsStats{BySource: []SourceStats{}, ByCategory: []CategoryStats{}},
	}

	// --- статус импорта ---
	paused, reason, err := s.Paused(ctx)
	if err != nil {
		return nil, err
	}
	heartbeat, _ := s.LastHeartbeat(ctx)
	ov.Import.Paused = paused
	ov.Import.PauseReason = reason
	ov.Import.IntervalSeconds = interval.Seconds()
	if interval <= 0 {
		ov.Import.IntervalSeconds = 0
	}
	if heartbeat.IsZero() == false {
		ov.Import.WorkerHeartbeatAt = rfc3339Ptr(&heartbeat)
	}
	freshHeartbeat := !heartbeat.IsZero() && now.Sub(heartbeat) < 90*time.Second
	ov.Import.Active = freshHeartbeat && !paused
	switch {
	case paused && strings.HasPrefix(reason, "auth:"):
		ov.Import.Status = "auth_paused"
	case paused:
		ov.Import.Status = "paused"
	case freshHeartbeat:
		ov.Import.Status = "running"
	case !heartbeat.IsZero():
		ov.Import.Status = "offline"
	default:
		ov.Import.Status = "unknown"
	}
	ov.NormalizationActive = ov.Import.Active

	var reqTotal, reqOK int64
	var lastOutcome, lastError string
	var lastAttempt time.Time
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE outcome = 'ok')
		FROM ads_api_requests WHERE requested_at > now() - interval '24 hours'`).Scan(&reqTotal, &reqOK); err != nil {
		return nil, fmt.Errorf("ads overview requests: %w", err)
	}
	ov.Import.Requests24h = reqTotal
	if reqTotal > 0 {
		ov.Import.SuccessRate24h = math.Round(float64(reqOK)/float64(reqTotal)*1000) / 10
	}
	var lastSuccess *time.Time
	_ = s.pool.QueryRow(ctx, `SELECT max(requested_at) FROM ads_api_requests WHERE outcome = 'ok'`).Scan(&lastSuccess)
	ov.Import.LastSuccessAt = rfc3339Ptr(lastSuccess)
	if err := s.pool.QueryRow(ctx, `
		SELECT requested_at, outcome, error FROM ads_api_requests
		ORDER BY requested_at DESC LIMIT 1`).Scan(&lastAttempt, &lastOutcome, &lastError); err == nil {
		ov.Import.LastAttemptAt = rfc3339Ptr(&lastAttempt)
		ov.Import.LastOutcome = lastOutcome
		ov.Import.LastError = lastError
	}

	// --- объявления ---
	if err := s.pool.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM ads_listings WHERE current_version_id IS NOT NULL),
			(SELECT count(*) FROM ads_listings WHERE current_version_id IS NOT NULL AND first_seen_at > now() - interval '24 hours'),
			(SELECT count(*) FROM ads_versions)`).Scan(
		&ov.Listings.Total, &ov.Listings.Added24h, &ov.Listings.VersionsTotal); err != nil {
		return nil, fmt.Errorf("ads overview listings: %w", err)
	}

	srcRows, err := s.pool.Query(ctx, `
		SELECT s.source_id, s.code, s.name,
			count(l.id) FILTER (WHERE l.current_version_id IS NOT NULL),
			count(l.id) FILTER (WHERE l.current_version_id IS NOT NULL AND l.first_seen_at > now() - interval '24 hours'),
			count(v.id)
		FROM ads_sources s
		LEFT JOIN ads_listings l ON l.source_id = s.source_id
		LEFT JOIN ads_versions v ON v.listing_id = l.id
		GROUP BY s.source_id, s.code, s.name ORDER BY s.source_id`)
	if err != nil {
		return nil, fmt.Errorf("ads overview sources: %w", err)
	}
	for srcRows.Next() {
		var st SourceStats
		if err := srcRows.Scan(&st.SourceID, &st.Code, &st.Name, &st.Listings, &st.Added24h, &st.Versions); err != nil {
			srcRows.Close()
			return nil, err
		}
		ov.Listings.BySource = append(ov.Listings.BySource, st)
	}
	srcRows.Close()

	catRows, err := s.pool.Query(ctx, `
		SELECT c.category_id, c.name, COALESCE(x.cnt, 0)
		FROM ads_categories c
		LEFT JOIN (
			SELECT v.category_id, count(*) AS cnt
			FROM ads_listings l
			JOIN ads_versions v ON v.id = l.current_version_id
			WHERE v.category_id IS NOT NULL
			GROUP BY v.category_id
		) x ON x.category_id = c.category_id
		ORDER BY c.category_id`)
	if err != nil {
		return nil, fmt.Errorf("ads overview categories: %w", err)
	}
	for catRows.Next() {
		var st CategoryStats
		var ref CategoryRef
		// by_category считает только совпавшие текущие версии.
		if err := catRows.Scan(&ref.CategoryID, &ref.Name, &st.Listings); err != nil {
			catRows.Close()
			return nil, err
		}
		st.CategoryID = ref.CategoryID
		st.Name = ref.Name
		ov.Listings.ByCategory = append(ov.Listings.ByCategory, st)
	}
	catRows.Close()

	// Справочник категорий (включая домен/тип для настройки).
	refRows, err := s.pool.Query(ctx, `SELECT category_id, name, domain, property_type FROM ads_categories ORDER BY category_id`)
	if err == nil {
		for refRows.Next() {
			var ref CategoryRef
			if err := refRows.Scan(&ref.CategoryID, &ref.Name, &ref.Domain, &ref.PropertyType); err == nil {
				ov.Categories = append(ov.Categories, ref)
			}
		}
		refRows.Close()
	}

	regRows, err := s.pool.Query(ctx, `
		SELECT DISTINCT current_region FROM ads_listings
		WHERE current_region <> '' ORDER BY 1 LIMIT 500`)
	if err == nil {
		for regRows.Next() {
			var r string
			if err := regRows.Scan(&r); err == nil {
				ov.Regions = append(ov.Regions, r)
			}
		}
		regRows.Close()
	}

	// --- историческая загрузка ---
	if job, err := s.LastJob(ctx, "historical", 0); err == nil && job != nil {
		jid := job.ID.String()
		ov.Historical.JobID = &jid
		ov.Historical.Status = job.Status
		ov.Historical.IntervalsTotal = job.IntervalsTotal
		ov.Historical.IntervalsDone = job.IntervalsDone
		ov.Historical.IntervalsFailed = job.IntervalsFailed
		ov.Historical.IntervalsPending = job.IntervalsTotal - job.IntervalsDone - job.IntervalsFailed
		if ov.Historical.IntervalsPending < 0 {
			ov.Historical.IntervalsPending = 0
		}
		if job.IntervalsTotal > 0 {
			ov.Historical.ProcessedPercent = math.Round(float64(job.IntervalsDone)/float64(job.IntervalsTotal)*1000) / 10
		}
		ov.Historical.RowsLoaded = job.RowsLoaded
		ov.Historical.RowsNew = job.RowsNew
		ov.Historical.RowsUpdated = job.RowsUpdated
		ov.Historical.RowsSkipped = job.RowsSkipped
		df := rfc3339(job.DateFrom)
		dt := rfc3339(job.DateTo)
		ov.Historical.DateFrom = &df
		ov.Historical.DateTo = &dt
	}

	// График: версии по дням за 7 дней (Москва).
	chartRows, err := s.pool.Query(ctx, `
		SELECT to_char(created_at AT TIME ZONE 'Europe/Moscow', 'YYYY-MM-DD') AS d, count(*)
		FROM ads_versions
		WHERE created_at > now() - interval '7 days'
		GROUP BY 1 ORDER BY 1`)
	chartMap := map[string]int64{}
	if err == nil {
		for chartRows.Next() {
			var d string
			var n int64
			if err := chartRows.Scan(&d, &n); err == nil {
				chartMap[d] = n
			}
		}
		chartRows.Close()
	}
	mskNow := time.Now().In(mskLocation)
	for i := 6; i >= 0; i-- {
		d := mskNow.AddDate(0, 0, -i).Format("2006-01-02")
		ov.Historical.Chart7d = append(ov.Historical.Chart7d, ChartPoint{Date: d, Rows: chartMap[d]})
	}

	// --- очередь и задания ---
	if qs, err := s.QueueStats(ctx); err == nil {
		ov.Queue = QueueStatus{Pending: qs.Pending, Running: qs.Running, Failed: qs.Failed, Incomplete: qs.Incomplete, Done: qs.Done}
	}
	if jobs, err := s.ListJobsAll(ctx, 20); err == nil {
		for i := range jobs {
			ov.Jobs = append(ov.Jobs, jobDTO(&jobs[i]))
		}
	}

	// --- ошибки ---
	ov.Errors = s.recentErrors(ctx, 20)

	// --- качество ---
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*),
			count(*) FILTER (WHERE 'missing_price' = ANY(quality_flags)),
			count(*) FILTER (WHERE 'missing_area' = ANY(quality_flags)),
			count(*) FILTER (WHERE 'missing_coords' = ANY(quality_flags)),
			count(*) FILTER (WHERE quality_flags && ARRAY['price_anomaly','price_per_m2_anomaly','area_anomaly','rooms_anomaly']),
			count(*) FILTER (WHERE 'unknown_deal' = ANY(quality_flags)),
			count(*) FILTER (WHERE quality_score < 60)
		FROM ads_versions`).Scan(
		&ov.Quality.VersionsTotal, &ov.Quality.MissingPrice, &ov.Quality.MissingArea,
		&ov.Quality.MissingCoords, &ov.Quality.Anomalies, &ov.Quality.UnknownDeal, &ov.Quality.LowQuality); err != nil {
		return nil, fmt.Errorf("ads overview quality: %w", err)
	}
	if raw, _ := s.GetState(ctx, "duplicate_candidates"); raw != "" {
		var n int64
		if _, err := fmt.Sscanf(raw, "%d", &n); err == nil {
			ov.Quality.DuplicateCandidates = n
		}
	}

	// --- актуальность ---
	if err := s.pool.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE last_check_at IS NOT NULL),
			count(*) FILTER (WHERE is_actual = true),
			count(*) FILTER (WHERE is_actual = false),
			count(*) FILTER (WHERE last_check_at IS NULL)
		FROM ads_listings`).Scan(
		&ov.Actuality.Checked, &ov.Actuality.Actual, &ov.Actuality.Inactive, &ov.Actuality.Unchecked); err != nil {
		return nil, fmt.Errorf("ads overview actuality: %w", err)
	}

	// --- полная выгрузка через startid ---
	if scans, err := s.BackfillScans(ctx); err == nil && len(scans) > 0 {
		var upper, expected int64
		if raw, _ := s.GetState(ctx, "backfill_upper_id"); raw != "" {
			_, _ = fmt.Sscanf(raw, "%d", &upper)
		}
		if raw, _ := s.GetState(ctx, "backfill_expected_rows"); raw != "" {
			_, _ = fmt.Sscanf(raw, "%d", &expected)
		}
		bs := BackfillStats{Enabled: true, Scans: scans, ExpectedRows: expected}
		bs.CategoriesTotal = len(scans)
		status := "done"
		pctSum := 0.0
		hasRunning, hasPending, hasFailed := false, false, false
		for _, sc := range scans {
			bs.Pages += sc.Pages
			bs.RowsReceived += sc.RowsReceived
			bs.RowsNew += sc.RowsNew
			bs.RowsUpdated += sc.RowsUpdated
			bs.RowsSkipped += sc.RowsSkipped
			bs.RowsRejected += sc.RowsRejected
			pct := 0.0
			switch sc.Status {
			case "done":
				bs.CategoriesDone++
				pct = 100
			case "failed":
				bs.CategoriesFailed++
				hasFailed = true
			case "running":
				hasRunning = true
				status = "running"
				if bs.CurrentCategoryID == 0 {
					bs.CurrentCategoryID = sc.CategoryID
					bs.CurrentCategoryName = sc.CategoryName
					bs.CurrentRegion = sc.Region
					bs.NextStartID = sc.NextStartID
				}
				if upper > 0 && sc.NextStartID > 0 {
					pct = float64(sc.NextStartID) / float64(upper) * 100
				}
				if pct > 99.9 {
					pct = 99.9
				}
			case "pending":
				hasPending = true
				if status == "done" {
					status = "pending"
				}
				if bs.CurrentCategoryID == 0 && !hasRunning {
					bs.CurrentCategoryID = sc.CategoryID
					bs.CurrentCategoryName = sc.CategoryName
					bs.CurrentRegion = sc.Region
					bs.NextStartID = sc.NextStartID
				}
			}
			pctSum += pct
		}
		if !hasRunning && hasPending && status == "done" {
			status = "pending"
		}
		if !hasRunning && !hasPending {
			if hasFailed {
				status = "failed"
			} else {
				status = "done"
			}
		}
		bs.Status = status
		bs.UpperID = upper
		if expected > 0 {
			// Прогресс по объёму строк (оценка из разведки API). ID-пространство
			// крайне неравномерно, поэтому ID-доля для прогресса не подходит.
			pct := float64(bs.RowsReceived) / float64(expected) * 100
			if status == "done" {
				pct = 100
			} else if pct > 99.9 {
				pct = 99.9
			}
			bs.ProgressPercent = math.Round(pct*10) / 10
		} else {
			bs.ProgressPercent = math.Round(pctSum/float64(len(scans))*10) / 10
			if bs.ProgressPercent > 100 {
				bs.ProgressPercent = 100
			}
		}
		ov.Backfill = bs
	}

	// Стабильный порядок источников/категорий уже задан SQL.
	return ov, nil
}

func (s *Store) recentErrors(ctx context.Context, limit int) []ErrorItem {
	if limit <= 0 {
		limit = 20
	}
	out := []ErrorItem{}
	rows, err := s.pool.Query(ctx, `
		SELECT requested_at, method, outcome, error
		FROM ads_api_requests
		WHERE outcome <> 'ok'
		ORDER BY requested_at DESC LIMIT $1`, limit)
	if err == nil {
		for rows.Next() {
			var ts time.Time
			var method, outcome, errText string
			if err := rows.Scan(&ts, &method, &outcome, &errText); err == nil {
				out = append(out, ErrorItem{
					TS: rfc3339(ts), Source: "api", Method: method, Outcome: outcome, Message: errText,
					Code: 0,
				})
			}
		}
		rows.Close()
	}
	rows2, err := s.pool.Query(ctx, `
		SELECT updated_at, kind, status, last_error
		FROM ads_import_intervals
		WHERE status IN ('failed', 'incomplete') AND last_error <> ''
		ORDER BY updated_at DESC LIMIT $1`, maxInt(1, limit/2))
	if err == nil {
		for rows2.Next() {
			var ts time.Time
			var kind, status, errText string
			if err := rows2.Scan(&ts, &kind, &status, &errText); err == nil {
				out = append(out, ErrorItem{
					TS: rfc3339(ts), Source: "interval:" + kind, Method: kind, Outcome: status, Message: errText,
				})
			}
		}
		rows2.Close()
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS > out[j].TS })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// CountDuplicateCandidates ищет потенциальные дубли между площадками по
// текущим версиям: тот же город/тип/сделка, площадь ±2%, цена ±3%, разные
// источники. Это эвристика (кандидаты), а не подтверждённые дубли.
func (s *Store) CountDuplicateCandidates(ctx context.Context) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `
		WITH cand AS (
			SELECT id, source_id, current_city, current_property_type, current_deal_type,
				current_area_m2, current_price
			FROM ads_listings
			WHERE current_version_id IS NOT NULL AND current_city <> ''
			  AND current_area_m2 IS NOT NULL AND current_price IS NOT NULL
			  AND current_observed_at > now() - interval '90 days'
			LIMIT 50000
		)
		SELECT count(*) FROM (
			SELECT 1
			FROM cand a JOIN cand b
			  ON a.id < b.id AND a.source_id <> b.source_id
			 AND a.current_city = b.current_city
			 AND a.current_property_type = b.current_property_type
			 AND a.current_deal_type = b.current_deal_type
			 AND abs(a.current_area_m2 - b.current_area_m2) <= GREATEST(a.current_area_m2, 1) * 0.02
			 AND abs(a.current_price - b.current_price) <= GREATEST(a.current_price, 1) * 0.03
			LIMIT 1000
		) t`).Scan(&n)
	if err != nil {
		return 0, err
	}
	return n, nil
}

// JobByID ищет задание по строковому UUID (для HTTP).
func (s *Store) JobByID(ctx context.Context, raw string) (*Job, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid job id")
	}
	return s.GetJob(ctx, id)
}

// MetricsSnapshot — компактный срез для Prometheus-метрик (без тяжёлых
// запросов), обновляется воркером периодически.
type MetricsSnapshot struct {
	Listings    int64
	Versions    int64
	Added24h    int64
	Pending     int64
	Running     int64
	Failed      int64
	Incomplete  int64
	Requests24h int64
	OK24h       int64
	LastSuccess *time.Time
	Paused      bool
	HistTotal   int
	HistDone    int
}

// MetricsSnapshot собирает метрики импорта.
func (s *Store) MetricsSnapshot(ctx context.Context) (MetricsSnapshot, error) {
	var m MetricsSnapshot
	if err := s.pool.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM ads_listings WHERE current_version_id IS NOT NULL),
			(SELECT count(*) FROM ads_versions),
			(SELECT count(*) FROM ads_listings WHERE current_version_id IS NOT NULL AND first_seen_at > now() - interval '24 hours')`).Scan(
		&m.Listings, &m.Versions, &m.Added24h); err != nil {
		return m, err
	}
	qs, err := s.QueueStats(ctx)
	if err != nil {
		return m, err
	}
	m.Pending, m.Running, m.Failed, m.Incomplete = qs.Pending, qs.Running, qs.Failed, qs.Incomplete
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE outcome = 'ok')
		FROM ads_api_requests WHERE requested_at > now() - interval '24 hours'`).Scan(&m.Requests24h, &m.OK24h); err != nil {
		return m, err
	}
	_ = s.pool.QueryRow(ctx, `SELECT max(requested_at) FROM ads_api_requests WHERE outcome = 'ok'`).Scan(&m.LastSuccess)
	paused, _, err := s.Paused(ctx)
	if err != nil {
		return m, err
	}
	m.Paused = paused
	_ = s.pool.QueryRow(ctx, `
		SELECT intervals_total, intervals_done FROM ads_import_jobs
		WHERE kind = 'historical' ORDER BY created_at DESC LIMIT 1`).Scan(&m.HistTotal, &m.HistDone)
	return m, nil
}
