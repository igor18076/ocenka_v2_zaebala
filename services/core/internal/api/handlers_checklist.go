package api

import (
	"net/http"

	"ocenka/libs/go/authz"
	"ocenka/services/core/internal/store"
)

// handleProjectChecklist — GET /api/v1/projects/{id}/checklist.
// «Готовность к отчёту» вычисляется по данным проекта (legacy CTL-09/INT-01).
func (s *Server) handleProjectChecklist(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	checklist, err := s.store.ProjectChecklist(r.Context(), p, id, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, checklist)
}
