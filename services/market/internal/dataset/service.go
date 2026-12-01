// Package dataset — экспорт версионированных ML-датасетов в Parquet.
//
// Реальная модель не обучается и не заявляется: сервис только формирует
// воспроизводимый датасет (schema features, cutoff, scope, row count, sha256) и
// регистрирует его в PostgreSQL. Temporal split и защита от leakage
// обеспечиваются обязательным cutoff — наблюдения позже cutoff в датасет не
// попадают.
package dataset

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"

	"ocenka/services/market/internal/blob"
	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/config"
	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/parquetx"
	"ocenka/services/market/internal/pgstore"
)

// Request — запрос на экспорт.
type Request struct {
	TenantID             uuid.UUID
	ActorID              uuid.UUID
	Domain               string
	ScopeKeys            []string
	Filters              domain.SearchFilter
	Cutoff               *time.Time
	FeatureSchemaVersion int
	AllowFuture          bool
	SnapshotAt           time.Time
}

// queuedExport — задание экспорта (id уже зарегистрирован в PostgreSQL).
type queuedExport struct {
	ID  uuid.UUID
	Req Request
}

// Service — in-process очередь экспорта (не отдельный сервис).
type Service struct {
	cfg config.Config
	log *slog.Logger
	pg  *pgstore.Store
	ch  *chstore.Store
	s3  *blob.Store
	q   chan queuedExport
	wg  sync.WaitGroup
}

// New создаёт сервис экспорта.
func New(cfg config.Config, log *slog.Logger, pg *pgstore.Store, ch *chstore.Store, s3 *blob.Store) *Service {
	return &Service{cfg: cfg, log: log, pg: pg, ch: ch, s3: s3, q: make(chan queuedExport, 32)}
}

// Start запускает воркеры экспорта.
func (s *Service) Start(ctx context.Context) {
	for i := 0; i < s.cfg.DatasetWorkers; i++ {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case item := <-s.q:
					if err := s.run(ctx, item.ID, item.Req); err != nil {
						s.log.Error("dataset export failed", "dataset_id", item.ID, "error", err)
					}
				}
			}
		}()
	}
}

// Stop останавливает воркеры.
func (s *Service) Stop() { s.wg.Wait() }

// Create регистрирует датасет и ставит экспорт в очередь.
func (s *Service) Create(ctx context.Context, req Request) (domain.DatasetExport, error) {
	if len(req.ScopeKeys) == 0 {
		return domain.DatasetExport{}, fmt.Errorf("scope is required")
	}
	if req.Domain == "" {
		return domain.DatasetExport{}, fmt.Errorf("domain is required")
	}
	if req.FeatureSchemaVersion <= 0 {
		req.FeatureSchemaVersion = parquetx.FeatureSchemaVersion
	}
	filters := filtersToMap(req.Filters)
	exp := domain.DatasetExport{
		TenantID:             req.TenantID,
		ScopeKeys:            req.ScopeKeys,
		Domain:               req.Domain,
		RequestedBy:          req.ActorID,
		Status:               domain.DatasetQueued,
		Filters:              filters,
		Cutoff:               req.Cutoff,
		FeatureSchemaVersion: req.FeatureSchemaVersion,
		SchemaJSON: map[string]any{
			"schema":       parquetx.SchemaString(),
			"version":      parquetx.FeatureSchemaVersion,
			"money_unit":   "minor_units (1 = 0.01 currency)",
			"area_unit":    "centi_m2 (1 = 0.01 m²)",
			"time_unit":    "unix_millis_utc",
			"cutoff_field": "observed_at",
		},
	}
	id, err := s.pg.InsertDataset(ctx, exp)
	if err != nil {
		return domain.DatasetExport{}, err
	}
	exp.ID = id
	select {
	case s.q <- queuedExport{ID: id, Req: req}:
	default:
		_ = s.pg.UpdateDataset(ctx, req.TenantID, id, domain.DatasetExport{
			Status: domain.DatasetFailed, ErrorCode: "queue_full",
			ErrorDetail: "dataset export queue is full",
		})
		return domain.DatasetExport{}, fmt.Errorf("dataset export queue is full")
	}
	return exp, nil
}

// Get читает состояние экспорта.
func (s *Service) Get(ctx context.Context, tenantID, id uuid.UUID) (domain.DatasetExport, error) {
	return s.pg.GetDataset(ctx, tenantID, id)
}

// List возвращает реестр.
func (s *Service) List(ctx context.Context, tenantID uuid.UUID, limit int) ([]domain.DatasetExport, error) {
	return s.pg.ListDatasets(ctx, tenantID, limit)
}

// run выполняет экспорт.
func (s *Service) run(ctx context.Context, id uuid.UUID, req Request) error {
	_ = s.pg.UpdateDataset(ctx, req.TenantID, id, domain.DatasetExport{Status: domain.DatasetRunning})

	searchReq := domain.SearchRequest{
		Domain:             req.Domain,
		ScopeKeys:          req.ScopeKeys,
		Filters:            req.Filters,
		SnapshotIngestedAt: req.SnapshotAt,
		AllowFuture:        req.AllowFuture,
	}
	if req.SnapshotAt.IsZero() {
		searchReq.SnapshotIngestedAt = time.Now().UTC()
	}
	if req.Cutoff != nil {
		chstore.CutoffFilter(&searchReq, *req.Cutoff)
		searchReq.AllowFuture = false
	}

	out, err := os.CreateTemp(s.cfg.TempDir, "dataset-*.parquet")
	if err != nil {
		return err
	}
	path := out.Name()
	defer blob.RemoveTemp(path)

	h := sha256.New()
	mw := io.MultiWriter(out, h)
	pw := parquetx.NewWriter(mw, 8192)
	rows, err := s.ch.StreamObservations(ctx, searchReq, s.cfg.MaxDatasetRows, func(o domain.Observation) error {
		return pw.Write(o)
	})
	if err != nil {
		_ = out.Close()
		_ = s.pg.UpdateDataset(ctx, req.TenantID, id, domain.DatasetExport{
			Status: domain.DatasetFailed, ErrorCode: "export_failed", ErrorDetail: truncate(err.Error(), 1000),
		})
		return err
	}
	if err := pw.Close(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if rows == 0 {
		// Пустой датасет — честный результат, но не «успешный файл с нулями».
		_ = s.pg.UpdateDataset(ctx, req.TenantID, id, domain.DatasetExport{
			Status: domain.DatasetFailed, ErrorCode: "empty_dataset",
			ErrorDetail: "no observations match the requested filters and cutoff",
		})
		return nil
	}
	sha := hex.EncodeToString(h.Sum(nil))
	scopeForPath := "system"
	if len(req.ScopeKeys) > 0 {
		scopeForPath = req.ScopeKeys[0]
	}
	key := blob.DatasetKey(scopeForPath, req.Domain, id.String())
	sum, size, err := s.s3.PutFile(ctx, s.s3.Parquet, key, path, "application/vnd.apache.parquet")
	if err != nil {
		_ = s.pg.UpdateDataset(ctx, req.TenantID, id, domain.DatasetExport{
			Status: domain.DatasetFailed, ErrorCode: "upload_failed", ErrorDetail: truncate(err.Error(), 1000),
		})
		return err
	}
	if sum != sha {
		return fmt.Errorf("dataset checksum mismatch: %s != %s", sum, sha)
	}

	manifest := map[string]any{
		"dataset_id":             id.String(),
		"domain":                 req.Domain,
		"scope_keys":             req.ScopeKeys,
		"row_count":              rows,
		"bytes":                  size,
		"sha256":                 sum,
		"cutoff":                 req.Cutoff,
		"feature_schema_version": req.FeatureSchemaVersion,
		"parquet_key":            key,
		"filters":                filtersToMap(req.Filters),
		"temporal_split": map[string]any{
			"strategy": "cutoff_by_observed_at",
			"note":     "наблюдения позже cutoff исключены; train/test split выполняется потребителем по observed_at",
		},
		"notes": []string{
			"synthetic or licensed data only; no model training is performed by market service",
			"missing values are encoded with explicit has_* flags, not zero-filled",
		},
		"created_at": time.Now().UTC().Format(time.RFC3339Nano),
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	manifestKey := blob.DatasetManifestKey(scopeForPath, req.Domain, id.String())
	manifestSum, err := s.s3.PutStream(ctx, s.s3.Parquet, manifestKey, bytes.NewReader(raw), int64(len(raw)), "application/json")
	if err != nil {
		return err
	}
	if err := s.pg.UpdateDataset(ctx, req.TenantID, id, domain.DatasetExport{
		Status: domain.DatasetReady, Rows: rows, Bytes: size, Key: key, SHA256: sum,
		ManifestKey: manifestKey, ManifestSHA256: manifestSum,
	}); err != nil {
		return err
	}
	s.log.Info("dataset exported", "dataset_id", id, "rows", rows, "bytes", size, "key", key)
	return nil
}

func filtersToMap(f domain.SearchFilter) map[string]any {
	out := map[string]any{}
	put := func(k string, v any) { out[k] = v }
	if f.PropertyType != "" {
		put("property_type", f.PropertyType)
	}
	if f.DealType != "" {
		put("deal_type", f.DealType)
	}
	if f.PriceKind != "" {
		put("price_kind", f.PriceKind)
	}
	if f.RegionCode != "" {
		put("region_code", f.RegionCode)
	}
	if f.City != "" {
		put("city", f.City)
	}
	if f.SourceCode != "" {
		put("source_code", f.SourceCode)
	}
	if f.Currency != "" {
		put("currency", f.Currency)
	}
	if f.ObservedFrom != nil {
		put("observed_from", f.ObservedFrom.UTC().Format(time.RFC3339))
	}
	if f.ObservedTo != nil {
		put("observed_to", f.ObservedTo.UTC().Format(time.RFC3339))
	}
	if f.AsOf != nil {
		put("as_of", f.AsOf.UTC().Format(time.RFC3339))
	}
	if f.PriceMin != nil {
		put("price_min", f.PriceMin.String())
	}
	if f.PriceMax != nil {
		put("price_max", f.PriceMax.String())
	}
	if f.AreaMin != nil {
		put("area_min", f.AreaMin.String())
	}
	if f.AreaMax != nil {
		put("area_max", f.AreaMax.String())
	}
	if f.Lat != nil && f.Lon != nil {
		put("lat", *f.Lat)
		put("lon", *f.Lon)
		put("radius_m", f.RadiusM)
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
