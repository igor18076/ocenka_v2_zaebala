package api

import (
	"net/http"

	"ocenka/libs/go/authz"
	"ocenka/services/core/internal/domain"
	"ocenka/services/core/internal/store"
)

// handleGetProfile — GET /api/v1/me/profile (CORE-15).
func (s *Server) handleGetProfile(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	profile, err := s.store.GetProfile(r.Context(), p.TenantID, p.ActorID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, profile)
}

// handlePutProfile — PUT /api/v1/me/profile (CORE-15, REP-04).
func (s *Server) handlePutProfile(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	var in domain.ProfileInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := in.Validate(); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	profile, err := s.store.SaveProfile(r.Context(), p.TenantID, p.ActorID, in, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, profile)
}
