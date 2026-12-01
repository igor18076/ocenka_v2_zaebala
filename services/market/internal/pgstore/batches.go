package pgstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/evt"
	"ocenka/services/market/internal/domain"
)

// SourceConfigInput — параметры регистрации источника.
type SourceConfigInput struct {
	TenantID    uuid.UUID
	Code        string
	Name        string
	Kind        string
	Domain      string
	ScopeKind   string
	LicenseNote string
	ParseConfig map[string]any
}

// EnsureSource создаёт источник или обновляет его описание. Источник — это
// конфигурация адаптера (разделитель, кодировка, колонки), а не данные рынка.
func (s *Store) EnsureSource(ctx context.Context, in SourceConfigInput) (uuid.UUID, error) {
	if in.Kind == "" {
		in.Kind = "csv"
	}
	if in.Domain == "" {
		in.Domain = domain.DomainRealEstate
	}
	if in.ScopeKind == "" {
		in.ScopeKind = domain.ScopeKindTenant
	}
	if in.ParseConfig == nil {
		in.ParseConfig = map[string]any{}
	}
	body, err := json.Marshal(in.ParseConfig)
	if err != nil {
		return uuid.Nil, fmt.Errorf("marshal parse config: %w", err)
	}
	var id uuid.UUID
	err = s.withTenant(ctx, in.TenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			INSERT INTO market_sources
				(tenant_id, code, name, kind, domain, scope_kind, license_note, parse_config)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (tenant_id, code) DO UPDATE
			SET name = EXCLUDED.name,
			    kind = EXCLUDED.kind,
			    domain = EXCLUDED.domain,
			    scope_kind = EXCLUDED.scope_kind,
			    license_note = EXCLUDED.license_note,
			    parse_config = EXCLUDED.parse_config,
			    updated_at = now()
			RETURNING id`,
			in.TenantID, in.Code, in.Name, in.Kind, in.Domain, in.ScopeKind, in.LicenseNote, string(body),
		).Scan(&id)
	})
	if err != nil {
		return uuid.Nil, mapErr(err, "ensure source")
	}
	return id, nil
}

// GetSource возвращает конфигурацию источника по коду.
func (s *Store) GetSource(ctx context.Context, tenantID uuid.UUID, code string) (domain.SourceConfig, error) {
	var (
		out   domain.SourceConfig
		cfg   []byte
		scope string
	)
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, code, name, kind, domain, scope_kind, license_note, parse_config
			FROM market_sources
			WHERE tenant_id = $1 AND code = $2`,
			tenantID, code,
		).Scan(&out.SourceID, &out.Code, &out.Name, &out.Kind, &out.Domain, &scope, &out.LicenseNote, &cfg)
	})
	if err != nil {
		return domain.SourceConfig{}, mapErr(err, "get source")
	}
	out.Scope = scope
	out.TenantID = tenantID
	out.HasHeader = true
	if len(cfg) > 0 {
		var parsed struct {
			Delimiter string            `json:"delimiter"`
			Encoding  string            `json:"encoding"`
			Columns   map[string]string `json:"columns"`
			SkipRows  int               `json:"skip_rows"`
			HasHeader *bool             `json:"has_header"`
		}
		if err := json.Unmarshal(cfg, &parsed); err == nil {
			out.Delimiter = parsed.Delimiter
			out.Encoding = parsed.Encoding
			out.Columns = parsed.Columns
			out.SkipRows = parsed.SkipRows
			if parsed.HasHeader != nil {
				out.HasHeader = *parsed.HasHeader
			}
		}
	}
	return out, nil
}

// CreateBatchParams — создание партии.
type CreateBatchParams struct {
	TenantID       uuid.UUID
	ScopeKey       string
	ScopeKind      string
	SourceID       uuid.UUID
	Domain         string
	ObjectRef      string
	SchemaVersion  int
	AdapterVersion int
	IdempotencyKey string
	DryRun         bool
	CreatedBy      uuid.UUID
}

// CreateBatch создаёт партию идемпотентно по (tenant_id, idempotency_key).
// Возвращает created=false, если партия с таким ключом уже существует.
func (s *Store) CreateBatch(ctx context.Context, p CreateBatchParams) (uuid.UUID, bool, error) {
	if p.SchemaVersion <= 0 {
		p.SchemaVersion = 1
	}
	if p.AdapterVersion <= 0 {
		p.AdapterVersion = 1
	}
	if p.IdempotencyKey == "" {
		return uuid.Nil, false, fmt.Errorf("idempotency key is required")
	}
	var created bool
	var id uuid.UUID
	err := s.withTenant(ctx, p.TenantID.String(), p.CreatedBy.String(), func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			INSERT INTO import_batches
				(tenant_id, scope_key, scope_kind, source_id, domain, object_ref,
				 schema_version, adapter_version, idempotency_key, dry_run, status, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'queued', $11)
			ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
			RETURNING id`,
			p.TenantID, p.ScopeKey, p.ScopeKind, p.SourceID, p.Domain, p.ObjectRef,
			p.SchemaVersion, p.AdapterVersion, p.IdempotencyKey, p.DryRun, p.CreatedBy,
		).Scan(&id)
		if err == nil {
			created = true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return tx.QueryRow(ctx, `
			SELECT id FROM import_batches WHERE tenant_id = $1 AND idempotency_key = $2`,
			p.TenantID, p.IdempotencyKey).Scan(&id)
	})
	if err != nil {
		return uuid.Nil, false, mapErr(err, "create batch")
	}
	return id, created, nil
}

const batchSelect = `
	SELECT b.id, b.tenant_id, b.scope_key, b.scope_kind, b.source_id, s.code, b.domain,
	       b.object_ref, b.schema_version, b.adapter_version, b.status, b.idempotency_key,
	       b.dry_run, b.raw_bucket, b.raw_key, b.raw_sha256, b.raw_bytes, b.format,
	       b.encoding, b.delimiter, b.rows_read, b.rows_accepted, b.rows_rejected,
	       b.rows_duplicate, b.rows_updated, b.error_summary, b.error_code, b.error_detail,
	       b.watermark_at, b.lease_owner, b.lease_epoch, b.lease_expires_at,
	       b.created_at, b.started_at, b.finished_at, b.cancel_requested
	FROM import_batches b
	JOIN market_sources s ON s.id = b.source_id`

func scanBatch(row pgx.Row) (domain.ImportBatch, error) {
	var (
		b         domain.ImportBatch
		summary   []byte
		cancelReq bool
	)
	err := row.Scan(
		&b.ID, &b.TenantID, &b.ScopeKey, &b.ScopeKind, &b.SourceID, &b.SourceCode, &b.Domain,
		&b.ObjectRef, &b.SchemaVersion, &b.AdapterVersion, &b.Status, &b.IdempotencyKey,
		&b.DryRun, &b.RawBucket, &b.RawKey, &b.RawSHA256, &b.RawBytes, &b.Format,
		&b.Encoding, &b.Delimiter, &b.RowsRead, &b.RowsAccepted, &b.RowsRejected,
		&b.RowsDuplicate, &b.RowsUpdated, &summary, &b.ErrorCode, &b.ErrorDetail,
		&b.WatermarkAt, &b.LeaseOwner, &b.LeaseEpoch, &b.LeaseExpiresAt,
		&b.CreatedAt, &b.StartedAt, &b.FinishedAt, &cancelReq,
	)
	if err != nil {
		return domain.ImportBatch{}, err
	}
	b.ErrorSummary = map[string]any{}
	if len(summary) > 0 {
		_ = json.Unmarshal(summary, &b.ErrorSummary)
	}
	if cancelReq {
		b.ErrorSummary["cancel_requested"] = true
	}
	return b, nil
}

// GetBatch возвращает партию.
func (s *Store) GetBatch(ctx context.Context, tenantID, id uuid.UUID) (domain.ImportBatch, error) {
	var out domain.ImportBatch
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(ctx, batchSelect+` WHERE b.tenant_id = $1 AND b.id = $2`, tenantID, id)
		b, err := scanBatch(row)
		if err != nil {
			return err
		}
		out = b
		return nil
	})
	if err != nil {
		return domain.ImportBatch{}, mapErr(err, "get batch")
	}
	return out, nil
}

// ListBatches возвращает последние партии арендатора.
func (s *Store) ListBatches(ctx context.Context, tenantID uuid.UUID, limit int) ([]domain.ImportBatch, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []domain.ImportBatch
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, batchSelect+`
			WHERE b.tenant_id = $1 ORDER BY b.created_at DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			b, err := scanBatch(rows)
			if err != nil {
				return err
			}
			out = append(out, b)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, mapErr(err, "list batches")
	}
	return out, nil
}

// FindBatchByChecksum находит незавершённую или опубликованную партию с тем же
// содержимым файла: повторная загрузка того же файла не создаёт дублей.
func (s *Store) FindBatchByChecksum(ctx context.Context, tenantID, sourceID uuid.UUID, sha256 string) (*domain.ImportBatch, error) {
	if sha256 == "" {
		return nil, nil
	}
	var found *domain.ImportBatch
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(ctx, batchSelect+`
			WHERE b.tenant_id = $1 AND b.source_id = $2 AND b.raw_sha256 = $3
			  AND b.status IN ('queued', 'running', 'normalizing', 'writing', 'published')
			ORDER BY b.created_at DESC LIMIT 1`, tenantID, sourceID, sha256)
		b, err := scanBatch(row)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = &b
		return nil
	})
	if err != nil {
		return nil, mapErr(err, "find batch by checksum")
	}
	return found, nil
}

// SetRaw фиксирует параметры загруженного оригинала.
func (s *Store) SetRaw(ctx context.Context, tenantID, batchID uuid.UUID, bucket, key, sha256 string, size int64, format, encoding, delimiter string) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET raw_bucket = $3, raw_key = $4, raw_sha256 = $5, raw_bytes = $6,
			    format = $7, encoding = $8, delimiter = $9
			WHERE tenant_id = $1 AND id = $2`,
			tenantID, batchID, bucket, key, sha256, size, format, encoding, delimiter)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
	return mapErr(err, "set raw")
}

// MarkRunning переводит партию в running и фиксирует started_at.
func (s *Store) MarkRunning(ctx context.Context, tenantID, batchID uuid.UUID) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET status = 'running', started_at = COALESCE(started_at, now()), finished_at = NULL
			WHERE tenant_id = $1 AND id = $2 AND status IN ('queued', 'running', 'normalizing', 'writing', 'failed')`,
			tenantID, batchID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("batch %s is not resumable", batchID)
		}
		return nil
	})
	return mapErr(err, "mark running")
}

// SetStatus меняет статус партии.
func (s *Store) SetStatus(ctx context.Context, tenantID, batchID uuid.UUID, status, code, detail string) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET status = $3, error_code = $4, error_detail = $5,
			    finished_at = CASE WHEN $3 IN ('published', 'failed', 'cancelled') THEN now() ELSE finished_at END
			WHERE tenant_id = $1 AND id = $2`,
			tenantID, batchID, status, code, detail)
		return err
	})
	return mapErr(err, "set status")
}

// RequestCancel помечает партию отменяемой. Worker увидит флаг на следующей
// границе chunk'а и завершит её как cancelled, сохранив уже записанные данные.
func (s *Store) RequestCancel(ctx context.Context, tenantID, batchID uuid.UUID) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET cancel_requested = true,
			    status = CASE WHEN status IN ('queued', 'failed') THEN 'cancelled' ELSE status END,
			    finished_at = CASE WHEN status IN ('queued', 'failed') THEN now() ELSE finished_at END
			WHERE tenant_id = $1 AND id = $2 AND status NOT IN ('published', 'cancelled')`,
			tenantID, batchID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("batch %s is already finished", batchID)
		}
		return nil
	})
	return mapErr(err, "request cancel")
}

// CancelRequested сообщает, запрошена ли отмена.
func (s *Store) CancelRequested(ctx context.Context, tenantID, batchID uuid.UUID) (bool, error) {
	var cancel bool
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT cancel_requested FROM import_batches WHERE tenant_id = $1 AND id = $2`,
			tenantID, batchID).Scan(&cancel)
	})
	return cancel, mapErr(err, "cancel requested")
}

// Requeue возвращает партию в очередь для resume после сбоя.
func (s *Store) Requeue(ctx context.Context, tenantID, batchID uuid.UUID) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET status = 'queued', cancel_requested = false, error_code = '', error_detail = '',
			    lease_owner = '', lease_expires_at = NULL, finished_at = NULL
			WHERE tenant_id = $1 AND id = $2 AND status IN ('failed', 'cancelled', 'quarantined')`,
			tenantID, batchID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("batch %s cannot be requeued (already published or running)", batchID)
		}
		return nil
	})
	return mapErr(err, "requeue batch")
}

// AcquireLease берёт lease на партию и увеличивает fencing-эпоху.
func (s *Store) AcquireLease(ctx context.Context, tenantID, batchID uuid.UUID, owner string, ttl time.Duration) (int64, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	var epoch int64
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			UPDATE import_batches
			SET lease_owner = $3, lease_epoch = lease_epoch + 1,
			    lease_expires_at = now() + make_interval(secs => $4)
			WHERE tenant_id = $1 AND id = $2
			  AND status IN ('queued', 'running', 'normalizing', 'writing')
			  AND (lease_owner = '' OR lease_owner = $3 OR lease_expires_at IS NULL OR lease_expires_at < now())
			RETURNING lease_epoch`,
			tenantID, batchID, owner, ttl.Seconds()).Scan(&epoch)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLeaseLost
		}
		return err
	})
	if err != nil {
		return 0, mapErr(err, "acquire lease")
	}
	return epoch, nil
}

// ForceLease берёт lease независимо от статуса партии. Используется только
// административным replay (восстановление опубликованной партии из Parquet):
// обычный импорт не может перехватить опубликованную/чужую партию.
func (s *Store) ForceLease(ctx context.Context, tenantID, batchID uuid.UUID, owner string, ttl time.Duration) (int64, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	var epoch int64
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			UPDATE import_batches
			SET lease_owner = $3, lease_epoch = lease_epoch + 1,
			    lease_expires_at = now() + make_interval(secs => $4)
			WHERE tenant_id = $1 AND id = $2
			RETURNING lease_epoch`,
			tenantID, batchID, owner, ttl.Seconds()).Scan(&epoch)
	})
	if err != nil {
		return 0, mapErr(err, "force lease")
	}
	return epoch, nil
}

// RenewLease продлевает lease только владельцу.
func (s *Store) RenewLease(ctx context.Context, tenantID, batchID uuid.UUID, owner string, epoch int64, ttl time.Duration) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET lease_expires_at = now() + make_interval(secs => $5)
			WHERE tenant_id = $1 AND id = $2 AND lease_owner = $3 AND lease_epoch = $4`,
			tenantID, batchID, owner, epoch, ttl.Seconds())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrLeaseLost
		}
		return nil
	})
	return mapErr(err, "renew lease")
}

// ReleaseLease освобождает lease.
func (s *Store) ReleaseLease(ctx context.Context, tenantID, batchID uuid.UUID, owner string, epoch int64) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET lease_owner = '', lease_expires_at = NULL
			WHERE tenant_id = $1 AND id = $2 AND lease_owner = $3 AND lease_epoch = $4`,
			tenantID, batchID, owner, epoch)
		return err
	})
	return mapErr(err, "release lease")
}

// Progress — счётчики сверки.
type Progress struct {
	Read      int64
	Accepted  int64
	Rejected  int64
	Duplicate int64
	Updated   int64
	Status    string
}

// UpdateProgress пишет счётчики под fencing-контролем: устаревший worker не
// может перезаписать прогресс более нового.
func (s *Store) UpdateProgress(ctx context.Context, tenantID, batchID uuid.UUID, owner string, epoch int64, p Progress) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET rows_read = $5, rows_accepted = $6, rows_rejected = $7,
			    rows_duplicate = $8, rows_updated = $9, status = $10
			WHERE tenant_id = $1 AND id = $2 AND lease_owner = $3 AND lease_epoch = $4`,
			tenantID, batchID, owner, epoch, p.Read, p.Accepted, p.Rejected, p.Duplicate, p.Updated, p.Status)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrLeaseLost
		}
		return nil
	})
	return mapErr(err, "update progress")
}

// SetPublished фиксирует публикацию партии и watermark.
func (s *Store) SetPublished(ctx context.Context, tenantID, batchID uuid.UUID, watermark time.Time, p Progress) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET status = 'published', watermark_at = $3, finished_at = now(),
			    rows_read = $4, rows_accepted = $5, rows_rejected = $6,
			    rows_duplicate = $7, rows_updated = $8,
			    error_code = '', error_detail = '', lease_owner = '', lease_expires_at = NULL
			WHERE tenant_id = $1 AND id = $2`,
			tenantID, batchID, watermark, p.Read, p.Accepted, p.Rejected, p.Duplicate, p.Updated)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
	return mapErr(err, "set published")
}

// Checkpoint — завершённый chunk партии.
type Checkpoint struct {
	ID          int64
	BatchID     uuid.UUID
	ChunkIndex  int
	OffsetBytes int64
	Rows        int64
	ParquetKey  string
	ParquetSHA  string
	MinObserved *time.Time
	MaxObserved *time.Time
	Status      string
}

// SaveCheckpoint пишет checkpoint chunk'а (upsert: повтор chunk'а после сбоя
// перезаписывает запись, а не создаёт вторую).
func (s *Store) SaveCheckpoint(ctx context.Context, tenantID, batchID uuid.UUID, owner string, epoch int64, c Checkpoint) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		var leaseOK bool
		if err := tx.QueryRow(ctx, `
			SELECT lease_owner = $3 AND lease_epoch = $4 FROM import_batches WHERE tenant_id = $1 AND id = $2`,
			tenantID, batchID, owner, epoch).Scan(&leaseOK); err != nil {
			return err
		}
		if !leaseOK {
			return ErrLeaseLost
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO batch_checkpoints
				(batch_id, tenant_id, chunk_index, offset_bytes, rows, parquet_key, parquet_sha256,
				 min_observed_at, max_observed_at, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (batch_id, chunk_index) DO UPDATE
			SET offset_bytes = EXCLUDED.offset_bytes, rows = EXCLUDED.rows,
			    parquet_key = EXCLUDED.parquet_key, parquet_sha256 = EXCLUDED.parquet_sha256,
			    min_observed_at = EXCLUDED.min_observed_at, max_observed_at = EXCLUDED.max_observed_at,
			    status = EXCLUDED.status, updated_at = now()`,
			batchID, tenantID, c.ChunkIndex, c.OffsetBytes, c.Rows, c.ParquetKey, c.ParquetSHA,
			c.MinObserved, c.MaxObserved, c.Status)
		return err
	})
	return mapErr(err, "save checkpoint")
}

// UpdateCheckpointStatus обновляет состояние chunk'а.
func (s *Store) UpdateCheckpointStatus(ctx context.Context, tenantID, batchID uuid.UUID, chunkIndex int, status string) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE batch_checkpoints SET status = $4, updated_at = now()
			WHERE tenant_id = $1 AND batch_id = $2 AND chunk_index = $3`,
			tenantID, batchID, chunkIndex, status)
		return err
	})
	return mapErr(err, "update checkpoint status")
}

// ListCheckpoints возвращает chunk'ы партии.
func (s *Store) ListCheckpoints(ctx context.Context, tenantID, batchID uuid.UUID) ([]Checkpoint, error) {
	var out []Checkpoint
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, batch_id, chunk_index, offset_bytes, rows, parquet_key, parquet_sha256,
			       min_observed_at, max_observed_at, status
			FROM batch_checkpoints WHERE tenant_id = $1 AND batch_id = $2 ORDER BY chunk_index`,
			tenantID, batchID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Checkpoint
			if err := rows.Scan(&c.ID, &c.BatchID, &c.ChunkIndex, &c.OffsetBytes, &c.Rows,
				&c.ParquetKey, &c.ParquetSHA, &c.MinObserved, &c.MaxObserved, &c.Status); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, mapErr(err, "list checkpoints")
	}
	return out, nil
}

// LastVerifiedChunk возвращает индекс последнего полностью записанного chunk'а
// и его смещение — точка возобновления импорта.
func (s *Store) LastVerifiedChunk(ctx context.Context, tenantID, batchID uuid.UUID) (int, int64, bool, error) {
	var (
		index  int
		offset int64
		found  bool
	)
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			SELECT chunk_index, offset_bytes FROM batch_checkpoints
			WHERE tenant_id = $1 AND batch_id = $2 AND status IN ('inserted', 'verified')
			ORDER BY chunk_index DESC LIMIT 1`, tenantID, batchID).Scan(&index, &offset)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return nil
	})
	if err != nil {
		return 0, 0, false, mapErr(err, "last verified chunk")
	}
	return index, offset, found, nil
}

// Manifest — манифест записанного объекта S3.
type Manifest struct {
	ID            uuid.UUID
	BatchID       uuid.UUID
	TenantID      uuid.UUID
	Kind          string
	ChunkIndex    int
	Key           string
	SHA256        string
	Rows          int64
	Bytes         int64
	MinObservedAt *time.Time
	MaxObservedAt *time.Time
	ScopeKey      string
	Meta          map[string]any
	CreatedAt     time.Time
}

// InsertManifest пишет манифест идемпотентно по (batch_id, kind, chunk_index).
func (s *Store) InsertManifest(ctx context.Context, m Manifest) (uuid.UUID, error) {
	if m.Meta == nil {
		m.Meta = map[string]any{}
	}
	body, err := json.Marshal(m.Meta)
	if err != nil {
		return uuid.Nil, fmt.Errorf("marshal manifest meta: %w", err)
	}
	var id uuid.UUID
	err = s.withTenant(ctx, m.TenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			INSERT INTO manifests
				(batch_id, tenant_id, kind, chunk_index, key, sha256, rows, bytes,
				 min_observed_at, max_observed_at, scope_key, meta)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (batch_id, kind, chunk_index) DO UPDATE
			SET key = EXCLUDED.key, sha256 = EXCLUDED.sha256, rows = EXCLUDED.rows,
			    bytes = EXCLUDED.bytes, min_observed_at = EXCLUDED.min_observed_at,
			    max_observed_at = EXCLUDED.max_observed_at, scope_key = EXCLUDED.scope_key,
			    meta = EXCLUDED.meta
			RETURNING id`,
			m.BatchID, m.TenantID, m.Kind, m.ChunkIndex, m.Key, m.SHA256, m.Rows, m.Bytes,
			m.MinObservedAt, m.MaxObservedAt, m.ScopeKey, string(body)).Scan(&id)
	})
	if err != nil {
		return uuid.Nil, mapErr(err, "insert manifest")
	}
	return id, nil
}

// ListManifests возвращает манифесты партии.
func (s *Store) ListManifests(ctx context.Context, tenantID, batchID uuid.UUID) ([]Manifest, error) {
	var out []Manifest
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, batch_id, tenant_id, kind, chunk_index, key, sha256, rows, bytes,
			       min_observed_at, max_observed_at, scope_key, meta, created_at
			FROM manifests WHERE tenant_id = $1 AND batch_id = $2
			ORDER BY kind, chunk_index`, tenantID, batchID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				m    Manifest
				meta []byte
			)
			if err := rows.Scan(&m.ID, &m.BatchID, &m.TenantID, &m.Kind, &m.ChunkIndex, &m.Key,
				&m.SHA256, &m.Rows, &m.Bytes, &m.MinObservedAt, &m.MaxObservedAt, &m.ScopeKey,
				&meta, &m.CreatedAt); err != nil {
				return err
			}
			m.Meta = map[string]any{}
			_ = json.Unmarshal(meta, &m.Meta)
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, mapErr(err, "list manifests")
	}
	return out, nil
}

// ErrorSummary — агрегированная ошибка строк.
type ErrorSummary struct {
	Code          string `json:"error_code"`
	Count         int64  `json:"count"`
	SampleRow     int    `json:"sample_row"`
	SampleReason  string `json:"sample_reason"`
	QuarantineKey string `json:"quarantine_key"`
}

// UpsertErrorSummaries записывает абсолютные счётчики ошибок партии.
func (s *Store) UpsertErrorSummaries(ctx context.Context, tenantID, batchID uuid.UUID, items []ErrorSummary, quarantineKey string) error {
	if len(items) == 0 {
		return nil
	}
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		for _, it := range items {
			if _, err := tx.Exec(ctx, `
				INSERT INTO import_error_summaries
					(batch_id, tenant_id, error_code, count, sample_row, sample_reason, quarantine_key)
				VALUES ($1, $2, $3, $4, $5, $6, $7)
				ON CONFLICT (batch_id, error_code) DO UPDATE
				SET count = EXCLUDED.count, sample_row = EXCLUDED.sample_row,
				    sample_reason = EXCLUDED.sample_reason,
				    quarantine_key = EXCLUDED.quarantine_key, updated_at = now()`,
				batchID, tenantID, it.Code, it.Count, it.SampleRow, truncate(it.SampleReason, 500),
				quarantineKey); err != nil {
				return err
			}
		}
		return nil
	})
	return mapErr(err, "upsert error summaries")
}

// ListErrorSummaries возвращает ошибки партии (ограниченная выдача).
func (s *Store) ListErrorSummaries(ctx context.Context, tenantID, batchID uuid.UUID, limit int) ([]ErrorSummary, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var out []ErrorSummary
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT error_code, count, sample_row, sample_reason, quarantine_key
			FROM import_error_summaries WHERE tenant_id = $1 AND batch_id = $2
			ORDER BY count DESC, error_code LIMIT $3`, tenantID, batchID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e ErrorSummary
			if err := rows.Scan(&e.Code, &e.Count, &e.SampleRow, &e.SampleReason, &e.QuarantineKey); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, mapErr(err, "list error summaries")
	}
	return out, nil
}

// OutboxEvent — событие, публикуемое через transactional outbox.
type OutboxEvent struct {
	Env        evt.Envelope
	Exchange   string
	RoutingKey string
}

// FinalizePublish атомарно фиксирует публикацию: статус партии, watermark
// scope и события outbox — в одной транзакции. Это точка фиксации: до неё
// данные физически в ClickHouse, но watermark ещё не сдвинут; после — партия
// считается опубликованной, а поиск видит её через историю.
func (s *Store) FinalizePublish(ctx context.Context, tenantID, batchID uuid.UUID, watermark time.Time,
	p Progress, scopeKey string, manifestID uuid.UUID, rowsAccepted int64, events []OutboxEvent) error {
	return s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET status = 'published', watermark_at = $3, finished_at = now(),
			    rows_read = $4, rows_accepted = $5, rows_rejected = $6,
			    rows_duplicate = $7, rows_updated = $8,
			    error_code = '', error_detail = '', lease_owner = '', lease_expires_at = NULL
			WHERE tenant_id = $1 AND id = $2`,
			tenantID, batchID, watermark, p.Read, p.Accepted, p.Rejected, p.Duplicate, p.Updated)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		var manifest any
		if manifestID != uuid.Nil {
			manifest = manifestID
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO published_watermarks (scope_key, batch_id, watermark_at, manifest_id, rows_accepted)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (scope_key) DO UPDATE
			SET batch_id = EXCLUDED.batch_id,
			    watermark_at = GREATEST(published_watermarks.watermark_at, EXCLUDED.watermark_at),
			    published_at = now(),
			    manifest_id = EXCLUDED.manifest_id,
			    rows_accepted = EXCLUDED.rows_accepted`,
			scopeKey, batchID, watermark, manifest, rowsAccepted); err != nil {
			return err
		}
		for _, e := range events {
			if err := s.InsertOutbox(ctx, tx, e.Env, e.Exchange, e.RoutingKey); err != nil {
				return err
			}
		}
		return nil
	})
}

// FailBatch фиксирует окончательную ошибку партии и события job.failed /
// market.imported(status=failed) в одной транзакции.
func (s *Store) FailBatch(ctx context.Context, tenantID, batchID uuid.UUID, code, detail string,
	p *Progress, events []OutboxEvent) error {
	return s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		if p != nil {
			_, err := tx.Exec(ctx, `
				UPDATE import_batches
				SET status = 'failed', error_code = $3, error_detail = $4, finished_at = now(),
				    rows_read = $5, rows_accepted = $6, rows_rejected = $7,
				    rows_duplicate = $8, rows_updated = $9,
				    lease_owner = '', lease_expires_at = NULL
				WHERE tenant_id = $1 AND id = $2`,
				tenantID, batchID, code, truncate(detail, 2000),
				p.Read, p.Accepted, p.Rejected, p.Duplicate, p.Updated)
			if err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `
				UPDATE import_batches
				SET status = 'failed', error_code = $3, error_detail = $4, finished_at = now(),
				    lease_owner = '', lease_expires_at = NULL
				WHERE tenant_id = $1 AND id = $2`,
			tenantID, batchID, code, truncate(detail, 2000)); err != nil {
			return err
		}
		for _, e := range events {
			if err := s.InsertOutbox(ctx, tx, e.Env, e.Exchange, e.RoutingKey); err != nil {
				return err
			}
		}
		return nil
	})
}

// FinalizeDryRun фиксирует результат dry-run: счётчики и события, но без
// watermark (данные не записаны и не видны поиску).
func (s *Store) FinalizeDryRun(ctx context.Context, tenantID, batchID uuid.UUID,
	p Progress, events []OutboxEvent) error {
	return s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET status = 'published', finished_at = now(),
			    rows_read = $3, rows_accepted = $4, rows_rejected = $5,
			    rows_duplicate = $6, rows_updated = $7,
			    error_code = '', error_detail = '', lease_owner = '', lease_expires_at = NULL
			WHERE tenant_id = $1 AND id = $2`,
			tenantID, batchID, p.Read, p.Accepted, p.Rejected, p.Duplicate, p.Updated)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		for _, e := range events {
			if err := s.InsertOutbox(ctx, tx, e.Env, e.Exchange, e.RoutingKey); err != nil {
				return err
			}
		}
		return nil
	})
}

// CancelBatch фиксирует управляемую отмену партии (без публикации данных).
func (s *Store) CancelBatch(ctx context.Context, tenantID, batchID uuid.UUID,
	p *Progress, events []OutboxEvent) error {
	return s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		if p != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE import_batches
				SET status = 'cancelled', finished_at = now(), cancel_requested = true,
				    rows_read = $3, rows_accepted = $4, rows_rejected = $5,
				    rows_duplicate = $6, rows_updated = $7,
				    lease_owner = '', lease_expires_at = NULL
				WHERE tenant_id = $1 AND id = $2`,
				tenantID, batchID, p.Read, p.Accepted, p.Rejected, p.Duplicate, p.Updated); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET status = 'cancelled', finished_at = now(), cancel_requested = true,
			    lease_owner = '', lease_expires_at = NULL
			WHERE tenant_id = $1 AND id = $2`, tenantID, batchID); err != nil {
			return err
		}
		for _, e := range events {
			if err := s.InsertOutbox(ctx, tx, e.Env, e.Exchange, e.RoutingKey); err != nil {
				return err
			}
		}
		return nil
	})
}

// PublishWatermark фиксирует опубликованный срез scope. Вызывается только после
// успешной записи в ClickHouse и сверки счётчиков.
func (s *Store) PublishWatermark(ctx context.Context, w domain.Watermark) error {
	var manifest any
	if w.ManifestID != uuid.Nil {
		manifest = w.ManifestID
	}
	err := s.withTenant(ctx, "", "", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO published_watermarks
				(scope_key, batch_id, watermark_at, manifest_id, rows_accepted)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (scope_key) DO UPDATE
			SET batch_id = EXCLUDED.batch_id,
			    watermark_at = GREATEST(published_watermarks.watermark_at, EXCLUDED.watermark_at),
			    published_at = now(),
			    manifest_id = EXCLUDED.manifest_id,
			    rows_accepted = EXCLUDED.rows_accepted`,
			w.ScopeKey, w.BatchID, w.WatermarkAt, manifest, w.RowsAccepted)
		return err
	})
	return mapErr(err, "publish watermark")
}

// Watermarks возвращает watermark по scope-ключам.
func (s *Store) Watermarks(ctx context.Context, scopeKeys []string) (map[string]domain.Watermark, error) {
	out := map[string]domain.Watermark{}
	if len(scopeKeys) == 0 {
		return out, nil
	}
	err := s.withTenant(ctx, "", "", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT w.scope_key, w.batch_id, w.watermark_at, w.published_at,
			       COALESCE(w.manifest_id, '00000000-0000-0000-0000-000000000000'), w.rows_accepted
			FROM published_watermarks w WHERE w.scope_key = ANY($1)`, scopeKeys)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w domain.Watermark
			if err := rows.Scan(&w.ScopeKey, &w.BatchID, &w.WatermarkAt, &w.PublishedAt,
				&w.ManifestID, &w.RowsAccepted); err != nil {
				return err
			}
			out[w.ScopeKey] = w
		}
		return rows.Err()
	})
	if err != nil {
		return nil, mapErr(err, "watermarks")
	}
	return out, nil
}

// MaxWatermark возвращает максимальный watermark по видимым scope (нулевое
// время, если данных ещё нет).
func (s *Store) MaxWatermark(ctx context.Context, scopeKeys []string) (time.Time, error) {
	marks, err := s.Watermarks(ctx, scopeKeys)
	if err != nil {
		return time.Time{}, err
	}
	var max time.Time
	for _, w := range marks {
		if w.WatermarkAt.After(max) {
			max = w.WatermarkAt
		}
	}
	return max, nil
}

// ScopeGrants возвращает лицензированные scope, выданные арендатору.
func (s *Store) ScopeGrants(ctx context.Context, tenantID uuid.UUID) ([]string, error) {
	var out []string
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT scope_key FROM market_scope_grants
			WHERE tenant_id = $1 AND (expires_at IS NULL OR expires_at > now())
			ORDER BY scope_key`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				return err
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, mapErr(err, "scope grants")
	}
	return out, nil
}

// AddScopeGrant выдаёт лицензированный scope арендатору (явный ACL).
func (s *Store) AddScopeGrant(ctx context.Context, tenantID uuid.UUID, scopeKey string, grantedBy uuid.UUID) error {
	err := s.withTenant(ctx, tenantID.String(), grantedBy.String(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO market_scope_grants (scope_key, tenant_id, granted_by)
			VALUES ($1, $2, $3)
			ON CONFLICT (scope_key, tenant_id) DO NOTHING`, scopeKey, tenantID, grantedBy)
		return err
	})
	return mapErr(err, "add scope grant")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// EnqueueQueued фиксирует партию в персистентной очереди: если сервис
// перезапустится, она будет возвращена в обработку.
func (s *Store) EnqueueQueued(ctx context.Context, tenantID, batchID uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO import_queue (batch_id, tenant_id) VALUES ($1, $2)
		ON CONFLICT (batch_id) DO UPDATE SET attempts = import_queue.attempts + 1`,
		batchID, tenantID)
	if err != nil {
		return fmt.Errorf("enqueue queue row: %w", err)
	}
	return nil
}

// DequeueQueued удаляет партию из персистентной очереди после терминального
// статуса (published/failed/cancelled).
func (s *Store) DequeueQueued(ctx context.Context, batchID uuid.UUID) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM import_queue WHERE batch_id = $1`, batchID); err != nil {
		return fmt.Errorf("dequeue queue row: %w", err)
	}
	return nil
}

// PendingQueued возвращает партии из персистентной очереди (без tenant-контекста:
// таблица служебная, RLS нет).
func (s *Store) PendingQueued(ctx context.Context, limit int) ([]PendingBatch, error) {
	if limit <= 0 {
		limit = 64
	}
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, batch_id FROM import_queue ORDER BY enqueued_at LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("pending queue rows: %w", err)
	}
	defer rows.Close()
	var out []PendingBatch
	for rows.Next() {
		var item PendingBatch
		if err := rows.Scan(&item.TenantID, &item.BatchID); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// PendingBatch — партия, которую нужно вернуть в очередь после рестарта.
type PendingBatch struct {
	TenantID uuid.UUID
	BatchID  uuid.UUID
}

// PendingBatchesForRecovery возвращает queued/running партии без tenant-контекста
// (SECURITY DEFINER market_pending_batches, миграция 0002). Нужно, чтобы рестарт
// сервиса не оставлял задания «висеть» в БД.
func (s *Store) PendingBatchesForRecovery(ctx context.Context, limit int) ([]PendingBatch, error) {
	rows, err := s.pool.Query(ctx, `SELECT tenant_id, batch_id FROM market_pending_batches($1)`, limit)
	if err != nil {
		return nil, fmt.Errorf("pending batches: %w", err)
	}
	defer rows.Close()
	var out []PendingBatch
	for rows.Next() {
		var item PendingBatch
		if err := rows.Scan(&item.TenantID, &item.BatchID); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// PublishStages — какие стадии публикации партии в ClickHouse уже выполнены.
// Нужно для идемпотентного повторного запуска после падения: общих транзакций
// между PostgreSQL и ClickHouse нет, поэтому прогресс фиксируется здесь.
type PublishStages struct {
	History  bool
	Registry bool
	Current  bool
}

// Done сообщает, все ли стадии выполнены.
func (s PublishStages) Done() bool { return s.History && s.Registry && s.Current }

// GetPublishStages читает отметки стадий публикации.
func (s *Store) GetPublishStages(ctx context.Context, tenantID, batchID uuid.UUID) (PublishStages, error) {
	var out PublishStages
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		var history, registry, current *time.Time
		if err := tx.QueryRow(ctx, `
			SELECT published_history_at, published_registry_at, published_current_at
			FROM import_batches WHERE tenant_id = $1 AND id = $2`,
			tenantID, batchID).Scan(&history, &registry, &current); err != nil {
			return err
		}
		out.History = history != nil
		out.Registry = registry != nil
		out.Current = current != nil
		return nil
	})
	return out, mapErr(err, "get publish stages")
}

// MarkPublishStage отмечает выполненную стадию публикации (идемпотентно).
func (s *Store) MarkPublishStage(ctx context.Context, tenantID, batchID uuid.UUID, stage string) error {
	var column string
	switch stage {
	case "history":
		column = "published_history_at"
	case "registry":
		column = "published_registry_at"
	case "current":
		column = "published_current_at"
	default:
		return fmt.Errorf("unknown publish stage %q", stage)
	}
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, fmt.Sprintf(
			`UPDATE import_batches SET %s = COALESCE(%s, now()) WHERE tenant_id = $1 AND id = $2`,
			column, column), tenantID, batchID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
	return mapErr(err, "mark publish stage")
}

// ResetPublishStages очищает отметки (используется при перезапуске партии с
// нуля: staging очищен, публикация будет выполнена заново).
func (s *Store) ResetPublishStages(ctx context.Context, tenantID, batchID uuid.UUID) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE import_batches
			SET published_history_at = NULL, published_registry_at = NULL, published_current_at = NULL
			WHERE tenant_id = $1 AND id = $2`, tenantID, batchID)
		return err
	})
	return mapErr(err, "reset publish stages")
}
