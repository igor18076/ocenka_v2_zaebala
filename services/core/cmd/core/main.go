// РљРѕРјР°РЅРґР° core вЂ” Application Core СЃРµСЂРІРёСЃ РїР»Р°С‚С„РѕСЂРјС‹ Ocenka.
//
// РџРѕРґРєРѕРјР°РЅРґС‹: serve (РїРѕ СѓРјРѕР»С‡Р°РЅРёСЋ), migrate, healthcheck.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"

	"ocenka/libs/go/evt"
	"ocenka/libs/go/obs"
	"ocenka/libs/go/oidcx"
	"ocenka/libs/go/outbox"
	"ocenka/libs/go/pgdb"
	"ocenka/libs/go/s3x"
	"ocenka/services/core/internal/api"
	"ocenka/services/core/internal/clients"
	"ocenka/services/core/internal/config"
	"ocenka/services/core/internal/storage"
	"ocenka/services/core/internal/store"
	"ocenka/services/core/internal/worker"
	"ocenka/services/core/migrations"
)

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "serve":
		os.Exit(runServe())
	case "migrate":
		os.Exit(runMigrate())
	case "seed-demo":
		os.Exit(runSeedDemo())
	case "healthcheck":
		cfg, err := config.LoadHealthcheck()
		if err != nil {
			fmt.Fprintln(os.Stderr, "core healthcheck:", err)
			os.Exit(1)
		}
		os.Exit(obs.Healthcheck(cfg.HTTPAddr))
	default:
		fmt.Fprintf(os.Stderr, "usage: %s [serve|migrate|healthcheck|seed-demo]\n", os.Args[0])
		os.Exit(2)
	}
}

func runMigrate() int {
	cfg, err := config.LoadMigrate()
	if err != nil {
		fmt.Fprintln(os.Stderr, "core migrate:", err)
		return 2
	}
	logger := obs.NewLogger("core", cfg.LogLevel)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	applied, err := pgdb.Migrate(ctx, cfg.MigrateDBURL, migrations.FS, ".", pgdb.LockKey("core"))
	if err != nil {
		logger.Error("migration failed", "error", err)
		return 1
	}
	if len(applied) == 0 {
		logger.Info("migrations: nothing to apply")
	} else {
		logger.Info("migrations applied", "versions", applied)
	}
	return 0
}

func runServe() int {
	cfg, err := config.LoadServe()
	if err != nil {
		fmt.Fprintln(os.Stderr, "core:", err)
		return 2
	}
	logger := obs.NewLogger("core", cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgdb.Open(ctx, cfg.DBURL, 20)
	if err != nil {
		logger.Error("db connect failed", "error", err)
		return 1
	}
	defer pool.Close()

	s3client, err := s3x.New(cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey)
	if err != nil {
		logger.Error("s3 client init failed", "error", err)
		return 1
	}
	blobs := storage.NewS3(s3client, cfg.S3Bucket)
	if err := blobs.Ready(ctx); err != nil {
		// Bucket РјРѕР¶РµС‚ СЃРѕР·РґР°РІР°С‚СЊСЃСЏ РїР°СЂР°Р»Р»РµР»СЊРЅРѕ (minio-init) вЂ” РЅРµ РїР°РґР°РµРј,
		// РіРѕС‚РѕРІРЅРѕСЃС‚СЊ Р±СѓРґРµС‚ РѕС‚СЂРёС†Р°С‚РµР»СЊРЅРѕР№ РґРѕ РїРѕСЏРІР»РµРЅРёСЏ bucket-Р°.
		logger.Warn("s3 bucket is not ready yet", "error", err, "bucket", cfg.S3Bucket)
	}

	oidcProvider, err := connectOIDC(ctx, cfg, logger)
	if err != nil {
		logger.Error("oidc provider init failed", "error", err)
		return 1
	}

	broker, err := evt.Connect(ctx, cfg.RabbitURL, logger)
	if err != nil {
		logger.Error("rabbitmq connect failed", "error", err)
		return 1
	}
	defer func() { _ = broker.Close() }()

	st := store.New(pool, cfg.S3Bucket)

	controlClient := clients.New("control", cfg.ControlURL, cfg.InternalToken, cfg.UpstreamTimeout)
	marketClient := clients.New("market", cfg.MarketURL, cfg.InternalToken, cfg.UpstreamTimeout)
	valuationClient := clients.New("valuation", cfg.ValuationURL, cfg.InternalToken, cfg.UpstreamTimeout)
	intelligenceClient := clients.New("intelligence", cfg.IntelligenceURL, cfg.InternalToken, cfg.UpstreamTimeout)
	reportClient := clients.New("report", cfg.ReportURL, cfg.InternalToken, cfg.UpstreamTimeout)

	// Р”РµС‚Р°Р»СЊРЅС‹Р№ СЂРµР·СѓР»СЊС‚Р°С‚ СЂР°СЃС‡С‘С‚Р° РїРѕРґС‚СЏРіРёРІР°РµС‚СЃСЏ Сѓ valuation; РїСЂРё РЅРµРґРѕСЃС‚СѓРїРЅРѕСЃС‚Рё
	// РѕСЃС‚Р°С‘С‚СЃСЏ РёС‚РѕРі РёР· СЃРѕР±С‹С‚РёСЏ valuation.completed.v1.
	st.SetCalculationFetcher(func(ctx context.Context, tenantID uuid.UUID, calculationID string) (map[string]any, error) {
		principal := clients.Principal{
			TenantID:    tenantID,
			Roles:       []string{"service"},
			Permissions: []string{"*"},
			Service:     "core",
		}
		return valuationClient.ValuationCalculation(ctx, principal, calculationID)
	})

	consumer := worker.New(st, broker, logger)
	if err := consumer.Declare(); err != nil {
		logger.Error("queue declaration failed", "error", err)
		return 1
	}
	if err := consumer.Run(ctx); err != nil {
		logger.Error("consumer start failed", "error", err)
		return 1
	}
	go outbox.Relay(ctx, pool, broker, store.OutboxTable, cfg.OutboxInterval, logger)

	httpServer := api.New(api.Deps{
		Config: cfg, Store: st, Blobs: blobs,
		Control: controlClient, Market: marketClient, Valuation: valuationClient,
		Intelligence: intelligenceClient, Report: reportClient,
		Sessions:   newControlSessionResolver(controlClient, 5*time.Second),
		Authorizer: controlAuthorizer{client: controlClient},
		OIDC:       oidcProvider,
		Logger:     logger,
	})

	ready := func(ctx context.Context) error {
		if err := pgdb.Ready(pool)(ctx); err != nil {
			return fmt.Errorf("postgres: %w", err)
		}
		if err := pingBroker(ctx, cfg.RabbitURL); err != nil {
			return fmt.Errorf("rabbitmq: %w", err)
		}
		if err := blobs.Ready(ctx); err != nil {
			return fmt.Errorf("s3: %w", err)
		}
		return nil
	}

	if err := obs.Run(ctx, obs.Config{
		Service:     "core",
		Addr:        cfg.HTTPAddr,
		Logger:      logger,
		Ready:       ready,
		ReadTimeout: 5 * time.Minute,
	}, httpServer.Handler()); err != nil {
		logger.Error("server stopped with error", "error", err)
		return 1
	}
	logger.Info("core stopped")
	return 0
}

// controlSessionResolver адаптирует клиент control к api.SessionResolver и
// сглаживает всплески: одна страница рабочего места делает несколько
// параллельных запросов, каждый из которых иначе валидировал бы сессию в
// control отдельной транзакцией (пул control = 10 → очередь/500 → breaker
// core открывался и все запросы получали 503). Кэш на 5 с + singleflight
// схлопывают параллельные проверки одного токена; отзыв сессии применяется
// с задержкой не более TTL (logout дополнительно вызывает RevokeSession).
type sessionCacheEntry struct {
	session *clients.Session
	expires time.Time
}

type controlSessionResolver struct {
	client *clients.Client
	ttl    time.Duration
	mu     sync.Mutex
	cache  map[string]sessionCacheEntry
	sf     singleflight.Group
}

func newControlSessionResolver(client *clients.Client, ttl time.Duration) *controlSessionResolver {
	return &controlSessionResolver{client: client, ttl: ttl, cache: map[string]sessionCacheEntry{}}
}

func (r *controlSessionResolver) Validate(ctx context.Context, token string) (*clients.Session, error) {
	now := time.Now()
	r.mu.Lock()
	if e, ok := r.cache[token]; ok && now.Before(e.expires) {
		s := *e.session
		r.mu.Unlock()
		return &s, nil
	}
	r.mu.Unlock()
	v, err, _ := r.sf.Do(token, func() (any, error) {
		r.mu.Lock()
		if e, ok := r.cache[token]; ok && time.Now().Before(e.expires) {
			s := *e.session
			r.mu.Unlock()
			return &s, nil
		}
		r.mu.Unlock()
		s, err := r.client.ValidateSession(ctx, token, "", "")
		if err != nil {
			return nil, err
		}
		r.mu.Lock()
		// Ограничиваем размер кэша: удаляем истёкшие записи.
		if len(r.cache) > 512 {
			for k, e := range r.cache {
				if time.Now().After(e.expires) {
					delete(r.cache, k)
				}
			}
		}
		r.cache[token] = sessionCacheEntry{session: s, expires: time.Now().Add(r.ttl)}
		r.mu.Unlock()
		return s, nil
	})
	if err != nil {
		return nil, err
	}
	s := *(v.(*clients.Session))
	return &s, nil
}

// controlAuthorizer Р°РґР°РїС‚РёСЂСѓРµС‚ РєР»РёРµРЅС‚ control Рє api.Authorizer.
type controlAuthorizer struct{ client *clients.Client }

func (a controlAuthorizer) Authorize(ctx context.Context, p clients.Principal, permission string,
	projectOwnerID *uuid.UUID) error {
	return a.client.Authorize(ctx, p, permission, projectOwnerID)
}

// connectOIDC РёРЅРёС†РёР°Р»РёР·РёСЂСѓРµС‚ РїСЂРѕРІР°Р№РґРµСЂР° СЃ РѕРіСЂР°РЅРёС‡РµРЅРЅС‹Рј РѕР¶РёРґР°РЅРёРµРј: Dex РјРѕР¶РµС‚
// СЃС‚Р°СЂС‚РѕРІР°С‚СЊ РѕРґРЅРѕРІСЂРµРјРµРЅРЅРѕ СЃ core.
func connectOIDC(ctx context.Context, cfg *config.Config, logger interface {
	Warn(msg string, args ...any)
}) (*oidcx.Provider, error) {
	deadline := time.Now().Add(90 * time.Second)
	for {
		provider, err := oidcx.NewFromEnv(ctx, cfg.OIDCIssuer, cfg.OIDCClientID, cfg.OIDCClientSecret, cfg.OIDCRedirectURL)
		if err == nil {
			return provider, nil
		}
		logger.Warn("oidc discovery failed, retrying", "error", err)
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("oidc provider unavailable: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// pingBroker РїСЂРѕРІРµСЂСЏРµС‚ TCP-РґРѕСЃС‚СѓРїРЅРѕСЃС‚СЊ RabbitMQ Р±РµР· РїСѓР±Р»РёРєР°С†РёРё СЃРѕРѕР±С‰РµРЅРёСЏ.
func pingBroker(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	host := u.Host
	if host == "" {
		return errors.New("invalid RABBITMQ_URL")
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, "5672")
	}
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return err
	}
	return conn.Close()
}
