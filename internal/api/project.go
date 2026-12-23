package api

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/service"
)

func (s *server) projectRoutes() {
	s.handleProject(http.MethodGet, "", domain.RoleRead, nil, false, s.getProject)
	s.handleAdmin(http.MethodGet, "/projects", pageParams(), false, s.administered(s.listProjects))
	s.handleAdmin(http.MethodPost, "/projects", nil, true, s.administered(s.createProject))
	// For an administrator without a grant, whom the project's own route refuses.
	s.handleAdmin(http.MethodGet, "/admin/projects/{slug}", nil, false, s.administered(s.getAnyProject))
	s.handleAdmin(http.MethodPatch, "/projects/{slug}", nil, true, s.administered(s.renameProject), acceptsIfMatch)
	s.handleAdmin(http.MethodPost, "/projects/{slug}/archive", nil, false, s.administered(s.archiveProject))
	s.handleAdmin(http.MethodPost, "/projects/{slug}/unarchive", nil, false, s.administered(s.unarchiveProject))
	s.handleAdmin(http.MethodDelete, "/projects/{slug}", queryParams{"confirm": single, "dry_run": single}, false,
		s.administered(s.deleteProject), acceptsIfMatch)
}

func (s *server) deleteProject(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	dryRun, err := boolParam(r, "dry_run")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := a.DeleteProject(r.Context(), r.PathValue("slug"), r.URL.Query().Get("confirm"), dryRun,
		func(current service.ProjectView) error { return checkIfMatch(r, current) })
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) archiveProject(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	v, err := a.ArchiveProject(r.Context(), r.PathValue("slug"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) unarchiveProject(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	v, err := a.UnarchiveProject(r.Context(), r.PathValue("slug"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) getProject(w http.ResponseWriter, r *http.Request) {
	svc, ok := requestService(r.Context())
	if !ok {
		s.fail(w, r, errors.New("reading the project: no service"))
		return
	}
	v, err := svc.GetProject(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeTagged(w, r, http.StatusOK, v)
}

func (s *server) getAnyProject(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	v, err := a.GetProject(r.Context(), r.PathValue("slug"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeTagged(w, r, http.StatusOK, v)
}

func (s *server) listProjects(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	p, err := parsePage(r, "projects")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views, err := a.ListProjects(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.ProjectView) string { return v.Slug })
}

func (s *server) createProject(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	var body struct {
		Name string  `json:"name"`
		Slug *string `json:"slug"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Name == "" {
		s.fail(w, r, errRequired("name"))
		return
	}
	var slug string
	if body.Slug != nil {
		if slug = *body.Slug; slug == "" {
			s.fail(w, r, fmt.Errorf("%w: slug must not be empty", domain.ErrInvalid))
			return
		}
	}
	v, err := a.CreateProject(r.Context(), body.Name, slug)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeTagged(w, r, http.StatusCreated, v)
}

func (s *server) renameProject(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	var body struct {
		Name *string `json:"name"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	v, err := a.RenameProject(r.Context(), r.PathValue("slug"), body.Name,
		func(current service.ProjectView) error { return checkIfMatch(r, current) })
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeTagged(w, r, http.StatusOK, v)
}
