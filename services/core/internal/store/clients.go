package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
)

const clientColumns = `id::text, tenant_id::text, name, kind, inn, legal_address,
	contact_name, email, phone, notes, archived_at, created_at, updated_at`

func scanClient(row pgx.Row) (*domain.Client, error) {
	var c domain.Client
	if err := row.Scan(&c.ID, &c.TenantID, &c.Name, &c.Kind, &c.INN, &c.LegalAddress,
		&c.ContactName, &c.Email, &c.Phone, &c.Notes, &c.ArchivedAt, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	return &c, nil
}

// ListClients возвращает справочник клиентов организации.
// q — подстрока по наименованию/ИНН/контакту; archived включает архивные.
func (s *Store) ListClients(ctx context.Context, p Principal, q string, limit int, archived bool) ([]domain.Client, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var items []domain.Client
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT `+clientColumns+`
			FROM clients
			WHERE tenant_id = $1
			  AND ($3 OR archived_at IS NULL)
			  AND ($2 = '' OR name ILIKE '%'||$2||'%' OR inn ILIKE '%'||$2||'%'
			       OR contact_name ILIKE '%'||$2||'%' OR email ILIKE '%'||$2||'%')
			ORDER BY archived_at NULLS FIRST, name
			LIMIT $4`, p.TenantID, strings.TrimSpace(q), archived, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanClient(rows)
			if err != nil {
				return err
			}
			items = append(items, *c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []domain.Client{}
	}
	return items, nil
}

// CreateClient создаёт карточку клиента.
func (s *Store) CreateClient(ctx context.Context, p Principal, in domain.ClientInput, meta RequestMeta) (*domain.Client, error) {
	var result *domain.Client
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		kind := strings.TrimSpace(in.Kind)
		if kind == "" {
			kind = "company"
		}
		client, err := scanClient(tx.QueryRow(ctx, `
			INSERT INTO clients (tenant_id, name, kind, inn, legal_address, contact_name,
			                     email, phone, notes, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			RETURNING `+clientColumns,
			p.TenantID, strings.TrimSpace(in.Name), kind, strings.TrimSpace(in.INN),
			strings.TrimSpace(in.LegalAddress), strings.TrimSpace(in.ContactName),
			strings.TrimSpace(in.Email), strings.TrimSpace(in.Phone), strings.TrimSpace(in.Notes),
			p.ActorID))
		if err != nil {
			if isUniqueViolation(err) {
				return httpx.Conflict("client_inn_taken", "Клиент с таким ИНН уже есть в организации")
			}
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, Action: "client.created",
			TargetType: "client", TargetID: client.ID,
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{"name": client.Name, "inn": client.INN},
		}); err != nil {
			return err
		}
		result = client
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// GetClient возвращает карточку клиента.
func (s *Store) GetClient(ctx context.Context, p Principal, id uuid.UUID) (*domain.Client, error) {
	var result *domain.Client
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		client, err := scanClient(tx.QueryRow(ctx, `
			SELECT `+clientColumns+` FROM clients WHERE tenant_id = $1 AND id = $2`, p.TenantID, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("client_not_found", "Клиент не найден")
		}
		if err != nil {
			return err
		}
		result = client
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// UpdateClient изменяет карточку клиента (архивация — флагом archived).
func (s *Store) UpdateClient(ctx context.Context, p Principal, id uuid.UUID, in domain.ClientInput, meta RequestMeta) (*domain.Client, error) {
	var result *domain.Client
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		kind := strings.TrimSpace(in.Kind)
		if kind == "" {
			kind = "company"
		}
		archivedAt := "archived_at"
		if in.Archived != nil {
			if *in.Archived {
				archivedAt = "coalesce(archived_at, now())"
			} else {
				archivedAt = "NULL"
			}
		}
		client, err := scanClient(tx.QueryRow(ctx, `
			UPDATE clients SET
				name = $3, kind = $4, inn = $5, legal_address = $6, contact_name = $7,
				email = $8, phone = $9, notes = $10,
				archived_at = `+archivedAt+`,
				updated_at = now()
			WHERE tenant_id = $1 AND id = $2
			RETURNING `+clientColumns,
			p.TenantID, id, strings.TrimSpace(in.Name), kind, strings.TrimSpace(in.INN),
			strings.TrimSpace(in.LegalAddress), strings.TrimSpace(in.ContactName),
			strings.TrimSpace(in.Email), strings.TrimSpace(in.Phone), strings.TrimSpace(in.Notes)))
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("client_not_found", "Клиент не найден")
		}
		if err != nil {
			if isUniqueViolation(err) {
				return httpx.Conflict("client_inn_taken", "Клиент с таким ИНН уже есть в организации")
			}
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, Action: "client.updated",
			TargetType: "client", TargetID: client.ID,
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{"name": client.Name, "archived": client.ArchivedAt != nil},
		}); err != nil {
			return err
		}
		result = client
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ArchiveClient архивирует клиента (мягкое удаление: история заданий цела).
func (s *Store) ArchiveClient(ctx context.Context, p Principal, id uuid.UUID, meta RequestMeta) error {
	return s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE clients SET archived_at = coalesce(archived_at, now()), updated_at = now()
			WHERE tenant_id = $1 AND id = $2`, p.TenantID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return httpx.NotFound("client_not_found", "Клиент не найден")
		}
		return InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, Action: "client.archived",
			TargetType: "client", TargetID: id.String(),
			RequestID: meta.RequestID, IP: meta.IP,
		})
	})
}

// clientForAssignment загружает клиента и снимок реквизитов для задания.
func clientForAssignment(ctx context.Context, tx pgx.Tx, tenantID, id uuid.UUID) (*domain.Client, error) {
	client, err := scanClient(tx.QueryRow(ctx, `
		SELECT `+clientColumns+` FROM clients WHERE tenant_id = $1 AND id = $2`, tenantID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("client %s: %w", id, httpx.NotFound("client_not_found", "Клиент не найден"))
	}
	if err != nil {
		return nil, err
	}
	return client, nil
}
