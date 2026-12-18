// Package api — внутренний HTTP API сервиса valuation (/internal/v1).
//
// Маршруты (SERVICE_CONVENTIONS §6):
//
//	GET  /internal/v1/methods
//	GET  /internal/v1/methods/{code}
//	POST /internal/v1/calculations
//	GET  /internal/v1/calculations/{id}
//	POST /internal/v1/calculations/verify
//	POST /internal/v1/validate
//
// Дополнительно только для чтения:
//
//	GET /internal/v1/ncs/tables
//	GET /internal/v1/ncs/tables/{tableID}
//
// Все маршруты требуют служебный токен и tenant-контекст (кроме каталога
// методик и таблиц НЦС — это системные данные).
package api

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/valuation/internal/methodology"
	"ocenka/services/valuation/internal/store"
)

var (
	calculationsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "valuation_calculations_total",
		Help: "Calculations by method and status.",
	}, []string{"method", "status"})

	calculationDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "valuation_calculation_duration_seconds",
		Help:    "Calculation duration by method.",
		Buckets: []float64{0.0001, 0.0005, 0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1},
	}, []string{"method"})

	verificationsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "valuation_verifications_total",
		Help: "Verify calls by result (match/mismatch).",
	}, []string{"result"})

	failedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "valuation_calculation_errors_total",
		Help: "Rejected or failed calculations by error code.",
	}, []string{"code"})
)

// Options — зависимости HTTP-слоя.
type Options struct {
	Engine       *methodology.Engine
	Store        store.Store
	Logger       *slog.Logger
	ServiceToken string
	MaxBodyBytes int64
}

// Server — обработчик внутреннего API.
type Server struct {
	engine  *methodology.Engine
	store   store.Store
	log     *slog.Logger
	token   string
	maxBody int64
}

// New создаёт сервер.
func New(opts Options) *Server {
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 1 << 20
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		engine:  opts.Engine,
		store:   opts.Store,
		log:     logger,
		token:   opts.ServiceToken,
		maxBody: maxBody,
	}
}

// Handler собирает маршруты и middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/v1/methods", s.handleMethods)
	mux.HandleFunc("GET /internal/v1/methods/{code}", s.handleMethod)
	mux.HandleFunc("GET /internal/v1/ncs/tables", s.handleNCSTables)
	mux.HandleFunc("GET /internal/v1/ncs/tables/{tableID}", s.handleNCSTable)
	mux.HandleFunc("POST /internal/v1/calculations", s.withTenant(s.requirePermission("calculation.run", s.handleCreateCalculation)))
	mux.HandleFunc("GET /internal/v1/calculations/{id}", s.withTenant(s.handleGetCalculation))
	mux.HandleFunc("POST /internal/v1/calculations/verify", s.withTenant(s.requirePermission("calculation.run", s.handleVerify)))
	mux.HandleFunc("POST /internal/v1/validate", s.withTenant(s.requirePermission("calculation.run", s.handleValidate)))

	return authz.InternalAuth(s.token)(mux)
}

// requirePermission требует разрешение из контекста внутреннего вызова.
// Права вычисляет core; valuation обязан их проверить, а не доверять факту вызова.
func (s *Server) requirePermission(perm string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := authz.PrincipalFrom(r.Context())
		if !ok || !p.Has(perm) {
			httpx.WriteError(w, r, httpx.Forbidden("permission_denied", "permission denied: "+perm))
			return
		}
		next(w, r)
	}
}

// withTenant требует tenant-контекст внутреннего вызова.
func (s *Server) withTenant(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := authz.PrincipalFrom(r.Context())
		if !ok || p.TenantID == uuid.Nil {
			httpx.WriteError(w, r, httpx.Forbidden("tenant_required", "tenant context is required"))
			return
		}
		next(w, r)
	}
}

// writeFault переводит доменную ошибку в RFC 9457 Problem Details.
func (s *Server) writeFault(w http.ResponseWriter, r *http.Request, err error) {
	var fault *methodology.Fault
	if errors.As(err, &fault) {
		fields := make([]httpx.FieldError, 0, len(fault.Fields))
		for _, fe := range fault.Fields {
			fields = append(fields, httpx.FieldError{Field: fe.Field, Code: fe.Code, Message: fe.Message})
		}
		failedTotal.WithLabelValues(fault.Code).Inc()
		status := methodology.FaultStatus(fault)
		httpx.WriteError(w, r, &httpx.Error{
			Status: status,
			Code:   fault.Code,
			Title:  http.StatusText(status),
			Detail: fault.Detail,
			Fields: fields,
		})
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		httpx.WriteError(w, r, httpx.NotFound("calculation_not_found", "расчёт не найден"))
		return
	}
	if errors.Is(err, store.ErrMethodNotFound) {
		httpx.WriteError(w, r, httpx.NotFound("method_not_found", "методика не найдена в каталоге"))
		return
	}
	var apiErr *httpx.Error
	if errors.As(err, &apiErr) {
		httpx.WriteError(w, r, apiErr)
		return
	}
	s.log.Error("internal error", "error", err, "path", r.URL.Path)
	httpx.WriteError(w, r, httpx.Internal(err))
}
