package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// LegacyImport — запись о выполненном импорте старого приложения.
type LegacyImport struct {
	ID           uuid.UUID       `json:"id"`
	TenantID     uuid.UUID       `json:"tenant_id"`
	SourceSHA256 string          `json:"source_sha256"`
	Schema       string          `json:"schema"`
	SourceKey    string          `json:"source_key"`
	Report       json.RawMessage `json:"report"`
	CreatedBy    uuid.UUID       `json:"created_by"`
	CreatedAt    time.Time       `json:"created_at"`
}

// ProjectCodes возвращает существующие коды проектов организации (для проверки
// конфликтов перед импортом).
func (s *Store) ProjectCodes(ctx context.Context, p Principal) (map[string]bool, error) {
	codes := map[string]bool{}
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT code FROM projects`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var code string
			if err := rows.Scan(&code); err != nil {
				return err
			}
			codes[code] = true
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// FindLegacyImport ищет ранее выполненный импорт по sha256 файла.
func (s *Store) FindLegacyImport(ctx context.Context, p Principal, sha string) (*LegacyImport, error) {
	var out *LegacyImport
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `
			SELECT id, tenant_id, source_sha256, schema, source_key, report, created_by, created_at
			FROM legacy_imports WHERE source_sha256 = $1`, sha)
		var item LegacyImport
		if err := row.Scan(&item.ID, &item.TenantID, &item.SourceSHA256, &item.Schema,
			&item.SourceKey, &item.Report, &item.CreatedBy, &item.CreatedAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		out = &item
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SaveLegacyImport фиксирует результат импорта. Повторная запись того же файла
// возвращает существующую запись (идемпотентность по tenant+sha256).
func (s *Store) SaveLegacyImport(ctx context.Context, p Principal, in LegacyImport) (*LegacyImport, error) {
	var out *LegacyImport
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `
			INSERT INTO legacy_imports (id, tenant_id, source_sha256, schema, source_key, report, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (tenant_id, source_sha256) DO UPDATE
				SET report = legacy_imports.report
			RETURNING id, tenant_id, source_sha256, schema, source_key, report, created_by, created_at`,
			uuid.New(), p.TenantID, in.SourceSHA256, in.Schema, in.SourceKey, in.Report, p.ActorID)
		var item LegacyImport
		if err := row.Scan(&item.ID, &item.TenantID, &item.SourceSHA256, &item.Schema,
			&item.SourceKey, &item.Report, &item.CreatedBy, &item.CreatedAt); err != nil {
			return fmt.Errorf("insert legacy import: %w", err)
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID:    &p.ActorID,
			Action:     "legacy.imported",
			TargetType: "legacy_import",
			TargetID:   item.ID.String(),
			Metadata:   map[string]any{"sha256": item.SourceSHA256, "schema": item.Schema},
		}); err != nil {
			return err
		}
		out = &item
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListLegacyImports возвращает историю импортов организации.
func (s *Store) ListLegacyImports(ctx context.Context, p Principal, limit int) ([]LegacyImport, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	items := make([]LegacyImport, 0, limit)
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, source_sha256, schema, source_key, report, created_by, created_at
			FROM legacy_imports ORDER BY created_at DESC LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item LegacyImport
			if err := rows.Scan(&item.ID, &item.TenantID, &item.SourceSHA256, &item.Schema,
				&item.SourceKey, &item.Report, &item.CreatedBy, &item.CreatedAt); err != nil {
				return err
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}
