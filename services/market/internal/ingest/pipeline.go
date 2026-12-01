package ingest

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/google/uuid"

	"ocenka/libs/go/evt"
	"ocenka/services/market/internal/blob"
	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/metrics"
	"ocenka/services/market/internal/normalize"
	"ocenka/services/market/internal/parquetx"
	"ocenka/services/market/internal/parser"
	"ocenka/services/market/internal/pgstore"
)

// maxChunkRows — жёсткий предел строк chunk'а (память ≈ 200 тыс. лёгких
// наблюдений). Реальный размер chunk'а определяется ChunkTargetBytes.
const maxChunkRows = 200_000

type errAgg struct {
	Count        int64
	SampleRow    int
	SampleReason string
}

// runState — состояние обработки одной партии.
type runState struct {
	tenantID uuid.UUID
	batch    domain.ImportBatch
	source   domain.SourceConfig
	scope    domain.Scope

	progress pgstore.Progress

	chunkIndex int
	chunkObs   []domain.Observation
	chunkBytes int
	chunkRows  int64
	minObs     time.Time
	maxObs     time.Time
	lastOffset int64

	checkpoints map[int]pgstore.Checkpoint
	monthSet    map[string]time.Time

	errors     map[string]*errAgg
	quarantine *bufio.Writer
	quarFile   *os.File
	quarPath   string
	quarRows   int64

	leaseEpoch int64
	startedAt  time.Time
}

// Process выполняет партию целиком: parse → normalize → dedupe → parquet →
// staging → publish. Повторный вызов после сбоя продолжает с последнего
// checkpoint (или перезапускает партию с начала, если поток не был seekable).
func (s *Service) Process(ctx context.Context, tenantID, batchID uuid.UUID) error {
	started := time.Now()
	batch, err := s.pg.GetBatch(ctx, tenantID, batchID)
	if err != nil {
		return err
	}
	if domain.IsTerminal(batch.Status) {
		// Партия уже завершена (например, отменена до старта) — снимаем метку
		// из персистентной очереди, чтобы она не всплывала при рестарте.
		_ = s.pg.DequeueQueued(ctx, batchID)
		return nil
	}
	defer func() {
		// Терминальный статус — партия больше не требует обработки.
		if current, gerr := s.pg.GetBatch(context.WithoutCancel(ctx), tenantID, batchID); gerr == nil {
			if domain.IsTerminal(current.Status) {
				_ = s.pg.DequeueQueued(context.WithoutCancel(ctx), batchID)
			}
		}
	}()
	if batch.RawKey == "" {
		return s.failBatch(ctx, batch, nil, "raw_missing", "batch has no raw object; upload the file again")
	}

	epoch, err := s.pg.AcquireLease(ctx, tenantID, batchID, s.workerID, s.cfg.LeaseTTL)
	if err != nil {
		if errors.Is(err, pgstore.ErrLeaseLost) {
			metrics.LeasesLost.Inc()
			return fmt.Errorf("batch %s is processed by another worker", batchID)
		}
		return err
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.pg.ReleaseLease(releaseCtx, tenantID, batchID, s.workerID, epoch)
	}()
	if err := s.pg.MarkRunning(ctx, tenantID, batchID); err != nil {
		return err
	}

	source, err := s.pg.GetSource(ctx, tenantID, batch.SourceCode)
	if err != nil {
		return s.failBatch(ctx, batch, nil, "source_missing", err.Error())
	}
	scope, err := domain.ParseScopeKey(batch.ScopeKey)
	if err != nil {
		return s.failBatch(ctx, batch, nil, "scope_invalid", err.Error())
	}
	st := &runState{
		tenantID:    tenantID,
		batch:       batch,
		source:      source,
		scope:       scope,
		progress:    pgstore.Progress{Read: batch.RowsRead, Accepted: batch.RowsAccepted, Rejected: batch.RowsRejected, Duplicate: batch.RowsDuplicate, Updated: batch.RowsUpdated},
		checkpoints: map[int]pgstore.Checkpoint{},
		monthSet:    map[string]time.Time{},
		errors:      map[string]*errAgg{},
		leaseEpoch:  epoch,
		startedAt:   started,
	}
	defer st.closeQuarantine()

	cps, err := s.pg.ListCheckpoints(ctx, tenantID, batchID)
	if err != nil {
		return err
	}
	// Повторный запуск партии с частичным прогрессом: чекпоинты и счётчики
	// относились к прошлому проходу, а файл будет прочитан с начала (offset
	// внутри архива/CSV ненадёжен между проходами). Поэтому прогресс
	// сбрасывается, staging очищается, а чекпоинты игнорируются — иначе сверка
	// «прочитано = принято+отклонено+дубль» даёт read=210k на файле в 100k строк.
	restartFromScratch := batch.RowsRead > 0 || batch.RowsAccepted > 0 ||
		batch.RowsRejected > 0 || batch.RowsDuplicate > 0
	if restartFromScratch {
		if err := s.ch.PurgeStaging(ctx, batchID); err != nil {
			s.log.Warn("staging purge on restart failed", "batch_id", batchID, "error", err)
		}
		// Staging очищен, файл будет прочитан заново — отметки стадий
		// публикации от прошлого прохода недействительны.
		if err := s.pg.ResetPublishStages(ctx, tenantID, batchID); err != nil {
			s.log.Warn("reset publish stages failed", "batch_id", batchID, "error", err)
		}
		st.progress = pgstore.Progress{}
		s.log.Info("restarting batch from scratch", "batch_id", batchID,
			"previous_read", batch.RowsRead, "previous_accepted", batch.RowsAccepted)
	} else {
		for _, cp := range cps {
			st.checkpoints[cp.ChunkIndex] = cp
		}
	}

	resumeOffset := int64(0)
	startChunk := 0
	pendingOffset, hasPending := s.resumePoint(batchID, cps)
	if hasPending {
		resumeOffset = pendingOffset
		startChunk = highestCheckpoint(cps) + 1
		s.log.Info("resuming import from checkpoint", "batch_id", batchID, "chunk", startChunk, "offset", resumeOffset)
	} else if batch.RowsRead > 0 || batch.RowsAccepted > 0 || batch.RowsDuplicate > 0 || batch.RowsRejected > 0 {
		// Повторный запуск без валидного чекпоинта (партия упала между чанками):
		// файл будет прочитан с начала, поэтому счётчики обнуляются, а staging
		// очищается — иначе reconcile_mismatch (read=210k при 100k строк) и
		// повторная вставка тех же строк.
		if err := s.ch.PurgeStaging(ctx, batchID); err != nil {
			s.log.Warn("staging purge on restart failed", "batch_id", batchID, "error", err)
		}
		st.progress = pgstore.Progress{}
		s.log.Info("restarting failed batch from scratch", "batch_id", batchID,
			"previous_read", batch.RowsRead, "previous_accepted", batch.RowsAccepted)
	}

	parsePath, cleanup, err := s.prepareParseFile(ctx, batch)
	if err != nil {
		return s.failBatch(ctx, st.batch, &st.progress, "raw_read_failed", err.Error())
	}
	defer cleanup()

	f, err := os.Open(parsePath)
	if err != nil {
		return s.failBatch(ctx, st.batch, &st.progress, "raw_read_failed", err.Error())
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}

	geoIdx := s.loadGeoIndex(ctx)
	opts := parser.DefaultOptions()
	opts.Delimiter = batch.Delimiter
	if opts.Delimiter == "" {
		opts.Delimiter = source.Delimiter
	}
	opts.Encoding = source.Encoding
	opts.Columns = source.Columns
	opts.SkipRows = source.SkipRows
	opts.HasHeader = source.HasHeader
	opts.MaxRowBytes = s.cfg.MaxRowBytes
	opts.ResumeOffset = resumeOffset

	pr, err := parser.Open(batch.Format, f, f, fi.Size(), opts)
	if err != nil {
		return s.failBatch(ctx, st.batch, &st.progress, "parser_init_failed", err.Error())
	}
	defer pr.Close()

	st.chunkIndex = startChunk
	_ = st.ensureQuarantine(s.cfg.TempDir)
	normCfg := normalize.Config{
		Scope:           scope,
		Domain:          batch.Domain,
		SourceCode:      batch.SourceCode,
		SchemaVersion:   batch.SchemaVersion,
		BatchID:         batch.ID,
		Now:             time.Now().UTC(),
		Columns:         pr.Columns(),
		DefaultCurrency: s.cfg.DefaultCurrency,
		Geo:             geoIdx,
	}

	cancelCheckCounter := 0
	for {
		row, perr := pr.Next()
		if perr != nil {
			if errors.Is(perr, io.EOF) {
				break
			}
			if errors.Is(perr, parser.ErrRowTooLong) {
				return s.failBatch(ctx, st.batch, &st.progress, "row_too_long",
					fmt.Sprintf("строка превышает MARKET_MAX_ROW_BYTES=%d; поток невосстановим", s.cfg.MaxRowBytes))
			}
			return s.failBatch(ctx, st.batch, &st.progress, "parse_error", perr.Error())
		}
		st.progress.Read++
		st.lastOffset = row.Offset
		if cancelCheckCounter%5000 == 0 {
			cancelled, cerr := s.pg.CancelRequested(ctx, tenantID, batchID)
			if cerr != nil {
				return cerr
			}
			if cancelled {
				return s.cancelBatch(ctx, st)
			}
		}
		cancelCheckCounter++

		res := s.normalizeRow(row, normCfg)
		if res.Failed() {
			st.progress.Rejected++
			re := res.Errors[0]
			st.recordError(re.Code, row.Line, re.Detail)
			st.quarantineReject(row, re)
			metrics.RejectsTotal.WithLabelValues(re.Code).Inc()
			continue
		}
		o := *res.Observation
		st.chunkBytes += estimateSize(&o)
		st.chunkObs = append(st.chunkObs, o)
		st.chunkRows++
		if st.minObs.IsZero() || o.ObservedAt.Before(st.minObs) {
			st.minObs = o.ObservedAt
		}
		if o.ObservedAt.After(st.maxObs) {
			st.maxObs = o.ObservedAt
		}
		month := time.Date(o.ObservedAt.Year(), o.ObservedAt.Month(), 1, 0, 0, 0, 0, time.UTC)
		st.monthSet[month.Format("2006-01")] = month

		if st.chunkBytes >= int(s.cfg.ChunkTargetBytes) || len(st.chunkObs) >= maxChunkRows {
			if err := s.flushChunk(ctx, st); err != nil {
				return s.handleFlushError(ctx, st, err)
			}
			if cancelled, cerr := s.pg.CancelRequested(ctx, tenantID, batchID); cerr != nil {
				return cerr
			} else if cancelled {
				return s.cancelBatch(ctx, st)
			}
		}
	}
	// Последний неполный chunk.
	if err := s.flushChunk(ctx, st); err != nil {
		return s.handleFlushError(ctx, st, err)
	}
	return s.finalize(ctx, st)
}

// normalizeRow нормализует строку; ошибки нормализации — в quarantine.
func (s *Service) normalizeRow(row parser.Row, cfg normalize.Config) normalize.Result {
	return normalize.Normalize(row.Fields, cfg)
}

func estimateSize(o *domain.Observation) int {
	n := 320
	n += len(o.Address) + len(o.City) + len(o.District) + len(o.Description)/4
	for k, v := range o.Attributes {
		n += len(k) + len(v)
	}
	return n
}

// resumePoint возвращает смещение последнего завершённого chunk'а.
func (s *Service) resumePoint(batchID uuid.UUID, cps []pgstore.Checkpoint) (int64, bool) {
	var last *pgstore.Checkpoint
	for i := range cps {
		cp := cps[i]
		if cp.Status != "inserted" && cp.Status != "verified" {
			continue
		}
		if last == nil || cp.ChunkIndex > last.ChunkIndex {
			last = &cp
		}
	}
	if last == nil {
		return 0, false
	}
	return last.OffsetBytes, true
}

func highestCheckpoint(cps []pgstore.Checkpoint) int {
	highest := -1
	for _, cp := range cps {
		if cp.ChunkIndex > highest {
			highest = cp.ChunkIndex
		}
	}
	return highest
}

// prepareParseFile готовит файл для парсинга: скачивает оригинал и, если нужно,
// распаковывает gzip во временный файл (это делает поток seekable для resume).
func (s *Service) prepareParseFile(ctx context.Context, batch domain.ImportBatch) (string, func(), error) {
	suffix := blob.SafeExt(batch.RawKey)
	rawPath, _, err := s.s3.DownloadToTemp(ctx, s.s3.Raw, batch.RawKey, suffix)
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { blob.RemoveTemp(rawPath) }
	if !parser.IsGzip(batch.RawKey, nil) {
		return rawPath, cleanup, nil
	}
	src, err := os.Open(rawPath)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	defer src.Close()
	gz, err := gzip.NewReader(src)
	if err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("gzip open: %w", err)
	}
	defer gz.Close()
	out, err := os.CreateTemp(s.cfg.TempDir, "decompressed-*")
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	limited := io.LimitReader(gz, s.cfg.MaxDecompressBytes+1)
	n, err := io.Copy(out, limited)
	closeErr := out.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(out.Name())
		cleanup()
		if err == nil {
			err = closeErr
		}
		return "", func() {}, fmt.Errorf("gzip decompress: %w", err)
	}
	if n > s.cfg.MaxDecompressBytes {
		_ = os.Remove(out.Name())
		cleanup()
		return "", func() {}, fmt.Errorf("decompressed size exceeds MARKET_MAX_DECOMPRESS_BYTES=%d", s.cfg.MaxDecompressBytes)
	}
	return out.Name(), func() {
		blob.RemoveTemp(out.Name())
		cleanup()
	}, nil
}

// flushChunk дедуплицирует chunk, пишет Parquet, staging и checkpoint.
func (s *Service) flushChunk(ctx context.Context, st *runState) error {
	if len(st.chunkObs) == 0 {
		return nil
	}
	chunkIndex := st.chunkIndex
	dedupeStarted := time.Now()
	unique, err := s.dedupeChunk(ctx, st)
	if err != nil {
		return err
	}
	s.log.Info("chunk phase", "batch_id", st.batch.ID, "phase", "dedupe",
		"rows", len(st.chunkObs), "unique", len(unique), "dur_ms", time.Since(dedupeStarted).Milliseconds())
	minObs, maxObs := st.minObs, st.maxObs
	if minObs.IsZero() {
		minObs = st.batch.CreatedAt
	}
	if maxObs.IsZero() {
		maxObs = minObs
	}
	rows := int64(len(unique))

	if !st.batch.DryRun {
		if _, reprocess := st.checkpoints[chunkIndex]; reprocess {
			// Повторная обработка chunk'а после сбоя: удаляем прежние строки
			// staging, иначе сверка счётчиков не сойдётся.
			if err := s.ch.DeleteStagingChunk(ctx, st.batch.ID, chunkIndex); err != nil {
				return err
			}
		}
		parquetKey := blob.ParquetKey(st.batch.ScopeKey, st.batch.SourceCode, st.batch.ID.String(), chunkIndex)
		parquetStarted := time.Now()
		sha, size, err := s.writeParquetChunk(ctx, unique, parquetKey)
		if err != nil {
			return err
		}
		metrics.BytesTotal.WithLabelValues("parquet", "out").Add(float64(size))
		if _, err := s.pg.InsertManifest(ctx, pgstore.Manifest{
			BatchID:       st.batch.ID,
			TenantID:      st.tenantID,
			Kind:          "parquet",
			ChunkIndex:    chunkIndex,
			Key:           parquetKey,
			SHA256:        sha,
			Rows:          rows,
			Bytes:         size,
			MinObservedAt: &minObs,
			MaxObservedAt: &maxObs,
			ScopeKey:      st.batch.ScopeKey,
			Meta: map[string]any{
				"normalization_version": normalize.NormalizationVersion,
				"schema_version":        st.batch.SchemaVersion,
				"feature_schema":        parquetx.FeatureSchemaVersion,
				"source_code":           st.batch.SourceCode,
				"domain":                st.batch.Domain,
			},
		}); err != nil {
			return err
		}
		s.log.Info("chunk phase", "batch_id", st.batch.ID, "phase", "parquet+s3",
			"rows", len(unique), "dur_ms", time.Since(parquetStarted).Milliseconds())
		stagingStarted := time.Now()
		if _, err := s.ch.InsertStaging(ctx, st.batch.ID, chunkIndex, unique, s.cfg.CHInsertBatchRows); err != nil {
			return err
		}
		s.log.Info("chunk phase", "batch_id", st.batch.ID, "phase", "staging",
			"rows", len(unique), "dur_ms", time.Since(stagingStarted).Milliseconds())
		if err := s.pg.SaveCheckpoint(ctx, st.tenantID, st.batch.ID, s.workerID, st.leaseEpoch, pgstore.Checkpoint{
			BatchID:     st.batch.ID,
			ChunkIndex:  chunkIndex,
			OffsetBytes: st.lastOffset,
			Rows:        rows,
			ParquetKey:  parquetKey,
			ParquetSHA:  sha,
			MinObserved: &minObs,
			MaxObserved: &maxObs,
			Status:      "inserted",
		}); err != nil {
			return err
		}
	}

	st.progress.Accepted += rows
	metrics.RowsTotal.WithLabelValues("accepted").Add(float64(rows))
	// Статус обязателен: UpdateProgress пишет его в import_batches.status
	// (CHECK-ограничение не допускает пустое значение).
	st.progress.Status = domain.BatchWriting
	if err := s.pg.UpdateProgress(ctx, st.tenantID, st.batch.ID, s.workerID, st.leaseEpoch, st.progress); err != nil {
		return err
	}
	st.chunkObs = st.chunkObs[:0]
	st.chunkBytes = 0
	st.chunkRows = 0
	st.minObs = time.Time{}
	st.maxObs = time.Time{}
	st.chunkIndex++
	return nil
}

// dedupeChunk выполняет дедупликацию в пределах chunk'а и против ClickHouse.
func (s *Service) dedupeChunk(ctx context.Context, st *runState) ([]domain.Observation, error) {
	seen := make(map[string]string, len(st.chunkObs))
	unique := make([]domain.Observation, 0, len(st.chunkObs))
	for _, o := range st.chunkObs {
		if prev, ok := seen[o.ObservationID]; ok {
			if prev == o.PayloadSHA256 {
				st.progress.Duplicate++
				metrics.DuplicatesTotal.Inc()
				continue
			}
			st.progress.Rejected++
			code := "observation_identity_conflict"
			st.recordError(code, 0, "same observation_id with different payload in one chunk")
			st.quarantineConflict(o, "same observation_id, different payload within chunk")
			metrics.RejectsTotal.WithLabelValues(code).Inc()
			continue
		}
		seen[o.ObservationID] = o.PayloadSHA256
		unique = append(unique, o)
	}
	if len(unique) == 0 {
		return unique, nil
	}
	ids := make([]string, len(unique))
	for i := range unique {
		ids[i] = unique[i].ObservationID
	}
	existing, err := s.ch.ExistingObservations(ctx, ids)
	if err != nil {
		return nil, err
	}
	final := unique[:0]
	for _, o := range unique {
		prevHash, ok := existing[o.ObservationID]
		if !ok {
			final = append(final, o)
			continue
		}
		if prevHash == o.PayloadSHA256 {
			st.progress.Duplicate++
			metrics.DuplicatesTotal.Inc()
			continue
		}
		st.progress.Rejected++
		code := "observation_identity_conflict"
		st.recordError(code, 0, "observation_id already published with different payload")
		st.quarantineConflict(o, "observation_id already published with different payload")
		metrics.RejectsTotal.WithLabelValues(code).Inc()
	}
	return final, nil
}

// writeParquetChunk пишет нормализованный chunk в S3 и возвращает sha256/размер.
func (s *Service) writeParquetChunk(ctx context.Context, obs []domain.Observation, key string) (string, int64, error) {
	f, err := os.CreateTemp(s.cfg.TempDir, "chunk-*.parquet")
	if err != nil {
		return "", 0, fmt.Errorf("create parquet temp: %w", err)
	}
	path := f.Name()
	defer blob.RemoveTemp(path)

	h := sha256.New()
	mw := io.MultiWriter(f, h)
	w := parquetx.NewWriter(mw, 4096)
	for i := range obs {
		if err := w.Write(obs[i]); err != nil {
			_ = f.Close()
			return "", 0, err
		}
	}
	if err := w.Close(); err != nil {
		_ = f.Close()
		return "", 0, fmt.Errorf("close parquet writer: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", 0, err
	}
	shaLocal := hex.EncodeToString(h.Sum(nil))
	sum, size, err := s.s3.PutFile(ctx, s.s3.Parquet, key, path, "application/vnd.apache.parquet")
	if err != nil {
		return "", 0, err
	}
	if sum != shaLocal {
		return "", 0, fmt.Errorf("parquet checksum mismatch: local %s, s3 %s", shaLocal, sum)
	}
	return sum, size, nil
}

func (s *Service) handleFlushError(ctx context.Context, st *runState, err error) error {
	if errors.Is(err, pgstore.ErrLeaseLost) {
		metrics.LeasesLost.Inc()
		return fmt.Errorf("lease lost while writing chunk: %w", err)
	}
	return s.failBatch(ctx, st.batch, &st.progress, "write_failed", err.Error())
}

// recordError агрегирует ошибки строк для PostgreSQL (ограниченный набор).
func (st *runState) recordError(code string, line int, detail string) {
	agg, ok := st.errors[code]
	if !ok {
		if len(st.errors) >= 200 {
			return
		}
		agg = &errAgg{}
		st.errors[code] = agg
	}
	agg.Count++
	if agg.SampleRow == 0 {
		agg.SampleRow = line
		agg.SampleReason = truncate(detail, 400)
	}
}

// quarantineRow — запись файла quarantine (JSONL).
type quarantineRow struct {
	Line          int    `json:"line"`
	Code          string `json:"code"`
	Field         string `json:"field,omitempty"`
	Detail        string `json:"detail"`
	ObservationID string `json:"observation_id,omitempty"`
	ExternalID    string `json:"external_id,omitempty"`
	Raw           string `json:"raw,omitempty"`
}

// quarantineReject пишет отклонённую строку в quarantine-файл партии.
func (st *runState) quarantineReject(row parser.Row, re normalize.RowError) {
	st.writeQuarantineRow(quarantineRow{
		Line:   row.Line,
		Code:   re.Code,
		Field:  re.Field,
		Detail: truncate(re.Detail, 500),
		Raw:    truncate(row.Raw, 2000),
	})
}

// quarantineConflict пишет конфликт идентичности (наблюдение уже опубликовано
// с другим payload либо встретилось дважды в chunk'е с разным содержимым).
func (st *runState) quarantineConflict(o domain.Observation, detail string) {
	st.writeQuarantineRow(quarantineRow{
		Code:          "observation_identity_conflict",
		Detail:        truncate(detail, 500),
		ObservationID: o.ObservationID,
		ExternalID:    o.ExternalID,
	})
}

func (st *runState) writeQuarantineRow(qr quarantineRow) {
	if st.quarantine == nil {
		return
	}
	b, err := json.Marshal(qr)
	if err != nil {
		return
	}
	if _, err := st.quarantine.Write(b); err != nil {
		return
	}
	if err := st.quarantine.WriteByte('\n'); err != nil {
		return
	}
	st.quarRows++
}

func (st *runState) ensureQuarantine(dir string) error {
	if st.quarantine != nil {
		return nil
	}
	f, err := os.CreateTemp(dir, "quarantine-*.jsonl")
	if err != nil {
		return err
	}
	st.quarFile = f
	st.quarPath = f.Name()
	st.quarantine = bufio.NewWriterSize(f, 64*1024)
	return nil
}

func (st *runState) closeQuarantine() {
	if st.quarantine != nil {
		_ = st.quarantine.Flush()
	}
	if st.quarFile != nil {
		_ = st.quarFile.Close()
	}
	if st.quarPath != "" && st.quarRows == 0 {
		blob.RemoveTemp(st.quarPath)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// finalize завершает партию: quarantine, ошибки, сверка, публикация.
func (s *Service) finalize(ctx context.Context, st *runState) error {
	st.closeQuarantine()
	quarantineKey := ""
	if st.quarRows > 0 && st.quarPath != "" {
		key := blob.QuarantineKey(st.batch.ScopeKey, st.batch.ID.String())
		sum, size, err := s.s3.PutFile(ctx, s.s3.Quarantine, key, st.quarPath, "application/x-ndjson")
		if err != nil {
			s.log.Error("quarantine upload failed", "batch_id", st.batch.ID, "error", err)
		} else {
			quarantineKey = key
			metrics.BytesTotal.WithLabelValues("quarantine", "out").Add(float64(size))
			if _, err := s.pg.InsertManifest(ctx, pgstore.Manifest{
				BatchID:  st.batch.ID,
				TenantID: st.tenantID,
				Kind:     "quarantine",
				Key:      key,
				SHA256:   sum,
				Rows:     st.quarRows,
				Bytes:    size,
				ScopeKey: st.batch.ScopeKey,
				Meta:     map[string]any{"errors": len(st.errors)},
			}); err != nil {
				s.log.Warn("quarantine manifest write failed", "error", err)
			}
		}
		_ = os.Remove(st.quarPath)
	}
	if len(st.errors) > 0 {
		items := make([]pgstore.ErrorSummary, 0, len(st.errors))
		for code, agg := range st.errors {
			items = append(items, pgstore.ErrorSummary{
				Code:          code,
				Count:         agg.Count,
				SampleRow:     agg.SampleRow,
				SampleReason:  agg.SampleReason,
				QuarantineKey: quarantineKey,
			})
		}
		if err := s.pg.UpsertErrorSummaries(ctx, st.tenantID, st.batch.ID, items, quarantineKey); err != nil {
			s.log.Warn("error summaries write failed", "error", err)
		}
	}

	p := st.progress
	if p.Read != p.Accepted+p.Rejected+p.Duplicate {
		return s.failBatch(ctx, st.batch, &p, "reconcile_mismatch",
			fmt.Sprintf("read=%d accepted=%d rejected=%d duplicate=%d", p.Read, p.Accepted, p.Rejected, p.Duplicate))
	}

	if st.batch.DryRun {
		return s.finalizeDryRun(ctx, st, p)
	}

	// Сверка фактической записи ДО публикации: staging содержит все строки
	// партии, включая дубли внутри партии.
	stagingCount, err := s.ch.StagingCount(ctx, st.batch.ID)
	if err != nil {
		return s.failBatch(ctx, st.batch, &p, "staging_verify_failed", err.Error())
	}
	distinctCount, err := s.ch.StagingDistinctCount(ctx, st.batch.ID)
	if err != nil {
		return s.failBatch(ctx, st.batch, &p, "staging_verify_failed", err.Error())
	}
	if intra := stagingCount - distinctCount; intra > 0 {
		// Дедупликация между chunk'ами одной партии: логический счётчик не
		// должен учитывать такие строки как принятые.
		p.Accepted -= intra
		p.Duplicate += intra
		metrics.DuplicatesTotal.Add(float64(intra))
	}
	if p.Accepted != distinctCount {
		// Партия могла успеть опубликоваться до падения: staging ещё содержит её
		// строки (очистка — асинхронная mutation), а повторный проход видит всё
		// как дубликаты (accepted=0). Если в истории уже ровно столько же
		// уникальных строк, партию считаем опубликованной, а не падаем.
		if historyRows, herr := s.ch.HistoryDistinctCount(ctx, st.batch.ID); herr == nil &&
			historyRows > 0 && historyRows == distinctCount {
			p.Accepted = distinctCount
			s.log.Info("batch already published before failure, finalizing", "batch_id", st.batch.ID,
				"rows", distinctCount)
		} else {
			return s.failBatch(ctx, st.batch, &p, "reconcile_mismatch",
				fmt.Sprintf("accepted=%d but staging has %d distinct rows (staging rows %d)", p.Accepted, distinctCount, stagingCount))
		}
	}

	// Публикуем стадийно: уже выполненные стадии пропускаются, а каждая новая
	// сразу отмечается в PostgreSQL. Так падение между вставками не требует
	// ручного восстановления и не создаёт дублей в реестре.
	stages, serr := s.pg.GetPublishStages(ctx, st.tenantID, st.batch.ID)
	if serr != nil {
		return s.failBatch(ctx, st.batch, &p, "publish_state_failed", serr.Error())
	}
	if !stages.Done() {
		_, err = s.ch.PublishBatch(ctx, st.batch.ID, chstore.PublishOptions{
			Stages: chstore.PublishStages{
				History:  stages.History,
				Registry: stages.Registry,
				Current:  stages.Current,
			},
			OnStage: func(stage string) error {
				return s.pg.MarkPublishStage(ctx, st.tenantID, st.batch.ID, stage)
			},
		})
		if err != nil {
			return s.failBatch(ctx, st.batch, &p, "publish_failed", err.Error())
		}
	} else {
		s.log.Info("publish stages already done, skipping inserts", "batch_id", st.batch.ID)
	}
	historyDistinct, err := s.ch.HistoryDistinctCount(ctx, st.batch.ID)
	if err != nil {
		return s.failBatch(ctx, st.batch, &p, "publish_verify_failed", err.Error())
	}
	if historyDistinct != distinctCount {
		return s.failBatch(ctx, st.batch, &p, "publish_verify_failed",
			fmt.Sprintf("history has %d distinct observations, expected %d", historyDistinct, distinctCount))
	}
	metrics.RowsTotal.WithLabelValues("published").Add(float64(p.Accepted))

	watermark := st.maxObs
	if watermark.IsZero() {
		watermark = time.Now().UTC()
	}
	manifestKey := blob.ManifestKey(st.batch.ScopeKey, st.batch.SourceCode, st.batch.ID.String())
	manifestID, manifestMeta, err := s.uploadManifest(ctx, st, p, watermark, manifestKey, stagingCount, distinctCount)
	if err != nil {
		s.log.Warn("batch manifest upload failed", "batch_id", st.batch.ID, "error", err)
	}

	// Staging очищается ДО того, как партия станет published: статус published
	// означает, что данные уже в истории, реестре и current, а временные строки
	// убраны. Иначе внешняя проверка сразу после published видит «хвост»
	// staging и не может отличить норму от незавершённой уборки.
	if err := s.ch.PurgeStaging(ctx, st.batch.ID); err != nil {
		s.log.Warn("staging purge failed before publish finalize", "batch_id", st.batch.ID, "error", err)
	}

	events := s.publishEvents(st, p, watermark, manifestKey)
	if err := s.pg.FinalizePublish(ctx, st.tenantID, st.batch.ID, watermark, p, st.batch.ScopeKey, manifestID, p.Accepted, events); err != nil {
		return err
	}
	metrics.PublishTotal.WithLabelValues(st.batch.ScopeKind, "published").Inc()
	metrics.ImportDuration.WithLabelValues("published").Observe(time.Since(st.startedAt).Seconds())
	metrics.ImportRowsPerSecond.Observe(domain.RowsPerSecond(p.Read, time.Since(st.startedAt)))

	s.rebuildAggregates(ctx, st)
	_ = stages
	_ = manifestMeta
	s.log.Info("batch published",
		"batch_id", st.batch.ID, "rows_read", p.Read, "accepted", p.Accepted,
		"rejected", p.Rejected, "duplicate", p.Duplicate,
		"watermark", watermark, "duration_s", time.Since(st.startedAt).Seconds(),
		"scope", st.batch.ScopeKey, "source", st.batch.SourceCode, "dry_run", false,
		"manifest", manifestKey)
	return nil
}

// finalizeDryRun фиксирует результат dry-run без записи данных и watermark.
func (s *Service) finalizeDryRun(ctx context.Context, st *runState, p pgstore.Progress) error {
	events := s.publishEvents(st, p, time.Time{}, "")
	if err := s.pg.FinalizeDryRun(ctx, st.tenantID, st.batch.ID, p, events); err != nil {
		return err
	}
	metrics.ImportDuration.WithLabelValues("dry_run").Observe(time.Since(st.startedAt).Seconds())
	s.log.Info("batch dry-run finished", "batch_id", st.batch.ID, "rows_read", p.Read,
		"accepted", p.Accepted, "rejected", p.Rejected, "duplicate", p.Duplicate)
	return nil
}

// cancelBatch завершает партию управляемой отменой. Уже записанные chunk'и
// остаются в staging (невидимы поиску) и не публикуются.
func (s *Service) cancelBatch(ctx context.Context, st *runState) error {
	st.closeQuarantine()
	if st.quarRows > 0 && st.quarPath != "" {
		if _, _, err := s.s3.PutFile(ctx, s.s3.Quarantine,
			blob.QuarantineKey(st.batch.ScopeKey, st.batch.ID.String()), st.quarPath, "application/x-ndjson"); err != nil {
			s.log.Warn("quarantine upload failed on cancel", "error", err)
		}
		_ = os.Remove(st.quarPath)
	}
	events := s.failureEvents(st.batch, "import_cancelled", "import cancelled by operator", false)
	if err := s.pg.CancelBatch(ctx, st.tenantID, st.batch.ID, &st.progress, events); err != nil {
		return err
	}
	s.log.Info("batch cancelled", "batch_id", st.batch.ID, "rows_read", st.progress.Read)
	return nil
}

// failBatch фиксирует окончательную ошибку и публикует события.
func (s *Service) failBatch(ctx context.Context, batch domain.ImportBatch, p *pgstore.Progress, code, detail string) error {
	s.log.Error("import failed", "batch_id", batch.ID, "code", code, "detail", detail)
	events := s.failureEvents(batch, code, detail, true)
	base := context.Background()
	if err := s.pg.FailBatch(base, batch.TenantID, batch.ID, code, detail, p, events); err != nil {
		s.log.Error("failed to persist batch failure", "batch_id", batch.ID, "error", err)
	}
	metrics.Errors.WithLabelValues("import").Inc()
	metrics.ImportDuration.WithLabelValues("failed").Observe(time.Since(batch.CreatedAt).Seconds())
	return fmt.Errorf("import %s: %s: %s", batch.ID, code, detail)
}

func (s *Service) failureEvents(batch domain.ImportBatch, code, detail string, retryable bool) []pgstore.OutboxEvent {
	imported, err := evt.New("market.imported.v1", map[string]any{
		"batch_id": batch.ID.String(),
		"status":   "failed",
	}, evt.WithTenant(batch.TenantID), evt.WithJob(batch.ID))
	if err != nil {
		return nil
	}
	failed, err := evt.New("job.failed.v1", map[string]any{
		"job_id":       batch.ID.String(),
		"failed_type":  "market.import",
		"error_code":   code,
		"error_detail": truncate(detail, 2000),
		"retryable":    retryable,
	}, evt.WithTenant(batch.TenantID), evt.WithJob(batch.ID))
	if err != nil {
		return nil
	}
	return []pgstore.OutboxEvent{
		{Env: imported, Exchange: evt.EventsExchange, RoutingKey: "market.imported.v1"},
		{Env: failed, Exchange: evt.EventsExchange, RoutingKey: "job.failed.v1"},
	}
}

func (s *Service) publishEvents(st *runState, p pgstore.Progress, watermark time.Time, manifestKey string) []pgstore.OutboxEvent {
	imported, err := evt.New("market.imported.v1", map[string]any{
		"batch_id":       st.batch.ID.String(),
		"status":         "published",
		"rows_read":      p.Read,
		"rows_accepted":  p.Accepted,
		"rows_rejected":  p.Rejected,
		"rows_duplicate": p.Duplicate,
		"rows_updated":   p.Updated,
		"watermark_at":   watermark.UTC().Format(time.RFC3339Nano),
		"manifest_key":   manifestKey,
		"dry_run":        st.batch.DryRun,
	}, evt.WithTenant(st.tenantID), evt.WithJob(st.batch.ID))
	if err != nil {
		return nil
	}
	progress, err := evt.New("job.progress.v1", map[string]any{
		"job_id":  st.batch.ID.String(),
		"percent": 100,
		"message": "import published",
	}, evt.WithTenant(st.tenantID), evt.WithJob(st.batch.ID))
	if err != nil {
		return nil
	}
	return []pgstore.OutboxEvent{
		{Env: imported, Exchange: evt.EventsExchange, RoutingKey: "market.imported.v1"},
		{Env: progress, Exchange: evt.EventsExchange, RoutingKey: "job.progress.v1"},
	}
}

// uploadManifest пишет JSON-манифест партии в S3 (машиночитаемая сверка).
func (s *Service) uploadManifest(ctx context.Context, st *runState, p pgstore.Progress,
	watermark time.Time, key string, stagingRows, distinctRows int64) (uuid.UUID, map[string]any, error) {
	manifests, err := s.pg.ListManifests(ctx, st.tenantID, st.batch.ID)
	if err != nil {
		return uuid.Nil, nil, err
	}
	chunks := make([]map[string]any, 0, len(manifests))
	var manifestID uuid.UUID
	for _, m := range manifests {
		if m.Kind == "parquet" {
			chunks = append(chunks, map[string]any{
				"chunk_index":     m.ChunkIndex,
				"key":             m.Key,
				"sha256":          m.SHA256,
				"rows":            m.Rows,
				"bytes":           m.Bytes,
				"min_observed_at": m.MinObservedAt,
				"max_observed_at": m.MaxObservedAt,
			})
			if m.ID != uuid.Nil {
				manifestID = m.ID
			}
		}
	}
	body := map[string]any{
		"batch_id":              st.batch.ID.String(),
		"scope_key":             st.batch.ScopeKey,
		"scope_kind":            st.batch.ScopeKind,
		"source_code":           st.batch.SourceCode,
		"domain":                st.batch.Domain,
		"raw_sha256":            st.batch.RawSHA256,
		"raw_key":               st.batch.RawKey,
		"schema_version":        st.batch.SchemaVersion,
		"normalization_version": normalize.NormalizationVersion,
		"rows_read":             p.Read,
		"rows_accepted":         p.Accepted,
		"rows_rejected":         p.Rejected,
		"rows_duplicate":        p.Duplicate,
		"staging_rows":          stagingRows,
		"distinct_rows":         distinctRows,
		"watermark_at":          watermark.UTC().Format(time.RFC3339Nano),
		"chunks":                chunks,
		"dry_run":               st.batch.DryRun,
		"synthetic":             false,
	}
	raw, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return uuid.Nil, nil, err
	}
	sum, err := s.s3.PutStream(ctx, s.s3.Parquet, key, bytes.NewReader(raw), int64(len(raw)), "application/json")
	if err != nil {
		return uuid.Nil, nil, err
	}
	id, err := s.pg.InsertManifest(ctx, pgstore.Manifest{
		BatchID:  st.batch.ID,
		TenantID: st.tenantID,
		Kind:     "manifest",
		Key:      key,
		SHA256:   sum,
		Rows:     p.Accepted,
		Bytes:    int64(len(raw)),
		ScopeKey: st.batch.ScopeKey,
		Meta:     body,
	})
	if err != nil {
		return uuid.Nil, body, err
	}
	if manifestID == uuid.Nil {
		manifestID = id
	}
	return manifestID, body, nil
}

// rebuildAggregates пересобирает витрины за затронутые месяцы (best-effort:
// ошибка агрегатов не отменяет публикацию, данные в истории уже консистентны).
func (s *Service) rebuildAggregates(ctx context.Context, st *runState) {
	if !s.cfg.AggregatesEnabled || len(st.monthSet) == 0 {
		return
	}
	months := make([]time.Time, 0, len(st.monthSet))
	for _, m := range st.monthSet {
		months = append(months, m)
	}
	if len(months) > 24 {
		months = months[:24]
	}
	for _, m := range months {
		if _, err := s.ch.RebuildAggregates(ctx, st.batch.ScopeKey, m); err != nil {
			s.log.Warn("aggregate rebuild failed", "scope", st.batch.ScopeKey, "month", m.Format("2006-01"), "error", err)
		}
		// Срезы пересобираются по месяцам и на больших объёмах заметно дороже
		// самого импорта (6 срезов × месяцы партии). На массовых загрузках их
		// выключают и строят разово: scripts/market-aggregates-backfill.sh.
		if s.cfg.DimensionsEnabled {
			if _, err := s.ch.RebuildDimensions(ctx, st.batch.ScopeKey, m); err != nil {
				s.log.Warn("dimension rebuild failed", "scope", st.batch.ScopeKey, "month", m.Format("2006-01"), "error", err)
			}
		}
	}
}

func (s *Service) loadGeoIndex(ctx context.Context) normalize.GeoResolver {
	idx, err := s.pg.LoadGeoIndex(ctx, s.log)
	if err != nil {
		s.log.Warn("geo reference unavailable, importing without enrichment", "error", err)
		return nil
	}
	if !s.cfg.ReverseGeocode {
		// Оставляем только прямое сопоставление по коду/названию.
		return idx
	}
	return idx
}

// ReplayBatch — повторное проигрывание партии из Parquet-манифестов в
// ClickHouse (например, после восстановления из backup или при переезде).
// Реализовано отдельной подкомандой `replay`; здесь — проверка предусловий.
func (s *Service) ReplayBatch(ctx context.Context, tenantID, batchID uuid.UUID) error {
	batch, err := s.pg.GetBatch(ctx, tenantID, batchID)
	if err != nil {
		return err
	}
	epoch, err := s.pg.ForceLease(ctx, tenantID, batchID, s.workerID, s.cfg.LeaseTTL)
	if err != nil {
		return err
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.pg.ReleaseLease(releaseCtx, tenantID, batchID, s.workerID, epoch)
	}()
	manifests, err := s.pg.ListManifests(ctx, tenantID, batchID)
	if err != nil {
		return err
	}
	if len(manifests) == 0 {
		return fmt.Errorf("batch %s has no manifests to replay", batchID)
	}
	st := &runState{tenantID: tenantID, batch: batch, monthSet: map[string]time.Time{}}
	var total int64
	for _, m := range manifests {
		if m.Kind != "parquet" {
			continue
		}
		path, _, err := s.s3.DownloadToTemp(ctx, s.s3.Parquet, m.Key, ".parquet")
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			blob.RemoveTemp(path)
			return err
		}
		rd := parquetx.NewReader(f)
		buf := make([]parquetx.Row, 4096)
		var chunkObs []domain.Observation
		for {
			n, rerr := rd.Read(buf)
			for i := 0; i < n; i++ {
				o := parquetx.FromRow(buf[i])
				o.BatchID = batch.ID
				o.TenantID = tenantID
				month := time.Date(o.ObservedAt.Year(), o.ObservedAt.Month(), 1, 0, 0, 0, 0, time.UTC)
				st.monthSet[month.Format("2006-01")] = month
				chunkObs = append(chunkObs, o)
			}
			if rerr == io.EOF || n == 0 {
				break
			}
			if rerr != nil {
				_ = rd.Close()
				_ = f.Close()
				blob.RemoveTemp(path)
				return fmt.Errorf("read parquet chunk %s: %w", m.Key, rerr)
			}
		}
		_ = rd.Close()
		_ = f.Close()
		blob.RemoveTemp(path)
		// Replay не должен физически дублировать уже опубликованные
		// наблюдения: известные observation_id с тем же payload пропускаем
		// (логическая идентичность сохраняется, история не растёт).
		if len(chunkObs) > 0 {
			ids := make([]string, len(chunkObs))
			for i := range chunkObs {
				ids[i] = chunkObs[i].ObservationID
			}
			if existing, xerr := s.ch.ExistingObservations(ctx, ids); xerr == nil {
				kept := chunkObs[:0]
				for _, o := range chunkObs {
					if _, ok := existing[o.ObservationID]; ok {
						continue
					}
					kept = append(kept, o)
				}
				chunkObs = kept
			} else {
				s.log.Warn("replay dedup lookup failed", "error", xerr)
			}
		}
		if len(chunkObs) == 0 {
			continue
		}
		if _, err := s.ch.InsertStaging(ctx, batch.ID, m.ChunkIndex, chunkObs, s.cfg.CHInsertBatchRows); err != nil {
			return err
		}
		if err := s.pg.SaveCheckpoint(ctx, tenantID, batchID, s.workerID, epoch, pgstore.Checkpoint{
			BatchID: batchID, ChunkIndex: m.ChunkIndex, Rows: int64(len(chunkObs)),
			ParquetKey: m.Key, ParquetSHA: m.SHA256, Status: "inserted",
			MinObserved: m.MinObservedAt, MaxObserved: m.MaxObservedAt,
		}); err != nil {
			return err
		}
		total += int64(len(chunkObs))
	}
	if _, err := s.ch.PublishBatch(ctx, batch.ID, chstore.PublishOptions{}); err != nil {
		return err
	}
	st.progress = pgstore.Progress{Read: total, Accepted: total}
	watermark := time.Now().UTC()
	if m, ok, err := s.ch.PublishScopeWatermarkTime(ctx, batch.ID); err == nil && ok {
		watermark = m
	}
	if err := s.pg.FinalizePublish(ctx, tenantID, batchID, watermark, st.progress, batch.ScopeKey, uuid.Nil, total, nil); err != nil {
		return err
	}
	if err := s.ch.PurgeStaging(ctx, batch.ID); err != nil {
		s.log.Warn("staging purge after replay failed", "error", err)
	}
	s.rebuildAggregates(ctx, st)
	s.log.Info("batch replayed from parquet", "batch_id", batchID, "rows", total, "watermark", watermark)
	return nil
}
