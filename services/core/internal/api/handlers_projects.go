package api

import (
	"net/http"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
	"ocenka/services/core/internal/store"
)

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	page, err := s.store.ListProjects(r.Context(), p, store.ProjectFilter{
		Status: r.URL.Query().Get("status"),
		Query:  r.URL.Query().Get("q"),
		Limit:  queryLimit(r, 25, 100),
		Cursor: r.URL.Query().Get("cursor"),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, page)
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	var in domain.ProjectCreateInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := in.Validate(); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	project, err := s.store.CreateProject(r.Context(), p, in, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusCreated, project)
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	project, err := s.store.GetProject(r.Context(), p, id, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, project)
}

func (s *Server) handlePatchProject(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in domain.ProjectPatchInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rev, err := ifMatchRevision(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rev != nil {
		in.ExpectedRevision = rev
	}
	if err := in.Validate(); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	project, err := s.store.PatchProject(r.Context(), p, id, in, meta)
	if err != nil {
		s.failRevisionAware(w, r, err, rev != nil)
		return
	}
	respond(w, http.StatusOK, project)
}

func (s *Server) handleListAssets(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.store.ListAssets(r.Context(), p, id, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleCreateAsset(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in domain.AssetInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rev, err := ifMatchRevision(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rev != nil {
		in.ExpectedRevision = rev
	}
	if err := in.Validate(true); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	asset, err := s.store.CreateAsset(r.Context(), p, id, in, meta)
	if err != nil {
		s.failRevisionAware(w, r, err, rev != nil)
		return
	}
	respond(w, http.StatusCreated, asset)
}

func (s *Server) handleUpdateAsset(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	assetID, err := pathUUID(r, "asset_id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in domain.AssetInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rev, err := ifMatchRevision(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rev != nil {
		in.ExpectedRevision = rev
	}
	if err := in.Validate(false); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	asset, err := s.store.UpdateAsset(r.Context(), p, projectID, assetID, in, meta)
	if err != nil {
		s.failRevisionAware(w, r, err, rev != nil)
		return
	}
	respond(w, http.StatusOK, asset)
}

func (s *Server) handleGetAssignment(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	assignment, err := s.store.GetAssignment(r.Context(), p, id, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, assignment)
}

func (s *Server) handleUpsertAssignment(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	id, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in domain.AssignmentInput
	if err := decodeBody(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rev, err := ifMatchRevision(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rev != nil {
		in.ExpectedRevision = rev
	}
	if err := in.Validate(); err != nil {
		s.fail(w, r, validationError(err))
		return
	}
	assignment, err := s.store.UpsertAssignment(r.Context(), p, id, in, meta)
	if err != nil {
		s.failRevisionAware(w, r, err, rev != nil)
		return
	}
	respond(w, http.StatusOK, assignment)
}

// validationError превращает ошибки полей в 422 Problem Details.
func validationError(err error) error {
	var fe *domain.FieldErrors
	if ok := asFieldErrors(err, &fe); ok && fe != nil {
		fields := make([]httpx.FieldError, 0, len(fe.Items))
		for _, item := range fe.Items {
			fields = append(fields, httpx.FieldError{Field: item.Field, Code: item.Code, Message: item.Message})
		}
		return httpx.Unprocessable("validation_failed", "Проверьте заполнение полей", fields)
	}
	return err
}

func asFieldErrors(err error, target **domain.FieldErrors) bool {
	fe, ok := err.(*domain.FieldErrors)
	if ok {
		*target = fe
	}
	return ok
}
