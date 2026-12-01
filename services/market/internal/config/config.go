// Package config читает конфигурацию Market Service только из переменных
// окружения. Секретов в коде нет: отсутствие обязательной переменной — ошибка.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ocenka/libs/go/envx"
)

// Config — полная конфигурация сервиса.
type Config struct {
	Env      string
	LogLevel string
	HTTPAddr string

	DBURL        string
	MigrateDBURL string

	ClickHouseAddr         []string
	ClickHouseDB           string
	ClickHouseUser         string
	ClickHousePassword     string
	ClickHouseMigratorUser string
	ClickHouseMigratorPass string

	S3Endpoint       string
	S3AccessKey      string
	S3SecretKey      string
	BucketRaw        string
	BucketParquet    string
	BucketQuarantine string

	RabbitMQURL     string
	RabbitMQQueue   string
	RabbitMQEnabled bool
	InternalToken   string
	CoreInternalURL string

	MaxUploadBytes     int64
	ImportWorkers      int
	ChunkTargetBytes   int64
	CHInsertBatchRows  int
	MaxRowBytes        int
	MaxDecompressBytes int64
	QueueDepth         int
	LeaseTTL           time.Duration
	WorkerPollInterval time.Duration
	TempDir            string
	SearchCandidates   int
	QueryTimeout       time.Duration
	DefaultCurrency    string
	ReverseGeocode     bool
	AggregatesEnabled  bool
	DimensionsEnabled  bool
	APIWorkers         int
	DatasetWorkers     int
	MaxDatasetRows     int64
}

// Load читает конфигурацию и проверяет обязательные поля для выбранной
// подкоманды. Проверка секретов делается в cmd/market, чтобы `migrate` не
// требовал runtime-токенов и наоборот.
func Load() (Config, error) {
	cfg := Config{
		Env:      envx.Get("ENV", "dev"),
		LogLevel: envx.Get("LOG_LEVEL", "info"),
		HTTPAddr: ":" + envx.Get("HTTP_PORT", "8083"),

		DBURL:        strings.TrimSpace(os.Getenv("DB_URL")),
		MigrateDBURL: strings.TrimSpace(os.Getenv("MIGRATE_DB_URL")),

		ClickHouseAddr:         splitAddrs(envx.Get("CLICKHOUSE_ADDR", "")),
		ClickHouseDB:           envx.Get("CLICKHOUSE_DB", "market"),
		ClickHouseUser:         envx.Get("CLICKHOUSE_USER", "market_app"),
		ClickHousePassword:     os.Getenv("CLICKHOUSE_PASSWORD"),
		ClickHouseMigratorUser: envx.Get("CLICKHOUSE_MIGRATOR_USER", "market_migrator"),
		ClickHouseMigratorPass: os.Getenv("CLICKHOUSE_MIGRATOR_PASSWORD"),

		S3Endpoint:       envx.Get("S3_ENDPOINT", ""),
		S3AccessKey:      os.Getenv("S3_ACCESS_KEY"),
		S3SecretKey:      os.Getenv("S3_SECRET_KEY"),
		BucketRaw:        firstNonEmpty(envx.Get("S3_BUCKET_RAW", ""), envx.Get("S3_BUCKET_MARKET_RAW", "ocenka-market-raw")),
		BucketParquet:    firstNonEmpty(envx.Get("S3_BUCKET_PARQUET", ""), envx.Get("S3_BUCKET_MARKET_PARQUET", "ocenka-market-parquet")),
		BucketQuarantine: firstNonEmpty(envx.Get("S3_BUCKET_QUARANTINE", ""), envx.Get("S3_BUCKET_MARKET_QUARANTINE", "ocenka-market-quarantine")),

		RabbitMQURL:     envx.Get("RABBITMQ_URL", ""),
		RabbitMQQueue:   envx.Get("MARKET_COMMANDS_QUEUE", "market.commands"),
		RabbitMQEnabled: envx.GetBool("MARKET_CONSUMER_ENABLED", true),
		InternalToken:   os.Getenv("INTERNAL_SERVICE_TOKEN"),
		CoreInternalURL: envx.Get("CORE_INTERNAL_URL", ""),

		MaxUploadBytes:     envx.GetInt64("MARKET_MAX_UPLOAD_BYTES", 2<<30, 1<<20, 64<<30),
		ImportWorkers:      envx.GetInt("MARKET_IMPORT_WORKERS", 2, 1, 64),
		ChunkTargetBytes:   envx.GetInt64("MARKET_CHUNK_TARGET_BYTES", 256<<20, 1<<20, 2<<30),
		CHInsertBatchRows:  envx.GetInt("MARKET_CH_INSERT_BATCH_ROWS", 50000, 1000, 500000),
		MaxRowBytes:        envx.GetInt("MARKET_MAX_ROW_BYTES", 1<<20, 4096, 64<<20),
		MaxDecompressBytes: envx.GetInt64("MARKET_MAX_DECOMPRESS_BYTES", 8<<30, 1<<20, 200<<30),
		QueueDepth:         envx.GetInt("MARKET_QUEUE_DEPTH", 64, 1, 4096),
		LeaseTTL:           envx.GetDuration("MARKET_LEASE_TTL", 5*time.Minute),
		WorkerPollInterval: envx.GetDuration("MARKET_WORKER_POLL", 2*time.Second),
		TempDir:            envx.Get("MARKET_TEMP_DIR", filepath.Join(os.TempDir(), "ocenka-market")),
		SearchCandidates:   envx.GetInt("MARKET_SEARCH_CANDIDATES", 2000, 100, 20000),
		QueryTimeout:       envx.GetDuration("MARKET_QUERY_TIMEOUT", 30*time.Second),
		DefaultCurrency:    strings.ToUpper(envx.Get("MARKET_DEFAULT_CURRENCY", "RUB")),
		ReverseGeocode:     envx.GetBool("MARKET_REVERSE_GEOCODE", true),
		AggregatesEnabled:  envx.GetBool("MARKET_AGGREGATES_ENABLED", true),
		DimensionsEnabled:  envx.GetBool("MARKET_DIMENSIONS_ENABLED", true),
		APIWorkers:         envx.GetInt("MARKET_API_WORKERS", 32, 1, 512),
		DatasetWorkers:     envx.GetInt("MARKET_DATASET_WORKERS", 1, 1, 16),
		MaxDatasetRows:     envx.GetInt64("MARKET_MAX_DATASET_ROWS", 50_000_000, 1000, 2_000_000_000),
	}
	if cfg.ClickHouseDB == "" {
		return Config{}, fmt.Errorf("CLICKHOUSE_DB must not be empty")
	}
	return cfg, nil
}

// ValidateServe проверяет обязательные зависимости режима serve.
func (c Config) ValidateServe() error {
	var missing []string
	if c.DBURL == "" {
		missing = append(missing, "DB_URL")
	}
	if len(c.ClickHouseAddr) == 0 {
		missing = append(missing, "CLICKHOUSE_ADDR")
	}
	if c.ClickHousePassword == "" {
		missing = append(missing, "CLICKHOUSE_PASSWORD")
	}
	if c.S3Endpoint == "" {
		missing = append(missing, "S3_ENDPOINT")
	}
	if c.S3AccessKey == "" || c.S3SecretKey == "" {
		missing = append(missing, "S3_ACCESS_KEY/S3_SECRET_KEY")
	}
	if c.InternalToken == "" {
		missing = append(missing, "INTERNAL_SERVICE_TOKEN")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required environment variables: %s", strings.Join(missing, ", "))
	}
	return nil
}

// ValidateMigrate проверяет обязательные зависимости режима migrate.
func (c Config) ValidateMigrate() error {
	var missing []string
	if c.MigrateDBURL == "" {
		missing = append(missing, "MIGRATE_DB_URL")
	}
	if len(c.ClickHouseAddr) == 0 {
		missing = append(missing, "CLICKHOUSE_ADDR")
	}
	if c.ClickHouseMigratorUser == "" {
		missing = append(missing, "CLICKHOUSE_MIGRATOR_USER")
	}
	if c.ClickHouseMigratorPass == "" {
		missing = append(missing, "CLICKHOUSE_MIGRATOR_PASSWORD")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required environment variables: %s", strings.Join(missing, ", "))
	}
	return nil
}

// ClickHouseAddrDefault возвращает адрес ClickHouse или ошибку.
func (c Config) ClickHouseAddrDefault() (string, error) {
	if len(c.ClickHouseAddr) == 0 {
		return "", fmt.Errorf("CLICKHOUSE_ADDR is empty")
	}
	return c.ClickHouseAddr[0], nil
}

func splitAddrs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// IntString — вспомогательное форматирование (используется в логах).
func IntString(v int) string { return strconv.Itoa(v) }
