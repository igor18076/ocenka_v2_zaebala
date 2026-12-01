package api

import (
	"net/http"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/store"
)

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	var projectID *uuid.UUID
	if raw := r.URL.Query().Get("project_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			s.fail(w, r, httpx.BadRequest("invalid_project_id", "project_id должен быть UUID"))
			return
		}
		projectID = &id
	}
	page, err := s.store.ListJobs(r.Context(), p, projectID, queryLimit(r, 25, 100), r.URL.Query().Get("cursor"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, page)
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	job, err := s.store.GetJob(r.Context(), p, id, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, job)
}

func (s *Server) handleRetryJob(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	job, err := s.store.RetryJob(r.Context(), p, id, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusAccepted, job)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	job, err := s.store.CancelJob(r.Context(), p, id, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusAccepted, job)
}
