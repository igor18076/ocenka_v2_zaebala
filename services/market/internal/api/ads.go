package api

import (
	"net/http"
	"strings"
	"time"

	"ocenka/libs/go/httpx"
	"ocenka/services/market/internal/ads"
)

// adsControlRequest — запуск/пауза импорта.
type adsControlRequest struct {
	Action string `json:"action"`
}

func (a *API) handleAdsOverview(w http.ResponseWriter, r *http.Request) {
	if a.ADS == nil {
		httpx.WriteError(w, r, httpx.New(http.StatusServiceUnavailable, "ads_unavailable", "ADS импорт не сконфигурирован"))
		return
	}
	ctx, cancel := a.queryContext(r)
	defer cancel()
	interval := a.ADSCfg.MinInterval
	if interval <= 0 {
		interval = 6 * time.Second
	}
	ov, err := a.ADS.Overview(ctx, interval)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, ov)
}

func (a *API) handleAdsControl(w http.ResponseWriter, r *http.Request) {
	if a.ADS == nil {
		httpx.WriteError(w, r, httpx.New(http.StatusServiceUnavailable, "ads_unavailable", "ADS импорт не сконфигурирован"))
		return
	}
	var req adsControlRequest
	if err := decodeJSONAllowScope(w, r, 16*1024, &req); err != nil {
		writeErr(w, r, err)
		return
	}
	ctx, cancel := a.queryContext(r)
	defer cancel()
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "pause":
		if err := a.ADS.SetPaused(ctx, true, "manual"); err != nil {
			writeErr(w, r, err)
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"paused": true, "action": "pause"})
	case "start", "resume":
		if err := a.ADS.SetPaused(ctx, false, ""); err != nil {
			writeErr(w, r, err)
			return
		}
		if err := a.ADS.WakeIntervals(ctx); err != nil {
			writeErr(w, r, err)
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"paused": false, "action": "start"})
	default:
		httpx.WriteError(w, r, httpx.BadRequest("invalid_action", "action должен быть start или pause"))
	}
}

// adsJobRequest — историческая загрузка за период.
type adsJobRequest struct {
	Kind       string `json:"kind,omitempty"`
	DateFrom   string `json:"date_from"`
	DateTo     string `json:"date_to"`
	Categories []int  `json:"categories,omitempty"`
	Sources    []int  `json:"sources,omitempty"`
	Region     string `json:"region,omitempty"`
}

func (a *API) handleAdsCreateJob(w http.ResponseWriter, r *http.Request) {
	if a.ADS == nil {
		httpx.WriteError(w, r, httpx.New(http.StatusServiceUnavailable, "ads_unavailable", "ADS импорт не сконфигурирован"))
		return
	}
	var req adsJobRequest
	if err := decodeJSONAllowScope(w, r, 32*1024, &req); err != nil {
		writeErr(w, r, err)
		return
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != "" && kind != "historical" {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_kind", "административный запуск поддерживает только historical"))
		return
	}
	from, ferr := parseAdsDate(req.DateFrom, false)
	to, terr := parseAdsDate(req.DateTo, true)
	if ferr != nil || terr != nil {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_period", "date_from/date_to должны быть датами YYYY-MM-DD или RFC3339"))
		return
	}
	if !to.After(from) {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_period", "date_to должен быть позже date_from"))
		return
	}
	if to.Sub(from) > 366*24*time.Hour {
		httpx.WriteError(w, r, httpx.BadRequest("period_too_long", "один исторический запуск — не более 366 дней"))
		return
	}
	categories := req.Categories
	if len(categories) == 0 {
		categories = a.ADSCfg.Categories
	}
	if len(categories) == 0 {
		httpx.WriteError(w, r, httpx.BadRequest("categories_required", "укажите категории"))
		return
	}
	seen := map[int]bool{}
	cleanCats := make([]int, 0, len(categories))
	for _, c := range categories {
		if c <= 0 || c > 1000 || seen[c] {
			httpx.WriteError(w, r, httpx.BadRequest("invalid_categories", "категории должны быть положительными ID без повторов"))
			return
		}
		seen[c] = true
		cleanCats = append(cleanCats, c)
	}
	sources := req.Sources
	seenSrc := map[int]bool{}
	cleanSrc := make([]int, 0, len(sources))
	for _, s := range sources {
		if s <= 0 || s > 1000 || seenSrc[s] {
			httpx.WriteError(w, r, httpx.BadRequest("invalid_sources", "источники должны быть положительными ID без повторов"))
			return
		}
		seenSrc[s] = true
		cleanSrc = append(cleanSrc, s)
	}
	region := strings.TrimSpace(req.Region)
	if len(region) > 120 {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_region", "регион слишком длинный"))
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	job, err := a.ADS.CreateJob(ctx, "historical", from, to, cleanCats, cleanSrc, region, map[string]any{
		"requested_by": p.ActorID.String(),
		"schedule":     "manual",
	})
	if err != nil {
		writeErr(w, r, err)
		return
	}
	planned := len(cleanCats)
	if len(cleanSrc) > 0 {
		planned = len(cleanCats) * len(cleanSrc)
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{
		"job_id":            job.ID.String(),
		"kind":              "historical",
		"status":            "queued",
		"intervals_planned": planned,
		"date_from":         from.UTC().Format(time.RFC3339),
		"date_to":           to.UTC().Format(time.RFC3339),
	})
}

// parseAdsDate разбирает дату периода: YYYY-MM-DD (московское время,
// включительно для конца периода) или RFC3339/московское время.
func parseAdsDate(raw string, endOfDay bool) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, httpx.BadRequest("date_required", "дата обязательна")
	}
	if t, err := time.ParseInLocation("2006-01-02", raw, time.FixedZone("MSK", 3*3600)); err == nil {
		if endOfDay {
			t = t.Add(24 * time.Hour)
		}
		return t.UTC(), nil
	}
	t, err := ads.ParseAPITime(raw)
	if err != nil {
		return time.Time{}, err
	}
	return t, nil
}
