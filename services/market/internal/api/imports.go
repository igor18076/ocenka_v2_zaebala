package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"ocenka/libs/go/httpx"
	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/ingest"
)

// importBatchDTO — ответ по партии (совместим с ImportBatch в core.v1.yaml,
// плюс служебные поля).
type importBatchDTO struct {
	ID             string  `json:"id"`
	SourceCode     string  `json:"source_code"`
	Domain         string  `json:"domain"`
	Scope          string  `json:"scope"`
	ScopeKey       string  `json:"scope_key"`
	Status         string  `json:"status"`
	DryRun         bool    `json:"dry_run"`
	IdempotencyKey string  `json:"idempotency_key"`
	RowsRead       int64   `json:"rows_read"`
	RowsAccepted   int64   `json:"rows_accepted"`
	RowsRejected   int64   `json:"rows_rejected"`
	RowsDuplicate  int64   `json:"rows_duplicate"`
	RowsUpdated    int64   `json:"rows_updated"`
	RawSHA256      *string `json:"raw_sha256"`
	RawBytes       int64   `json:"raw_bytes"`
	Format         string  `json:"format"`
	Encoding       string  `json:"encoding"`
	Delimiter      string  `json:"delimiter"`
	ErrorCode      string  `json:"error_code,omitempty"`
	ErrorDetail    string  `json:"error_detail,omitempty"`
	WatermarkAt    *string `json:"watermark_at"`
	CreatedAt      string  `json:"created_at"`
	StartedAt      *string `json:"started_at"`
	FinishedAt     *string `json:"finished_at"`
	Replay         bool    `json:"idempotent_replay,omitempty"`
}

func batchDTO(b domain.ImportBatch) importBatchDTO {
	dto := importBatchDTO{
		ID:             b.ID.String(),
		SourceCode:     b.SourceCode,
		Domain:         b.Domain,
		Scope:          b.ScopeKind,
		ScopeKey:       b.ScopeKey,
		Status:         b.Status,
		DryRun:         b.DryRun,
		IdempotencyKey: b.IdempotencyKey,
		RowsRead:       b.RowsRead,
		RowsAccepted:   b.RowsAccepted,
		RowsRejected:   b.RowsRejected,
		RowsDuplicate:  b.RowsDuplicate,
		RowsUpdated:    b.RowsUpdated,
		RawBytes:       b.RawBytes,
		Format:         b.Format,
		Encoding:       b.Encoding,
		Delimiter:      b.Delimiter,
		ErrorCode:      b.ErrorCode,
		ErrorDetail:    b.ErrorDetail,
		WatermarkAt:    jsonTimePtr(b.WatermarkAt),
		CreatedAt:      jsonTime(b.CreatedAt),
		StartedAt:      jsonTimePtr(b.StartedAt),
		FinishedAt:     jsonTimePtr(b.FinishedAt),
	}
	if b.RawSHA256 != "" {
		dto.RawSHA256 = strPtr(b.RawSHA256)
	}
	return dto
}

// handleCreateImport принимает файл через multipart и ставит партию в очередь.
//
// Файл не читается в память: часть multipart потоково пишется во временный файл
// (лимит MARKET_MAX_UPLOAD_BYTES), checksum считается при записи.
func (a *API) handleCreateImport(w http.ResponseWriter, r *http.Request) {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(ct), "multipart/form-data") {
		httpx.WriteError(w, r, httpx.BadRequest("multipart_required", "Content-Type must be multipart/form-data"))
		return
	}
	idemKey := strings.TrimSpace(r.Header.Get("X-Idempotency-Key"))
	if idemKey == "" {
		httpx.WriteError(w, r, httpx.BadRequest("idempotency_key_required",
			"X-Idempotency-Key header is required for import creation"))
		return
	}
	overhead := int64(16 << 20)
	r.Body = http.MaxBytesReader(w, r.Body, a.Cfg.MaxUploadBytes+overhead)
	mr, err := r.MultipartReader()
	if err != nil {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_multipart", err.Error()))
		return
	}
	fields := map[string]string{}
	var (
		filePath string
		fileName string
		fileSize int64
		fileSHA  string
		fileSeen bool
	)
	defer func() {
		if filePath != "" {
			_ = os.Remove(filePath)
		}
	}()
	for {
		part, perr := mr.NextPart()
		if errors.Is(perr, io.EOF) {
			break
		}
		if perr != nil {
			if strings.Contains(perr.Error(), "request body too large") {
				httpx.WriteError(w, r, httpx.New(http.StatusRequestEntityTooLarge, "body_too_large", "upload exceeds limit"))
				return
			}
			httpx.WriteError(w, r, httpx.BadRequest("invalid_multipart", perr.Error()))
			return
		}
		name := part.FormName()
		if name == "file" {
			if fileSeen {
				_ = part.Close()
				httpx.WriteError(w, r, httpx.BadRequest("multiple_files", "exactly one file part is allowed"))
				return
			}
			fileSeen = true
			fileName = part.FileName()
			filePath, fileSHA, fileSize, err = a.spoolPart(part)
			_ = part.Close()
			if err != nil {
				if errors.Is(err, ingest.ErrUploadTooLarge) {
					httpx.WriteError(w, r, httpx.New(http.StatusRequestEntityTooLarge, "upload_too_large",
						"file exceeds MARKET_MAX_UPLOAD_BYTES"))
					return
				}
				// Причина 5xx должна попадать в лог: иначе клиент видит только
				// internal_error, а диагностика невозможна.
				a.Log.Error("import spool failed", "error", err, "file", fileName, "temp_dir", a.Cfg.TempDir)
				httpx.WriteError(w, r, httpx.Internal(err))
				return
			}
			continue
		}
		buf, rerr := io.ReadAll(io.LimitReader(part, 64*1024))
		_ = part.Close()
		if rerr != nil {
			httpx.WriteError(w, r, httpx.BadRequest("invalid_multipart", "cannot read form field"))
			return
		}
		fields[name] = strings.TrimSpace(string(buf))
	}
	if !fileSeen {
		httpx.WriteError(w, r, httpx.BadRequest("file_required", "multipart part \"file\" is required"))
		return
	}
	for key := range fields {
		if _, forbidden := forbiddenScopeKeys[strings.ToLower(key)]; forbidden {
			httpx.WriteError(w, r, scopeInjectionError())
			return
		}
	}
	sourceCode := fields["source_code"]
	if sourceCode == "" {
		httpx.WriteError(w, r, httpx.BadRequest("source_code_required", "form field source_code is required"))
		return
	}
	domainName := fields["domain"]
	if domainName == "" {
		domainName = domain.DomainRealEstate
	}
	scopeValue := fields["scope"]
	sc, serr := a.scopeForRequest(r, scopeValue)
	if serr != nil {
		writeErr(w, r, serr)
		return
	}
	columns := map[string]string{}
	if raw := fields["columns"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &columns); err != nil {
			httpx.WriteError(w, r, httpx.BadRequest("invalid_columns", "columns must be a JSON object canonical→header"))
			return
		}
	}
	skipRows, _ := strconv.Atoi(fields["skip_rows"])
	hasHeader := true
	if raw := strings.ToLower(fields["has_header"]); raw == "false" || raw == "0" {
		hasHeader = false
	}
	dryRun := strings.EqualFold(fields["dry_run"], "true") || fields["dry_run"] == "1"
	schemaVersion, _ := strconv.Atoi(fields["schema_version"])

	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	res, err := a.Ingest.Submit(ctx, ingest.SubmitRequest{
		TenantID:       p.TenantID,
		ActorID:        p.ActorID,
		Scope:          sc,
		SourceCode:     sourceCode,
		SourceName:     fields["source_name"],
		Domain:         domainName,
		ObjectRef:      fields["object_ref"],
		SchemaVersion:  schemaVersion,
		DryRun:         dryRun,
		IdempotencyKey: idemKey,
		Filename:       fileName,
		Delimiter:      fields["delimiter"],
		Encoding:       fields["encoding"],
		Columns:        columns,
		SkipRows:       skipRows,
		HasHeader:      hasHeader,
		TempPath:       filePath,
		SHA256:         fileSHA,
		Size:           fileSize,
	})
	if err != nil {
		a.Deps.Log.Error("import submit failed", "error", err, "request_id", p.RequestID)
		writeErr(w, r, err)
		return
	}
	dto := batchDTO(res.Batch)
	dto.Replay = res.Replay
	status := http.StatusAccepted
	if res.Replay {
		status = http.StatusOK
	}
	httpx.JSON(w, status, dto)
}

// spoolPart потоково сохраняет часть multipart в temp-файл.
func (a *API) spoolPart(r io.Reader) (string, string, int64, error) {
	f, err := os.CreateTemp(a.Cfg.TempDir, "upload-*")
	if err != nil {
		return "", "", 0, err
	}
	path := f.Name()
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, a.Cfg.MaxUploadBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(path)
		return "", "", 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return "", "", 0, closeErr
	}
	if n > a.Cfg.MaxUploadBytes {
		_ = os.Remove(path)
		return "", "", 0, ingest.ErrUploadTooLarge
	}
	if n == 0 {
		_ = os.Remove(path)
		return "", "", 0, fmt.Errorf("uploaded file is empty")
	}
	return path, hex.EncodeToString(h.Sum(nil)), n, nil
}

func (a *API) handleListImports(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	limit := parseLimit(r, 50, 200)
	items, err := a.PG.ListBatches(ctx, p.TenantID, limit)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := make([]importBatchDTO, 0, len(items))
	for _, b := range items {
		out = append(out, batchDTO(b))
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": out, "limit": limit})
}

func (a *API) handleGetImport(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	b, err := a.PG.GetBatch(ctx, p.TenantID, id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, batchDTO(b))
}

func (a *API) handleCancelImport(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	b, err := a.PG.GetBatch(ctx, p.TenantID, id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	switch b.Status {
	case domain.BatchPublished:
		httpx.WriteError(w, r, httpx.Conflict("batch_published", "published batch cannot be cancelled"))
		return
	case domain.BatchCancelled:
		httpx.JSON(w, http.StatusAccepted, map[string]any{"batch_id": id.String(), "status": domain.BatchCancelled})
		return
	}
	if err := a.PG.RequestCancel(ctx, p.TenantID, id); err != nil {
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusAccepted, map[string]any{
		"batch_id": id.String(), "status": "cancel_requested",
		"note": "worker stops at the next chunk boundary; already written staging rows stay unpublished",
	})
}

func (a *API) handleResumeImport(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	b, err := a.PG.GetBatch(ctx, p.TenantID, id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	switch b.Status {
	case domain.BatchPublished:
		httpx.WriteError(w, r, httpx.Conflict("batch_published", "batch is already published"))
		return
	case domain.BatchRunning, domain.BatchQueued, domain.BatchNormalizing, domain.BatchWriting:
		httpx.WriteError(w, r, httpx.Conflict("batch_active", "batch is already being processed"))
		return
	}
	if err := a.PG.Requeue(ctx, p.TenantID, id); err != nil {
		writeErr(w, r, err)
		return
	}
	if err := a.Ingest.Enqueue(ctx, p.TenantID, id, true); err != nil {
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusAccepted, map[string]any{
		"batch_id": id.String(), "status": "queued", "resume": true,
	})
}

func (a *API) handleImportErrors(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	limit := parseLimit(r, 100, 500)
	items, err := a.PG.ListErrorSummaries(ctx, p.TenantID, id, limit)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit})
}

func (a *API) handleImportManifest(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		writeErr(w, r, err)
		return
	}
	p := principal(r)
	ctx, cancel := a.queryContext(r)
	defer cancel()
	b, err := a.PG.GetBatch(ctx, p.TenantID, id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	manifests, err := a.PG.ListManifests(ctx, p.TenantID, id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(manifests))
	for _, m := range manifests {
		item := map[string]any{
			"kind":        m.Kind,
			"chunk_index": m.ChunkIndex,
			"key":         m.Key,
			"sha256":      m.SHA256,
			"rows":        m.Rows,
			"bytes":       m.Bytes,
			"scope_key":   m.ScopeKey,
			"created_at":  jsonTime(m.CreatedAt),
			"meta":        m.Meta,
		}
		if m.MinObservedAt != nil {
			item["min_observed_at"] = jsonTime(*m.MinObservedAt)
		}
		if m.MaxObservedAt != nil {
			item["max_observed_at"] = jsonTime(*m.MaxObservedAt)
		}
		items = append(items, item)
	}
	// Ссылка на оригинал — короткоживущая (≤ 5 минут), только после проверки прав.
	rawURL := ""
	if b.RawBucket != "" && b.RawKey != "" {
		if u, perr := a.S3.PresignGet(ctx, b.RawBucket, b.RawKey, 5*time.Minute); perr == nil {
			rawURL = u
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"batch":                   batchDTO(b),
		"items":                   items,
		"raw_url":                 nullIfEmpty(rawURL),
		"raw_presign_ttl_seconds": 300,
	})
}
