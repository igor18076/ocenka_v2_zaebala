// Package config читает конфигурацию core только из переменных окружения.
// Отсутствие обязательной переменной — ошибка старта, а не тихий fallback.
package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"ocenka/libs/go/envx"
)

// Config — полная конфигурация сервиса.
type Config struct {
	Env      string
	LogLevel string

	HTTPAddr string
	DBURL    string
	// MigrateDBURL — DSN владельца схемы; задаётся только для `core migrate`.
	MigrateDBURL string

	RabbitURL     string
	InternalToken string

	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string
	// OIDCRedirectURLHTTPS — второй redirect_uri для HTTPS-входа (необязателен).
	// Выбирается, если запрос пришёл по HTTPS (X-Forwarded-Proto: https);
	// должен быть в redirectURIs клиента Dex.
	OIDCRedirectURLHTTPS string
	PublicBaseURL        string
	CookieSecure         bool
	// DefaultTenantID — организация по умолчанию для входа без ?tenant=.
	// Нужна для одноорганизационных/dev-развёртываний: control создаёт сессию
	// только в конкретной организации. Для мультитенантного SaaS параметр
	// передаётся явно: GET /auth/login?tenant=<uuid>.
	DefaultTenantID string

	ControlURL      string
	MarketURL       string
	ValuationURL    string
	IntelligenceURL string
	ReportURL       string

	S3Endpoint  string
	S3AccessKey string
	S3SecretKey string
	S3Bucket    string

	MaxUploadBytes    int64
	UpstreamTimeout   time.Duration
	ReadyTimeout      time.Duration
	IdempotencyExpiry time.Duration
	OutboxInterval    time.Duration
	SessionCookieName string
}

// LoadServe загружает конфигурацию для команды serve.
func LoadServe() (*Config, error) {
	cfg, err := load(false)
	if err != nil {
		return nil, err
	}
	required := map[string]string{
		"RABBITMQ_URL":      cfg.RabbitURL,
		"OIDC_ISSUER":       cfg.OIDCIssuer,
		"OIDC_CLIENT_ID":    cfg.OIDCClientID,
		"OIDC_REDIRECT_URL": cfg.OIDCRedirectURL,
		"PUBLIC_BASE_URL":   cfg.PublicBaseURL,
		"S3_ENDPOINT":       cfg.S3Endpoint,
		"S3_ACCESS_KEY":     cfg.S3AccessKey,
		"S3_SECRET_KEY":     cfg.S3SecretKey,
		"S3_BUCKET_CORE":    cfg.S3Bucket,
	}
	for name, value := range required {
		if strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("required environment variable %s is not set", name)
		}
	}
	return cfg, nil
}

// LoadMigrate загружает конфигурацию для команды migrate (нужен только DSN владельца).
func LoadMigrate() (*Config, error) {
	cfg, err := load(true)
	if err != nil {
		return nil, err
	}
	if cfg.MigrateDBURL == "" {
		return nil, fmt.Errorf("MIGRATE_DB_URL or DB_URL must be set for migrate")
	}
	return cfg, nil
}

// LoadHealthcheck загружает минимальную конфигурацию для команды healthcheck
// (достаточно порта: docker healthcheck не должен зависеть от секретов).
func LoadHealthcheck() (*Config, error) {
	return &Config{HTTPAddr: ":" + envx.Get("HTTP_PORT", "8081")}, nil
}

func load(allowMigrateOnly bool) (*Config, error) {
	cfg := &Config{
		Env:                  envx.Get("ENV", "dev"),
		LogLevel:             envx.Get("LOG_LEVEL", "info"),
		DBURL:                envx.Get("DB_URL", ""),
		MigrateDBURL:         envx.Get("MIGRATE_DB_URL", ""),
		RabbitURL:            envx.Get("RABBITMQ_URL", ""),
		InternalToken:        envx.Get("INTERNAL_SERVICE_TOKEN", ""),
		OIDCIssuer:           envx.Get("OIDC_ISSUER", ""),
		OIDCClientID:         envx.Get("OIDC_CLIENT_ID", ""),
		OIDCClientSecret:     envx.Get("OIDC_CLIENT_SECRET", ""),
		OIDCRedirectURL:      envx.Get("OIDC_REDIRECT_URL", ""),
		OIDCRedirectURLHTTPS: strings.TrimRight(strings.TrimSpace(envx.Get("OIDC_REDIRECT_URL_HTTPS", "")), "/"),
		PublicBaseURL:        strings.TrimRight(envx.Get("PUBLIC_BASE_URL", "http://localhost:8080"), "/"),
		CookieSecure:         envx.GetBool("SESSION_COOKIE_SECURE", false),
		DefaultTenantID:      envx.Get("CORE_DEFAULT_TENANT_ID", ""),
		ControlURL:           strings.TrimRight(envx.Get("CONTROL_URL", "http://control:8082"), "/"),
		MarketURL:            strings.TrimRight(envx.Get("MARKET_URL", "http://market:8083"), "/"),
		ValuationURL:         strings.TrimRight(envx.Get("VALUATION_URL", "http://valuation:8084"), "/"),
		IntelligenceURL:      strings.TrimRight(envx.Get("INTELLIGENCE_URL", "http://intelligence:8085"), "/"),
		ReportURL:            strings.TrimRight(envx.Get("REPORT_URL", "http://report:8086"), "/"),
		S3Endpoint:           envx.Get("S3_ENDPOINT", ""),
		S3AccessKey:          envx.Get("S3_ACCESS_KEY", ""),
		S3SecretKey:          envx.Get("S3_SECRET_KEY", ""),
		S3Bucket:             envx.Get("S3_BUCKET_CORE", "ocenka-core"),
		MaxUploadBytes:       envx.GetInt64("CORE_MAX_UPLOAD_BYTES", 50<<20, 1<<20, 2<<30),
		UpstreamTimeout:      envx.GetDuration("CORE_UPSTREAM_TIMEOUT", 30*time.Second),
		ReadyTimeout:         envx.GetDuration("CORE_READY_TIMEOUT", 3*time.Second),
		IdempotencyExpiry:    envx.GetDuration("CORE_IDEMPOTENCY_TTL", 24*time.Hour),
		OutboxInterval:       envx.GetDuration("CORE_OUTBOX_INTERVAL", 2*time.Second),
		SessionCookieName:    envx.Get("SESSION_COOKIE_NAME", "ocenka_session"),
	}
	cfg.HTTPAddr = ":" + envx.Get("HTTP_PORT", "8081")

	if strings.TrimSpace(cfg.DBURL) == "" && !allowMigrateOnly {
		return nil, fmt.Errorf("required environment variable DB_URL is not set")
	}
	if strings.TrimSpace(cfg.InternalToken) == "" && !allowMigrateOnly {
		// Без служебного токена невозможно безопасно вызывать внутренние API
		// (control/market/valuation/intelligence/report) и подписывать cookie state.
		return nil, fmt.Errorf("required environment variable INTERNAL_SERVICE_TOKEN is not set")
	}
	return cfg, nil
}

// MustLoadServe — удобно для main, где ошибка конфигурации фатальна.
func MustLoadServe() *Config {
	cfg, err := LoadServe()
	if err != nil {
		fmt.Fprintln(os.Stderr, "core: configuration error:", err)
		os.Exit(2)
	}
	return cfg
}
