package api

import (
	"net/http"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
	"ocenka/services/core/internal/store"
)

// handleListEvidence отдаёт факты проекта с фильтром по статусу проверки.
func (s *Server) handleListEvidence(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.store.ListEvidence(r.Context(), p, projectID, r.URL.Query().Get("review_status"), meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

// handleCreateEvidence добавляет факт; второй факт по тому же полю с другим
// значением создаёт конфликт, а не перезапись.
func (s *Server) handleCreateEvidence(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in domain.EvidenceInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := in.Validate(); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	evidence, err := s.store.CreateEvidence(r.Context(), p, projectID, in, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusCreated, evidence)
}

// handleEvidenceConflicts отдаёт зафиксированные конфликты фактов.
func (s *Server) handleEvidenceConflicts(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.store.EvidenceConflicts(r.Context(), p, projectID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

// handleDecideEvidence утверждает/отклоняет факт (permission evidence.approve).
func (s *Server) handleDecideEvidence(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	evidenceID, err := pathUUID(r, "evidence_id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		ReviewStatus     string `json:"review_status"`
		Note             string `json:"note,omitempty"`
		ExpectedRevision *int   `json:"expected_revision,omitempty"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	if body.ReviewStatus != "approved" && body.ReviewStatus != "rejected" {
		s.fail(w, r, httpx.Unprocessable("invalid_field", "Некорректное решение",
			[]httpx.FieldError{{Field: "review_status", Code: "invalid_value",
				Message: "Решение должно быть approved или rejected"}}))
		return
	}
	rev, err := ifMatchRevision(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rev != nil {
		body.ExpectedRevision = rev
	}
	evidence, err := s.store.DecideEvidence(r.Context(), p, projectID, evidenceID,
		body.ReviewStatus, body.Note, body.ExpectedRevision, meta)
	if err != nil {
		s.failRevisionAware(w, r, err, rev != nil)
		return
	}
	respond(w, http.StatusOK, evidence)
}
