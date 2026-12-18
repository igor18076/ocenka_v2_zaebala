package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"ocenka/libs/go/evt"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
)

const projectColumns = `id, tenant_id, code, title, status, stage, revision, assignee_id,
	created_by, created_at, updated_at, archived_at, coalesce(status_before_archive, ''),
	coalesce(selected_method_code, ''), coalesce(selected_method_version, 0),
	coalesce(method_parameters, '{}'::jsonb), selection_closed_at`

func scanProject(row pgx.Row) (*Project, error) {
	var p Project
	var methodParams []byte
	err := row.Scan(&p.ID, &p.TenantID, &p.Code, &p.Title, &p.Status, &p.Stage, &p.Revision,
		&p.AssigneeID, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt, &p.ArchivedAt, &p.StatusBeforeArch,
		&p.SelectedMethodCode, &p.SelectedMethodVersion, &methodParams, &p.SelectionClosedAt)
	if err != nil {
		return nil, err
	}
	decodeJSON(methodParams, &p.MethodParameters)
	if p.MethodParameters == nil {
		p.MethodParameters = map[string]any{}
	}
	for _, s := range domain.AllowedNext(p.Status) {
		p.AllowedNext = append(p.AllowedNext, string(s))
	}
	return &p, nil
}

func lockProject(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID) (*Project, error) {
	return scanProject(tx.QueryRow(ctx,
		`SELECT `+projectColumns+` FROM projects
		 WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, projectID, tenantID))
}

func readProject(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID) (*Project, error) {
	return scanProject(tx.QueryRow(ctx,
		`SELECT `+projectColumns+` FROM projects WHERE id = $1 AND tenant_id = $2`,
		projectID, tenantID))
}

// errRollback прерывает tenant-транзакцию без потери причины ошибки:
// частичные изменения не коммитятся, а аудит отказа пишется отдельно.
var errRollback = errors.New("store: rollback requested")

// WithProject выполняет fn в tenant-транзакции с заблокированным проектом.
// Если проект не существует или принадлежит другому tenant — возвращает 404
// (не 403: наличие чужого объекта не раскрывается) и фиксирует попытку в
// аудите. Любая ошибка API внутри fn откатывает транзакцию целиком, поэтому
// частичные изменения не остаются в БД.
func (s *Store) WithProject(ctx context.Context, p Principal, projectID uuid.UUID,
	action string, meta RequestMeta, fn func(context.Context, pgx.Tx, *Project) error) error {

	var apiErr error
	var auditFail *AuditInput
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := lockProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				pid := projectID
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				auditFail = &AuditInput{
					ActorID: &p.ActorID, ProjectID: &pid,
					Action: action + ".not_found", TargetType: "project", TargetID: projectID.String(),
					Result: "denied", RequestID: meta.RequestID, IP: meta.IP,
					Metadata: map[string]any{"reason": "not_found_or_foreign"},
				}
				return errRollback
			}
			return err
		}
		if err := fn(ctx, tx, project); err != nil {
			var he *httpx.Error
			if errors.As(err, &he) && he.Status < 500 {
				pid := project.ID
				apiErr = err
				auditFail = &AuditInput{
					ActorID: &p.ActorID, ProjectID: &pid,
					Action: action + ".rejected", TargetType: "project", TargetID: projectID.String(),
					Result: "denied", RequestID: meta.RequestID, IP: meta.IP,
					Metadata: map[string]any{"code": he.Code, "status": he.Status},
				}
				return errRollback
			}
			return err
		}
		return nil
	})
	if errors.Is(err, errRollback) {
		err = nil
	}
	if err != nil {
		return err
	}
	if auditFail != nil {
		s.InsertAuditStandalone(ctx, p.TenantID, *auditFail)
	}
	return apiErr
}

// CreateProject создаёт проект и первую ревизию-снимок.
func (s *Store) CreateProject(ctx context.Context, p Principal, in domain.ProjectCreateInput, meta RequestMeta) (*Project, error) {
	var result *Project
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		code := strings.TrimSpace(in.Code)
		if code == "" {
			code = "PRJ-" + strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", "")[:8])
		}
		var assignee any
		if in.AssigneeID != nil && *in.AssigneeID != "" {
			id, parseErr := uuid.Parse(*in.AssigneeID)
			if parseErr != nil {
				return httpx.Unprocessable("invalid_field", "Некорректный ответственный",
					[]httpx.FieldError{{Field: "assignee_id", Code: "invalid_uuid", Message: "Ответственный должен быть UUID"}})
			}
			assignee = id
		}
		project, err := scanProject(tx.QueryRow(ctx, `
			INSERT INTO projects (tenant_id, code, title, status, stage, revision, assignee_id, created_by)
			VALUES ($1, $2, $3, 'DRAFT', 'draft', 1, $4, $5)
			RETURNING `+projectColumns,
			p.TenantID, code, strings.TrimSpace(in.Title), assignee, p.ActorID))
		if err != nil {
			if isUniqueViolation(err) {
				return httpx.Conflict("project_code_taken", "Проект с таким кодом уже существует в организации")
			}
			return err
		}
		snapshot, err := buildRevisionSnapshot(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_revisions (tenant_id, project_id, revision, snapshot, reason, created_by)
			VALUES ($1, $2, 1, $3, 'project.created', $4)`,
			p.TenantID, project.ID, mustJSON(snapshot), p.ActorID); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
			ActorID: &p.ActorID, ProjectID: &project.ID, Action: "project.created",
			TargetType: "project", TargetID: project.ID.String(),
			RequestID: meta.RequestID, IP: meta.IP,
			Metadata: map[string]any{"code": project.Code, "revision": project.Revision},
		}); err != nil {
			return err
		}
		result = project
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ListProjects возвращает страницу проектов.
func (s *Store) ListProjects(ctx context.Context, p Principal, f ProjectFilter) (*Page[Project], error) {
	if f.Limit <= 0 {
		f.Limit = 25
	}
	out := Page[Project]{Items: []Project{}}
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		args := []any{p.TenantID, f.Limit + 1}
		where := []string{"tenant_id = $1"}
		if f.Status != "" {
			args = append(args, f.Status)
			where = append(where, fmt.Sprintf("status = $%d", len(args)))
		}
		if f.Query != "" {
			args = append(args, "%"+escapeLike(strings.TrimSpace(f.Query))+"%")
			where = append(where, fmt.Sprintf("(code ILIKE $%d ESCAPE '\\' OR title ILIKE $%d ESCAPE '\\')", len(args), len(args)))
		}
		if f.Cursor != "" {
			ts, id, err := decodeCursor(f.Cursor)
			if err != nil {
				return err
			}
			args = append(args, ts, id)
			where = append(where, fmt.Sprintf("(updated_at, id) < ($%d, $%d)", len(args)-1, len(args)))
		}
		rows, err := tx.Query(ctx, `SELECT `+projectColumns+` FROM projects WHERE `+
			strings.Join(where, " AND ")+` ORDER BY updated_at DESC, id DESC LIMIT $2`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			project, err := scanProject(rows)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, *project)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out.Items) > f.Limit {
			last := out.Items[f.Limit-1]
			out.NextCursor = encodeCursor(last.UpdatedAt, last.ID)
			out.Items = out.Items[:f.Limit]
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetProject возвращает проект.
func (s *Store) GetProject(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) (*Project, error) {
	var project *Project
	err := s.WithProject(ctx, p, projectID, "project.read", meta,
		func(ctx context.Context, tx pgx.Tx, pr *Project) error {
			project = pr
			return nil
		})
	if err != nil {
		return nil, err
	}
	return project, nil
}

// PatchProject меняет название/ответственного и/или архивирует проект.
func (s *Store) PatchProject(ctx context.Context, p Principal, projectID uuid.UUID, in domain.ProjectPatchInput, meta RequestMeta) (*Project, error) {
	var result *Project
	err := s.WithProject(ctx, p, projectID, "project.updated", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			if in.ExpectedRevision != nil && *in.ExpectedRevision != project.Revision {
				return revisionConflict(*in.ExpectedRevision, project.Revision)
			}
			if in.Archived != nil {
				if *in.Archived && project.Status != domain.StatusArchived {
					if err := s.transitionLocked(ctx, tx, p, project, domain.StatusArchived, "project.archived", meta, true); err != nil {
						return err
					}
				} else if !*in.Archived && project.Status == domain.StatusArchived {
					back := domain.Status(project.StatusBeforeArch)
					if !domain.ValidStatus(back) || back == domain.StatusArchived {
						back = domain.StatusDraft
					}
					updated, err := scanProject(tx.QueryRow(ctx, `
						UPDATE projects SET status = $3, stage = $4, archived_at = NULL, status_before_archive = NULL
						WHERE id = $1 AND tenant_id = $2 RETURNING `+projectColumns,
						project.ID, p.TenantID, back, domain.Stage(back)))
					if err != nil {
						return err
					}
					project = updated
					if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
						ActorID: &p.ActorID, ProjectID: &project.ID, Action: "project.unarchived",
						TargetType: "project", TargetID: project.ID.String(),
						RequestID: meta.RequestID, IP: meta.IP,
					}); err != nil {
						return err
					}
				}
			}
			titleChanged := in.Title != nil && strings.TrimSpace(*in.Title) != project.Title
			assigneeChanged := false
			if in.AssigneeID != nil {
				current := ""
				if project.AssigneeID != nil {
					current = project.AssigneeID.String()
				}
				assigneeChanged = current != *in.AssigneeID
			}
			if titleChanged || assigneeChanged {
				if project.Status == domain.StatusArchived {
					return httpx.Conflict("project_archived", "Проект в архиве: изменения запрещены")
				}
				var title any
				if in.Title != nil {
					title = strings.TrimSpace(*in.Title)
				}
				var assignee any
				if in.AssigneeID != nil {
					if *in.AssigneeID == "" {
						assignee = nil
					} else {
						id, parseErr := uuid.Parse(*in.AssigneeID)
						if parseErr != nil {
							return httpx.Unprocessable("invalid_field", "Некорректный ответственный",
								[]httpx.FieldError{{Field: "assignee_id", Code: "invalid_uuid", Message: "Ответственный должен быть UUID"}})
						}
						assignee = id
					}
				}
				updated, err := scanProject(tx.QueryRow(ctx, `
					UPDATE projects SET
						title = COALESCE($3, title),
						assignee_id = CASE WHEN $4::boolean THEN $5 ELSE assignee_id END
					WHERE id = $1 AND tenant_id = $2 RETURNING `+projectColumns,
					project.ID, p.TenantID, title, in.AssigneeID != nil, assignee))
				if err != nil {
					return err
				}
				project = updated
				if err := bumpRevision(ctx, tx, p, project, "project.updated"); err != nil {
					return err
				}
				if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
					ActorID: &p.ActorID, ProjectID: &project.ID, Action: "project.updated",
					TargetType: "project", TargetID: project.ID.String(),
					RequestID: meta.RequestID, IP: meta.IP,
					Metadata: map[string]any{"revision": project.Revision},
				}); err != nil {
					return err
				}
			}
			result = project
			return nil
		})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func revisionConflict(expected, actual int) error {
	return httpx.NewWithFields(409, "revision_conflict",
		fmt.Sprintf("Проект уже изменён: текущая ревизия %d, ожидалась %d", actual, expected),
		[]httpx.FieldError{{
			Field: "expected_revision", Code: "revision_conflict",
			Message: fmt.Sprintf("Актуальная ревизия: %d. Обновите данные и повторите", actual),
		}})
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// bumpRevision увеличивает ревизию проекта и сохраняет снимок.
func bumpRevision(ctx context.Context, tx pgx.Tx, p Principal, project *Project, reason string) error {
	var revision int
	if err := tx.QueryRow(ctx, `
		UPDATE projects SET revision = revision + 1
		WHERE id = $1 AND tenant_id = $2 RETURNING revision`,
		project.ID, p.TenantID).Scan(&revision); err != nil {
		return err
	}
	project.Revision = revision
	snapshot, err := buildRevisionSnapshot(ctx, tx, p.TenantID, project.ID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO project_revisions (tenant_id, project_id, revision, snapshot, reason, created_by)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		p.TenantID, project.ID, revision, mustJSON(snapshot), reason, p.ActorID); err != nil {
		return err
	}
	// Устаревшие (не утверждённые) расчёты помечаются superseded: утверждённые
	// версии не переписываются и остаются в истории.
	if _, err := tx.Exec(ctx, `
		UPDATE calculations SET status = 'superseded'
		WHERE tenant_id = $1 AND project_id = $2 AND revision < $3 AND status IN ('pending', 'computed')`,
		p.TenantID, project.ID, revision); err != nil {
		return err
	}
	return nil
}

// buildRevisionSnapshot собирает неизменяемый снимок значимой ревизии.
func buildRevisionSnapshot(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID) (map[string]any, error) {
	project, err := readProject(ctx, tx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	snapshot := map[string]any{
		"taken_at": time.Now().UTC().Format(time.RFC3339),
		"project": map[string]any{
			"id": project.ID, "code": project.Code, "title": project.Title,
			"status": project.Status, "revision": project.Revision,
		},
		"assets":      []any{},
		"documents":   []any{},
		"evidence":    []any{},
		"comparables": []any{},
		"assignment":  nil,
	}

	rows, err := tx.Query(ctx, `
		SELECT id, kind, address, region, city, cadastral_no, coalesce(area_m2::text, ''),
		       coalesce(floors, 0), year_built, walls, condition,
		       coalesce(lat::text, ''), coalesce(lon::text, '')
		FROM assets WHERE tenant_id = $1 AND project_id = $2 ORDER BY created_at`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	assets := []any{}
	for rows.Next() {
		var id uuid.UUID
		var kind, address, region, city, cadastral, area, walls, condition, lat, lon string
		var floors int
		var year pgtype.Int4
		if err := rows.Scan(&id, &kind, &address, &region, &city, &cadastral, &area,
			&floors, &year, &walls, &condition, &lat, &lon); err != nil {
			rows.Close()
			return nil, err
		}
		// Год постройки может отсутствовать (например, в реальных ADS-объявлениях
		// он часто NULL). Не подменяем его нулём: report snapshot требует
		// year_built >= 1000, поэтому отсутствие передаётся как null.
		var yearVal any
		if year.Valid && year.Int32 > 0 {
			yearVal = int(year.Int32)
		}
		assets = append(assets, map[string]any{
			"id": id, "kind": kind, "address": address, "region": region, "city": city,
			"cadastral_no": cadastral, "area_m2": area, "floors": floors, "year_built": yearVal,
			"walls": walls, "condition": condition, "lat": lat, "lon": lon,
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	snapshot["assets"] = assets

	var purpose, valueType, customer, restrictions, basis string
	var valuationDate *string
	err = tx.QueryRow(ctx, `
		SELECT purpose, value_type, to_char(valuation_date, 'YYYY-MM-DD'), customer, restrictions, basis
		FROM assignments WHERE tenant_id = $1 AND project_id = $2`, tenantID, projectID).
		Scan(&purpose, &valueType, &valuationDate, &customer, &restrictions, &basis)
	if err == nil {
		snapshot["assignment"] = map[string]any{
			"purpose": purpose, "value_type": valueType, "valuation_date": valuationDate,
			"customer": customer, "restrictions": restrictions, "basis": basis,
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	docRows, err := tx.Query(ctx, `
		SELECT id, filename, sha256, kind, status, version, mime, size_bytes
		FROM documents WHERE tenant_id = $1 AND project_id = $2 ORDER BY uploaded_at`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	documents := []any{}
	for docRows.Next() {
		var id uuid.UUID
		var filename, sha, kind, status, mime string
		var version int
		var size int64
		if err := docRows.Scan(&id, &filename, &sha, &kind, &status, &version, &mime, &size); err != nil {
			docRows.Close()
			return nil, err
		}
		documents = append(documents, map[string]any{
			"id": id, "filename": filename, "sha256": sha, "kind": kind,
			"status": status, "version": version, "mime": mime, "size_bytes": size,
		})
	}
	docRows.Close()
	if err := docRows.Err(); err != nil {
		return nil, err
	}
	snapshot["documents"] = documents

	evRows, err := tx.Query(ctx, `
		SELECT id, field_key, value_type, coalesce(value_text, ''),
		       coalesce(value_num::text, ''), coalesce(to_char(value_date, 'YYYY-MM-DD'), ''),
		       coalesce(value_bool, false), coalesce(unit, ''), coalesce(currency, ''),
		       review_status, coalesce(confidence::text, '')
		FROM evidence WHERE tenant_id = $1 AND project_id = $2 ORDER BY created_at`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	evidence := []any{}
	for evRows.Next() {
		var id uuid.UUID
		var fieldKey, valueType, text, num, date, unit, currency, status, confidence string
		var boolVal bool
		if err := evRows.Scan(&id, &fieldKey, &valueType, &text, &num, &date, &boolVal,
			&unit, &currency, &status, &confidence); err != nil {
			evRows.Close()
			return nil, err
		}
		evidence = append(evidence, map[string]any{
			"id": id, "field_key": fieldKey, "value_type": valueType,
			"value_text": text, "value_num": num, "value_date": date, "value_bool": boolVal,
			"unit": unit, "currency": currency, "review_status": status, "confidence": confidence,
		})
	}
	evRows.Close()
	if err := evRows.Err(); err != nil {
		return nil, err
	}
	snapshot["evidence"] = evidence

	cmpRows, err := tx.Query(ctx, `
		SELECT id, status, coalesce(observation_id, ''), source, coalesce(source_url, ''),
		       coalesce(to_char(observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		       selection_reason, snapshot, coalesce(rank, 0)
		FROM comparable_snapshots WHERE tenant_id = $1 AND project_id = $2 ORDER BY created_at`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	comparables := []any{}
	for cmpRows.Next() {
		var id uuid.UUID
		var status, observationID, source, sourceURL, observedAt, reason string
		var snap []byte
		var rank int
		if err := cmpRows.Scan(&id, &status, &observationID, &source, &sourceURL,
			&observedAt, &reason, &snap, &rank); err != nil {
			cmpRows.Close()
			return nil, err
		}
		var snapshotObj map[string]any
		decodeJSON(snap, &snapshotObj)
		item := map[string]any{
			"id": id, "status": status, "observation_id": observationID,
			"source": source, "source_url": sourceURL, "observed_at": observedAt,
			"rank": rank, "selection_reason": reason, "snapshot": snapshotObj,
		}
		comparables = append(comparables, item)
	}
	cmpRows.Close()
	if err := cmpRows.Err(); err != nil {
		return nil, err
	}
	snapshot["comparables"] = comparables
	return snapshot, nil
}

// --------------------------------------------------------------- переходы

// transitionLocked выполняет атомарный переход статуса: проверка диаграммы,
// UPDATE, аудит, уведомление ответственного и outbox-событие в одной транзакции.
func (s *Store) transitionLocked(ctx context.Context, tx pgx.Tx, p Principal, project *Project,
	to domain.Status, action string, meta RequestMeta, archive bool) error {

	from := project.Status
	if from == to {
		return nil
	}
	if err := domain.CheckTransition(from, to); err != nil {
		return httpx.Conflict("invalid_transition",
			fmt.Sprintf("Переход %s → %s запрещён диаграммой состояний", from, to))
	}
	var archivedAt any
	var before any
	if archive {
		archivedAt = time.Now().UTC()
		before = string(from)
	}
	var revision int
	err := tx.QueryRow(ctx, `
		UPDATE projects SET
			status = $3,
			stage = $4,
			archived_at = CASE WHEN $5::boolean THEN $6 ELSE archived_at END,
			status_before_archive = CASE WHEN $5::boolean THEN $7 ELSE status_before_archive END
		WHERE id = $1 AND tenant_id = $2 AND status = $8
		RETURNING revision`,
		project.ID, p.TenantID, to, domain.Stage(to), archive, archivedAt, before, from).Scan(&revision)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.Conflict("project_state_changed", "Статус проекта изменился, повторите действие")
		}
		return err
	}
	project.Status = to
	project.Stage = domain.Stage(to)
	project.Revision = revision
	if archive {
		archived := archivedAt.(time.Time)
		project.ArchivedAt = &archived
	}
	project.AllowedNext = nil
	for _, st := range domain.AllowedNext(to) {
		project.AllowedNext = append(project.AllowedNext, string(st))
	}

	if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
		ActorID: &p.ActorID, ProjectID: &project.ID, Action: action,
		TargetType: "project", TargetID: project.ID.String(),
		RequestID: meta.RequestID, IP: meta.IP,
		Metadata: map[string]any{"from": string(from), "to": string(to), "revision": revision},
	}); err != nil {
		return err
	}

	// Уведомление ответственному (или автору операции, если ответственный не задан).
	recipient := p.ActorID
	if project.AssigneeID != nil {
		recipient = *project.AssigneeID
	}
	if err := Notify(ctx, tx, p.TenantID, recipient, "project_status",
		"Статус проекта изменён", fmt.Sprintf("%s → %s", from, to), &project.ID, nil); err != nil {
		return err
	}

	env, err := evt.New("project.status_changed.v1", map[string]any{
		"project_id": project.ID, "from": string(from), "to": string(to),
		"revision": revision, "stage": domain.Stage(to),
	}, evt.WithTenant(p.TenantID), evt.WithActor(p.ActorID),
		evt.WithProject(project.ID, int64(revision)), evt.WithCorrelation(meta.CorrelationID, uuid.Nil, ""))
	if err != nil {
		return err
	}
	return EmitEvent(ctx, tx, env)
}

// TransitionTo выполняет переход по требованию API (используется внутри store).
func (s *Store) TransitionTo(ctx context.Context, p Principal, projectID uuid.UUID,
	to domain.Status, action string, meta RequestMeta) (*Project, error) {
	var result *Project
	err := s.WithProject(ctx, p, projectID, action, meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			if err := s.transitionLocked(ctx, tx, p, project, to, action, meta, to == domain.StatusArchived); err != nil {
				return err
			}
			result = project
			return nil
		})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// autoTransition переводит проект, если он находится в ожидаемом статусе.
// Нужен для шагов, которые не являются отдельным API-действием (например,
// «все факты подтверждены»).
func (s *Store) autoTransition(ctx context.Context, tx pgx.Tx, p Principal, project *Project,
	from, to domain.Status, action string, meta RequestMeta) error {
	if project.Status != from {
		return nil
	}
	return s.transitionLocked(ctx, tx, p, project, to, action, meta, false)
}

// ---------------------------------------------------------------- объекты

const assetColumns = `id, tenant_id, project_id, kind, address, region, city, cadastral_no,
	coalesce(area_m2::text, ''), floors, year_built, walls, condition,
	coalesce(lat::text, ''), coalesce(lon::text, ''), attributes, created_at, updated_at`

func scanAsset(row pgx.Row) (*Asset, error) {
	var a Asset
	var area, lat, lon string
	var attrs []byte
	err := row.Scan(&a.ID, &a.TenantID, &a.ProjectID, &a.Kind, &a.Address, &a.Region, &a.City,
		&a.CadastralNo, &area, &a.Floors, &a.YearBuilt, &a.Walls, &a.Condition, &lat, &lon,
		&attrs, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if area != "" {
		a.AreaM2 = &area
	}
	if lat != "" {
		var f float64
		if _, err := fmt.Sscanf(lat, "%g", &f); err == nil {
			a.Lat = &f
		}
	}
	if lon != "" {
		var f float64
		if _, err := fmt.Sscanf(lon, "%g", &f); err == nil {
			a.Lon = &f
		}
	}
	decodeJSON(attrs, &a.Attributes)
	return &a, nil
}

// CreateAsset добавляет объект оценки и повышает ревизию проекта.
func (s *Store) CreateAsset(ctx context.Context, p Principal, projectID uuid.UUID,
	in domain.AssetInput, meta RequestMeta) (*Asset, error) {

	var result *Asset
	err := s.WithProject(ctx, p, projectID, "asset.created", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			if in.ExpectedRevision != nil && *in.ExpectedRevision != project.Revision {
				return revisionConflict(*in.ExpectedRevision, project.Revision)
			}
			if project.Status == domain.StatusArchived {
				return httpx.Conflict("project_archived", "Проект в архиве: изменения запрещены")
			}
			asset, err := scanAsset(tx.QueryRow(ctx, `
				INSERT INTO assets (tenant_id, project_id, kind, address, region, city, cadastral_no,
					area_m2, floors, year_built, walls, condition, lat, lon, attributes)
				VALUES ($1, $2, $3, coalesce($4, ''), coalesce($5, ''), coalesce($6, ''),
					coalesce($7, ''), nullif($8::text, '')::numeric, $9, $10,
					coalesce($11, ''), coalesce($12, ''), nullif($13::text, '')::numeric,
					nullif($14::text, '')::numeric, $15)
				RETURNING `+assetColumns,
				p.TenantID, project.ID, in.Kind, in.Address, in.Region, in.City, in.CadastralNo,
				derefString(in.AreaM2), in.Floors, in.YearBuilt, in.Walls, in.Condition,
				floatPtrString(in.Lat), floatPtrString(in.Lon), mustJSON(orEmptyMap(in.Attributes))))
			if err != nil {
				return err
			}
			if err := bumpRevision(ctx, tx, p, project, "asset.created"); err != nil {
				return err
			}
			if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
				ActorID: &p.ActorID, ProjectID: &project.ID, Action: "asset.created",
				TargetType: "asset", TargetID: asset.ID.String(),
				RequestID: meta.RequestID, IP: meta.IP,
				Metadata: map[string]any{"kind": asset.Kind, "revision": project.Revision},
			}); err != nil {
				return err
			}
			result = asset
			return nil
		})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// UpdateAsset изменяет объект оценки.
func (s *Store) UpdateAsset(ctx context.Context, p Principal, projectID, assetID uuid.UUID,
	in domain.AssetInput, meta RequestMeta) (*Asset, error) {

	var result *Asset
	err := s.WithProject(ctx, p, projectID, "asset.updated", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			if in.ExpectedRevision != nil && *in.ExpectedRevision != project.Revision {
				return revisionConflict(*in.ExpectedRevision, project.Revision)
			}
			if project.Status == domain.StatusArchived {
				return httpx.Conflict("project_archived", "Проект в архиве: изменения запрещены")
			}
			asset, err := scanAsset(tx.QueryRow(ctx, `
				UPDATE assets SET
					kind = COALESCE($4, kind),
					address = COALESCE($5, address),
					region = COALESCE($6, region),
					city = COALESCE($7, city),
					cadastral_no = COALESCE($8, cadastral_no),
					area_m2 = CASE WHEN $9::boolean THEN nullif($10::text, '')::numeric ELSE area_m2 END,
					floors = CASE WHEN $11::boolean THEN $12 ELSE floors END,
					year_built = CASE WHEN $13::boolean THEN $14 ELSE year_built END,
					walls = COALESCE($15, walls),
					condition = COALESCE($16, condition),
					lat = CASE WHEN $17::boolean THEN nullif($18::text, '')::numeric ELSE lat END,
					lon = CASE WHEN $19::boolean THEN nullif($20::text, '')::numeric ELSE lon END,
					attributes = COALESCE($21, attributes)
				WHERE id = $1 AND tenant_id = $2 AND project_id = $3
				RETURNING `+assetColumns,
				assetID, p.TenantID, project.ID,
				nullableString(in.Kind), in.Address, in.Region, in.City, in.CadastralNo,
				in.AreaM2 != nil, derefString(in.AreaM2),
				in.Floors != nil, in.Floors,
				in.YearBuilt != nil, in.YearBuilt,
				in.Walls, in.Condition,
				in.Lat != nil, floatPtrString(in.Lat),
				in.Lon != nil, floatPtrString(in.Lon),
				nilIfNil(in.Attributes)))
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					_ = InsertAudit(ctx, tx, p.TenantID, AuditInput{
						ActorID: &p.ActorID, ProjectID: &project.ID, Action: "asset.not_found",
						TargetType: "asset", TargetID: assetID.String(), Result: "denied",
						RequestID: meta.RequestID, IP: meta.IP,
					})
					return httpx.NotFound("asset_not_found", "Объект оценки не найден")
				}
				return err
			}
			if err := bumpRevision(ctx, tx, p, project, "asset.updated"); err != nil {
				return err
			}
			if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
				ActorID: &p.ActorID, ProjectID: &project.ID, Action: "asset.updated",
				TargetType: "asset", TargetID: asset.ID.String(),
				RequestID: meta.RequestID, IP: meta.IP,
				Metadata: map[string]any{"revision": project.Revision},
			}); err != nil {
				return err
			}
			result = asset
			return nil
		})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ListAssets возвращает объекты проекта.
func (s *Store) ListAssets(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) ([]Asset, error) {
	out := []Asset{}
	err := s.WithProject(ctx, p, projectID, "asset.list", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			rows, err := tx.Query(ctx, `SELECT `+assetColumns+`
				FROM assets WHERE tenant_id = $1 AND project_id = $2 ORDER BY created_at, id`,
				p.TenantID, project.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				asset, err := scanAsset(rows)
				if err != nil {
					return err
				}
				out = append(out, *asset)
			}
			return rows.Err()
		})
	return out, err
}

// -------------------------------------------------------------- задание

// GetAssignment возвращает задание на оценку (или 404).
func (s *Store) GetAssignment(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) (*Assignment, error) {
	var result *Assignment
	err := s.WithProject(ctx, p, projectID, "assignment.read", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			var a Assignment
			var snapshot []byte
			err := tx.QueryRow(ctx, `
				SELECT project_id, purpose, value_type, to_char(valuation_date, 'YYYY-MM-DD'),
				       customer, restrictions, basis, client_id, client_snapshot, updated_at
				FROM assignments WHERE tenant_id = $1 AND project_id = $2`,
				p.TenantID, project.ID).
				Scan(&a.ProjectID, &a.Purpose, &a.ValueType, &a.ValuationDate,
					&a.Customer, &a.Restrictions, &a.Basis, &a.ClientID, &snapshot, &a.UpdatedAt)
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.NotFound("assignment_not_found", "Задание на оценку не заполнено")
			}
			if err != nil {
				return err
			}
			if len(snapshot) > 0 {
				_ = json.Unmarshal(snapshot, &a.ClientSnapshot)
			}
			result = &a
			return nil
		})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// UpsertAssignment создаёт или заменяет задание на оценку.
func (s *Store) UpsertAssignment(ctx context.Context, p Principal, projectID uuid.UUID,
	in domain.AssignmentInput, meta RequestMeta) (*Assignment, error) {

	var result *Assignment
	err := s.WithProject(ctx, p, projectID, "assignment.updated", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			if in.ExpectedRevision != nil && *in.ExpectedRevision != project.Revision {
				return revisionConflict(*in.ExpectedRevision, project.Revision)
			}
			if project.Status == domain.StatusArchived {
				return httpx.Conflict("project_archived", "Проект в архиве: изменения запрещены")
			}
			// Клиент из справочника: фиксируем ссылку и снимок реквизитов,
			// чтобы изменение карточки не переписывало историю заданий.
			var clientID any
			clientSnapshot := []byte(`{}`)
			var customer any
			if in.Customer != nil && strings.TrimSpace(*in.Customer) != "" {
				customer = strings.TrimSpace(*in.Customer)
			}
			if in.ClientID != nil && strings.TrimSpace(*in.ClientID) != "" {
				cid, parseErr := uuid.Parse(strings.TrimSpace(*in.ClientID))
				if parseErr != nil {
					return httpx.Unprocessable("invalid_field", "Некорректный client_id",
						[]httpx.FieldError{{Field: "client_id", Code: "invalid_uuid", Message: "Ожидается UUID"}})
				}
				client, err := clientForAssignment(ctx, tx, p.TenantID, cid)
				if err != nil {
					return err
				}
				if customer == nil {
					customer = client.Name
				}
				clientID = cid
				if clientSnapshot, err = json.Marshal(client.Snapshot()); err != nil {
					return err
				}
			}
			var a Assignment
			var returnedSnapshot []byte
			err := tx.QueryRow(ctx, `
				INSERT INTO assignments (tenant_id, project_id, purpose, value_type, valuation_date,
					customer, restrictions, basis, client_id, client_snapshot)
				VALUES ($1, $2, $3, $4, nullif($5::text, '')::date, coalesce($6::text, ''), coalesce($7::text, ''), coalesce($8::text, ''),
				        $9::uuid, $10::jsonb)
				ON CONFLICT (project_id) DO UPDATE SET
					purpose = EXCLUDED.purpose,
					value_type = EXCLUDED.value_type,
					valuation_date = EXCLUDED.valuation_date,
					customer = EXCLUDED.customer,
					restrictions = EXCLUDED.restrictions,
					basis = EXCLUDED.basis,
					client_id = EXCLUDED.client_id,
					client_snapshot = EXCLUDED.client_snapshot
				RETURNING project_id, purpose, value_type, to_char(valuation_date, 'YYYY-MM-DD'),
					customer, restrictions, basis, client_id, client_snapshot, updated_at`,
				p.TenantID, project.ID, in.Purpose, in.ValueType, in.ValuationDate,
				customer, derefString(in.Restrictions), derefString(in.Basis),
				clientID, clientSnapshot).
				Scan(&a.ProjectID, &a.Purpose, &a.ValueType, &a.ValuationDate,
					&a.Customer, &a.Restrictions, &a.Basis, &a.ClientID, &returnedSnapshot, &a.UpdatedAt)
			if len(returnedSnapshot) > 0 {
				_ = json.Unmarshal(returnedSnapshot, &a.ClientSnapshot)
			}
			if err != nil {
				return err
			}
			if err := bumpRevision(ctx, tx, p, project, "assignment.updated"); err != nil {
				return err
			}
			if err := InsertAudit(ctx, tx, p.TenantID, AuditInput{
				ActorID: &p.ActorID, ProjectID: &project.ID, Action: "assignment.updated",
				TargetType: "assignment", TargetID: project.ID.String(),
				RequestID: meta.RequestID, IP: meta.IP,
				Metadata: map[string]any{"revision": project.Revision},
			}); err != nil {
				return err
			}
			result = &a
			return nil
		})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ------------------------------------------------------- проверки состояния

// requireApprovedEvidence требует отсутствия неподтверждённых фактов.
func requireApprovedEvidence(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID) error {
	var pending int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM evidence
		WHERE tenant_id = $1 AND project_id = $2 AND review_status IN ('proposed', 'conflict')`,
		tenantID, projectID).Scan(&pending); err != nil {
		return err
	}
	if pending > 0 {
		return httpx.Conflict("evidence_not_approved",
			fmt.Sprintf("Есть неподтверждённые факты (%d). Утвердите или отклоните их", pending))
	}
	return nil
}

// requireApprovedComparables требует наличия утверждённых аналогов и отсутствия
// нерассмотренных кандидатов.
func requireApprovedComparables(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID) error {
	var approved, proposed int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status = 'approved'),
		       count(*) FILTER (WHERE status = 'proposed')
		FROM comparable_snapshots WHERE tenant_id = $1 AND project_id = $2`,
		tenantID, projectID).Scan(&approved, &proposed); err != nil {
		return err
	}
	if approved == 0 {
		return httpx.Conflict("comparables_not_approved", "Нет утверждённых аналогов")
	}
	if proposed > 0 {
		return httpx.Conflict("comparables_not_reviewed",
			fmt.Sprintf("Есть нерассмотренные аналоги-кандидаты (%d)", proposed))
	}
	return nil
}

// helpers для nullable-параметров

func nullableString(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func nilIfNil(m map[string]any) any {
	if m == nil {
		return nil
	}
	return mustJSON(m)
}

func derefString(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func floatPtrString(f *float64) any {
	if f == nil {
		return nil
	}
	return fmt.Sprintf("%v", *f)
}

func orEmptyMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}
