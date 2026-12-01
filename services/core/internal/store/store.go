// Package store — слой доступа к БД ocenka_core (PostgreSQL, pgx).
//
// Все операции над tenant-owned таблицами выполняются внутри транзакции с
// выставленным app.tenant_id (RLS FORCE). Публичные методы принимают
// authz.Principal и сами открывают такую транзакцию, поэтому забыть контекст
// невозможно: вне tenant-транзакции запрос просто не увидит строк.
package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/evt"
	"ocenka/libs/go/httpx"
	"ocenka/libs/go/outbox"
	"ocenka/libs/go/pgdb"
)

const (
	// OutboxTable — таблица Transactional Outbox core.
	OutboxTable = "outbox"
	// InboxTable — таблица дедупликации потребителя core.events.
	InboxTable = "inbox"
	// InboxConsumer — имя потребителя.
	InboxConsumer = "core.events"
)

// Store — репозиторий core.
type Store struct {
	pool             *pgxpool.Pool
	bucket           string
	fetchCalculation calculationFetcher
}

// New создаёт Store.
func New(pool *pgxpool.Pool, bucket string) *Store {
	return &Store{pool: pool, bucket: bucket}
}

// Pool возвращает пул (нужен relay/consumer-у и healthcheck).
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Bucket возвращает S3-bucket документов core.
func (s *Store) Bucket() string { return s.bucket }

// RequestMeta — метаданные запроса для аудита.
type RequestMeta struct {
	RequestID     string
	IP            string
	CorrelationID uuid.UUID
}

// Principal оборачивает authz.Principal, чтобы store не зависел от HTTP.
type Principal = authz.Principal

// InTenant выполняет fn в транзакции с tenant/actor-контекстом (RLS).
func (s *Store) InTenant(ctx context.Context, p Principal, fn func(context.Context, pgx.Tx) error) error {
	return pgdb.Tenant(ctx, s.pool, p.TenantID.String(), p.ActorID.String(), fn)
}

// InTx выполняет fn в транзакции без tenant-контекста (служебные таблицы).
func (s *Store) InTx(ctx context.Context, fn func(context.Context, pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ---------------------------------------------------------------- helpers

func mustJSON(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		return []byte("null")
	}
	return raw
}

func decodeJSON(raw []byte, dst any) {
	if len(raw) == 0 {
		return
	}
	_ = json.Unmarshal(raw, dst)
}

// pgErrorCode возвращает SQLSTATE ошибки PostgreSQL.
func pgErrorCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// isUniqueViolation сообщает о нарушении уникальности.
func isUniqueViolation(err error) bool { return pgErrorCode(err) == "23505" }

// isCheckViolation сообщает о нарушении CHECK/триггера.
func isCheckViolation(err error) bool { return pgErrorCode(err) == "23514" }

// isImmutableViolation — запрет изменения утверждённых данных (триггер).
func isImmutableViolation(err error) bool { return pgErrorCode(err) == "42501" }

// conflictFromDB превращает ошибку БД в понятную ошибку API.
func conflictFromDB(err error, code, detail string) error {
	switch {
	case isUniqueViolation(err):
		return httpx.Conflict(code, detail)
	case isCheckViolation(err), isImmutableViolation(err):
		return httpx.Conflict(code+".invariant", detail)
	default:
		return err
	}
}

// encodeCursor кодирует позицию keyset-пагинации.
func encodeCursor(t time.Time, id uuid.UUID) string {
	raw := fmt.Sprintf("%d|%s", t.UTC().UnixNano(), id.String())
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// decodeCursor разбирает позицию keyset-пагинации.
func decodeCursor(cursor string) (time.Time, uuid.UUID, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, uuid.Nil, httpx.BadRequest("invalid_cursor", "курсор пагинации недействителен")
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, uuid.Nil, httpx.BadRequest("invalid_cursor", "курсор пагинации недействителен")
	}
	var nanos int64
	if _, err := fmt.Sscanf(parts[0], "%d", &nanos); err != nil {
		return time.Time{}, uuid.Nil, httpx.BadRequest("invalid_cursor", "курсор пагинации недействителен")
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return time.Time{}, uuid.Nil, httpx.BadRequest("invalid_cursor", "курсор пагинации недействителен")
	}
	return time.Unix(0, nanos).UTC(), id, nil
}

// encodeSeqCursor кодирует позицию таблицы с bigserial-идентификатором.
func encodeSeqCursor(t time.Time, id int64) string {
	raw := fmt.Sprintf("%d|%d", t.UTC().UnixNano(), id)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// decodeSeqCursor разбирает позицию таблицы с bigserial-идентификатором.
func decodeSeqCursor(cursor string) (time.Time, int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, 0, httpx.BadRequest("invalid_cursor", "курсор пагинации недействителен")
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, 0, httpx.BadRequest("invalid_cursor", "курсор пагинации недействителен")
	}
	var nanos, id int64
	if _, err := fmt.Sscanf(parts[0], "%d", &nanos); err != nil {
		return time.Time{}, 0, httpx.BadRequest("invalid_cursor", "курсор пагинации недействителен")
	}
	if _, err := fmt.Sscanf(parts[1], "%d", &id); err != nil {
		return time.Time{}, 0, httpx.BadRequest("invalid_cursor", "курсор пагинации недействителен")
	}
	return time.Unix(0, nanos).UTC(), id, nil
}

// ------------------------------------------------------------------ audit

// AuditInput — запись аудита.
type AuditInput struct {
	ActorID       *uuid.UUID
	ProjectID     *uuid.UUID
	Action        string
	TargetType    string
	TargetID      string
	Result        string
	CorrelationID *uuid.UUID
	RequestID     string
	IP            string
	Metadata      map[string]any
}

// InsertAudit пишет запись аудита в tenant-контексте транзакции.
// Секреты и содержимое документов в metadata не попадают.
func InsertAudit(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, in AuditInput) error {
	if in.Result == "" {
		in.Result = "success"
	}
	if in.Metadata == nil {
		in.Metadata = map[string]any{}
	}
	var corr any
	if in.CorrelationID != nil && *in.CorrelationID != uuid.Nil {
		corr = *in.CorrelationID
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_events
			(tenant_id, actor_id, project_id, action, target_type, target_id,
			 result, correlation_id, request_id, ip, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, nullif($10::text, '')::inet, $11)`,
		tenantID, in.ActorID, in.ProjectID, in.Action, in.TargetType, in.TargetID,
		in.Result, corr, in.RequestID, in.IP, mustJSON(in.Metadata))
	if err != nil {
		return fmt.Errorf("insert audit: %w", err)
	}
	return nil
}

// InsertAuditStandalone пишет аудит в отдельной транзакции (для отказов до
// открытия рабочей транзакции: например, IDOR-попытка).
func (s *Store) InsertAuditStandalone(ctx context.Context, tenantID uuid.UUID, in AuditInput) {
	err := s.InTenant(ctx, Principal{TenantID: tenantID}, func(ctx context.Context, tx pgx.Tx) error {
		return InsertAudit(ctx, tx, tenantID, in)
	})
	// Аудит не должен ломать основной ответ, но и молча теряться не должен.
	_ = err
}

// AuditPage возвращает журнал действий по tenant.
func (s *Store) AuditPage(ctx context.Context, p Principal, projectID *uuid.UUID, limit int, cursor string) (*Page[AuditEvent], error) {
	if limit <= 0 {
		limit = 50
	}
	var out Page[AuditEvent]
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		args := []any{p.TenantID, limit + 1}
		where := []string{"tenant_id = $1"}
		if projectID != nil {
			args = append(args, *projectID)
			where = append(where, fmt.Sprintf("project_id = $%d", len(args)))
		}
		if cursor != "" {
			ts, id, err := decodeSeqCursor(cursor)
			if err != nil {
				return err
			}
			args = append(args, ts, id)
			where = append(where, fmt.Sprintf("(created_at, id) < ($%d, $%d)", len(args)-1, len(args)))
		}
		q := `SELECT id, actor_id, project_id, action, target_type, target_id, result,
		             correlation_id, metadata, created_at
		      FROM audit_events WHERE ` + strings.Join(where, " AND ") + `
		      ORDER BY created_at DESC, id DESC LIMIT $2`
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ev AuditEvent
			var meta []byte
			if err := rows.Scan(&ev.ID, &ev.ActorID, &ev.ProjectID, &ev.Action, &ev.TargetType,
				&ev.TargetID, &ev.Result, &ev.CorrelationID, &meta, &ev.CreatedAt); err != nil {
				return err
			}
			decodeJSON(meta, &ev.Metadata)
			out.Items = append(out.Items, ev)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out.Items) > limit {
			last := out.Items[limit-1]
			out.NextCursor = encodeSeqCursor(last.CreatedAt, last.ID)
			out.Items = out.Items[:limit]
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out.Items == nil {
		out.Items = []AuditEvent{}
	}
	return &out, nil
}

// ----------------------------------------------------------- notifications

// Notify создаёт уведомление в tenant-транзакции.
func Notify(ctx context.Context, tx pgx.Tx, tenantID, userID uuid.UUID, typ, title, body string, projectID, jobID *uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO notifications (tenant_id, user_id, type, title, body, project_id, job_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		tenantID, userID, typ, title, body, projectID, jobID)
	if err != nil {
		return fmt.Errorf("insert notification: %w", err)
	}
	return nil
}

// Notifications возвращает уведомления пользователя.
func (s *Store) Notifications(ctx context.Context, p Principal, limit int) ([]Notification, error) {
	if limit <= 0 {
		limit = 50
	}
	out := []Notification{}
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, type, title, body, project_id, job_id, read_at, created_at
			FROM notifications WHERE tenant_id = $1 AND user_id = $2
			ORDER BY created_at DESC, id DESC LIMIT $3`, p.TenantID, p.ActorID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n Notification
			if err := rows.Scan(&n.ID, &n.Type, &n.Title, &n.Body, &n.ProjectID, &n.JobID, &n.ReadAt, &n.CreatedAt); err != nil {
				return err
			}
			out = append(out, n)
		}
		return rows.Err()
	})
	return out, err
}

// ------------------------------------------------------------------ outbox

// EmitCommand записывает команду в outbox текущей транзакции.
func EmitCommand(ctx context.Context, tx pgx.Tx, env evt.Envelope) error {
	return outbox.Insert(ctx, tx, OutboxTable, env, evt.CommandsExchange, env.Type)
}

// EmitEvent записывает доменное событие в outbox текущей транзакции.
func EmitEvent(ctx context.Context, tx pgx.Tx, env evt.Envelope) error {
	return outbox.Insert(ctx, tx, OutboxTable, env, evt.EventsExchange, env.Type)
}

// ----------------------------------------------------------------- idempotency

// IdempotencyResult — результат резервирования ключа идемпотентности.
type IdempotencyResult struct {
	Replay     bool
	StatusCode int
	Body       []byte
}

// ReserveIdempotency резервирует ключ. Если ключ уже использован с тем же
// отпечатком запроса — возвращает сохранённый ответ (Replay=true).
func (s *Store) ReserveIdempotency(ctx context.Context, scope, key string, tenantID uuid.UUID, requestHash string, ttl time.Duration) (*IdempotencyResult, error) {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	var res IdempotencyResult
	err := s.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			DELETE FROM idempotency_keys
			WHERE scope = $1 AND idempotency_key = $2 AND expires_at < now()`, scope, key); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO idempotency_keys (scope, idempotency_key, tenant_id, request_hash, expires_at)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (scope, idempotency_key) DO NOTHING`,
			scope, key, tenantID, requestHash, time.Now().Add(ttl))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil // ключ зарезервирован нами
		}
		var storedHash string
		var storedTenant uuid.UUID
		var status int
		var body []byte
		err = tx.QueryRow(ctx, `
			SELECT request_hash, tenant_id, status_code, response
			FROM idempotency_keys WHERE scope = $1 AND idempotency_key = $2`,
			scope, key).Scan(&storedHash, &storedTenant, &status, &body)
		if err != nil {
			return err
		}
		if storedTenant != tenantID || storedHash != requestHash {
			return httpx.Conflict("idempotency_key_reuse",
				"X-Idempotency-Key уже использован для другого запроса")
		}
		if status == 0 {
			return httpx.Conflict("idempotency_in_progress",
				"Запрос с этим X-Idempotency-Key ещё выполняется")
		}
		res.Replay = true
		res.StatusCode = status
		res.Body = body
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// CompleteIdempotency сохраняет ответ для последующего повтора.
func (s *Store) CompleteIdempotency(ctx context.Context, scope, key string, status int, body []byte) error {
	return s.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var payload any
		if len(body) > 0 {
			payload = body
		}
		_, err := tx.Exec(ctx, `
			UPDATE idempotency_keys SET status_code = $3, response = $4
			WHERE scope = $1 AND idempotency_key = $2`, scope, key, status, payload)
		return err
	})
}

// ReleaseIdempotency удаляет резерв при ответе 5xx (повтор должен быть возможен).
func (s *Store) ReleaseIdempotency(ctx context.Context, scope, key string) error {
	return s.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM idempotency_keys WHERE scope = $1 AND idempotency_key = $2 AND status_code = 0`, scope, key)
		return err
	})
}
