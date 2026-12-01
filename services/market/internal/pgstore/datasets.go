package pgstore

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/evt"
	"ocenka/libs/go/outbox"
	"ocenka/services/market/internal/domain"
)

// InboxSeen регистрирует message_id и сообщает, был ли он уже обработан.
// Проверка и регистрация — в одной транзакции с обработкой эффектов.
func (s *Store) InboxSeen(ctx context.Context, tx pgx.Tx, messageID, consumer string) (bool, error) {
	return outbox.Seen(ctx, tx, "inbox", messageID, consumer)
}

// InsertOutbox пишет событие в outbox в переданной транзакции.
func (s *Store) InsertOutbox(ctx context.Context, tx pgx.Tx, env evt.Envelope, exchange, routingKey string) error {
	return outbox.Insert(ctx, tx, "outbox", env, exchange, routingKey)
}

// WithTenantTx выполняет fn в транзакции с tenant-контекстом (для атомарных
// доменных изменений вместе с outbox).
func (s *Store) WithTenantTx(ctx context.Context, tenantID, actorID string, fn func(context.Context, pgx.Tx) error) error {
	return s.withTenant(ctx, tenantID, actorID, fn)
}

// InsertDataset регистрирует экспорт ML-датасета.
func (s *Store) InsertDataset(ctx context.Context, d domain.DatasetExport) (uuid.UUID, error) {
	filters, err := json.Marshal(d.Filters)
	if err != nil {
		return uuid.Nil, fmt.Errorf("marshal dataset filters: %w", err)
	}
	schema, err := json.Marshal(d.SchemaJSON)
	if err != nil {
		return uuid.Nil, fmt.Errorf("marshal dataset schema: %w", err)
	}
	if d.Status == "" {
		d.Status = domain.DatasetQueued
	}
	var id uuid.UUID
	err = s.withTenant(ctx, d.TenantID.String(), d.RequestedBy.String(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			INSERT INTO market_datasets
				(tenant_id, scope_keys, domain, requested_by, status, filters, cutoff,
				 feature_schema_version, schema_json)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			RETURNING id`,
			d.TenantID, d.ScopeKeys, d.Domain, d.RequestedBy, d.Status, string(filters), d.Cutoff,
			d.FeatureSchemaVersion, string(schema)).Scan(&id)
	})
	if err != nil {
		return uuid.Nil, mapErr(err, "insert dataset")
	}
	return id, nil
}

// UpdateDataset фиксирует результат экспорта.
func (s *Store) UpdateDataset(ctx context.Context, tenantID, id uuid.UUID, d domain.DatasetExport) error {
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE market_datasets
			SET status = $3, rows = $4, bytes = $5, key = $6, sha256 = $7,
			    manifest_key = $8, manifest_sha256 = $9, error_code = $10, error_detail = $11,
			    finished_at = CASE WHEN $3 IN ('ready', 'failed') THEN now() ELSE finished_at END
			WHERE tenant_id = $1 AND id = $2`,
			tenantID, id, d.Status, d.Rows, d.Bytes, d.Key, d.SHA256,
			d.ManifestKey, d.ManifestSHA256, d.ErrorCode, d.ErrorDetail)
		return err
	})
	return mapErr(err, "update dataset")
}

// GetDataset читает реестр датасета.
func (s *Store) GetDataset(ctx context.Context, tenantID, id uuid.UUID) (domain.DatasetExport, error) {
	var (
		d               domain.DatasetExport
		filters, schema []byte
		scopes          []string
	)
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, tenant_id, scope_keys, domain, requested_by, status, filters, cutoff,
			       feature_schema_version, schema_json, rows, bytes, key, sha256,
			       manifest_key, manifest_sha256, error_code, error_detail, created_at, finished_at
			FROM market_datasets WHERE tenant_id = $1 AND id = $2`, tenantID, id).
			Scan(&d.ID, &d.TenantID, &scopes, &d.Domain, &d.RequestedBy, &d.Status, &filters, &d.Cutoff,
				&d.FeatureSchemaVersion, &schema, &d.Rows, &d.Bytes, &d.Key, &d.SHA256,
				&d.ManifestKey, &d.ManifestSHA256, &d.ErrorCode, &d.ErrorDetail, &d.CreatedAt, &d.FinishedAt)
	})
	if err != nil {
		return domain.DatasetExport{}, mapErr(err, "get dataset")
	}
	d.ScopeKeys = scopes
	d.Filters = map[string]any{}
	_ = json.Unmarshal(filters, &d.Filters)
	d.SchemaJSON = map[string]any{}
	_ = json.Unmarshal(schema, &d.SchemaJSON)
	return d, nil
}

// ListDatasets возвращает реестр датасетов арендатора.
func (s *Store) ListDatasets(ctx context.Context, tenantID uuid.UUID, limit int) ([]domain.DatasetExport, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var out []domain.DatasetExport
	err := s.withTenant(ctx, tenantID.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, domain, requested_by, status, cutoff, feature_schema_version,
			       rows, bytes, key, sha256, manifest_key, error_code, created_at, finished_at
			FROM market_datasets WHERE tenant_id = $1 ORDER BY created_at DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d domain.DatasetExport
			if err := rows.Scan(&d.ID, &d.TenantID, &d.Domain, &d.RequestedBy, &d.Status, &d.Cutoff,
				&d.FeatureSchemaVersion, &d.Rows, &d.Bytes, &d.Key, &d.SHA256, &d.ManifestKey,
				&d.ErrorCode, &d.CreatedAt, &d.FinishedAt); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, mapErr(err, "list datasets")
	}
	return out, nil
}

// OutboxPendingCount — диагностика отставания relay (для метрик).
func (s *Store) OutboxPendingCount(ctx context.Context) (int64, error) {
	var n int64
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM outbox WHERE published_at IS NULL`).Scan(&n); err != nil {
		return 0, fmt.Errorf("outbox backlog: %w", err)
	}
	return n, nil
}

// ImportProgressLag — возраст самой старой незавершённой партии (checkpoint lag).
func (s *Store) ImportProgressLag(ctx context.Context) (time.Duration, error) {
	var oldest *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT min(COALESCE(started_at, created_at)) FROM import_batches
		WHERE status IN ('queued', 'running', 'normalizing', 'writing')`).Scan(&oldest)
	if err != nil {
		return 0, fmt.Errorf("import lag: %w", err)
	}
	if oldest == nil {
		return 0, nil
	}
	return time.Since(*oldest), nil
}
