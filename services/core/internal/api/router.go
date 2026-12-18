// Package api — внешний HTTP API core (/api/v1). Единственная точка входа
// для frontend: аутентификация по cookie-сессии, авторизация на каждый
// маршрут, идемпотентность, проксирование внутренних сервисов.
package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/libs/go/oidcx"
	"ocenka/services/core/internal/clients"
	"ocenka/services/core/internal/config"
	"ocenka/services/core/internal/store"
)

// SessionResolver проверяет cookie-токен сессии (control или double в тестах).
type SessionResolver interface {
	Validate(ctx context.Context, token string) (*clients.Session, error)
}

// OIDCProvider — минимальный интерфейс OIDC (oidcx.Provider).
type OIDCProvider interface {
	AuthCodeURL(state, verifier string) string
	// AuthCodeURLFor/ExchangeFor — варианты с явным redirect_uri (HTTP/HTTPS).
	AuthCodeURLFor(state, verifier, redirectURL string) string
	Exchange(ctx context.Context, code, verifier string) (*oidcx.Claims, error)
	ExchangeFor(ctx context.Context, code, verifier, redirectURL string) (*oidcx.Claims, error)
}

// BlobStore — хранилище документов (S3 в production, память в тестах).
type BlobStore interface {
	Put(ctx context.Context, key string, r io.Reader, contentType string) (sha256 string, size int64, err error)
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Remove(ctx context.Context, key string) error
	Stat(ctx context.Context, key string) (int64, error)
	Ready(ctx context.Context) error
}

// Authorizer проверяет право на конкретную операцию (control /authorize:
// лицензия, подписка, членство, владение проектом). Локальная проверка по
// permissions из сессии выполняется всегда; authorize вызывается на
// изменяющие операции как дополнительный серверный контроль.
type Authorizer interface {
	Authorize(ctx context.Context, p authz.Principal, permission string, projectOwnerID *uuid.UUID) error
}

// Deps — зависимости API.
type Deps struct {
	Config       *config.Config
	Store        *store.Store
	Blobs        BlobStore
	Control      *clients.Client
	Market       *clients.Client
	Valuation    *clients.Client
	Intelligence *clients.Client
	Report       *clients.Client
	Sessions     SessionResolver
	Authorizer   Authorizer
	OIDC         OIDCProvider
	Logger       *slog.Logger
}

// Server — HTTP-слой core.
type Server struct {
	cfg          *config.Config
	store        *store.Store
	blobs        BlobStore
	control      *clients.Client
	market       *clients.Client
	valuation    *clients.Client
	intelligence *clients.Client
	report       *clients.Client
	sessions     SessionResolver
	authorizer   Authorizer
	oidc         OIDCProvider
	log          *slog.Logger
	cookieKey    []byte
}

// New создаёт Server.
func New(d Deps) *Server {
	key := hmac.New(sha256.New, []byte(d.Config.InternalToken))
	key.Write([]byte("ocenka.core.cookie.v1"))
	logger := d.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		cfg: d.Config, store: d.Store, blobs: d.Blobs, control: d.Control,
		market: d.Market, valuation: d.Valuation, intelligence: d.Intelligence,
		report: d.Report, sessions: d.Sessions, authorizer: d.Authorizer,
		oidc: d.OIDC, log: logger, cookieKey: key.Sum(nil),
	}
}

// Route — зарегистрированный маршрут. Таблица маршрутов — источник истины
// для contract-теста (каждый маршрут обязан быть в OpenAPI).
type Route struct {
	Method   string
	Path     string
	Perm     string
	Public   bool
	NoTenant bool
	Idem     idemMode
	Handler  handlerFunc
}

type handlerFunc func(*Server, http.ResponseWriter, *http.Request, authz.Principal, store.RequestMeta)

type idemMode int

const (
	idemNone idemMode = iota
	idemOptional
	idemRequired
)

// Routes возвращает таблицу маршрутов.
func Routes() []Route {
	s := &Server{}
	return s.routes()
}

// Handler собирает mux со всеми маршрутами и middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, route := range s.routes() {
		route := route
		mux.Handle(route.Method+" "+route.Path, s.wrap(route))
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, r, httpx.NotFound("route_not_found", "Маршрут не найден"))
	})
	return mux
}

func (s *Server) routes() []Route {
	return []Route{
		// --- auth -------------------------------------------------------
		{Method: "GET", Path: "/api/v1/auth/login", Public: true, Handler: (*Server).handleLogin},
		{Method: "GET", Path: "/api/v1/auth/callback", Public: true, Handler: (*Server).handleCallback},
		{Method: "POST", Path: "/api/v1/auth/logout", NoTenant: true, Handler: (*Server).handleLogout},

		// --- me ---------------------------------------------------------
		{Method: "GET", Path: "/api/v1/me", NoTenant: true, Handler: (*Server).handleMe},
		{Method: "GET", Path: "/api/v1/me/organizations", NoTenant: true, Handler: (*Server).handleMyOrganizations},
		{Method: "POST", Path: "/api/v1/me/active-organization", NoTenant: true, Handler: (*Server).handleActiveOrganization},
		{Method: "GET", Path: "/api/v1/me/profile", Perm: "profile.read", Handler: (*Server).handleGetProfile},
		{Method: "PUT", Path: "/api/v1/me/profile", Perm: "profile.write", Handler: (*Server).handlePutProfile},

		// --- organizations (BFF → control) ------------------------------
		{Method: "GET", Path: "/api/v1/organizations", Perm: "org.manage", Handler: (*Server).proxyOrganizations},
		{Method: "POST", Path: "/api/v1/organizations", Perm: "platform.admin", Idem: idemOptional, Handler: (*Server).proxyOrganizations},
		{Method: "GET", Path: "/api/v1/organizations/{id}/members", Perm: "org.manage", Handler: (*Server).proxyOrganizations},
		{Method: "POST", Path: "/api/v1/organizations/{id}/members", Perm: "org.manage", Idem: idemOptional, Handler: (*Server).proxyOrganizations},
		{Method: "GET", Path: "/api/v1/organizations/{id}/licenses", Perm: "license.manage", Handler: (*Server).proxyOrganizations},
		{Method: "POST", Path: "/api/v1/organizations/{id}/licenses", Perm: "license.manage", Idem: idemOptional, Handler: (*Server).proxyOrganizations},
		{Method: "DELETE", Path: "/api/v1/organizations/{id}/licenses/{license_id}", Perm: "license.manage", Handler: (*Server).proxyOrganizations},
		{Method: "GET", Path: "/api/v1/organizations/{id}/subscription", Perm: "license.manage", Handler: (*Server).proxyOrganizations},
		{Method: "PATCH", Path: "/api/v1/organizations/{id}/subscription", Perm: "platform.admin", Handler: (*Server).proxyOrganizations},
		{Method: "GET", Path: "/api/v1/organizations/{id}/usage", Perm: "license.manage", Handler: (*Server).proxyOrganizations},

		// --- projects ---------------------------------------------------
		{Method: "GET", Path: "/api/v1/projects", Perm: "project.read", Handler: (*Server).handleListProjects},
		// Импорт данных старого приложения (AC16/LA21).
		{Method: "POST", Path: "/api/v1/legacy/import/preview", Perm: "project.write", Handler: (*Server).handleLegacyPreview},
		{Method: "POST", Path: "/api/v1/legacy/import", Perm: "project.write", Idem: idemOptional, Handler: (*Server).handleLegacyImport},
		{Method: "GET", Path: "/api/v1/legacy/imports", Perm: "project.read", Handler: (*Server).handleLegacyImports}, {Method: "GET", Path: "/api/v1/projects/stats", Perm: "project.read", Handler: (*Server).handleProjectStats},
		{Method: "GET", Path: "/api/v1/projects/board", Perm: "project.read", Handler: (*Server).handleProjectBoard},
		{Method: "POST", Path: "/api/v1/projects", Perm: "project.write", Idem: idemOptional, Handler: (*Server).handleCreateProject},
		{Method: "GET", Path: "/api/v1/projects/{id}", Perm: "project.read", Handler: (*Server).handleGetProject},
		{Method: "PATCH", Path: "/api/v1/projects/{id}", Perm: "project.write", Handler: (*Server).handlePatchProject},
		{Method: "GET", Path: "/api/v1/projects/{id}/assets", Perm: "project.read", Handler: (*Server).handleListAssets},
		{Method: "POST", Path: "/api/v1/projects/{id}/assets", Perm: "project.write", Idem: idemOptional, Handler: (*Server).handleCreateAsset},
		{Method: "PATCH", Path: "/api/v1/projects/{id}/assets/{asset_id}", Perm: "project.write", Handler: (*Server).handleUpdateAsset},
		{Method: "GET", Path: "/api/v1/projects/{id}/assignment", Perm: "project.read", Handler: (*Server).handleGetAssignment},
		{Method: "PUT", Path: "/api/v1/projects/{id}/assignment", Perm: "project.write", Idem: idemOptional, Handler: (*Server).handleUpsertAssignment},

		// --- documents --------------------------------------------------
		{Method: "GET", Path: "/api/v1/projects/{id}/documents", Perm: "project.read", Handler: (*Server).handleListDocuments},
		{Method: "POST", Path: "/api/v1/projects/{id}/documents", Perm: "document.write", Handler: (*Server).handleUploadDocument},
		{Method: "GET", Path: "/api/v1/projects/{id}/documents/{document_id}", Perm: "project.read", Handler: (*Server).handleGetDocument},
		{Method: "GET", Path: "/api/v1/projects/{id}/documents/{document_id}/content", Perm: "project.read", Handler: (*Server).handleDocumentContent},
		{Method: "POST", Path: "/api/v1/projects/{id}/documents/{document_id}/extract", Perm: "document.write", Idem: idemRequired, Handler: (*Server).handleExtractDocument},

		// --- evidence ---------------------------------------------------
		{Method: "GET", Path: "/api/v1/projects/{id}/evidence", Perm: "project.read", Handler: (*Server).handleListEvidence},
		{Method: "POST", Path: "/api/v1/projects/{id}/evidence", Perm: "evidence.write", Idem: idemOptional, Handler: (*Server).handleCreateEvidence},
		{Method: "GET", Path: "/api/v1/projects/{id}/evidence/conflicts", Perm: "project.read", Handler: (*Server).handleEvidenceConflicts},
		{Method: "PATCH", Path: "/api/v1/projects/{id}/evidence/{evidence_id}", Perm: "evidence.approve", Handler: (*Server).handleDecideEvidence},

		// --- market (BFF → market) --------------------------------------
		{Method: "GET", Path: "/api/v1/market/imports", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/imports", Perm: "market.import", Handler: (*Server).proxyMarket},
		{Method: "GET", Path: "/api/v1/market/imports/{id}", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "GET", Path: "/api/v1/market/imports/{id}/errors", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/imports/{id}/cancel", Perm: "market.import", Idem: idemOptional, Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/imports/{id}/resume", Perm: "market.import", Idem: idemOptional, Handler: (*Server).proxyMarket},
		{Method: "GET", Path: "/api/v1/market/ads/overview", Perm: "market.ads", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/ads/control", Perm: "market.ads", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/ads/jobs", Perm: "market.ads", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/search", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/search/map", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/export", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/districts", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/aggregated", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/series", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/dimensions", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/v2/meta", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/v2/overview", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/v2/trends", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/v2/compare", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/v2/geo", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/v2/liquidity", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/v2/quality", Perm: "market.read", Handler: (*Server).proxyMarket},
		{Method: "POST", Path: "/api/v1/market/analytics/v2/export", Perm: "market.read", Handler: (*Server).proxyMarket},

		// --- comparables ------------------------------------------------
		{Method: "POST", Path: "/api/v1/projects/{id}/comparables/search", Perm: "comparable.write", Idem: idemRequired, Handler: (*Server).handleSearchComparables},
		{Method: "GET", Path: "/api/v1/projects/{id}/comparables", Perm: "project.read", Handler: (*Server).handleListComparables},
		{Method: "POST", Path: "/api/v1/projects/{id}/comparables", Perm: "comparable.write", Idem: idemOptional, Handler: (*Server).handleCreateComparable},
		{Method: "PATCH", Path: "/api/v1/projects/{id}/comparables/{comparable_id}", Perm: "comparable.approve", Handler: (*Server).handleDecideComparable},
		{Method: "POST", Path: "/api/v1/projects/{id}/comparables/bulk", Perm: "comparable.approve", Handler: (*Server).handleBulkComparables},
		{Method: "POST", Path: "/api/v1/projects/{id}/comparables/finish", Perm: "comparable.approve", Handler: (*Server).handleFinishComparables},
		{Method: "POST", Path: "/api/v1/projects/{id}/comparables/from-object", Perm: "comparable.write", Handler: (*Server).handleCreateComparableFromObject},
		{Method: "GET", Path: "/api/v1/projects/{id}/objects/{object_id}", Perm: "project.read", Handler: (*Server).handleProjectObject},
		{Method: "POST", Path: "/api/v1/projects/{id}/objects/batch", Perm: "project.read", Handler: (*Server).handleProjectObjectsBatch},
		{Method: "POST", Path: "/api/v1/projects/{id}/readiness", Perm: "project.read", Handler: (*Server).handleProjectReadiness},
		{Method: "PUT", Path: "/api/v1/projects/{id}/method", Perm: "project.write", Handler: (*Server).handleSetProjectMethod},

		// --- calculations ----------------------------------------------
		{Method: "GET", Path: "/api/v1/projects/{id}/calculations", Perm: "project.read", Handler: (*Server).handleListCalculations},
		{Method: "POST", Path: "/api/v1/projects/{id}/calculations", Perm: "calculation.run", Idem: idemRequired, Handler: (*Server).handleRequestCalculation},
		{Method: "POST", Path: "/api/v1/projects/{id}/calculations/{calculation_id}/approve", Perm: "calculation.approve", Idem: idemOptional, Handler: (*Server).handleApproveCalculation},

		// --- drafts -----------------------------------------------------
		{Method: "GET", Path: "/api/v1/projects/{id}/drafts", Perm: "project.read", Handler: (*Server).handleListDrafts},
		{Method: "POST", Path: "/api/v1/projects/{id}/drafts", Perm: "draft.write", Idem: idemRequired, Handler: (*Server).handleRequestDraft},
		{Method: "PATCH", Path: "/api/v1/projects/{id}/drafts/{draft_id}", Perm: "draft.write", Handler: (*Server).handleUpdateDraft},

		// --- validations ------------------------------------------------
		{Method: "GET", Path: "/api/v1/projects/{id}/checklist", Perm: "project.read", Handler: (*Server).handleProjectChecklist},
		{Method: "GET", Path: "/api/v1/projects/{id}/validations", Perm: "project.read", Handler: (*Server).handleListValidations},
		{Method: "POST", Path: "/api/v1/projects/{id}/validations", Perm: "validation.run", Idem: idemRequired, Handler: (*Server).handleRequestValidation},

		// --- reviews ----------------------------------------------------
		{Method: "GET", Path: "/api/v1/projects/{id}/reviews", Perm: "project.read", Handler: (*Server).handleListReviews},
		{Method: "POST", Path: "/api/v1/projects/{id}/reviews", NoTenant: false, Handler: (*Server).handleCreateReview},
		{Method: "POST", Path: "/api/v1/projects/{id}/reviews/finalize", Perm: "report.finalize", Idem: idemRequired, Handler: (*Server).handleFinalize},

		// --- reports ----------------------------------------------------
		{Method: "GET", Path: "/api/v1/projects/{id}/reports", Perm: "report.read", Handler: (*Server).handleListReports},
		{Method: "POST", Path: "/api/v1/projects/{id}/reports", Perm: "report.finalize", Idem: idemRequired, Handler: (*Server).handleRequestReport},
		{Method: "GET", Path: "/api/v1/projects/{id}/reports/{report_id}/artifacts/default", Perm: "report.read", Handler: (*Server).handleReportArtifactDefault},
		{Method: "GET", Path: "/api/v1/projects/{id}/reports/{report_id}/artifacts/{format}", Perm: "report.read", Handler: (*Server).handleReportArtifact},

		// --- jobs -------------------------------------------------------
		{Method: "GET", Path: "/api/v1/jobs", Perm: "project.read", Handler: (*Server).handleListJobs},
		{Method: "GET", Path: "/api/v1/jobs/{id}", Perm: "project.read", Handler: (*Server).handleGetJob},
		{Method: "POST", Path: "/api/v1/jobs/{id}/retry", Perm: "project.write", Idem: idemOptional, Handler: (*Server).handleRetryJob},
		{Method: "POST", Path: "/api/v1/jobs/{id}/cancel", Perm: "project.write", Idem: idemOptional, Handler: (*Server).handleCancelJob},

		// --- clients (справочник клиентов, CORE-09) ----------------------
		{Method: "GET", Path: "/api/v1/clients", Perm: "client.read", Handler: (*Server).handleListClients},
		{Method: "POST", Path: "/api/v1/clients", Perm: "client.write", Idem: idemOptional, Handler: (*Server).handleCreateClient},
		{Method: "GET", Path: "/api/v1/clients/{id}", Perm: "client.read", Handler: (*Server).handleGetClient},
		{Method: "PATCH", Path: "/api/v1/clients/{id}", Perm: "client.write", Idem: idemOptional, Handler: (*Server).handleUpdateClient},
		{Method: "DELETE", Path: "/api/v1/clients/{id}", Perm: "client.write", Handler: (*Server).handleArchiveClient},

		// --- knowledge (BFF → intelligence/valuation) -------------------
		{Method: "GET", Path: "/api/v1/knowledge/documents", Perm: "project.read", Handler: (*Server).proxyKnowledge},
		{Method: "GET", Path: "/api/v1/knowledge/rules", Perm: "project.read", Handler: (*Server).proxyKnowledge},
		{Method: "GET", Path: "/api/v1/knowledge/methods", Perm: "project.read", Handler: (*Server).handleKnowledgeMethods},
		{Method: "GET", Path: "/api/v1/knowledge/methods/{code}", Perm: "project.read", Handler: (*Server).proxyKnowledge},
		{Method: "GET", Path: "/api/v1/knowledge/ncs/tables", Perm: "project.read", Handler: (*Server).proxyKnowledge},
		{Method: "GET", Path: "/api/v1/knowledge/ncs/tables/{tableID}", Perm: "project.read", Handler: (*Server).proxyKnowledge},

		// --- audit / notifications --------------------------------------
		{Method: "GET", Path: "/api/v1/audit", Perm: "audit.read", Handler: (*Server).handleAudit},
		{Method: "GET", Path: "/api/v1/notifications", Handler: (*Server).handleNotifications},
	}
}

// setCookieSec подписывает значение cookie (HMAC-SHA256).
func (s *Server) signCookie(value string) string {
	mac := hmac.New(sha256.New, s.cookieKey)
	mac.Write([]byte(value))
	return value + "." + hex.EncodeToString(mac.Sum(nil))
}

// verifyCookie проверяет подпись cookie.
func (s *Server) verifyCookie(signed string) (string, bool) {
	idx := len(signed) - 65
	if idx <= 0 || signed[idx] != '.' {
		return "", false
	}
	value, sig := signed[:idx], signed[idx+1:]
	mac := hmac.New(sha256.New, s.cookieKey)
	mac.Write([]byte(value))
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return "", false
	}
	return value, true
}
