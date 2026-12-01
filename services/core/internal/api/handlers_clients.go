package api

import (
	"net/http"

	"ocenka/libs/go/authz"
	"ocenka/services/core/internal/domain"
	"ocenka/services/core/internal/store"
)

// handleListClients — GET /api/v1/clients?q=&limit=&archived=
func (s *Server) handleListClients(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	q := r.URL.Query().Get("q")
	archived := r.URL.Query().Get("archived") == "true" || r.URL.Query().Get("archived") == "1"
	limit := queryLimit(r, 50, 200)
	items, err := s.store.ListClients(r.Context(), p, q, limit, archived)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

// handleCreateClient — POST /api/v1/clients
func (s *Server) handleCreateClient(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	var in domain.ClientInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := in.Validate(); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	client, err := s.store.CreateClient(r.Context(), p, in, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusCreated, client)
}

// handleGetClient — GET /api/v1/clients/{id}
func (s *Server) handleGetClient(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	client, err := s.store.GetClient(r.Context(), p, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, client)
}

// handleUpdateClient — PATCH /api/v1/clients/{id}
func (s *Server) handleUpdateClient(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in domain.ClientInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := in.Validate(); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	client, err := s.store.UpdateClient(r.Context(), p, id, in, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, client)
}

// handleArchiveClient — DELETE /api/v1/clients/{id} (мягкое удаление)
func (s *Server) handleArchiveClient(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.ArchiveClient(r.Context(), p, id, meta); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
