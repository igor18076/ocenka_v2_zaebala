// Command valuation — сервис расчётов платформы Ocenka.
//
// Подкоманды: serve (по умолчанию), migrate, healthcheck.
//
// Env: DB_URL (runtime), MIGRATE_DB_URL (owner, только migrate),
// INTERNAL_SERVICE_TOKEN, RABBITMQ_URL (опционально), HTTP_PORT (8084),
// HTTP_ADDR, LOG_LEVEL, QUEUE_NAME, MAX_BODY_BYTES.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"ocenka/libs/go/evt"
	"ocenka/libs/go/obs"
	"ocenka/libs/go/outbox"
	"ocenka/libs/go/pgdb"
	"ocenka/services/valuation"
	"ocenka/services/valuation/internal/api"
	"ocenka/services/valuation/internal/config"
	"ocenka/services/valuation/internal/methodology"
	"ocenka/services/valuation/internal/store"
	"ocenka/services/valuation/internal/worker"
)

func main() {
	cfg, err := config.Load(os.Args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(2)
	}
	logger := obs.NewLogger(cfg.ServiceName, cfg.LogLevel)
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(2)
	}

	ctx := context.Background()
	switch cfg.Command {
	case config.CommandHealthcheck:
		os.Exit(obs.Healthcheck(cfg.HealthAddr()))
	case config.CommandMigrate:
		if err := runMigrate(ctx, cfg, logger); err != nil {
			logger.Error("migrate failed", "error", err)
			os.Exit(1)
		}
	case config.CommandServe:
		if err := runServe(ctx, cfg, logger); err != nil {
			logger.Error("serve failed", "error", err)
			os.Exit(1)
		}
	default:
		logger.Error("unknown command", "command", cfg.Command)
		os.Exit(2)
	}
}

// runMigrate применяет встроенные миграции и синхронизирует каталог методик.
func runMigrate(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	applied, err := pgdb.Migrate(ctx, cfg.MigrateDBURL, valuation.Migrations, "migrations", pgdb.LockKey("valuation"))
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}

	cat, err := methodology.DefaultCatalog()
	if err != nil {
		return fmt.Errorf("build method catalog: %w", err)
	}
	created, err := store.SyncCatalog(ctx, cfg.MigrateDBURL, cat.Definitions())
	if err != nil {
		return fmt.Errorf("sync method catalog: %w", err)
	}

	logger.Info("migrations applied",
		"service", cfg.ServiceName,
		"applied_versions", applied,
		"method_versions_created", created,
		"methods_total", len(cat.Definitions()),
	)
	return nil
}

// runServe запускает HTTP API, worker и outbox relay.
func runServe(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	pool, err := pgdb.Open(ctx, cfg.DBURL, 10)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer pool.Close()

	engine, err := methodology.NewEngine()
	if err != nil {
		return fmt.Errorf("init methodology engine: %w", err)
	}
	if engine.Tables().Len() != 6 {
		return fmt.Errorf("expected 6 embedded NCS tables, got %d", engine.Tables().Len())
	}

	st := store.NewPG(pool)
	logger.Info("valuation service starting",
		"methods", len(engine.Catalog().Definitions()),
		"ncs_tables", engine.Tables().Len(),
		"worker_enabled", cfg.WorkerEnabled(),
	)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if cfg.WorkerEnabled() {
		conn, err := evt.Connect(runCtx, cfg.RabbitURL, logger)
		if err != nil {
			return fmt.Errorf("connect rabbitmq: %w", err)
		}
		defer func() { _ = conn.Close() }()

		w := worker.New(engine, st, logger, cfg.QueueName)
		if err := w.Run(runCtx, conn); err != nil {
			return fmt.Errorf("start worker: %w", err)
		}
		go outbox.Relay(runCtx, pool, conn, "outbox", 2*time.Second, logger)
	} else {
		logger.Warn("RABBITMQ_URL is not set: worker and outbox relay are disabled (HTTP-only mode)")
	}

	router := api.New(api.Options{
		Engine:       engine,
		Store:        st,
		Logger:       logger,
		ServiceToken: cfg.ServiceToken,
		MaxBodyBytes: cfg.MaxBodyBytes,
	}).Handler()

	ready := func(ctx context.Context) error {
		if err := pgdb.Ready(pool)(ctx); err != nil {
			return err
		}
		// Без каталога методик расчёт невозможен (FK calculations → method_versions).
		methods, err := st.Methods(ctx)
		if err != nil {
			return fmt.Errorf("method catalog is not readable: %w", err)
		}
		if len(methods) == 0 {
			return errors.New("method catalog is empty: run `valuation migrate`")
		}
		return nil
	}

	return obs.Run(runCtx, obs.Config{
		Service: cfg.ServiceName,
		Addr:    cfg.HTTPAddr,
		Logger:  logger,
		Ready:   ready,
	}, router)
}
