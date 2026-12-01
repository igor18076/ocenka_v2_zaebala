package config

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("HTTP_PORT", "")
	t.Setenv("HTTP_ADDR", "")
	t.Setenv("SERVICE_NAME", "")
	cfg, err := Load([]string{"valuation"})
	require.NoError(t, err)
	require.Equal(t, CommandServe, cfg.Command)
	require.Equal(t, "valuation", cfg.ServiceName)
	require.Equal(t, ":8084", cfg.HTTPAddr)
	require.Equal(t, ":8084", cfg.HealthAddr())
	require.Equal(t, int64(1<<20), cfg.MaxBodyBytes)
	require.Equal(t, "valuation.commands", cfg.QueueName)
	require.False(t, cfg.WorkerEnabled())
}

func TestValidatePerCommand(t *testing.T) {
	base := Config{Command: CommandServe}

	cfg := base
	require.Error(t, cfg.Validate(), "serve без DB_URL и токена недопустим")

	cfg.DBURL = "postgres://localhost/x"
	require.Error(t, cfg.Validate(), "serve без INTERNAL_SERVICE_TOKEN недопустим")

	cfg.ServiceToken = "token"
	require.NoError(t, cfg.Validate())
	require.False(t, cfg.WorkerEnabled(), "без RABBITMQ_URL worker выключен")

	cfg.RabbitURL = "amqp://localhost"
	require.True(t, cfg.WorkerEnabled())

	migrate := Config{Command: CommandMigrate}
	require.Error(t, migrate.Validate(), "migrate требует MIGRATE_DB_URL")
	migrate.MigrateDBURL = "postgres://owner@localhost/x"
	require.NoError(t, migrate.Validate())

	require.NoError(t, Config{Command: CommandHealthcheck}.Validate())
	require.Error(t, Config{Command: "drop"}.Validate())
}

func TestHTTPAddrOverride(t *testing.T) {
	t.Setenv("HTTP_ADDR", "0.0.0.0:9999")
	t.Setenv("HTTP_PORT", "9999")
	cfg, err := Load([]string{"valuation"})
	require.NoError(t, err)
	require.Equal(t, "0.0.0.0:9999", cfg.HTTPAddr)
	require.Equal(t, ":9999", cfg.HealthAddr(), "healthcheck всегда идёт на локальный порт")

	_ = os.Unsetenv("HTTP_ADDR")
}
