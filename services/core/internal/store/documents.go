package store

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/evt"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
)

const documentColumns = `id, tenant_id, project_id, filename, mime, size_bytes, sha256, kind,
	status, rejection_reason, s3_bucket, s3_key, version, uploaded_at, verified_at`

func scanDocument(row pgx.Row) (*Document, error) {
	var d Document
	err := row.Scan(&d.ID, &d.TenantID, &d.ProjectID, &d.Filename, &d.Mime, &d.SizeBytes, &d.Sha256,
		&d.Kind, &d.Status, &d.RejectionReason, &d.S3Bucket, &d.S3Key, &d.Version,
		&d.UploadedAt, &d.VerifiedAt)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// NewDocument — метаданные уже загруженного в S3 файла.
type NewDocument struct {
	Filename  string
	Mime      string
	SizeBytes int64
	Sha256    string
	Kind      string
	S3Bucket  string
	S3Key     string
}

// CreateDocument регистрирует документ: pending → available, дедупликация по
// (project_id, sha256, kind), повышение ревизии проекта.
func (s *Store) CreateDocument(ctx context.Context, p Principal, projectID uuid.UUID,
	in NewDocument, meta RequestMeta) (*Document, error) {

	var result *Document
	err := s.WithProject(ctx, p, projectID, "document.uploaded", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			if project.Status == domain.StatusArchived {
				return httpx.Conflict("project_archived", "Проект в архиве: загрузка документов запрещена")
			}
			kind := strings.TrimSpace(in.Kind)
			if kind == "" {
				kind = "other"
			}
			var version int
			if err := tx.QueryRow(ctx, `
				SELECT coalesce(max(version), 0) + 1 FROM documents
				WHERE tenant_id = $1 AND project_id = $2 AND kind = $3`,
				p.TenantID, project.ID, kind).Scan(&version); err != nil {
				return err
			}
			doc, err := scanDocument(tx.QueryRow(ctx, `
				INSERT INTO documents (tenant_id, project_id, filename, mime, size_bytes, sha256,
					kind, status, s3_bucket, s3_key, version, uploaded_by)
				VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, $9, $10, $11)
				RETURNING `+documentColumns,
				p.TenantID, project.ID, in.Filename, in.Mime, in.SizeBytes, in.Sha256,
				kind, in.S3Bucket, in.S3Key, version, p.ActorID))
			if err != nil {
				if isUniqueViolation(err) {
					var existing uuid.UUID
					_ = tx.QueryRow(ctx, `
						SELECT id FROM documents
						WHERE project_id = $1 AND sha256 = $2 AND kind = $3
						LIMIT 1`, project.ID, in.Sha256, kind).Scan(&existing)
					_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
						ActorID: &p.ActorID, ProjectID: &project.ID, Action: "document.duplicate",
						TargetType: "document", TargetID: existing.String(), Result: "denied",
						RequestID: meta.RequestID, IP: meta.IP,
						Metadata: map[string]any{"sha256": in.Sha256, "kind": kind, "existing_id": existing.String()},
					})
					if existing != uuid.Nil {
						return httpx.Conflict("document_duplicate",
							"Такой документ уже загружен в проект (совпали sha256 и тип): "+existing.String())
					}
					return httpx.Conflict("document_duplicate", "Такой документ уже загружен в проект")
				}
				return conflictFromDB(err, "document_invalid", "Документ не прошёл проверку ограничений")
			}
			// Подтверждённая загрузка: pending → available.
			doc, err = scanDocument(tx.QueryRow(ctx, `
				UPDATE documents SET status = 'available', verified_at = now()
				WHERE id = $1 AND tenant_id = $2 RETURNING `+documentColumns, doc.ID, p.TenantID))
			if err != nil {
				return err
			}
			if err := bumpRevision(ctx, tx, p, project, "document.uploaded"); err != nil {
				return err
			}
			if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
				ActorID: &p.ActorID, ProjectID: &project.ID, Action: "document.uploaded",
				TargetType: "document", TargetID: doc.ID.String(),
				RequestID: meta.RequestID, IP: meta.IP,
				Metadata: map[string]any{
					"filename": doc.Filename, "mime": doc.Mime, "size_bytes": doc.SizeBytes,
					"sha256": doc.Sha256, "kind": doc.Kind, "version": doc.Version,
					"revision": project.Revision,
				},
			}); err != nil {
				return err
			}
			if err := s.autoTransition(ctx, tx, p, project, domain.StatusDraft,
				domain.StatusEvidenceReview, "project.evidence_started", meta); err != nil {
				return err
			}
			result = doc
			return nil
		})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ListDocuments возвращает документы проекта.
func (s *Store) ListDocuments(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) ([]Document, error) {
	out := []Document{}
	err := s.WithProject(ctx, p, projectID, "document.list", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			rows, err := tx.Query(ctx, `SELECT `+documentColumns+`
				FROM documents WHERE tenant_id = $1 AND project_id = $2
				ORDER BY uploaded_at DESC, id DESC`, p.TenantID, project.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				doc, err := scanDocument(rows)
				if err != nil {
					return err
				}
				out = append(out, *doc)
			}
			return rows.Err()
		})
	return out, err
}

// getDocumentLocked ищет документ проекта (без блокировки строки документа).
func getDocumentLocked(ctx context.Context, tx pgx.Tx, tenantID, projectID, documentID uuid.UUID) (*Document, error) {
	return scanDocument(tx.QueryRow(ctx, `SELECT `+documentColumns+`
		FROM documents WHERE id = $1 AND tenant_id = $2 AND project_id = $3`,
		documentID, tenantID, projectID))
}

// GetDocument возвращает метаданные документа.
func (s *Store) GetDocument(ctx context.Context, p Principal, projectID, documentID uuid.UUID, meta RequestMeta) (*Document, error) {
	var result *Document
	err := s.WithProject(ctx, p, projectID, "document.read", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			doc, err := getDocumentLocked(ctx, tx, p.TenantID, project.ID, documentID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
						ActorID: &p.ActorID, ProjectID: &project.ID, Action: "document.not_found",
						TargetType: "document", TargetID: documentID.String(), Result: "denied",
						RequestID: meta.RequestID, IP: meta.IP,
					})
					return httpx.NotFound("document_not_found", "Документ не найден")
				}
				return err
			}
			result = doc
			return nil
		})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// RejectDocument переводит документ в rejected с причиной (например, при
// несовпадении контрольной суммы или размера после загрузки).
func (s *Store) RejectDocument(ctx context.Context, p Principal, projectID, documentID uuid.UUID,
	reason string, meta RequestMeta) error {

	return s.WithProject(ctx, p, projectID, "document.rejected", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			doc, err := scanDocument(tx.QueryRow(ctx, `
				UPDATE documents SET status = 'rejected', rejection_reason = $3, verified_at = NULL
				WHERE id = $1 AND tenant_id = $2 RETURNING `+documentColumns,
				documentID, p.TenantID, truncateStr(reason, 500)))
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return httpx.NotFound("document_not_found", "Документ не найден")
				}
				return err
			}
			return InsertAudit(ctx, tx, p.TenantID, AuditInput{
				ActorID: &p.ActorID, ProjectID: &project.ID, Action: "document.rejected",
				TargetType: "document", TargetID: doc.ID.String(), Result: "denied",
				RequestID: meta.RequestID, IP: meta.IP,
				Metadata: map[string]any{"reason": reason, "sha256": doc.Sha256},
			})
		})
}

// RequestExtraction создаёт задание на извлечение фактов из документа.
func (s *Store) RequestExtraction(ctx context.Context, p Principal, projectID, documentID uuid.UUID,
	meta RequestMeta) (*Job, error) {

	var job *Job
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "document.extract", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		doc, err := getDocumentLocked(ctx, tx, p.TenantID, project.ID, documentID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
					ActorID: &p.ActorID, ProjectID: &project.ID, Action: "document.extract.not_found",
					TargetType: "document", TargetID: documentID.String(), Result: "denied",
					RequestID: meta.RequestID, IP: meta.IP,
				})
				apiErr = httpx.NotFound("document_not_found", "Документ не найден")
				return nil
			}
			return err
		}
		if doc.Status != "available" {
			return httpx.Conflict("document_not_ready",
				"Извлечение возможно только для подтверждённого документа (status=available)")
		}
		payload := documentExtractPayload(doc)
		j, err := insertJob(ctx, tx, p, NewJob{
			ProjectID:      &project.ID,
			Type:           "document.extract",
			InputRevision:  project.Revision,
			RequestType:    "document.extract.requested.v1",
			RequestPayload: payload,
			CorrelationID:  meta.CorrelationID,
		})
		if err != nil {
			return err
		}
		env, err := evt.New("document.extract.requested.v1", payload,
			evt.WithTenant(p.TenantID), evt.WithActor(p.ActorID),
			evt.WithProject(project.ID, int64(project.Revision)), evt.WithJob(j.ID),
			evt.WithCorrelation(meta.CorrelationID, uuid.Nil, ""))
		if err != nil {
			return err
		}
		if err := EmitCommand(ctx, tx, env); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "document.extract.requested",
			TargetType: "document", TargetID: doc.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{"job_id": j.ID.String(), "revision": project.Revision},
		}); err != nil {
			return err
		}
		job = j
		return nil
	})
	if err != nil {
		return nil, err
	}
	if apiErr != nil {
		return nil, apiErr
	}
	return job, nil
}

func auditProjectMissing(ctx context.Context, tx pgx.Tx, p Principal, projectID uuid.UUID,
	action string, meta RequestMeta) {
	pid := projectID
	_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
		ActorID: &p.ActorID, ProjectID: &pid, Action: action + ".not_found",
		TargetType: "project", TargetID: projectID.String(), Result: "denied",
		RequestID: meta.RequestID, IP: meta.IP,
		Metadata: map[string]any{"reason": "not_found_or_foreign"},
	})
}
