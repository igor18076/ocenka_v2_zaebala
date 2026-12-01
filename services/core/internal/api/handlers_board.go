package api

import (
	"net/http"
	"strconv"

	"ocenka/libs/go/authz"
	"ocenka/services/core/internal/store"
)

// handleProjectBoard — GET /api/v1/projects/board: канбан из 6 колонок (CTL-01).
func (s *Server) handleProjectBoard(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	perColumn := 50
	if raw := r.URL.Query().Get("per_column"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			perColumn = n
		}
	}
	columns, err := s.store.ProjectBoard(r.Context(), p, perColumn)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"columns": columns})
}
