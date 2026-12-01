// Control Service платформы Ocenka.
//
// Подкоманды:
//
//	serve        — HTTP-сервер внутреннего API (по умолчанию)
//	migrate      — применить SQL-миграции (MIGRATE_DB_URL или DB_URL)
//	healthcheck  — проверка /readyz для docker healthcheck
//	seed-demo    — идемпотентный демонстрационный seed (запрещён в production)
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ocenka/libs/go/envx"
	"ocenka/libs/go/obs"
	"ocenka/libs/go/pgdb"
	"ocenka/services/control/internal/api"
	"ocenka/services/control/internal/config"
	"ocenka/services/control/internal/seed"
	"ocenka/services/control/internal/service"
	"ocenka/services/control/migrations"
)

const serviceName = "control"

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "serve":
		if err := serve(); err != nil {
			slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("control serve failed", "error", err)
			os.Exit(1)
		}
	case "migrate":
		if err := migrate(); err != nil {
			slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("control migrate failed", "error", err)
			os.Exit(1)
		}
	case "seed-demo":
		if err := seedDemo(); err != nil {
			slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("control seed-demo failed", "error", err)
			os.Exit(1)
		}
	case "healthcheck":
		os.Exit(obs.Healthcheck(":" + envx.Get("HTTP_PORT", "8082")))
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Print(`Control Service (ocenka)

Usage:
  control [command]

Commands:
  serve        запустить HTTP API (по умолчанию)
  migrate      применить миграции (MIGRATE_DB_URL или DB_URL)
  seed-demo    идемпотентный демо-seed (недоступен при ENV=production)
  healthcheck  проверить /readyz на локальном порту
`)
}

func serve() error {
	cfg, err := config.Load("runtime")
	if err != nil {
		return err
	}
	logger := obs.NewLogger(serviceName, cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgdb.Open(ctx, cfg.DBURL, cfg.DBMaxConns)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer pool.Close()

	svc := service.New(pool, cfg, logger)
	go svc.RunJanitor(ctx, 5*time.Minute)

	handler := api.New(svc, logger, cfg.InternalToken)
	logger.Info("control starting", "addr", cfg.Addr(), "env", cfg.Env,
		"session_ttl", cfg.SessionTTL.String(), "oidc_issuer", cfg.OIDCIssuer)
	return obs.Run(ctx, obs.Config{
		Service: serviceName,
		Addr:    cfg.Addr(),
		Logger:  logger,
		Ready:   pgdb.Ready(pool),
	}, handler)
}

func migrate() error {
	cfg, err := config.Load("migrate")
	if err != nil {
		return err
	}
	logger := obs.NewLogger(serviceName, cfg.LogLevel)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	applied, err := pgdb.Migrate(ctx, cfg.MigrateDBURL, migrations.FS, migrations.Dir, pgdb.LockKey(serviceName))
	if err != nil {
		return err
	}
	if len(applied) == 0 {
		logger.Info("control migrations: схема актуальна, новых миграций нет")
		return nil
	}
	logger.Info("control migrations applied", "versions", applied)
	return nil
}

func seedDemo() error {
	cfg, err := config.Load("seed")
	if err != nil {
		return err
	}
	if !cfg.SeedEnabled {
		return fmt.Errorf("seed-demo запрещён при ENV=%s", cfg.Env)
	}
	logger := obs.NewLogger(serviceName, cfg.LogLevel)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	pool, err := pgdb.Open(ctx, cfg.DBURL, cfg.DBMaxConns)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer pool.Close()

	if err := seed.Run(ctx, pool, cfg, logger); err != nil {
		return err
	}
	fmt.Println("seed-demo: готово (синтетические данные, идемпотентно)")
	return nil
}
