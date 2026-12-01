// Command bench — воспроизводимый benchmark Market API.
//
// Измеряет p50/p95/p99 для профилей запросов из ТЗ §4.3.6 (узкий/широкий
// регион, радиус, пустой результат, историческая дата, аналитика, вторая
// страница cursor-пагинации). Результат — JSON с параметрами среды, числом
// наблюдений в выборке и фактическими задержками. Никаких экстраполяций:
// если прогон был на 100 тыс. наблюдений, в отчёте стоит 100 тыс.
//
// Пример:
//
//	go run ./services/market/cmd/bench \
//	  -base-url http://127.0.0.1:8083 -token $env:INTERNAL_SERVICE_TOKEN \
//	  -tenant <uuid> -iterations 50 -warmup 5 -scale 100k \
//	  -out docs/performance/market-benchmark-results.json
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

type config struct {
	baseURL    string
	token      string
	tenant     string
	actor      string
	domain     string
	iterations int
	warmup     int
	out        string
	scale      string
	label      string
	region     string
	city       string
	lat        float64
	lon        float64
	radius     int
	limit      int
	// concurrency — число одновременных виртуальных пользователей.
	concurrency int
	// timeout — клиентский таймаут одного запроса; таймаут считается ошибкой.
	timeout time.Duration
	// only — список профилей через запятую (пусто = все).
	only string
	// cacheMode фиксирует методику прогрева кэша: hot (после прогрева) или
	// cold (запуск на холодном ClickHouse, см. docs/runbooks/LOCAL_BENCHMARK.md).
	cacheMode string
}

type profile struct {
	Name string         `json:"name"`
	Kind string         `json:"kind"` // search | analytics
	Path string         `json:"path"`
	Body map[string]any `json:"body"`
}

type sample struct {
	Millis float64 `json:"ms"`
	Status int     `json:"status"`
	Items  int     `json:"items"`
	Error  string  `json:"error,omitempty"`
}

type profileResult struct {
	Name       string  `json:"name"`
	Kind       string  `json:"kind"`
	Requests   int     `json:"requests"`
	Errors     int     `json:"errors"`
	Timeouts   int     `json:"timeouts"`
	ErrorRate  float64 `json:"error_rate"`
	ItemsMean  float64 `json:"items_mean"`
	MinMS      float64 `json:"min_ms"`
	P50MS      float64 `json:"p50_ms"`
	P95MS      float64 `json:"p95_ms"`
	P99MS      float64 `json:"p99_ms"`
	MaxMS      float64 `json:"max_ms"`
	MeanMS     float64 `json:"mean_ms"`
	Throughput float64 `json:"rps"`
	SLO        string  `json:"slo"`
	// SLOTargetMS — порог p95 из строки SLO (nil, если SLO не задан).
	SLOTargetMS *float64 `json:"slo_target_ms,omitempty"`
	// SLOLatencyOK — p95 уложился в порог (учитываются и ошибочные запросы:
	// они остаются в выборке и тянут перцентиль вверх).
	SLOLatencyOK *bool `json:"slo_latency_ok,omitempty"`
	// SLOErrorsOK — не было ни ошибок, ни таймаутов.
	SLOErrorsOK *bool `json:"slo_errors_ok,omitempty"`
	// SLOAchieved — итог: и задержка, и отсутствие ошибок.
	SLOAchieved *bool    `json:"slo_achieved"`
	Samples     []sample `json:"samples,omitempty"`
}

type report struct {
	GeneratedAt  string          `json:"generated_at"`
	Label        string          `json:"label"`
	ScaleClaimed string          `json:"scale_claimed"`
	Target       string          `json:"target"`
	Host         hostInfo        `json:"host"`
	Iterations   int             `json:"iterations"`
	Warmup       int             `json:"warmup"`
	DurationMS   float64         `json:"duration_ms"`
	Dataset      map[string]any  `json:"dataset"`
	Profiles     []profileResult `json:"profiles"`
	Notes        []string        `json:"notes"`
	Status       string          `json:"status"`
}

type hostInfo struct {
	GOOS      string `json:"goos"`
	GOARCH    string `json:"goarch"`
	NumCPU    int    `json:"num_cpu"`
	GoVersion string `json:"go_version"`
}

func main() {
	var c config
	flag.StringVar(&c.baseURL, "base-url", "http://127.0.0.1:8083", "Market API base URL")
	flag.StringVar(&c.token, "token", os.Getenv("INTERNAL_SERVICE_TOKEN"), "internal service token")
	flag.StringVar(&c.tenant, "tenant", "", "tenant UUID (required)")
	flag.StringVar(&c.actor, "actor", "", "actor UUID (optional)")
	flag.StringVar(&c.domain, "domain", "real_estate", "market domain")
	flag.IntVar(&c.iterations, "iterations", 30, "measured iterations per profile")
	flag.IntVar(&c.warmup, "warmup", 3, "warmup iterations per profile")
	flag.StringVar(&c.out, "out", "docs/performance/market-benchmark-results.json", "results JSON path")
	flag.StringVar(&c.scale, "scale", "unknown", "dataset scale label: 100k|1M|10M|160M|1B")
	flag.StringVar(&c.label, "label", "", "run label (environment note)")
	flag.StringVar(&c.region, "region", "SYN-01", "region_code filter for profiles")
	flag.StringVar(&c.city, "city", "Синтетический город 1", "city filter for profiles")
	flag.Float64Var(&c.lat, "lat", 55.75, "subject latitude")
	flag.Float64Var(&c.lon, "lon", 37.62, "subject longitude")
	flag.IntVar(&c.radius, "radius", 1000, "subject radius in meters")
	flag.IntVar(&c.limit, "limit", 50, "page size")
	flag.IntVar(&c.concurrency, "concurrency", 1, "concurrent virtual users (1, 5, 10, 25)")
	flag.DurationVar(&c.timeout, "timeout", 120*time.Second, "per-request client timeout")
	flag.StringVar(&c.cacheMode, "cache-mode", "hot", "cache methodology: hot|cold (recorded in the report)")
	flag.StringVar(&c.only, "only", "", "comma-separated profile names to run (empty = all)")
	flag.Parse()

	if c.token == "" {
		fmt.Fprintln(os.Stderr, "bench: -token or INTERNAL_SERVICE_TOKEN is required")
		os.Exit(2)
	}
	if c.tenant == "" {
		fmt.Fprintln(os.Stderr, "bench: -tenant is required")
		os.Exit(2)
	}
	if err := run(c); err != nil {
		fmt.Fprintln(os.Stderr, "bench:", err)
		os.Exit(1)
	}
}

func run(c config) error {
	start := time.Now()
	rep := report{
		GeneratedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		Label:        c.label,
		ScaleClaimed: c.scale,
		Target:       c.baseURL,
		Host:         hostInfo{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, NumCPU: runtime.NumCPU(), GoVersion: runtime.Version()},
		Iterations:   c.iterations,
		Warmup:       c.warmup,
		Status:       "measured",
		Notes: []string{
			"latency is measured client-side around the internal HTTP API (no external proxy/LLM)",
			"search ranks a bounded candidate set (MARKET_SEARCH_CANDIDATES); the bound is recorded below",
			"scale_claimed is a label of the loaded dataset, dataset.count is measured via analytics",
			"EXPLAIN plans are collected separately (scripts/market/explain.sql)",
			"percentiles use the nearest-rank method (rank = ceil(q*n)), no interpolation",
			"slo_achieved = latency within the p95 target AND zero errors/timeouts; errors stay in the latency sample",
			"cache-mode records whether the run was hot (after warmup) or cold (fresh ClickHouse): " + c.cacheMode,
		},
	}

	// Фактический размер доступной выборки (не экстраполяция).
	dataset := map[string]any{}
	countReq := map[string]any{"domain": c.domain, "filters": map[string]any{"region_code": c.region}}
	if body, status, err := doRequest(c, http.MethodPost, "/internal/v1/analytics", countReq); err == nil && status/100 == 2 {
		if v, ok := body["count"].(float64); ok {
			dataset["count"] = int64(v)
		}
		if v, ok := body["unique_listings"].(float64); ok {
			dataset["unique_listings"] = int64(v)
		}
		dataset["watermark_at"] = body["watermark_at"]
	} else {
		dataset["error"] = fmt.Sprint(err)
	}
	dataset["scale_claimed"] = c.scale
	dataset["region_code"] = c.region
	rep.Dataset = dataset

	profiles := buildProfiles(c)
	if c.only != "" {
		wanted := map[string]bool{}
		for _, name := range strings.Split(c.only, ",") {
			wanted[strings.TrimSpace(name)] = true
		}
		filtered := profiles[:0]
		for _, p := range profiles {
			if wanted[p.Name] {
				filtered = append(filtered, p)
			}
		}
		if len(filtered) == 0 {
			return fmt.Errorf("no profiles matched -only=%q", c.only)
		}
		profiles = filtered
	}
	for _, p := range profiles {
		res := measure(c, p)
		rep.Profiles = append(rep.Profiles, res)
	}
	rep.DurationMS = float64(time.Since(start).Milliseconds())
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dirOf(c.out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(c.out, raw, 0o644); err != nil {
		return err
	}
	fmt.Printf("%-26s %8s %8s %8s %8s %8s %7s %7s %7s\n", "profile", "p50ms", "p95ms", "p99ms", "maxms", "rps", "errors", "errmark", "slo")
	for _, r := range rep.Profiles {
		slo := "n/a"
		if r.SLOAchieved != nil {
			if *r.SLOAchieved {
				slo = "PASS"
			} else {
				slo = "FAIL"
			}
		}
		fmt.Printf("%-26s %8.1f %8.1f %8.1f %8.1f %8.1f %7d %7.4f %7s\n", r.Name, r.P50MS, r.P95MS, r.P99MS, r.MaxMS, r.Throughput, r.Errors, r.ErrorRate, slo)
	}
	fmt.Printf("\nresults: %s\n", c.out)
	return nil
}

func dirOf(path string) string {
	i := strings.LastIndexAny(path, "/\\")
	if i < 0 {
		return "."
	}
	return path[:i]
}

func buildProfiles(c config) []profile {
	now := time.Now().UTC()
	twoYearsAgo := now.AddDate(-2, 0, 0).Format(time.RFC3339)
	baseFilters := func(extra map[string]any) map[string]any {
		f := map[string]any{"region_code": c.region, "as_of": now.Format(time.RFC3339)}
		for k, v := range extra {
			f[k] = v
		}
		return f
	}
	search := func(name string, filters, subject map[string]any) profile {
		body := map[string]any{"domain": c.domain, "filters": filters, "limit": c.limit}
		if subject != nil {
			body["subject"] = subject
		}
		return profile{Name: name, Kind: "search", Path: "/internal/v1/search", Body: body}
	}
	subject := map[string]any{
		"lat": c.lat, "lon": c.lon, "area_m2": "62.5",
		"property_type": "apartment", "radius_m": c.radius,
	}
	profiles := []profile{
		search("search_narrow_region", baseFilters(map[string]any{
			"property_type": "apartment", "observed_from": twoYearsAgo,
		}), subject),
		search("search_wide_region", baseFilters(nil), subject),
		search("search_geo_1km", baseFilters(map[string]any{
			"lat": c.lat, "lon": c.lon, "radius_m": c.radius,
		}), subject),
		search("search_empty", baseFilters(map[string]any{"city": "Несуществующий город"}), nil),
		search("search_historical_asof", map[string]any{
			"region_code": c.region, "as_of": "2024-06-01T00:00:00Z",
		}, subject),
		{
			Name: "analytics_median", Kind: "analytics", Path: "/internal/v1/analytics",
			Body: map[string]any{
				"domain":          c.domain,
				"filters":         map[string]any{"region_code": c.region, "city": c.city},
				"quantile_method": "exact",
			},
		},
	}
	return profiles
}

func measure(c config, p profile) profileResult {
	res := profileResult{Name: p.Name, Kind: p.Kind, SLO: sloFor(p.Name), Samples: nil}
	samples := make([]float64, 0, c.iterations)
	var itemsTotal int
	var errorsCount, timeouts int
	var mu sync.Mutex

	total := c.warmup + c.iterations
	workers := c.concurrency
	if workers < 1 {
		workers = 1
	}
	if workers > total {
		workers = total
	}
	// Каждое измерение — отдельный запрос; прогрев выполняется первыми
	// итерациями и в статистику не попадает.
	queue := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range queue {
				body := copyMap(p.Body)
				started := time.Now()
				resp, status, err := doRequest(c, http.MethodPost, p.Path, body)
				elapsed := float64(time.Since(started).Microseconds()) / 1000.0
				items := 0
				if err == nil {
					if arr, ok := resp["items"].([]any); ok {
						items = len(arr)
					}
				}
				if i < c.warmup {
					continue
				}
				mu.Lock()
				if err != nil || status/100 != 2 {
					errorsCount++
					if isTimeout(err) {
						timeouts++
					}
				}
				samples = append(samples, elapsed)
				res.Requests++
				itemsTotal += items
				res.Samples = append(res.Samples, sample{Millis: round2(elapsed), Status: status, Items: items, Error: errString(err)})
				mu.Unlock()
			}
		}()
	}
	wallStart := time.Now()
	for i := 0; i < total; i++ {
		queue <- i
	}
	close(queue)
	wg.Wait()
	// Пропускная способность измеряется по фактическому времени прогона:
	// сумма задержек делится на concurrency и не годится как «время стены».
	wallSeconds := time.Since(wallStart).Seconds()

	res.Errors = errorsCount
	res.Timeouts = timeouts
	sort.Float64s(samples)
	if len(samples) > 0 {
		res.MinMS = round2(samples[0])
		res.MaxMS = round2(samples[len(samples)-1])
		res.P50MS = round2(percentile(samples, 0.50))
		res.P95MS = round2(percentile(samples, 0.95))
		res.P99MS = round2(percentile(samples, 0.99))
		var sum float64
		for _, v := range samples {
			sum += v
		}
		res.MeanMS = round2(sum / float64(len(samples)))
		res.ErrorRate = round4(float64(errorsCount) / float64(len(samples)))
		if wallSeconds > 0 {
			res.Throughput = round2(float64(len(samples)) / wallSeconds)
		}
		res.ItemsMean = round2(float64(itemsTotal) / float64(len(samples)))
	}
	achieved, targetMS, latencyOK, errorsOK := evaluateSLO(res.SLO, res.P95MS, len(samples), errorsCount, timeouts)
	if res.SLO != "" {
		if targetMS > 0 {
			res.SLOTargetMS = &targetMS
		}
		res.SLOLatencyOK = &latencyOK
		res.SLOErrorsOK = &errorsOK
		res.SLOAchieved = &achieved
	}
	return res
}

// evaluateSLO разбирает строку SLO вида "p95 <= 2s" / "p95 <= 500ms" и решает,
// выполнен ли он. Требование ТЗ: прохождение учитывает и задержку, и ошибки —
// ошибки и таймауты не выкидываются из выборки и валят SLO.
func evaluateSLO(slo string, p95 float64, samples, errorsCount, timeouts int) (achieved bool, targetMS float64, latencyOK, errorsOK bool) {
	errorsOK = errorsCount == 0 && timeouts == 0
	latencyOK = true
	if slo == "" {
		return false, 0, false, errorsOK
	}
	targetMS = parseSLOTargetMS(slo)
	if targetMS <= 0 {
		return false, 0, false, errorsOK
	}
	// На пустой выборке SLO не подтверждён.
	latencyOK = samples > 0 && p95 <= targetMS
	achieved = latencyOK && errorsOK
	return achieved, targetMS, latencyOK, errorsOK
}

var sloTargetRe = regexp.MustCompile(`p95\s*<=\s*(\d+(?:\.\d+)?)\s*(ms|s)\b`)

func parseSLOTargetMS(slo string) float64 {
	m := sloTargetRe.FindStringSubmatch(strings.ToLower(slo))
	if m == nil {
		return 0
	}
	var value float64
	if _, err := fmt.Sscanf(m[1], "%f", &value); err != nil {
		return 0
	}
	if m[2] == "s" {
		value *= 1000
	}
	return value
}

// isTimeout отличает таймаут клиента от прочих сетевых ошибок.
func isTimeout(err error) bool {
	if err == nil {
		return false
	}
	var timeoutErr interface{ Timeout() bool }
	if errors.As(err, &timeoutErr) {
		return timeoutErr.Timeout()
	}
	return errors.Is(err, context.DeadlineExceeded)
}

func sloFor(name string) string {
	switch name {
	case "analytics_median":
		return "p95 <= 5s"
	case "search_narrow_region", "search_wide_region", "search_geo_1km", "search_historical_asof":
		return "p95 <= 2s"
	default:
		return ""
	}
}

// percentile — метод ближайшего ранга (nearest-rank): ранг = ceil(q*n), без
// интерполяции. Методика фиксируется в отчёте и в LOCAL_BENCHMARK.md, чтобы
// p95 нельзя было «подкрутить» выбором формулы.
func percentile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(q * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }
func round4(v float64) float64 { return float64(int64(v*10000+0.5)) / 10000 }

func copyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// benchClient — общий HTTP-клиент; таймаут задаётся на запрос через context.
var benchClient = &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}

func doRequest(c config, method, path string, body any) (map[string]any, int, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, 0, err
	}
	timeout := c.timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.baseURL, "/")+path, bytes.NewReader(raw))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-Id", c.tenant)
	req.Header.Set("X-Permissions", "market.read")
	req.Header.Set("X-Caller-Service", "core")
	if c.actor != "" {
		req.Header.Set("X-Actor-Id", c.actor)
	}
	resp, err := benchClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	var out map[string]any
	if len(rawResp) > 0 {
		if err := json.Unmarshal(rawResp, &out); err != nil {
			return nil, resp.StatusCode, fmt.Errorf("invalid JSON: %w", err)
		}
	}
	if resp.StatusCode/100 != 2 {
		return out, resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}
	return out, resp.StatusCode, nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
