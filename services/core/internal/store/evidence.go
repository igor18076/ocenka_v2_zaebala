package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
)

const evidenceColumns = `id, tenant_id, project_id, field_key, label, value_type,
	value_text, coalesce(value_num::text, ''), coalesce(to_char(value_date, 'YYYY-MM-DD'), ''),
	value_bool, unit, currency, source_type, source_document_id, source_page,
	source_fragment, source_observation_id, coalesce(confidence::text, ''),
	review_status, review_note, reviewed_by, reviewed_at, superseded_by, created_at, created_by`

func scanEvidence(row pgx.Row) (*Evidence, error) {
	var e Evidence
	var num, dateStr, conf string
	err := row.Scan(&e.ID, &e.TenantID, &e.ProjectID, &e.FieldKey, &e.Label, &e.ValueType,
		&e.ValueText, &num, &dateStr, &e.ValueBool, &e.Unit, &e.Currency,
		&e.SourceType, &e.SourceDocumentID, &e.SourcePage, &e.SourceFragment,
		&e.SourceObservationID, &conf, &e.ReviewStatus, &e.ReviewNote,
		&e.ReviewedBy, &e.ReviewedAt, &e.SupersededBy, &e.CreatedAt, &e.CreatedBy)
	if err != nil {
		return nil, err
	}
	if num != "" {
		e.ValueNum = &num
	}
	if dateStr != "" {
		e.ValueDate = &dateStr
	}
	if conf != "" {
		var f float64
		if _, err := fmt.Sscanf(conf, "%g", &f); err == nil {
			e.Confidence = &f
		}
	}
	return &e, nil
}

// normalizedEvidenceValue приводит значение факта к сравнимому виду.
func normalizedEvidenceValue(e *Evidence) string {
	switch e.ValueType {
	case "string", "enum":
		if e.ValueText == nil {
			return ""
		}
		return strings.TrimSpace(*e.ValueText)
	case "number", "money":
		if e.ValueNum == nil {
			return ""
		}
		d, err := decimal.NewFromString(strings.ReplaceAll(*e.ValueNum, ",", "."))
		if err != nil {
			return strings.TrimSpace(*e.ValueNum)
		}
		return d.String()
	case "date":
		if e.ValueDate == nil {
			return ""
		}
		return *e.ValueDate
	case "bool":
		if e.ValueBool != nil && *e.ValueBool {
			return "true"
		}
		return "false"
	}
	return ""
}

// CreateEvidence добавляет факт. Второй факт по тому же field_key с другим
// значением не перезаписывает первый, а создаёт конфликт для эксперта.
func (s *Store) CreateEvidence(ctx context.Context, p Principal, projectID uuid.UUID,
	in domain.EvidenceInput, meta RequestMeta) (*Evidence, error) {

	var result *Evidence
	err := s.WithProject(ctx, p, projectID, "evidence.created", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			if project.Status == domain.StatusArchived {
				return httpx.Conflict("project_archived", "Проект в архиве: изменения запрещены")
			}
			if in.SourceDocumentID != nil && *in.SourceDocumentID != "" {
				documentID, err := uuid.Parse(*in.SourceDocumentID)
				if err != nil {
					return httpx.Unprocessable("invalid_field", "Некорректный источник",
						[]httpx.FieldError{{Field: "source_document_id", Code: "invalid_uuid", Message: "Документ-источник должен быть UUID"}})
				}
				doc, err := getDocumentLocked(ctx, tx, p.TenantID, project.ID, documentID)
				if err != nil {
					if errors.Is(err, pgx.ErrNoRows) {
						_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
							ActorID: &p.ActorID, ProjectID: &project.ID, Action: "evidence.source.not_found",
							TargetType: "document", TargetID: documentID.String(), Result: "denied",
							RequestID: meta.RequestID, IP: meta.IP,
						})
						return httpx.NotFound("source_document_not_found", "Документ-источник не найден в проекте")
					}
					return err
				}
				if doc.Status != "available" {
					return httpx.Conflict("source_document_not_ready", "Документ-источник ещё не подтверждён")
				}
			}
			sourceType := in.SourceType
			if sourceType == "" {
				sourceType = "manual"
			}
			evidence, conflicting, err := insertEvidenceCore(ctx, tx, p.TenantID, project.ID,
				p.ActorID, in, sourceType)
			if err != nil {
				return err
			}
			if len(conflicting) > 0 {
				if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
					ActorID: &p.ActorID, ProjectID: &project.ID, Action: "evidence.conflict_detected",
					TargetType: "evidence", TargetID: evidence.ID.String(), Result: "denied",
					RequestID: meta.RequestID, IP: meta.IP,
					Metadata: map[string]any{
						"field_key":    evidence.FieldKey,
						"evidence_ids": idsToStrings(conflicting),
					},
				}); err != nil {
					return err
				}
			}

			if err := bumpRevision(ctx, tx, p, project, "evidence.created"); err != nil {
				return err
			}
			if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
				ActorID: &p.ActorID, ProjectID: &project.ID, Action: "evidence.created",
				TargetType: "evidence", TargetID: evidence.ID.String(),
				RequestID: meta.RequestID, IP: meta.IP,
				Metadata: map[string]any{
					"field_key": evidence.FieldKey, "value_type": evidence.ValueType,
					"source_type": evidence.SourceType, "review_status": evidence.ReviewStatus,
					"revision": project.Revision,
				},
			}); err != nil {
				return err
			}
			if err := s.autoTransition(ctx, tx, p, project, domain.StatusDraft,
				domain.StatusEvidenceReview, "project.evidence_started", meta); err != nil {
				return err
			}
			result = evidence
			return nil
		})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ListEvidence возвращает факты проекта.
func (s *Store) ListEvidence(ctx context.Context, p Principal, projectID uuid.UUID,
	reviewStatus string, meta RequestMeta) ([]Evidence, error) {

	out := []Evidence{}
	err := s.WithProject(ctx, p, projectID, "evidence.list", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			args := []any{p.TenantID, project.ID}
			q := `SELECT ` + evidenceColumns + ` FROM evidence WHERE tenant_id = $1 AND project_id = $2`
			if reviewStatus != "" {
				args = append(args, reviewStatus)
				q += ` AND review_status = $3`
			}
			q += ` ORDER BY created_at DESC, id DESC`
			rows, err := tx.Query(ctx, q, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				e, err := scanEvidence(rows)
				if err != nil {
					return err
				}
				out = append(out, *e)
			}
			return rows.Err()
		})
	return out, err
}

// EvidenceConflicts возвращает конфликты фактов проекта.
func (s *Store) EvidenceConflicts(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) ([]EvidenceConflict, error) {
	out := []EvidenceConflict{}
	err := s.WithProject(ctx, p, projectID, "evidence.conflicts", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			rows, err := tx.Query(ctx, `
				SELECT id, project_id, field_key, evidence_ids, resolution,
				       chosen_evidence_id, resolved_by, resolved_at, note, created_at
				FROM evidence_conflicts WHERE tenant_id = $1 AND project_id = $2
				ORDER BY resolution, created_at DESC`, p.TenantID, project.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var c EvidenceConflict
				if err := rows.Scan(&c.ID, &c.ProjectID, &c.FieldKey, &c.EvidenceIDs, &c.Resolution,
					&c.ChosenEvidenceID, &c.ResolvedBy, &c.ResolvedAt, &c.Note, &c.CreatedAt); err != nil {
					return err
				}
				out = append(out, c)
			}
			return rows.Err()
		})
	return out, err
}

// DecideEvidence утверждает или отклоняет факт. Утверждение факта, участвующего
// в конфликте, является разрешением конфликта: выбранный факт фиксируется,
// остальные отклоняются со ссылкой superseded_by.
func (s *Store) DecideEvidence(ctx context.Context, p Principal, projectID, evidenceID uuid.UUID,
	status, note string, expectedRevision *int, meta RequestMeta) (*Evidence, error) {

	var result *Evidence
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "evidence.decide", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		if expectedRevision != nil && *expectedRevision != project.Revision {
			apiErr = revisionConflict(*expectedRevision, project.Revision)
			return nil
		}
		evidence, err := scanEvidence(tx.QueryRow(ctx, `SELECT `+evidenceColumns+`
			FROM evidence WHERE id = $1 AND tenant_id = $2 AND project_id = $3 FOR UPDATE`,
			evidenceID, p.TenantID, project.ID))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
					ActorID: &p.ActorID, ProjectID: &project.ID, Action: "evidence.not_found",
					TargetType: "evidence", TargetID: evidenceID.String(), Result: "denied",
					RequestID: meta.RequestID, IP: meta.IP,
				})
				apiErr = httpx.NotFound("evidence_not_found", "Факт не найден")
				return nil
			}
			return err
		}
		if evidence.SupersededBy != nil && status == "approved" {
			return httpx.Conflict("evidence_superseded",
				"Факт заменён другим фактом и не может быть утверждён")
		}

		// Конфликт по этому полю (если есть) — разрешается этим решением.
		var conflictID uuid.UUID
		var conflictIDs []uuid.UUID
		err = tx.QueryRow(ctx, `
			SELECT id, evidence_ids FROM evidence_conflicts
			WHERE tenant_id = $1 AND project_id = $2 AND field_key = $3 AND resolution = 'pending'
			FOR UPDATE`, p.TenantID, project.ID, evidence.FieldKey).Scan(&conflictID, &conflictIDs)
		hasConflict := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		reviewNote := note
		if status == "approved" {
			if hasConflict {
				// Остальные участники конфликта отклоняются.
				if _, err := tx.Exec(ctx, `
					UPDATE evidence SET review_status = 'rejected', superseded_by = $4,
						reviewed_by = $5, reviewed_at = now(),
						review_note = CASE WHEN review_note = '' THEN $6 ELSE review_note END
					WHERE tenant_id = $1 AND project_id = $2 AND id = ANY($3::uuid[]) AND id <> $4`,
					p.TenantID, project.ID, conflictIDs, evidence.ID, p.ActorID,
					"Отклонён при разрешении конфликта"); err != nil {
					return err
				}
			}
			evidence, err = scanEvidence(tx.QueryRow(ctx, `
				UPDATE evidence SET review_status = 'approved', review_note = $4,
					reviewed_by = $5, reviewed_at = now()
				WHERE id = $1 AND tenant_id = $2 AND project_id = $3 RETURNING `+evidenceColumns,
				evidence.ID, p.TenantID, project.ID, reviewNote, p.ActorID))
			if err != nil {
				return err
			}
		} else {
			evidence, err = scanEvidence(tx.QueryRow(ctx, `
				UPDATE evidence SET review_status = 'rejected', review_note = $4,
					reviewed_by = $5, reviewed_at = now()
				WHERE id = $1 AND tenant_id = $2 AND project_id = $3 RETURNING `+evidenceColumns,
				evidence.ID, p.TenantID, project.ID, reviewNote, p.ActorID))
			if err != nil {
				return err
			}
		}

		if hasConflict {
			remaining := []uuid.UUID{}
			for _, id := range conflictIDs {
				if id == evidence.ID && status == "rejected" {
					continue
				}
				remaining = append(remaining, id)
			}
			var unreviewed int
			if err := tx.QueryRow(ctx, `
				SELECT count(*) FROM evidence
				WHERE tenant_id = $1 AND project_id = $2 AND id = ANY($3::uuid[])
				  AND review_status = 'conflict'`,
				p.TenantID, project.ID, remaining).Scan(&unreviewed); err != nil {
				return err
			}
			if unreviewed == 0 {
				var chosen any
				if status == "approved" {
					chosen = evidence.ID
				}
				if _, err := tx.Exec(ctx, `
					UPDATE evidence_conflicts SET resolution = 'chosen', chosen_evidence_id = $4,
						resolved_by = $5, resolved_at = now(), note = $6,
						evidence_ids = CASE WHEN cardinality($3::uuid[]) >= 1 THEN $3::uuid[] ELSE evidence_ids END
					WHERE id = $1 AND tenant_id = $2`,
					conflictID, p.TenantID, remaining, chosen, p.ActorID, reviewNote); err != nil {
					return err
				}
			} else if _, err := tx.Exec(ctx, `
				UPDATE evidence_conflicts SET evidence_ids = $3
				WHERE id = $1 AND tenant_id = $2`, conflictID, p.TenantID, remaining); err != nil {
				return err
			}
		}

		if err := bumpRevision(ctx, tx, p, project, "evidence."+status); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "evidence." + status,
			TargetType: "evidence", TargetID: evidence.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{
				"field_key": evidence.FieldKey, "conflict_resolved": hasConflict,
				"note": reviewNote, "revision": project.Revision,
			},
		}); err != nil {
			return err
		}
		// Все факты рассмотрены → этап сравнимых аналогов.
		if project.Status == domain.StatusEvidenceReview {
			var pending int
			if err := tx.QueryRow(ctx, `
				SELECT count(*) FROM evidence
				WHERE tenant_id = $1 AND project_id = $2 AND review_status IN ('proposed', 'conflict')`,
				p.TenantID, project.ID).Scan(&pending); err != nil {
				return err
			}
			if pending == 0 {
				if err := s.transitionLocked(ctx, tx, p, project,
					domain.StatusComparableReview, "project.evidence_reviewed", meta, false); err != nil {
					return err
				}
			}
		}
		result = evidence
		return nil
	})
	if err != nil {
		return nil, err
	}
	if apiErr != nil {
		return nil, apiErr
	}
	return result, nil
}

// insertEvidenceCore вставляет факт и, если по этому field_key уже есть факт с
// другим значением, переводит участников в conflict и пишет evidence_conflicts.
// Возвращает созданный факт и участников конфликта (включая сам факт).
func insertEvidenceCore(ctx context.Context, tx pgx.Tx, tenantID, projectID, actorID uuid.UUID,
	in domain.EvidenceInput, sourceType string) (*Evidence, []uuid.UUID, error) {

	var num, dateStr any
	if in.ValueNum != nil && *in.ValueNum != "" {
		num = strings.ReplaceAll(*in.ValueNum, ",", ".")
	}
	if in.ValueDate != nil && *in.ValueDate != "" {
		dateStr = *in.ValueDate
	}
	var sourceDoc any
	if in.SourceDocumentID != nil && *in.SourceDocumentID != "" {
		if id, parseErr := uuid.Parse(*in.SourceDocumentID); parseErr == nil {
			sourceDoc = id
		}
	}
	evidence, err := scanEvidence(tx.QueryRow(ctx, `
		INSERT INTO evidence (tenant_id, project_id, field_key, label, value_type,
			value_text, value_num, value_date, value_bool, unit, currency, source_type,
			source_document_id, source_page, source_fragment, source_observation_id,
			confidence, review_status, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, nullif($7::text, '')::numeric, nullif($8::text, '')::date,
			$9, $10, $11, $12, $13, $14, $15, $16, $17, 'proposed', $18)
		RETURNING `+evidenceColumns,
		tenantID, projectID, in.FieldKey, in.Label, in.ValueType, in.ValueText,
		num, dateStr, in.ValueBool, in.Unit, in.Currency, sourceType,
		sourceDoc, in.SourcePage, in.SourceFragment, in.SourceObservationID,
		in.Confidence, actorID))
	if err != nil {
		return nil, nil, conflictFromDB(err, "evidence_invalid", "Факт не прошёл проверку ограничений")
	}
	newValue := normalizedEvidenceValue(evidence)

	rows, err := tx.Query(ctx, `SELECT `+evidenceColumns+`
		FROM evidence
		WHERE tenant_id = $1 AND project_id = $2 AND field_key = $3 AND id <> $4
		  AND review_status IN ('proposed', 'approved', 'conflict')
		ORDER BY created_at`, tenantID, projectID, evidence.FieldKey, evidence.ID)
	if err != nil {
		return nil, nil, err
	}
	conflictingPeers := []uuid.UUID{}
	for rows.Next() {
		peer, err := scanEvidence(rows)
		if err != nil {
			rows.Close()
			return nil, nil, err
		}
		if normalizedEvidenceValue(peer) != newValue {
			conflictingPeers = append(conflictingPeers, peer.ID)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(conflictingPeers) == 0 {
		return evidence, nil, nil
	}

	ids := append([]uuid.UUID{evidence.ID}, conflictingPeers...)
	evidence.ReviewStatus = "conflict"
	if _, err := tx.Exec(ctx, `
		UPDATE evidence SET review_status = 'conflict'
		WHERE tenant_id = $1 AND project_id = $2 AND id = ANY($3::uuid[])`,
		tenantID, projectID, ids); err != nil {
		return nil, nil, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO evidence_conflicts (tenant_id, project_id, field_key, evidence_ids, resolution)
		VALUES ($1, $2, $3, $4, 'pending')
		ON CONFLICT (project_id, field_key) WHERE resolution = 'pending'
		DO UPDATE SET evidence_ids = EXCLUDED.evidence_ids`,
		tenantID, projectID, evidence.FieldKey, ids); err != nil {
		return nil, nil, err
	}
	return evidence, ids, nil
}

func idsToStrings(ids []uuid.UUID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.String())
	}
	return out
}
