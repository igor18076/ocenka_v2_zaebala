// Package config — конфигурация сервиса valuation из переменных окружения.
// Секреты только из env; отсутствие обязательного секрета — ошибка старта.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Command — подкоманда бинарника.
type Command string

const (
	// CommandServe — HTTP API и worker.
	CommandServe Command = "serve"
	// CommandMigrate — миграции + синхронизация каталога методик.
	CommandMigrate Command = "migrate"
	// CommandHealthcheck — проверка /readyz для docker healthcheck.
	CommandHealthcheck Command = "healthcheck"
)

// Config — параметры запуска.
type Config struct {
	Command      Command
	ServiceName  string
	HTTPAddr     string
	HTTPPort     string
	DBURL        string
	MigrateDBURL string
	ServiceToken string
	RabbitURL    string
	LogLevel     string
	MaxBodyBytes int64
	QueueName    string
}

// Load читает окружение. Значения по умолчанию — только не-секретные.
func Load(args []string) (Config, error) {
	cfg := Config{
		Command:      CommandServe,
		ServiceName:  envOr("SERVICE_NAME", "valuation"),
		HTTPPort:     envOr("HTTP_PORT", "8084"),
		DBURL:        os.Getenv("DB_URL"),
		MigrateDBURL: os.Getenv("MIGRATE_DB_URL"),
		ServiceToken: os.Getenv("INTERNAL_SERVICE_TOKEN"),
		RabbitURL:    os.Getenv("RABBITMQ_URL"),
		LogLevel:     envOr("LOG_LEVEL", "info"),
		MaxBodyBytes: int64Env("MAX_BODY_BYTES", 1<<20),
		QueueName:    envOr("QUEUE_NAME", "valuation.commands"),
	}
	if raw := strings.TrimSpace(os.Getenv("HTTP_ADDR")); raw != "" {
		cfg.HTTPAddr = raw
	} else {
		cfg.HTTPAddr = ":" + cfg.HTTPPort
	}
	if len(args) > 1 && strings.TrimSpace(args[1]) != "" {
		cfg.Command = Command(strings.TrimSpace(args[1]))
	}
	return cfg, nil
}

// Validate проверяет обязательные параметры для конкретной подкоманды.
func (c Config) Validate() error {
	switch c.Command {
	case CommandServe:
		if c.DBURL == "" {
			return fmt.Errorf("DB_URL is required for serve")
		}
		if c.ServiceToken == "" {
			return fmt.Errorf("INTERNAL_SERVICE_TOKEN is required for serve")
		}
	case CommandMigrate:
		if c.MigrateDBURL == "" {
			return fmt.Errorf("MIGRATE_DB_URL is required for migrate (owner DSN)")
		}
	case CommandHealthcheck:
		// ничего не требуется
	default:
		return fmt.Errorf("unknown command %q: expected serve|migrate|healthcheck", c.Command)
	}
	return nil
}

// WorkerEnabled сообщает, нужно ли поднимать потребителя очереди.
func (c Config) WorkerEnabled() bool { return c.Command == CommandServe && c.RabbitURL != "" }

// HealthAddr — адрес для подкоманды healthcheck: всегда локальный порт.
func (c Config) HealthAddr() string { return ":" + c.HTTPPort }

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func int64Env(key string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}
