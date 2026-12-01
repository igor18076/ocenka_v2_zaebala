package api

import (
	"net/http"

	"ocenka/libs/go/authz"
	"ocenka/services/core/internal/store"
)

// handleProjectStats — GET /api/v1/projects/stats: KPI дашборда и последние 5.
func (s *Server) handleProjectStats(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	stats, err := s.store.ProjectStats(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, stats)
}
