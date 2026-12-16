// Package ads — интеграция с внешним API объявлений ads-api.ru.
//
// Воркер работает внутри Market Service (седьмой сервис не добавляется):
// клиент API с централизованным rate limiter, загрузка исторических и
// инкрементальных интервалов, проверка актуальности, нормализация,
// запись в PostgreSQL и проекция в ClickHouse для поиска/оценки.
package ads

import (
	"os"
	"strconv"
	"strings"
	"time"

	"ocenka/libs/go/envx"
)

// Config — настройки ADS-импорта (только env; секреты не логируются).
type Config struct {
	Enabled      bool
	BaseURL      string
	User         string
	Token        string
	MinInterval  time.Duration
	Categories   []int
	SplitSources []int
	PollInterval time.Duration
	MaxRetries   int
	HTTPTimeout  time.Duration
	MaxAttempts  int
	ProjectCH    bool

	IncrementalInterval        time.Duration
	IncrementalOverlap         time.Duration
	IncrementalInitialLookback time.Duration

	CheckfeedEnabled         bool
	CheckfeedSources         []int
	CheckfeedInterval        time.Duration
	CheckfeedOverlap         time.Duration
	CheckfeedInitialLookback time.Duration

	// BackfillEnabled включает полную выгрузку всех версий недвижимости
	// через startid (все категории из BackfillCategories). Идёт в свободных
	// слотах rate limiter, уступая инкрементальной загрузке и checkfeed.
	BackfillEnabled    bool
	BackfillCategories []int
	// BackfillCategoryOrder — приоритетный порядок категорий (например,
	// 5,2,4,7,6,3,8: земля, квартиры, остальное). Пусто — BackfillCategories.
	BackfillCategoryOrder []int
	// BackfillPriorityRegion — регион, который сканируется первым отдельным
	// проходом (например, «Иркутская область»); затем идёт проход по всем
	// регионам. Пусто — только общий проход.
	BackfillPriorityRegion string
	// BackfillExpectedRows — оценка общего числа строк для прогресса
	// (0 — прогресс считается по диапазону id). Задаётся вручную/по разведке.
	BackfillExpectedRows int64

	// ParamsRefresh — как часто обновлять справочник параметров категорий.
	ParamsRefresh time.Duration

	// RequestLogRetention — срок хранения обезличенных журналов запросов.
	RequestLogRetention time.Duration
}

// LoadConfig читает настройки ADS из окружения.
func LoadConfig() Config {
	cfg := Config{
		Enabled:      envx.GetBool("ADS_ENABLED", false),
		BaseURL:      strings.TrimRight(envx.Get("ADS_API_BASE_URL", "https://ads-api.ru"), "/"),
		User:         strings.TrimSpace(os.Getenv("ADS_API_USER")),
		Token:        strings.TrimSpace(os.Getenv("ADS_API_TOKEN")),
		MinInterval:  time.Duration(envInt("ADS_MIN_INTERVAL_SECONDS", 6, 5, 3600)) * time.Second,
		Categories:   parseIntList(envx.Get("ADS_CATEGORIES", "2,3,4,5,6,7,8")),
		SplitSources: parseIntList(envx.Get("ADS_SPLIT_SOURCES", "1,3,4,5,6,10,11")),
		PollInterval: time.Duration(envInt("ADS_POLL_SECONDS", 5, 1, 300)) * time.Second,
		MaxRetries:   envInt("ADS_MAX_RETRIES", 3, 0, 10),
		HTTPTimeout:  time.Duration(envInt("ADS_HTTP_TIMEOUT_SECONDS", 60, 5, 600)) * time.Second,
		MaxAttempts:  envInt("ADS_MAX_ATTEMPTS", 6, 1, 100),
		ProjectCH:    envx.GetBool("ADS_PROJECT_CLICKHOUSE", true),

		IncrementalInterval:        time.Duration(envInt("ADS_INCREMENTAL_INTERVAL_MINUTES", 5, 1, 1440)) * time.Minute,
		IncrementalOverlap:         time.Duration(envInt("ADS_INCREMENTAL_OVERLAP_MINUTES", 15, 1, 1440)) * time.Minute,
		IncrementalInitialLookback: time.Duration(envInt("ADS_INCREMENTAL_INITIAL_LOOKBACK_MINUTES", 60, 1, 10080)) * time.Minute,

		CheckfeedEnabled:         envx.GetBool("ADS_CHECKFEED_ENABLED", true),
		CheckfeedSources:         parseIntList(envx.Get("ADS_CHECKFEED_SOURCES", "3,4,5,6,10")),
		CheckfeedInterval:        time.Duration(envInt("ADS_CHECKFEED_INTERVAL_MINUTES", 360, 5, 43200)) * time.Minute,
		CheckfeedOverlap:         time.Duration(envInt("ADS_CHECKFEED_OVERLAP_MINUTES", 60, 1, 10080)) * time.Minute,
		CheckfeedInitialLookback: time.Duration(envInt("ADS_CHECKFEED_INITIAL_LOOKBACK_HOURS", 24, 1, 720)) * time.Hour,
		BackfillEnabled:          envx.GetBool("ADS_BACKFILL_ENABLED", false),
		BackfillCategories:       parseIntList(envx.Get("ADS_BACKFILL_CATEGORIES", envx.Get("ADS_CATEGORIES", "2,3,4,5,6,7,8"))),
		BackfillCategoryOrder:    parseIntList(envx.Get("ADS_BACKFILL_CATEGORY_ORDER", "")),
		BackfillPriorityRegion:   strings.TrimSpace(envx.Get("ADS_BACKFILL_PRIORITY_REGION", "")),
		BackfillExpectedRows:     int64(envInt("ADS_BACKFILL_EXPECTED_ROWS", 0, 0, 2_000_000_000)),
		ParamsRefresh:            time.Duration(envInt("ADS_PARAMS_REFRESH_HOURS", 24, 1, 720)) * time.Hour,
		RequestLogRetention:      time.Duration(envInt("ADS_REQUEST_LOG_RETENTION_DAYS", 30, 1, 3650)) * 24 * time.Hour,
	}
	if cfg.MinInterval < 5*time.Second {
		cfg.MinInterval = 5 * time.Second
	}
	if len(cfg.BackfillCategories) == 0 {
		cfg.BackfillCategories = cfg.Categories
	}
	return cfg
}

func envInt(key string, def, min, max int) int {
	raw := strings.TrimSpace(envx.Get(key, ""))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	if v < min {
		v = min
	}
	if v > max {
		v = max
	}
	return v
}

func parseIntList(raw string) []int {
	out := []int{}
	seen := map[int]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		v, err := strconv.Atoi(part)
		if err != nil || v <= 0 || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}
