// Package config читает конфигурацию Control Service только из переменных
// окружения. Секреты в коде отсутствуют; отсутствие обязательного секрета —
// ошибка старта.
package config

import (
	"fmt"
	"net"
	"strings"
	"time"

	"ocenka/libs/go/envx"
)

// Config — полная конфигурация сервиса.
type Config struct {
	Env          string
	LogLevel     string
	HTTPPort     string
	DBURL        string
	MigrateDBURL string

	// InternalToken — общий служебный токен внутренней сети (authz.InternalAuth).
	InternalToken string

	// OIDCIssuer — ожидаемый issuer подтверждённого OIDC-контекста.
	OIDCIssuer string

	// SessionTTL — время жизни сессии (env SESSION_TTL, по умолчанию 8h).
	SessionTTL time.Duration

	// LoginRateMax/LoginRateWindow — лимит попыток входа на ключ email+IP.
	LoginRateMax    int
	LoginRateWindow time.Duration

	// MaxBodyBytes — предел тела внутреннего JSON-запроса.
	MaxBodyBytes int64

	// SeedEnabled — разрешён ли seed-demo (всегда запрещён при ENV=production).
	SeedEnabled bool

	// DBMaxConns — размер пула соединений.
	DBMaxConns int32
}

// Load собирает конфигурацию. dsnKind выбирает, какой DSN обязателен:
// "runtime" (DB_URL), "migrate" (MIGRATE_DB_URL или DB_URL).
func Load(dsnKind string) (Config, error) {
	cfg := Config{
		Env:             envx.Get("ENV", "dev"),
		LogLevel:        envx.Get("LOG_LEVEL", "info"),
		HTTPPort:        envx.Get("HTTP_PORT", "8082"),
		DBURL:           envx.Get("DB_URL", ""),
		MigrateDBURL:    envx.Get("MIGRATE_DB_URL", ""),
		InternalToken:   envx.Get("INTERNAL_SERVICE_TOKEN", ""),
		OIDCIssuer:      strings.TrimRight(envx.Get("OIDC_ISSUER", "http://localhost:8080/dex"), "/"),
		SessionTTL:      envx.GetDuration("SESSION_TTL", 8*time.Hour),
		LoginRateMax:    envx.GetInt("LOGIN_RATE_LIMIT_MAX", 10, 1, 1000),
		LoginRateWindow: envx.GetDuration("LOGIN_RATE_LIMIT_WINDOW", 10*time.Minute),
		MaxBodyBytes:    envx.GetInt64("MAX_BODY_BYTES", 64<<10, 1024, 1<<20),
		DBMaxConns:      int32(envx.GetInt("DB_MAX_CONNS", 10, 1, 200)),
	}
	cfg.SeedEnabled = !strings.EqualFold(cfg.Env, "production")

	if _, err := net.LookupPort("tcp", cfg.HTTPPort); err != nil {
		return Config{}, fmt.Errorf("invalid HTTP_PORT %q: %w", cfg.HTTPPort, err)
	}

	switch dsnKind {
	case "migrate":
		if cfg.MigrateDBURL == "" {
			cfg.MigrateDBURL = cfg.DBURL
		}
		if cfg.MigrateDBURL == "" {
			return Config{}, fmt.Errorf("MIGRATE_DB_URL (or DB_URL) is required")
		}
		// Миграции не должны требовать служебный токен.
		return cfg, nil
	case "seed":
		if cfg.DBURL == "" {
			return Config{}, fmt.Errorf("DB_URL is required")
		}
		return cfg, nil
	default:
		if cfg.DBURL == "" {
			return Config{}, fmt.Errorf("DB_URL is required")
		}
		if cfg.InternalToken == "" {
			return Config{}, fmt.Errorf("INTERNAL_SERVICE_TOKEN is required")
		}
		return cfg, nil
	}
}

// Addr — адрес прослушивания.
func (c Config) Addr() string { return ":" + c.HTTPPort }
