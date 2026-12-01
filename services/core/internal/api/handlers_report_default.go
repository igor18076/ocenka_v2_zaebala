package api

import (
	"net/http"

	"ocenka/libs/go/authz"
	"ocenka/services/core/internal/store"
)

// handleReportArtifactDefault отдаёт отчёт в формате по умолчанию из профиля
// пользователя (REP-04). Если профиль не заполнен — DOCX.
func (s *Server) handleReportArtifactDefault(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	format := "docx"
	if profile, err := s.store.GetProfile(r.Context(), p.TenantID, p.ActorID); err == nil &&
		(profile.DefaultReportFormat == "docx" || profile.DefaultReportFormat == "pdf") {
		format = profile.DefaultReportFormat
	}
	r.SetPathValue("format", format)
	s.handleReportArtifact(w, r, p, meta)
}
