package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/evt"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
)

const comparableColumns = `id, tenant_id, project_id, status, rank, coalesce(score::text, ''),
	score_explanation, observation_id, source, source_url, observed_at, snapshot,
	selection_reason, approved_by, approved_at, created_at`

func scanComparable(row pgx.Row) (*Comparable, error) {
	var c Comparable
	var score string
	var explanation []byte
	var snapshot []byte
	err := row.Scan(&c.ID, &c.TenantID, &c.ProjectID, &c.Status, &c.Rank, &score,
		&explanation, &c.ObservationID, &c.Source, &c.SourceURL, &c.ObservedAt,
		&snapshot, &c.SelectionReason, &c.ApprovedBy, &c.ApprovedAt, &c.CreatedAt)
	if err != nil {
		return nil, err
	}
	if score != "" {
		c.Score = &score
	}
	decodeJSON(explanation, &c.ScoreExplanation)
	decodeJSON(snapshot, &c.Snapshot)
	return &c, nil
}

// ListComparables возвращает кандидатов и утверждённые аналоги проекта.
func (s *Store) ListComparables(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) ([]Comparable, error) {
	out := []Comparable{}
	err := s.WithProject(ctx, p, projectID, "comparable.list", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			rows, err := tx.Query(ctx, `SELECT `+comparableColumns+`
				FROM comparable_snapshots WHERE tenant_id = $1 AND project_id = $2
				ORDER BY coalesce(rank, 1000000), created_at, id`, p.TenantID, project.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				c, err := scanComparable(rows)
				if err != nil {
					return err
				}
				out = append(out, *c)
			}
			return rows.Err()
		})
	return out, err
}

// CreateComparable добавляет аналог вручную (кандидат proposed).
func (s *Store) CreateComparable(ctx context.Context, p Principal, projectID uuid.UUID,
	in domain.ComparableCreateInput, meta RequestMeta) (*Comparable, error) {

	var result *Comparable
	err := s.WithProject(ctx, p, projectID, "comparable.created", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			if project.Status == domain.StatusArchived {
				return httpx.Conflict("project_archived", "Проект в архиве: изменения запрещены")
			}
			if in.ExpectedRevision != nil && *in.ExpectedRevision != project.Revision {
				return revisionConflict(*in.ExpectedRevision, project.Revision)
			}
			source := "manual"
			if raw, ok := in.Snapshot["source"].(string); ok && raw != "" {
				source = raw
			}
			var observation any
			if in.ObservationID != "" {
				observation = in.ObservationID
			}
			var rank int
			if err := tx.QueryRow(ctx, `
				SELECT coalesce(max(rank), 0) + 1 FROM comparable_snapshots
				WHERE tenant_id = $1 AND project_id = $2`, p.TenantID, project.ID).Scan(&rank); err != nil {
				return err
			}
			var sourceURL any
			if s, ok := in.Snapshot["source_url"].(string); ok && s != "" {
				sourceURL = s
			}
			var observedAt any
			if s, ok := in.Snapshot["observed_at"].(string); ok && s != "" {
				for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05Z"} {
					if t, perr := time.Parse(layout, s); perr == nil {
						observedAt = t.UTC()
						break
					}
				}
			}
			comp, err := scanComparable(tx.QueryRow(ctx, `
				INSERT INTO comparable_snapshots (tenant_id, project_id, status, rank, observation_id,
					source, source_url, observed_at, snapshot, selection_reason, created_by)
				VALUES ($1, $2, 'proposed', $3, $4, $5, $6, $7, $8, $9, $10)
				RETURNING `+comparableColumns,
				p.TenantID, project.ID, rank, observation, source, sourceURL, observedAt,
				mustJSON(in.Snapshot), in.SelectionReason, p.ActorID))
			if err != nil {
				if isUniqueViolation(err) {
					return httpx.Conflict("comparable_duplicate",
						"Аналог с таким observation_id уже добавлен в проект")
				}
				return err
			}
			if err := bumpRevision(ctx, tx, p, project, "comparable.created"); err != nil {
				return err
			}
			if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
				ActorID: &p.ActorID, ProjectID: &project.ID, Action: "comparable.created",
				TargetType: "comparable", TargetID: comp.ID.String(),
				RequestID: meta.RequestID, IP: meta.IP,
				Metadata: map[string]any{"source": source, "revision": project.Revision},
			}); err != nil {
				return err
			}
			result = comp
			return nil
		})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// DecideComparable утверждает/отклоняет аналог. При утверждении снимок
// фиксируется и больше не меняется (в т.ч. при повторном импорте рынка).
func (s *Store) DecideComparable(ctx context.Context, p Principal, projectID, comparableID uuid.UUID,
	in domain.ComparableDecisionInput, meta RequestMeta) (*Comparable, error) {

	var result *Comparable
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "comparable.decide", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		if in.ExpectedRevision != nil && *in.ExpectedRevision != project.Revision {
			apiErr = revisionConflict(*in.ExpectedRevision, project.Revision)
			return nil
		}
		if project.Status == domain.StatusArchived {
			return httpx.Conflict("project_archived", "Проект в архиве: изменения запрещены")
		}
		var reason any
		if in.SelectionReason != "" {
			reason = in.SelectionReason
		}
		var approvedBy any
		if in.Status == "approved" {
			approvedBy = p.ActorID
		}
		var comp *Comparable
		if in.Status == "approved" {
			comp, err = scanComparable(tx.QueryRow(ctx, `
				UPDATE comparable_snapshots SET status = 'approved', approved_by = $4,
					approved_at = now(),
					selection_reason = COALESCE($5, selection_reason)
				WHERE id = $1 AND tenant_id = $2 AND project_id = $3
				RETURNING `+comparableColumns,
				comparableID, p.TenantID, project.ID, approvedBy, reason))
		} else {
			comp, err = scanComparable(tx.QueryRow(ctx, `
				UPDATE comparable_snapshots SET status = 'rejected',
					approved_by = NULL, approved_at = NULL,
					selection_reason = COALESCE($4, selection_reason)
				WHERE id = $1 AND tenant_id = $2 AND project_id = $3
				RETURNING `+comparableColumns,
				comparableID, p.TenantID, project.ID, reason))
		}
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
					ActorID: &p.ActorID, ProjectID: &project.ID, Action: "comparable.not_found",
					TargetType: "comparable", TargetID: comparableID.String(), Result: "denied",
					RequestID: meta.RequestID, IP: meta.IP,
				})
				apiErr = httpx.NotFound("comparable_not_found", "Аналог не найден")
				return nil
			}
			if isImmutableViolation(err) {
				return httpx.Conflict("comparable_immutable", "Утверждённый снимок аналога изменять нельзя")
			}
			return err
		}
		if err := bumpRevision(ctx, tx, p, project, "comparable."+in.Status); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "comparable." + in.Status,
			TargetType: "comparable", TargetID: comp.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{
				"observation_id": comp.ObservationID, "revision": project.Revision,
				"selection_reason": in.SelectionReason,
			},
		}); err != nil {
			return err
		}
		if in.Status == "approved" && project.Status == domain.StatusComparableReview {
			var approved, proposed int
			if err := tx.QueryRow(ctx, `
				SELECT count(*) FILTER (WHERE status = 'approved'),
				       count(*) FILTER (WHERE status = 'proposed')
				FROM comparable_snapshots WHERE tenant_id = $1 AND project_id = $2`,
				p.TenantID, project.ID).Scan(&approved, &proposed); err != nil {
				return err
			}
			if approved > 0 && proposed == 0 {
				if err := s.transitionLocked(ctx, tx, p, project,
					domain.StatusCalculating, "project.comparables_approved", meta, false); err != nil {
					return err
				}
			}
		}
		result = comp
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

// SearchComparables создаёт задание поиска аналогов через market.
func (s *Store) SearchComparables(ctx context.Context, p Principal, projectID uuid.UUID,
	filters map[string]any, radiusM *int, limit *int, asOf *string, meta RequestMeta) (*Job, error) {

	// Аналоги по умолчанию ищем по сделкам продажи: без этого в выдачу
	// попадают объявления аренды (цена в месяц), что искажает сравнительный
	// подход. Явный filters.deal_type (sale/rent) уважается.
	if filters == nil {
		filters = map[string]any{}
	}
	if v, ok := filters["deal_type"]; !ok || v == nil || v == "" {
		filters["deal_type"] = "sale"
	}

	var job *Job
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				auditProjectMissing(ctx, tx, p, projectID, "comparable.search", meta)
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		if project.Status == domain.StatusArchived {
			return httpx.Conflict("project_archived", "Проект в архиве: поиск аналогов запрещён")
		}
		asset, err := primaryAsset(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.Conflict("asset_required",
					"Сначала заполните карточку объекта оценки: без неё поиск аналогов невозможен")
			}
			return err
		}
		if asset.AreaM2 == nil {
			return httpx.Unprocessable("asset_incomplete", "У объекта не указана площадь",
				[]httpx.FieldError{{Field: "area_m2", Code: "required", Message: "Укажите площадь объекта"}})
		}
		valuationDate, err := valuationDateFor(ctx, tx, p.TenantID, project.ID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if asOf != nil && *asOf != "" {
			valuationDate = asOf
		}
		j, err := insertJob(ctx, tx, p, NewJob{
			ProjectID:      &project.ID,
			Type:           "comparables.search",
			InputRevision:  project.Revision,
			RequestType:    "comparables.search.requested.v1",
			RequestPayload: map[string]any{"filters": filters},
			CorrelationID:  meta.CorrelationID,
		})
		if err != nil {
			return err
		}
		payload := comparablesSearchPayload(j.ID, asset, valuationDate, filters, radiusM, limit)
		env, err := evt.New("comparables.search.requested.v1", payload,
			evt.WithTenant(p.TenantID), evt.WithActor(p.ActorID),
			evt.WithProject(project.ID, int64(project.Revision)), evt.WithJob(j.ID),
			evt.WithCorrelation(meta.CorrelationID, uuid.Nil, ""))
		if err != nil {
			return err
		}
		if err := EmitCommand(ctx, tx, env); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE jobs SET request_payload = $3 WHERE id = $1 AND tenant_id = $2`,
			j.ID, p.TenantID, mustJSON(payload)); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "comparable.search.requested",
			TargetType: "job", TargetID: j.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{"revision": project.Revision},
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

// primaryAsset возвращает объект оценки, по которому идёт поиск аналогов.
func primaryAsset(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID) (*Asset, error) {
	return scanAsset(tx.QueryRow(ctx, `SELECT `+assetColumns+`
		FROM assets WHERE tenant_id = $1 AND project_id = $2
		ORDER BY created_at DESC, id DESC LIMIT 1`, tenantID, projectID))
}

// valuationDateFor возвращает дату оценки из задания.
func valuationDateFor(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID) (*string, error) {
	var date *string
	err := tx.QueryRow(ctx, `
		SELECT to_char(valuation_date, 'YYYY-MM-DD') FROM assignments
		WHERE tenant_id = $1 AND project_id = $2`, tenantID, projectID).Scan(&date)
	return date, err
}
