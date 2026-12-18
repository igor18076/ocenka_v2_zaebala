package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/libs/go/obs"
	"ocenka/services/core/internal/clients"
	"ocenka/services/core/internal/store"
)

type ctxKey int

const sessionCtxKey ctxKey = iota

const (
	maxJSONBody      = 4 << 20
	maxIdemBody      = 8 << 20
	maxBufferedReply = 1 << 20
)

// wrap собирает цепочку обработки запроса: сессия → права → CSRF →
// идемпотентность → handler.
func (s *Server) wrap(route Route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		meta := requestMeta(r)
		var principal authz.Principal
		if !route.Public {
			session, err := s.resolveSession(r)
			if err != nil {
				httpx.WriteError(w, r, err)
				return
			}
			principal = principalFromSession(session, meta.RequestID)
			if !route.NoTenant && principal.TenantID == uuid.Nil {
				httpx.WriteError(w, r, httpx.Forbidden("tenant_required",
					"Выберите активную организацию: POST /api/v1/me/active-organization"))
				return
			}
			if route.Perm != "" && !principal.Has(route.Perm) {
				s.auditDenied(r.Context(), principal, meta, "permission_denied", route.Perm)
				httpx.WriteError(w, r, httpx.Forbidden("permission_denied",
					"Недостаточно прав для операции: "+route.Perm))
				return
			}
			// Дополнительный серверный контроль для изменяющих операций:
			// лицензия, подписка и членство проверяются в control на каждой
			// операции, а не только при входе. project_owner_id здесь не
			// передаётся (nil): правило владельца проекта в control не
			// применяется, изоляция tenant'ов обеспечивается членством и RLS.
			if route.Perm != "" && isMutating(r.Method) && s.authorizer != nil {
				if err := s.authorizer.Authorize(r.Context(), principal, route.Perm, nil); err != nil {
					s.auditDenied(r.Context(), principal, meta, "authorize_denied", route.Perm)
					httpx.WriteError(w, r, err)
					return
				}
			}
			if isMutating(r.Method) && !s.csrfAllowed(r) {
				s.auditDenied(r.Context(), principal, meta, "csrf_rejected", route.Path)
				httpx.WriteError(w, r, httpx.Forbidden("csrf_rejected",
					"Запрос отклонён: несовпадение Origin"))
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), sessionCtxKey, session))
		}
		if route.Idem != idemNone {
			s.serveIdempotent(route, w, r, principal, meta)
			return
		}
		route.Handler(s, w, r, principal, meta)
	})
}

// resolveSession читает cookie и проверяет сессию в control.
func (s *Server) resolveSession(r *http.Request) (*clients.Session, error) {
	cookie, err := r.Cookie(s.cfg.SessionCookieName)
	if err != nil || cookie.Value == "" {
		return nil, httpx.Unauthorized("not_authenticated", "Требуется вход в систему")
	}
	session, err := s.sessions.Validate(r.Context(), cookie.Value)
	if err != nil {
		return nil, err
	}
	return session, nil
}

func principalFromSession(session *clients.Session, requestID string) authz.Principal {
	actor := session.ActorID
	if actor == uuid.Nil {
		actor = session.UserID
	}
	p := authz.Principal{
		ActorID:     actor,
		Roles:       session.Roles,
		Permissions: session.Permissions,
		RequestID:   requestID,
	}
	if session.TenantID != nil {
		p.TenantID = *session.TenantID
	}
	return p
}

func sessionFrom(ctx context.Context) *clients.Session {
	if v, ok := ctx.Value(sessionCtxKey).(*clients.Session); ok {
		return v
	}
	return nil
}

// auditDenied фиксирует отказ в доступе.
func (s *Server) auditDenied(ctx context.Context, p authz.Principal, meta store.RequestMeta,
	reason, detail string) {
	if p.TenantID == uuid.Nil {
		return
	}
	actor := p.ActorID
	s.store.InsertAuditStandalone(ctx, p.TenantID, store.AuditInput{
		ActorID: &actor, Action: "access.denied", TargetType: "route", TargetID: detail,
		Result: "denied", RequestID: meta.RequestID, IP: meta.IP,
		Metadata: map[string]any{"reason": reason},
	})
}

func isMutating(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// csrfAllowed проверяет Origin для cookie-сессий (SameSite=Lax — первый слой,
// проверка Origin — второй). Клиенты без Origin (curl, server-to-server)
// допускаются: они не несут cookie браузера автоматически.
func (s *Server) csrfAllowed(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site == "cross-site" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		origin = r.Header.Get("Referer")
		if origin != "" {
			if u, err := url.Parse(origin); err == nil {
				origin = u.Scheme + "://" + u.Host
			}
		}
	}
	if origin == "" {
		return true
	}
	base, err := url.Parse(s.cfg.PublicBaseURL)
	if err != nil {
		return false
	}
	want := base.Scheme + "://" + base.Host
	return strings.EqualFold(strings.TrimRight(origin, "/"), want)
}

// serveIdempotent выполняет обработчик с защитой от повторного применения.
func (s *Server) serveIdempotent(route Route, w http.ResponseWriter, r *http.Request,
	p authz.Principal, meta store.RequestMeta) {

	key := strings.TrimSpace(r.Header.Get("X-Idempotency-Key"))
	if key == "" {
		if route.Idem == idemRequired {
			httpx.WriteError(w, r, httpx.BadRequest("idempotency_key_required",
				"Для этой операции обязателен заголовок X-Idempotency-Key"))
			return
		}
		route.Handler(s, w, r, p, meta)
		return
	}
	if len(key) < 8 || len(key) > 200 {
		httpx.WriteError(w, r, httpx.BadRequest("idempotency_key_invalid",
			"X-Idempotency-Key должен быть от 8 до 200 символов"))
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxIdemBody+1))
	if err != nil {
		httpx.WriteError(w, r, httpx.BadRequest("invalid_body", "Не удалось прочитать тело запроса"))
		return
	}
	if int64(len(body)) > maxIdemBody {
		httpx.WriteError(w, r, httpx.New(http.StatusRequestEntityTooLarge, "body_too_large",
			"Тело запроса слишком велико"))
		return
	}
	sum := sha256.Sum256(append([]byte(r.Method+"\n"+r.URL.Path+"\n"), body...))
	requestHash := hex.EncodeToString(sum[:])
	scope := route.Method + " " + route.Path

	res, err := s.store.ReserveIdempotency(r.Context(), scope, key, p.TenantID, requestHash,
		s.cfg.IdempotencyExpiry)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if res.Replay {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Idempotent-Replayed", "true")
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(res.Body)
		return
	}

	r.Body = io.NopCloser(bytes.NewReader(body))
	rec := &recordingWriter{ResponseWriter: w}
	route.Handler(s, rec, r, p, meta)
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	if status < 500 {
		if err := s.store.CompleteIdempotency(r.Context(), scope, key, status, rec.buf.Bytes()); err != nil {
			s.log.Warn("idempotency store failed", "error", err)
		}
	} else {
		_ = s.store.ReleaseIdempotency(r.Context(), scope, key)
	}
	rec.flush()
}

// recordingWriter буферизует ответ для сохранения в idempotency_keys.
type recordingWriter struct {
	http.ResponseWriter
	status    int
	buf       bytes.Buffer
	truncated bool
	wrote     bool
}

func (w *recordingWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}

func (w *recordingWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if !w.truncated {
		remaining := maxBufferedReply - w.buf.Len()
		if remaining >= len(b) {
			w.buf.Write(b)
		} else {
			w.buf.Write(b[:remaining])
			w.truncated = true
		}
	}
	return len(b), nil
}

func (w *recordingWriter) flush() {
	w.wrote = true
	w.ResponseWriter.WriteHeader(w.status)
	if w.buf.Len() > 0 {
		_, _ = w.ResponseWriter.Write(w.buf.Bytes())
	}
}

// requestMeta собирает метаданные запроса для аудита.
func requestMeta(r *http.Request) store.RequestMeta {
	var correlation uuid.UUID
	if raw := r.Header.Get("X-Correlation-Id"); raw != "" {
		if id, err := uuid.Parse(raw); err == nil {
			correlation = id
		}
	}
	return store.RequestMeta{
		RequestID:     obs.RequestIDFrom(r.Context()),
		IP:            clientIP(r),
		CorrelationID: correlation,
	}
}

// clientIP берёт адрес соединения; X-Forwarded-For учитывается только от
// доверенного (приватного/локального) прокси, иначе его можно подделать.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" && isTrustedProxy(host) {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if net.ParseIP(first) != nil {
			return first
		}
	}
	return host
}

func isTrustedProxy(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

// ------------------------------------------------------------- helpers

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	// Внутренние ошибки логируем: клиент получает Problem Details без деталей,
	// а диагностика остаётся в структурированном логе.
	var he *httpx.Error
	if !errors.As(err, &he) || he.Status >= 500 {
		s.log.Error("request failed", "path", r.URL.Path, "error", err,
			"request_id", obs.RequestIDFrom(r.Context()))
	}
	httpx.WriteError(w, r, err)
}

// failRevisionAware превращает конфликт ревизии в 412, если клиент использовал
// If-Match (семантика HTTP preconditions), иначе оставляет 409.
func (s *Server) failRevisionAware(w http.ResponseWriter, r *http.Request, err error, ifMatch bool) {
	var he0 *httpx.Error
	if !errors.As(err, &he0) || he0.Status >= 500 {
		s.log.Error("request failed", "path", r.URL.Path, "error", err, "request_id", obs.RequestIDFrom(r.Context()))
	}
	if ifMatch {
		var he *httpx.Error
		if errors.As(err, &he) && he.Status == http.StatusConflict && he.Code == "revision_conflict" {
			converted := *he
			converted.Status = http.StatusPreconditionFailed
			converted.Title = http.StatusText(http.StatusPreconditionFailed)
			httpx.WriteError(w, r, &converted)
			return
		}
	}
	httpx.WriteError(w, r, err)
}

func respond(w http.ResponseWriter, status int, v any) {
	httpx.JSON(w, status, v)
}

func pathValue(r *http.Request, name string) string { return r.PathValue(name) }

func pathUUID(r *http.Request, name string) (uuid.UUID, error) {
	raw := r.PathValue(name)
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, httpx.BadRequest("invalid_path_id",
			fmt.Sprintf("Параметр пути %s должен быть UUID", name))
	}
	return id, nil
}

func decodeBody(r *http.Request, dst any) error {
	return httpx.Decode(r, maxJSONBody, dst)
}

// ifMatchRevision разбирает If-Match ("3", "\"3\"", "W/\"3\"") в ревизию.
func ifMatchRevision(r *http.Request) (*int, error) {
	raw := strings.TrimSpace(r.Header.Get("If-Match"))
	if raw == "" {
		return nil, nil
	}
	raw = strings.TrimPrefix(raw, "W/")
	raw = strings.Trim(raw, `"`)
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return nil, httpx.BadRequest("invalid_if_match", "If-Match должен содержать номер ревизии")
	}
	return &n, nil
}

func queryLimit(r *http.Request, fallback, max int) int {
	return httpx.ParseLimit(r.URL.Query().Get("limit"), fallback, max)
}
