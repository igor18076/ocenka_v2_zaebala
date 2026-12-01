package api

import (
	"net/http"

	"ocenka/libs/go/httpx"
	"ocenka/services/control/internal/service"
)

type reserveRequest struct {
	TenantID       string `json:"tenant_id"`
	Operation      string `json:"operation"`
	Units          string `json:"units"`
	IdempotencyKey string `json:"idempotency_key"`
	CorrelationID  string `json:"correlation_id"`
}

// reserveQuota — POST /internal/v1/quota/reservations.
func (a *API) reserveQuota(w http.ResponseWriter, r *http.Request) {
	var req reserveRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	view, err := a.svc.Reserve(ctx, service.ReserveInput{
		TenantID:       req.TenantID,
		Operation:      req.Operation,
		Units:          req.Units,
		IdempotencyKey: req.IdempotencyKey,
		ActorID:        caller.ActorID,
		CorrelationID:  req.CorrelationID,
	})
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	status := http.StatusCreated
	if view.IdempotentReplay {
		status = http.StatusOK
	}
	httpx.JSON(w, status, view)
}

type settleQuotaRequest struct {
	TenantID      string `json:"tenant_id"`
	ReservationID string `json:"reservation_id"`
	Units         string `json:"units"`
	CorrelationID string `json:"correlation_id"`
}

// commitQuota — POST /internal/v1/quota/commit.
func (a *API) commitQuota(w http.ResponseWriter, r *http.Request) {
	var req settleQuotaRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	view, err := a.svc.Commit(ctx, service.CommitInput{
		TenantID:      req.TenantID,
		ReservationID: req.ReservationID,
		Units:         req.Units,
		ActorID:       caller.ActorID,
		CorrelationID: req.CorrelationID,
	})
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, view)
}

// releaseQuota — POST /internal/v1/quota/release.
func (a *API) releaseQuota(w http.ResponseWriter, r *http.Request) {
	var req settleQuotaRequest
	if err := a.decode(r, &req); err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	caller, _, _ := callerFrom(r)
	ctx := service.WithCaller(r.Context(), caller)
	view, err := a.svc.Release(ctx, service.ReleaseInput{
		TenantID:      req.TenantID,
		ReservationID: req.ReservationID,
		ActorID:       caller.ActorID,
		CorrelationID: req.CorrelationID,
	})
	if err != nil {
		a.writeServiceError(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, view)
}
