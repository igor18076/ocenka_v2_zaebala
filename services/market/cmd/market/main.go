// Command market — Market Data Service (порт 8083): импорт, нормализация,
// хранение наблюдений в ClickHouse, поиск, аналитика, ML-экспорт.
//
// Подкоманды: serve (по умолчанию), migrate, healthcheck, geo-import, replay,
// rebuild-analytics [YYYY-MM ...].
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/google/uuid"

	"ocenka/libs/go/envx"
	"ocenka/libs/go/evt"
	"ocenka/libs/go/obs"
	"ocenka/libs/go/outbox"
	"ocenka/services/market/internal/ads"
	"ocenka/services/market/internal/api"
	"ocenka/services/market/internal/blob"
	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/config"
	"ocenka/services/market/internal/dataset"
	"ocenka/services/market/internal/ingest"
	"ocenka/services/market/internal/metrics"
	"ocenka/services/market/internal/pgstore"
	"ocenka/services/market/internal/queue"
	"ocenka/services/market/internal/search"
)

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(2)
	}
	log := obs.NewLogger("market", cfg.LogLevel)

	switch cmd {
	case "serve":
		if err := runServe(cfg, log); err != nil {
			log.Error("serve failed", "error", err)
			os.Exit(1)
		}
	case "migrate":
		if err := runMigrate(cfg, log); err != nil {
			log.Error("migrate failed", "error", err)
			os.Exit(1)
		}
	case "healthcheck":
		os.Exit(obs.Healthcheck(":" + envx.Get("HTTP_PORT", "8083")))
	case "geo-import":
		if err := runGeoImport(cfg, log); err != nil {
			log.Error("geo-import failed", "error", err)
			os.Exit(1)
		}
	case "replay":
		if err := runReplay(cfg, log, os.Args[2:]); err != nil {
			log.Error("replay failed", "error", err)
			os.Exit(1)
		}
	case "rebuild-analytics":
		if err := runRebuildAnalytics(cfg, log, os.Args[2:]); err != nil {
			log.Error("rebuild-analytics failed", "error", err)
			os.Exit(1)
		}
	case "rebuild-analytics-v2":
		if err := runRebuildAnalyticsV2(cfg, log, os.Args[2:]); err != nil {
			log.Error("rebuild-analytics-v2 failed", "error", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "usage: market [serve|migrate|healthcheck|geo-import|replay <batch_id> <tenant_id>|rebuild-analytics [YYYY-MM ...]|rebuild-analytics-v2 [YYYY-MM ...]]\n")
		os.Exit(2)
	}
}

func runServe(cfg config.Config, log *slog.Logger) error {
	if err := cfg.ValidateServe(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pg, err := pgstore.Open(ctx, cfg.DBURL, 16, log)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	defer pg.Close()

	if err := pg.Ping(ctx); err != nil {
		return fmt.Errorf("postgres ping: %w", err)
	}

	ch, err := chstore.Open(chstore.Options{
		Addrs:        cfg.ClickHouseAddr,
		Database:     cfg.ClickHouseDB,
		User:         cfg.ClickHouseUser,
		Password:     cfg.ClickHousePassword,
		QueryTimeout: cfg.QueryTimeout,
		MaxOpenConns: cfg.APIWorkers,
	}, log)
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()

	s3, err := blob.New(cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey,
		cfg.BucketRaw, cfg.BucketParquet, cfg.BucketQuarantine, cfg.TempDir)
	if err != nil {
		return err
	}
	if err := s3.EnsureBuckets(ctx); err != nil {
		log.Warn("s3 bucket ensure failed (check MinIO)", "error", err)
	}

	ingestSvc := ingest.New(cfg, log, pg, ch, s3)
	ingestSvc.Start(ctx)
	datasetSvc := dataset.New(cfg, log, pg, ch, s3)
	datasetSvc.Start(ctx)
	searchSvc := search.New(cfg, ch, pg)

	// RabbitMQ: команды импорта + relay outbox. Брокер обязателен для
	// длительных команд из core и outbox; после перезагрузки Docker может
	// поднять market раньше RabbitMQ, поэтому ошибка подключения здесь
	// возвращается наружу — контейнер перезапустится (restart: unless-stopped)
	// и подключится, когда брокер будет готов. Иначе команды импорта/поиска
	// аналогов остались бы отключены до ручного рестарта.
	var mq *evt.Conn
	if cfg.RabbitMQEnabled && cfg.RabbitMQURL != "" {
		mq, err = evt.Connect(ctx, cfg.RabbitMQURL, log)
		if err != nil {
			return fmt.Errorf("rabbitmq connect: %w", err)
		}
		defer func() { _ = mq.Close() }()
		if err := mq.Declare([]evt.QueueSpec{{
			Name:        cfg.RabbitMQQueue,
			Exchange:    evt.CommandsExchange,
			RoutingKeys: []string{"market.import.requested.v1", "comparables.search.requested.v1"},
		}}); err != nil {
			return fmt.Errorf("declare market queue: %w", err)
		}
		go outbox.Relay(ctx, pg.Pool(), mq, "outbox", 2*time.Second, log)
		consumer := &queue.Consumer{PG: pg, Ingest: ingestSvc, Search: searchSvc, Pub: mq, Log: log, Name: "market"}
		if err := mq.Consume(ctx, cfg.RabbitMQQueue, "market", 4, 5, consumer.Handle); err != nil {
			log.Warn("rabbitmq consume failed to start", "error", err)
		} else {
			log.Info("consuming import commands", "queue", cfg.RabbitMQQueue)
		}
	}

	metricsLoop(ctx, cfg, pg, ch, log)

	// ADS API импорт: фоновый воркер внутри Market Service (седьмой сервис не
	// добавляется). Управление доступно через внутренний API, см. ads.go.
	adsCfg := ads.LoadConfig()
	adsStore := ads.NewStore(pg.Pool(), log)
	if adsCfg.Enabled {
		if adsCfg.User == "" || adsCfg.Token == "" {
			log.Error("ADS_ENABLED=true, но ADS_API_USER/ADS_API_TOKEN не заданы — ADS-импорт не запущен")
		} else {
			limiter := ads.NewLimiter(pg.Pool(), adsCfg.MinInterval)
			client := ads.NewClient(adsCfg, limiter, log)
			worker := ads.NewWorker(adsCfg, log, adsStore, client, ch)
			worker.Start(ctx)
		}
	}

	app := api.New(api.Deps{Cfg: cfg, Log: log, PG: pg, CH: ch, S3: s3,
		Ingest: ingestSvc, Search: searchSvc, Dataset: datasetSvc,
		ADS: adsStore, ADSCfg: adsCfg})

	ready := func(ctx context.Context) error {
		if err := pg.Ready(ctx); err != nil {
			return err
		}
		if err := ch.Ready(ctx); err != nil {
			return err
		}
		if err := s3.Ready(ctx); err != nil {
			return err
		}
		return nil
	}

	log.Info("market service starting", "port", envx.Get("HTTP_PORT", "8083"),
		"clickhouse_db", cfg.ClickHouseDB, "env", cfg.Env)

	runErr := obs.Run(ctx, obs.Config{
		Service:     "market",
		Addr:        cfg.HTTPAddr,
		Logger:      log,
		Ready:       ready,
		ReadTimeout: 30 * time.Second,
		IdleTimeout: 60 * time.Second,
	}, app.Router())

	// Graceful shutdown: останавливаем фоновые воркеры после HTTP-сервера.
	cancel()
	ingestSvc.Stop()
	datasetSvc.Stop()
	return runErr
}

// metricsLoop периодически обновляет gauge-метрики, требующие запросов к
// ClickHouse/PostgreSQL.
func metricsLoop(ctx context.Context, cfg config.Config, pg *pgstore.Store, ch *chstore.Store, log *slog.Logger) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				if parts, err := ch.ActiveParts(qctx); err == nil {
					metrics.ActiveParts.Set(float64(parts))
				}
				if lag, err := pg.ImportProgressLag(qctx); err == nil {
					metrics.CheckpointLag.Set(lag.Seconds())
				}
				if backlog, err := pg.OutboxPendingCount(qctx); err == nil && backlog > 100 {
					log.Warn("outbox backlog is growing", "pending", backlog)
				}
				cancel()
			}
		}
	}()
}

func runMigrate(cfg config.Config, log *slog.Logger) error {
	if err := cfg.ValidateMigrate(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	if _, err := pgstore.Migrate(ctx, cfg.MigrateDBURL, log); err != nil {
		return fmt.Errorf("postgres migrations: %w", err)
	}
	if _, err := chstore.Migrate(ctx, chstore.Options{
		Addrs:    cfg.ClickHouseAddr,
		Database: cfg.ClickHouseDB,
		User:     cfg.ClickHouseMigratorUser,
		Password: cfg.ClickHouseMigratorPass,
	}, log); err != nil {
		return fmt.Errorf("clickhouse migrations: %w", err)
	}
	// Синтетический справочник территорий (PostGIS) — под owner-ролью.
	if envx.GetBool("MARKET_GEO_SEED", true) {
		owner, err := pgstore.Open(ctx, cfg.MigrateDBURL, 2, log)
		if err != nil {
			return fmt.Errorf("open owner connection for geo seed: %w", err)
		}
		defer owner.Close()
		n, err := owner.SeedSyntheticGeo(ctx)
		if err != nil {
			return fmt.Errorf("seed synthetic geo: %w", err)
		}
		log.Info("geo reference ready", "seeded", n)
	}
	log.Info("migrations complete")
	return nil
}

func runGeoImport(cfg config.Config, log *slog.Logger) error {
	if cfg.DBURL == "" {
		return fmt.Errorf("DB_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pg, err := pgstore.Open(ctx, cfg.DBURL, 2, log)
	if err != nil {
		return err
	}
	defer pg.Close()
	n, err := pg.SeedSyntheticGeo(ctx)
	if err != nil {
		return err
	}
	total, _ := pg.GeoCount(ctx)
	log.Info("synthetic geo reference imported", "inserted", n, "total", total,
		"note", "synthetic data, not an official registry")
	return nil
}

func runReplay(cfg config.Config, log *slog.Logger, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: market replay <batch_id> <tenant_id>")
	}
	batchID, err := uuid.Parse(args[0])
	if err != nil {
		return fmt.Errorf("invalid batch id: %w", err)
	}
	tenantID, err := uuid.Parse(args[1])
	if err != nil {
		return fmt.Errorf("invalid tenant id: %w", err)
	}
	if err := cfg.ValidateServe(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	pg, err := pgstore.Open(ctx, cfg.DBURL, 4, log)
	if err != nil {
		return err
	}
	defer pg.Close()
	ch, err := chstore.Open(chstore.Options{
		Addrs: cfg.ClickHouseAddr, Database: cfg.ClickHouseDB,
		User: cfg.ClickHouseUser, Password: cfg.ClickHousePassword,
		QueryTimeout: cfg.QueryTimeout,
	}, log)
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()
	s3, err := blob.New(cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey,
		cfg.BucketRaw, cfg.BucketParquet, cfg.BucketQuarantine, cfg.TempDir)
	if err != nil {
		return err
	}
	svc := ingest.New(cfg, log, pg, ch, s3)
	if err := svc.ReplayBatch(ctx, tenantID, batchID); err != nil {
		return err
	}
	return nil
}

// runRebuildAnalytics — операторская пересборка месячных витрин
// market_aggregates/market_dimensions для scope=system. Без аргументов
// пересобирает все месяцы из ads_versions; с аргументами YYYY-MM — только
// указанные (удобно для точечного ремонта/замера). Используется как ручной
// fallback для финальной пересборки, если фоновый maintenance не успевает.
func runRebuildAnalytics(cfg config.Config, log *slog.Logger, args []string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pg, err := pgstore.Open(ctx, cfg.DBURL, 4, log)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	defer pg.Close()
	if err := pg.Ping(ctx); err != nil {
		return fmt.Errorf("postgres ping: %w", err)
	}

	store := ads.NewStore(pg.Pool(), log)
	currentOnly := len(args) == 1 && args[0] == "--current-only"
	countsOnly := len(args) == 1 && args[0] == "--counts-only"
	var months []time.Time
	if !currentOnly && !countsOnly && len(args) > 0 {
		for _, a := range args {
			m, err := time.Parse("2006-01", a)
			if err != nil {
				return fmt.Errorf("month %q: ожидается YYYY-MM", a)
			}
			months = append(months, m.UTC())
		}
	} else if !currentOnly {
		months, err = store.ADSMonths(ctx)
		if err != nil {
			return err
		}
	}
	if !currentOnly && len(months) == 0 {
		return fmt.Errorf("нет месяцев для пересборки")
	}

	ch, err := chstore.Open(chstore.Options{
		Addrs:        cfg.ClickHouseAddr,
		Database:     cfg.ClickHouseDB,
		User:         cfg.ClickHouseUser,
		Password:     cfg.ClickHousePassword,
		QueryTimeout: cfg.QueryTimeout,
		MaxOpenConns: 4,
	}, log)
	if err != nil {
		return fmt.Errorf("clickhouse: %w", err)
	}
	defer func() { _ = ch.Close() }()

	startedAll := time.Now()
	failed := 0
	for _, month := range months {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		started := time.Now()
		rctx, c := context.WithTimeout(ctx, 10*time.Minute)
		n, err := ch.RebuildAggregates(rctx, "system", month)
		if err != nil {
			log.Error("analytics month rebuild failed", "month", month.Format("2006-01"), "error", err, "took", time.Since(started).Round(time.Millisecond))
			c()
			failed++
			continue
		}
		d, err := ch.RebuildDimensions(rctx, "system", month)
		if err != nil {
			log.Error("analytics dimensions rebuild failed", "month", month.Format("2006-01"), "error", err, "took", time.Since(started).Round(time.Millisecond))
			c()
			failed++
			continue
		}
		c()
		log.Info("analytics month rebuilt", "month", month.Format("2006-01"), "aggregate_rows", n, "dimension_rows", d, "took", time.Since(started).Round(time.Millisecond))
	}
	log.Info("analytics rebuild finished", "months", len(months), "failed", failed, "took", time.Since(startedAll).Round(time.Millisecond))
	if failed > 0 {
		return fmt.Errorf("%d месяц(ев) не пересобрано", failed)
	}
	return nil
}

// runRebuildAnalyticsV2 пересобирает витрины аналитики v2:
// analytics_monthly_v2 за месяцы (все или указанные YYYY-MM), затем
// listings_latest и listing_lifecycle по всей истории scope=system.
// INSERT-only, исходные данные не меняются, backfill не останавливается.
func runRebuildAnalyticsV2(cfg config.Config, log *slog.Logger, args []string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pg, err := pgstore.Open(ctx, cfg.DBURL, 4, log)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	defer pg.Close()
	if err := pg.Ping(ctx); err != nil {
		return fmt.Errorf("postgres ping: %w", err)
	}

	store := ads.NewStore(pg.Pool(), log)
	currentOnly := len(args) == 1 && args[0] == "--current-only"
	countsOnly := len(args) == 1 && args[0] == "--counts-only"
	var months []time.Time
	if !currentOnly && !countsOnly && len(args) > 0 {
		for _, a := range args {
			m, err := time.Parse("2006-01", a)
			if err != nil {
				return fmt.Errorf("month %q: ожидается YYYY-MM", a)
			}
			months = append(months, m.UTC())
		}
	} else if !currentOnly {
		months, err = store.ADSMonths(ctx)
		if err != nil {
			return err
		}
	}
	if !currentOnly && len(months) == 0 {
		return fmt.Errorf("нет месяцев для пересборки")
	}

	ch, err := chstore.Open(chstore.Options{
		Addrs:        cfg.ClickHouseAddr,
		Database:     cfg.ClickHouseDB,
		User:         cfg.ClickHouseUser,
		Password:     cfg.ClickHousePassword,
		QueryTimeout: cfg.QueryTimeout,
		MaxOpenConns: 4,
	}, log)
	if err != nil {
		return fmt.Errorf("clickhouse: %w", err)
	}
	defer func() { _ = ch.Close() }()

	if currentOnly {
		started := time.Now()
		n, err := ch.RebuildCurrentV2(ctx, "system")
		if err != nil {
			return err
		}
		log.Info("analytics v2 current summary rebuilt", "rows", n, "took", time.Since(started).Round(time.Millisecond))
		return nil
	}
	if countsOnly {
		for _, month := range months {
			started := time.Now()
			n, err := ch.RebuildMonthlyCountsV2(ctx, "system", month)
			if err != nil {
				return err
			}
			log.Info("analytics v2 counts rebuilt", "month", month.Format("2006-01"), "rows", n, "took", time.Since(started).Round(time.Millisecond))
		}
		return nil
	}

	// Месячный срез и текущие/lifecycle витрины независимы; при падении
	// месячного месяца всё равно пытаемся собрать текущий срез.
	var firstErr error
	for _, month := range months {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		started := time.Now()
		rctx, c := context.WithTimeout(ctx, 10*time.Minute)
		n, err := ch.RebuildMonthlyV2(rctx, "system", month)
		c()
		if err != nil {
			log.Error("analytics v2 month rebuild failed", "month", month.Format("2006-01"), "error", err, "took", time.Since(started).Round(time.Millisecond))
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		log.Info("analytics v2 month rebuilt", "month", month.Format("2006-01"), "rows", n, "took", time.Since(started).Round(time.Millisecond))
	}
	started := time.Now()
	if n, err := ch.RebuildLatestV2(ctx, "system"); err != nil {
		log.Error("analytics v2 latest rebuild failed", "error", err, "took", time.Since(started).Round(time.Millisecond))
		if firstErr == nil {
			firstErr = err
		}
	} else {
		log.Info("analytics v2 latest rebuilt", "rows", n, "took", time.Since(started).Round(time.Millisecond))
	}
	started = time.Now()
	if n, err := ch.RebuildLifecycleV2(ctx, "system"); err != nil {
		log.Error("analytics v2 lifecycle rebuild failed", "error", err, "took", time.Since(started).Round(time.Millisecond))
		if firstErr == nil {
			firstErr = err
		}
	} else {
		log.Info("analytics v2 lifecycle rebuilt", "rows", n, "took", time.Since(started).Round(time.Millisecond))
	}
	if firstErr != nil {
		return firstErr
	}
	log.Info("analytics v2 rebuild finished", "months", len(months))
	return nil
}
