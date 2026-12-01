// Package testsupport — общий harness для интеграционных тестов core.
//
// Пакет не входит в production-бинарник: он используется только тестами
// (tests/integration), которым по правилам Go нельзя импортировать
// services/core/internal напрямую.
package testsupport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"ocenka/libs/go/httpx"
	"ocenka/libs/go/pgdb"
	"ocenka/services/core/internal/api"
	"ocenka/services/core/internal/clients"
	"ocenka/services/core/internal/config"
	"ocenka/services/core/internal/store"
	"ocenka/services/core/migrations"
)

// TenantA, TenantB — фиксированные организации для проверки изоляции.
var (
	TenantA = uuid.MustParse("11111111-1111-1111-1111-111111111111")
	TenantB = uuid.MustParse("22222222-2222-2222-2222-222222222222")
	UserA   = uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	UserB   = uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
)

const (
	// TokenA / TokenB — cookie-токены тестовых сессий.
	TokenA = "test-session-token-a"
	TokenB = "test-session-token-b"
)

// Harness — поднятый сервис core на реальном PostgreSQL.
type Harness struct {
	Pool   *pgxpool.Pool
	Store  *store.Store
	Server *httptest.Server
	Blobs  *MemoryBlobs
}

type staticResolver struct{ sessions map[string]*clients.Session }

func (r staticResolver) Validate(_ context.Context, token string) (*clients.Session, error) {
	session, ok := r.sessions[token]
	if !ok {
		return nil, httpx.Unauthorized("invalid_session", "Сессия недействительна или истекла")
	}
	cp := *session
	return &cp, nil
}

// MemoryBlobs — хранилище документов в памяти (S3 недоступен в тестах
// без контейнеров; PostgreSQL при этом реальный).
type MemoryBlobs struct {
	mu      sync.Mutex
	objects map[string][]byte
}

// NewMemoryBlobs создаёт пустое хранилище.
func NewMemoryBlobs() *MemoryBlobs { return &MemoryBlobs{objects: map[string][]byte{}} }

// Put сохраняет объект и возвращает sha256/размер.
func (m *MemoryBlobs) Put(_ context.Context, key string, r io.Reader, _ string) (string, int64, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", 0, err
	}
	sum := sha256.Sum256(data)
	m.mu.Lock()
	m.objects[key] = data
	m.mu.Unlock()
	return hex.EncodeToString(sum[:]), int64(len(data)), nil
}

// Get открывает объект.
func (m *MemoryBlobs) Get(_ context.Context, key string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.objects[key]
	if !ok {
		return nil, fmt.Errorf("object %s not found", key)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// Remove удаляет объект.
func (m *MemoryBlobs) Remove(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}

// Stat возвращает размер объекта.
func (m *MemoryBlobs) Stat(_ context.Context, key string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.objects[key]
	if !ok {
		return 0, fmt.Errorf("object %s not found", key)
	}
	return int64(len(data)), nil
}

// Ready всегда готов.
func (m *MemoryBlobs) Ready(context.Context) error { return nil }

// Count возвращает число объектов (для проверки очистки при ошибке).
func (m *MemoryBlobs) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.objects)
}

// NewHarness поднимает сервис: миграции, очистка БД, HTTP-сервер с тестовыми
// сессиями. DSN должен указывать на отдельную тестовую БД.
func NewHarness(ctx context.Context, dsn string) (*Harness, error) {
	pool, err := pgdb.Open(ctx, dsn, 5)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	if _, err := pgdb.Migrate(ctx, dsn, migrations.FS, ".", pgdb.LockKey("core")); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err := truncateAll(ctx, pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("cleanup: %w", err)
	}

	blobs := NewMemoryBlobs()
	st := store.New(pool, "test-core-bucket")
	cfg := &config.Config{
		Env:               "test",
		HTTPAddr:          ":0",
		InternalToken:     "test-internal-service-token",
		OIDCIssuer:        "http://localhost:5556/dex",
		OIDCRedirectURL:   "http://localhost:8080/api/v1/callback",
		PublicBaseURL:     "http://localhost:8080",
		S3Bucket:          "test-core-bucket",
		MaxUploadBytes:    1 << 20,
		UpstreamTimeout:   time.Second,
		IdempotencyExpiry: time.Hour,
		OutboxInterval:    time.Hour,
		SessionCookieName: "ocenka_session",
	}
	resolver := staticResolver{sessions: map[string]*clients.Session{
		TokenA: {
			Valid:       true,
			SessionID:   uuid.New(),
			ActorID:     UserA,
			UserID:      UserA,
			User:        &clients.User{ID: UserA, Email: "appraiser@ocenka.local", DisplayName: "Оценщик A"},
			TenantID:    &TenantA,
			Tenant:      &clients.Tenant{ID: TenantA, Slug: "org-a", Name: "Org A", Status: "active"},
			Roles:       []string{"appraiser", "reviewer", "org_admin"},
			Permissions: []string{"*"},
			Memberships: []clients.Membership{{
				MembershipID: uuid.New(), TenantID: TenantA, TenantSlug: "org-a",
				TenantName: "Org A", TenantStatus: "active", Status: "active",
				Roles: []string{"appraiser"},
			}},
			ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		},
		TokenB: {
			Valid:       true,
			SessionID:   uuid.New(),
			ActorID:     UserB,
			UserID:      UserB,
			User:        &clients.User{ID: UserB, Email: "appraiser@other.local", DisplayName: "Оценщик B"},
			TenantID:    &TenantB,
			Tenant:      &clients.Tenant{ID: TenantB, Slug: "org-b", Name: "Org B", Status: "active"},
			Roles:       []string{"appraiser", "reviewer", "org_admin"},
			Permissions: []string{"*"},
			Memberships: []clients.Membership{{
				MembershipID: uuid.New(), TenantID: TenantB, TenantSlug: "org-b",
				TenantName: "Org B", TenantStatus: "active", Status: "active",
				Roles: []string{"appraiser"},
			}},
			ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		},
	}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := api.New(api.Deps{
		Config: cfg, Store: st, Blobs: blobs, Sessions: resolver, Logger: logger,
	})
	httpServer := httptest.NewServer(server.Handler())
	return &Harness{Pool: pool, Store: st, Server: httpServer, Blobs: blobs}, nil
}

// Close останавливает сервер и закрывает пул.
func (h *Harness) Close() {
	if h.Server != nil {
		h.Server.Close()
	}
	if h.Pool != nil {
		h.Pool.Close()
	}
}

var coreTables = []string{
	"report_artifacts", "reports", "validations", "drafts", "calculations",
	"comparable_snapshots", "evidence_conflicts", "evidence", "document_extractions",
	"documents", "assignments", "assets", "reviews", "project_revisions", "projects",
	"jobs", "job_events", "notifications", "audit_events", "outbox", "inbox",
	"idempotency_keys",
}

func truncateAll(ctx context.Context, pool *pgxpool.Pool) error {
	for _, table := range coreTables {
		if _, err := pool.Exec(ctx, "TRUNCATE TABLE "+table+" CASCADE"); err != nil {
			return fmt.Errorf("truncate %s: %w", table, err)
		}
	}
	return nil
}

// Response — ответ тестового клиента.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// JSON возвращает тело как строку (для диагностики).
func (r Response) String() string { return string(r.Body) }

// Do выполняет запрос к сервису с cookie-сессией.
func (h *Harness) Do(ctx context.Context, token, method, path string, body []byte,
	headers map[string]string) (*Response, error) {

	req, err := http.NewRequestWithContext(ctx, method, h.Server.URL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "ocenka_session", Value: token})
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", "http://localhost:8080")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := h.Server.Client().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return &Response{Status: resp.StatusCode, Header: resp.Header, Body: raw}, nil
}

// DoMultipart загружает файл через multipart/form-data.
func (h *Harness) DoMultipart(ctx context.Context, token, path, fieldName, filename string,
	content []byte, extra map[string]string) (*Response, error) {

	var buf bytes.Buffer
	writer := newMultipartWriter(&buf)
	if err := writer.WriteFile(fieldName, filename, content); err != nil {
		return nil, err
	}
	for k, v := range extra {
		if err := writer.WriteField(k, v); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.Server.URL+path, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", writer.ContentType())
	req.Header.Set("Origin", "http://localhost:8080")
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "ocenka_session", Value: token})
	}
	resp, err := h.Server.Client().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return &Response{Status: resp.StatusCode, Header: resp.Header, Body: raw}, nil
}

// GetContent скачивает документ по пути.
func (h *Harness) GetContent(ctx context.Context, token, path string) (*Response, error) {
	return h.Do(ctx, token, http.MethodGet, path, nil, nil)
}

// multipartWriter — обёртка над mime/multipart для тестовых загрузок.
type multipartWriter struct {
	w *multipart.Writer
}

func newMultipartWriter(buf *bytes.Buffer) *multipartWriter {
	return &multipartWriter{w: multipart.NewWriter(buf)}
}

func (m *multipartWriter) WriteFile(field, filename string, content []byte) error {
	part, err := m.w.CreateFormFile(field, filename)
	if err != nil {
		return err
	}
	_, err = part.Write(content)
	return err
}

func (m *multipartWriter) WriteField(key, value string) error {
	return m.w.WriteField(key, value)
}

func (m *multipartWriter) ContentType() string { return m.w.FormDataContentType() }

func (m *multipartWriter) Close() error { return m.w.Close() }
