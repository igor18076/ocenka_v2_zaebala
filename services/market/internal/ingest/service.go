// Package ingest — потоковый ETL рынка: приём файла, нормализация,
// дедупликация, геообогащение, Parquet-архив, загрузка в ClickHouse и
// публикация с watermark.
//
// Инварианты:
//   - файл никогда не читается в память целиком: поток → temp-файл → парсер;
//   - в ClickHouse пишутся только chunk'и через staging; поиск видит данные
//     лишь после publish;
//   - повтор файла с тем же checksum/idempotency key не создаёт данных;
//   - у партии один владелец (lease + fencing epoch), конкурентный worker
//     не может записать прогресс.
package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"ocenka/services/market/internal/blob"
	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/config"
	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/metrics"
	"ocenka/services/market/internal/parser"
	"ocenka/services/market/internal/pgstore"
)

// workItem — задание на обработку партии.
type workItem struct {
	TenantID uuid.UUID
	BatchID  uuid.UUID
	Resume   bool
}

// Service — ETL-сервис рынка.
type Service struct {
	cfg config.Config
	log *slog.Logger
	pg  *pgstore.Store
	ch  *chstore.Store
	s3  *blob.Store

	queue    chan workItem
	workerID string
	started  atomic.Bool
	wg       sync.WaitGroup
}

// New создаёт ETL-сервис. S3 и ClickHouse обязательны; RabbitMQ не нужен для
// работы HTTP-импорта (события уходят через outbox).
func New(cfg config.Config, log *slog.Logger, pg *pgstore.Store, ch *chstore.Store, s3 *blob.Store) *Service {
	host, _ := os.Hostname()
	return &Service{
		cfg:      cfg,
		log:      log,
		pg:       pg,
		ch:       ch,
		s3:       s3,
		queue:    make(chan workItem, cfg.QueueDepth),
		workerID: fmt.Sprintf("%s/%d/%s", host, os.Getpid(), uuid.NewString()[:8]),
	}
}

// Start запускает пул воркеров импорта.
func (s *Service) Start(ctx context.Context) {
	if !s.started.CompareAndSwap(false, true) {
		return
	}
	for i := 0; i < s.cfg.ImportWorkers; i++ {
		s.wg.Add(1)
		go func(n int) {
			defer s.wg.Done()
			s.worker(ctx, n)
		}(i)
	}
	s.log.Info("ingest workers started", "workers", s.cfg.ImportWorkers)
	// Возвращаем в очередь партии, оставшиеся queued/running после рестарта:
	// иначе они висят в БД и никто их не обрабатывает.
	go s.recoverPending(ctx)
}

// recoverPending ставит в очередь партии, потерянные при рестарте. Очередь
// ограничена, поэтому берём не больше её ёмкости; остальные подхватит
// следующий рестарт (или ручной resume).
func (s *Service) recoverPending(ctx context.Context) {
	limit := cap(s.queue)
	items, err := s.pg.PendingQueued(ctx, limit)
	if err != nil {
		s.log.Warn("pending batches recovery failed", "error", err)
		return
	}
	recovered := 0
	for _, item := range items {
		if err := s.Enqueue(ctx, item.TenantID, item.BatchID, true); err != nil {
			s.log.Warn("recovery enqueue stopped", "error", err, "recovered", recovered)
			break
		}
		recovered++
	}
	if recovered > 0 {
		s.log.Info("pending batches recovered", "count", recovered, "limit", limit)
	}
}

// Stop дожидается завершения воркеров. Канал очереди не закрывается: после
// отмены контекста воркеры выходят сами, а поздний Enqueue (например, из
// потребителя RabbitMQ во время shutdown) вернёт ошибку/backpressure, а не
// вызовет panic «send on closed channel».
func (s *Service) Stop() {
	s.wg.Wait()
}

func (s *Service) worker(ctx context.Context, n int) {
	for {
		select {
		case <-ctx.Done():
			return
		case item, ok := <-s.queue:
			if !ok {
				return
			}
			metrics.QueueDepth.Set(float64(len(s.queue)))
			func() {
				defer func() {
					if rec := recover(); rec != nil {
						s.log.Error("panic in import worker", "worker", n, "panic", fmt.Sprint(rec))
					}
				}()
				if err := s.Process(ctx, item.TenantID, item.BatchID); err != nil {
					s.log.Error("import processing failed", "batch_id", item.BatchID, "error", err)
				}
			}()
		}
	}
}

// Enqueue ставит партию в очередь. Backpressure: если очередь заполнена,
// возвращается ошибка (HTTP 503), а не бесконечное накопление.
func (s *Service) Enqueue(ctx context.Context, tenantID, batchID uuid.UUID, resume bool) error {
	item := workItem{TenantID: tenantID, BatchID: batchID, Resume: resume}
	select {
	case s.queue <- item:
		metrics.QueueDepth.Set(float64(len(s.queue)))
		return nil
	default:
		return fmt.Errorf("import queue is full (depth %d)", cap(s.queue))
	}
}

// SubmitRequest — параметры загрузки файла.
type SubmitRequest struct {
	TenantID       uuid.UUID
	ActorID        uuid.UUID
	Scope          domain.Scope
	SourceCode     string
	SourceName     string
	Domain         string
	ObjectRef      string
	SchemaVersion  int
	DryRun         bool
	IdempotencyKey string
	Filename       string
	Delimiter      string
	Encoding       string
	Columns        map[string]string
	SkipRows       int
	HasHeader      bool
	Body           io.Reader
	SizeHint       int64
	// TempPath/SHA256/Size — уже сохранённый оригинал (multipart-обработчик
	// пишет файл один раз). Если TempPath задан, Body игнорируется, а файл не
	// удаляется сервисом: владелец — вызывающий.
	TempPath string
	SHA256   string
	Size     int64
}

// SubmitResult — результат приёма файла.
type SubmitResult struct {
	Batch   domain.ImportBatch
	Created bool
	Replay  bool
}

var (
	// ErrUploadTooLarge — превышен MARKET_MAX_UPLOAD_BYTES.
	ErrUploadTooLarge = errors.New("upload exceeds MARKET_MAX_UPLOAD_BYTES")
	// ErrQueueFull — очередь импорта переполнена.
	ErrQueueFull = errors.New("import queue is full")
)

// Submit принимает файл: потоково сохраняет оригинал, считает checksum,
// регистрирует партию и ставит её в очередь. Файл не читается в память.
func (s *Service) Submit(ctx context.Context, req SubmitRequest) (SubmitResult, error) {
	if req.SourceCode == "" {
		return SubmitResult{}, fmt.Errorf("source_code is required")
	}
	if req.IdempotencyKey == "" {
		return SubmitResult{}, fmt.Errorf("idempotency key is required")
	}
	switch req.Domain {
	case domain.DomainRealEstate, domain.DomainVehicle, domain.DomainEquipment, domain.DomainMachinery:
	default:
		return SubmitResult{}, fmt.Errorf("unsupported domain %q", req.Domain)
	}
	if req.Scope.Kind == "" {
		return SubmitResult{}, fmt.Errorf("scope is required")
	}
	// Backpressure до создания партии: иначе при переполненной очереди партия
	// создаётся и сразу помечается failed(queue_full), а повтор с тем же
	// idempotency key вернул бы её как «уже принятую» — файл потерян.
	if len(s.queue) >= cap(s.queue) {
		return SubmitResult{}, fmt.Errorf("%w: depth %d", ErrQueueFull, cap(s.queue))
	}

	// 1. Потоковая запись оригинала во временный файл + checksum.
	var (
		tmpPath  string
		sha      string
		size     int64
		ownsTemp bool
	)
	if req.TempPath != "" {
		tmpPath = req.TempPath
		size = req.Size
		sha = req.SHA256
		if sha == "" || size <= 0 {
			var herr error
			sha, size, herr = blob.HashFile(tmpPath)
			if herr != nil {
				return SubmitResult{}, herr
			}
		}
	} else {
		if req.Body == nil {
			return SubmitResult{}, fmt.Errorf("file body is required")
		}
		var err error
		tmpPath, sha, size, err = s.spoolUpload(req.Body)
		if err != nil {
			return SubmitResult{}, err
		}
		ownsTemp = true
	}
	if ownsTemp {
		defer blob.RemoveTemp(tmpPath)
	}

	// 2. Формат по содержимому/расширению.
	head := make([]byte, 8)
	f, err := os.Open(tmpPath)
	if err == nil {
		_, _ = io.ReadFull(f, head)
		_ = f.Close()
	}
	format := parser.DetectFormat(req.Filename, head)
	gzipped := parser.IsGzip(req.Filename, head)

	// 3. Конфигурация источника (разделитель/кодировка/колонки).
	parseConfig := map[string]any{
		"delimiter":  req.Delimiter,
		"encoding":   req.Encoding,
		"columns":    req.Columns,
		"skip_rows":  req.SkipRows,
		"has_header": req.HasHeader,
		"format":     format,
		"gzip":       gzipped,
	}
	sourceID, err := s.pg.EnsureSource(ctx, pgstore.SourceConfigInput{
		TenantID:    req.TenantID,
		Code:        req.SourceCode,
		Name:        firstNonEmpty(req.SourceName, req.SourceCode),
		Kind:        format,
		Domain:      req.Domain,
		ScopeKind:   req.Scope.Kind,
		ParseConfig: parseConfig,
	})
	if err != nil {
		return SubmitResult{}, err
	}

	// 4. Повтор файла с тем же checksum → та же партия (идемпотентность).
	if existing, err := s.pg.FindBatchByChecksum(ctx, req.TenantID, sourceID, sha); err != nil {
		return SubmitResult{}, err
	} else if existing != nil && existing.DryRun == req.DryRun {
		s.requeueQueueFailed(ctx, *existing)
		return SubmitResult{Batch: *existing, Created: false, Replay: true}, nil
	}

	// 5. Создание партии (уникальность по tenant + idempotency key).
	batchID, created, err := s.pg.CreateBatch(ctx, pgstore.CreateBatchParams{
		TenantID:       req.TenantID,
		ScopeKey:       req.Scope.Key,
		ScopeKind:      req.Scope.Kind,
		SourceID:       sourceID,
		Domain:         req.Domain,
		ObjectRef:      req.ObjectRef,
		SchemaVersion:  req.SchemaVersion,
		AdapterVersion: 1,
		IdempotencyKey: req.IdempotencyKey,
		DryRun:         req.DryRun,
		CreatedBy:      req.ActorID,
	})
	if err != nil {
		return SubmitResult{}, err
	}
	batch, err := s.pg.GetBatch(ctx, req.TenantID, batchID)
	if err != nil {
		return SubmitResult{}, err
	}
	if !created {
		// Идемпотентный повтор: ту же партию не обрабатываем повторно, если она
		// уже выполняется или завершена. Исключение — партия, упавшая из-за
		// переполнения очереди: её нужно вернуть в обработку, иначе файл потерян.
		s.requeueQueueFailed(ctx, batch)
		return SubmitResult{Batch: batch, Created: false, Replay: true}, nil
	}

	// 6. Оригинал в S3 (immutable) и запись параметров.
	rawKey := blob.RawKey(req.Scope.Key, req.SourceCode, batchID.String(), req.Filename)
	sum, rawBytes, err := s.s3.PutFile(ctx, s.s3.Raw, rawKey, tmpPath, blob.ContentTypeOf(req.Filename))
	if err != nil {
		_ = s.pg.FailBatch(ctx, req.TenantID, batchID, "raw_upload_failed", err.Error(), nil, nil)
		return SubmitResult{}, err
	}
	if sum != sha {
		_ = s.pg.FailBatch(ctx, req.TenantID, batchID, "raw_checksum_mismatch", "checksum changed during upload", nil, nil)
		return SubmitResult{}, fmt.Errorf("raw checksum mismatch: %s != %s", sum, sha)
	}
	encoding := req.Encoding
	if encoding == "" || encoding == "auto" {
		encoding = "auto"
	}
	if err := s.pg.SetRaw(ctx, req.TenantID, batchID, s.s3.Raw, rawKey, sha, rawBytes, format, encoding, req.Delimiter); err != nil {
		return SubmitResult{}, err
	}
	if _, err := s.pg.InsertManifest(ctx, pgstore.Manifest{
		BatchID:  batchID,
		TenantID: req.TenantID,
		Kind:     "raw",
		Key:      rawKey,
		SHA256:   sha,
		Rows:     0,
		Bytes:    size,
		ScopeKey: req.Scope.Key,
		Meta: map[string]any{
			"format":       format,
			"gzip":         gzipped,
			"filename":     req.Filename,
			"encoding":     encoding,
			"delimiter":    req.Delimiter,
			"content_type": blob.ContentTypeOf(req.Filename),
			"synthetic":    false,
		},
	}); err != nil {
		return SubmitResult{}, err
	}
	metrics.BytesTotal.WithLabelValues("raw", "in").Add(float64(size))

	batch, err = s.pg.GetBatch(ctx, req.TenantID, batchID)
	if err != nil {
		return SubmitResult{}, err
	}
	if err := s.Enqueue(ctx, req.TenantID, batchID, false); err != nil {
		_ = s.pg.FailBatch(ctx, req.TenantID, batchID, "queue_full", err.Error(), nil, nil)
		return SubmitResult{}, fmt.Errorf("%w: %v", ErrQueueFull, err)
	}
	// Персистентная метка: при рестарте партия не потеряется.
	if err := s.pg.EnqueueQueued(ctx, req.TenantID, batchID); err != nil {
		s.log.Warn("persist queue row failed", "batch_id", batchID, "error", err)
	}
	return SubmitResult{Batch: batch, Created: true}, nil
}

// spoolUpload пишет поток во временный файл с ограничением размера и sha256.
func (s *Service) spoolUpload(r io.Reader) (path, sha string, size int64, err error) {
	f, err := os.CreateTemp(s.cfg.TempDir, "upload-*")
	if err != nil {
		return "", "", 0, fmt.Errorf("create temp file: %w", err)
	}
	path = f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(path)
	}
	h := sha256.New()
	limited := io.LimitReader(r, s.cfg.MaxUploadBytes+1)
	n, copyErr := io.Copy(io.MultiWriter(f, h), limited)
	if copyErr != nil {
		cleanup()
		return "", "", 0, fmt.Errorf("save upload: %w", copyErr)
	}
	if n > s.cfg.MaxUploadBytes {
		cleanup()
		return "", "", 0, ErrUploadTooLarge
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", "", 0, err
	}
	return path, hex.EncodeToString(h.Sum(nil)), n, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// ImportedEvent строит payload market.imported.v1.
func ImportedEvent(batch domain.ImportBatch, status string, manifestKey string) map[string]any {
	payload := map[string]any{
		"batch_id":       batch.ID.String(),
		"status":         status,
		"rows_read":      batch.RowsRead,
		"rows_accepted":  batch.RowsAccepted,
		"rows_rejected":  batch.RowsRejected,
		"rows_duplicate": batch.RowsDuplicate,
		"dry_run":        batch.DryRun,
	}
	if batch.WatermarkAt != nil {
		payload["watermark_at"] = batch.WatermarkAt.UTC().Format(time.RFC3339Nano)
	}
	if manifestKey != "" {
		payload["manifest_key"] = manifestKey
	}
	return payload
}

// requeueQueueFailed возвращает в очередь партию, которая была помечена failed
// из-за переполнения очереди (queue_full) до появления backpressure-проверки.
func (s *Service) requeueQueueFailed(ctx context.Context, batch domain.ImportBatch) {
	if batch.Status != domain.BatchFailed || batch.ErrorCode != "queue_full" {
		return
	}
	// Process() не обрабатывает терминальные партии, поэтому сначала переводим
	// failed → queued (как это делает штатный resume).
	if err := s.pg.Requeue(ctx, batch.TenantID, batch.ID); err != nil {
		s.log.Warn("requeue failed batch", "batch_id", batch.ID, "error", err)
		return
	}
	if err := s.Enqueue(ctx, batch.TenantID, batch.ID, true); err != nil {
		s.log.Warn("requeue failed batch", "batch_id", batch.ID, "error", err)
		return
	}
	if err := s.pg.EnqueueQueued(ctx, batch.TenantID, batch.ID); err != nil {
		s.log.Warn("persist requeue", "batch_id", batch.ID, "error", err)
	}
	s.log.Info("queue_full batch requeued", "batch_id", batch.ID)
}
