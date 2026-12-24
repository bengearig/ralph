package api

import (
	"errors"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/service"
)

const (
	repositoriesPath = "/projects/{slug}/repositories"
	repositoryPath   = repositoriesPath + "/{id}"
)

func (s *server) repositoryRoutes() {
	// Read access, as finding a bound repository changes nothing.
	s.handleProject(http.MethodPost, "/repositories/bind", domain.RoleRead, nil, true, s.serviced(s.bindRepository))
	s.handleAdmin(http.MethodPost, repositoriesPath, nil, true, s.administered(s.addRepository))
	s.handleAdmin(http.MethodPatch, repositoryPath, nil, true, s.administered(s.updateRepository))
	s.handleAdmin(http.MethodPost, repositoryPath+"/primary", nil, false, s.administered(s.setPrimaryRepository))
	s.handleAdmin(http.MethodDelete, repositoryPath, nil, false, s.administered(s.removeRepository))
}

// adminService returns the service of the project in the path for an
// administrator, who needs no grant on it. When it returns false it has already
// written the error response.
func (s *server) adminService(w http.ResponseWriter, r *http.Request, a *identity.Admin) (*service.Service, bool) {
	project, err := a.FindProject(r.Context(), r.PathValue("slug"))
	var svc *service.Service
	if err == nil {
		p, _ := principal(r.Context())
		svc, err = s.projectService(project.ID, p)
	}
	if err != nil {
		s.fail(w, r, err)
		return nil, false
	}
	return svc, true
}

// repositoryID reads the ID in the path. When it returns false it has already
// written the error response.
func (s *server) repositoryID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := domain.ParseID(domain.KindRepository, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return 0, false
	}
	return id, true
}

// logRepository records who changed a binding. The remote URL is left out, as
// it can hold credentials.
func (s *server) logRepository(r *http.Request, msg, repository string) {
	p, _ := principal(r.Context())
	s.log.InfoContext(r.Context(), msg, "project", r.PathValue("slug"), "repository", repository,
		"by", p.Name, "request_id", requestID(r.Context()))
}

func (s *server) addRepository(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	var body struct {
		Name       string `json:"name"`
		RemoteURL  string `json:"remote_url"`
		BaseBranch string `json:"base_branch"`
		Primary    bool   `json:"primary"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Name == "" {
		s.fail(w, r, errRequired("name"))
		return
	}
	svc, ok := s.adminService(w, r, a)
	if !ok {
		return
	}
	v, err := svc.AddRepository(r.Context(), service.RepositoryInput{
		Name: body.Name, RemoteURL: body.RemoteURL, BaseBranch: body.BaseBranch, Primary: body.Primary,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.logRepository(r, "repository added", v.ID)
	s.writeJSON(w, r, http.StatusCreated, v)
}

func (s *server) bindRepository(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Name       string `json:"name"`
		RemoteURL  string `json:"remote_url"`
		BaseBranch string `json:"base_branch"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Name == "" {
		s.fail(w, r, errRequired("name"))
		return
	}
	if body.RemoteURL == "" {
		s.fail(w, r, errRequired("remote_url"))
		return
	}
	_, role, ok := requestProject(r.Context())
	if !ok {
		s.fail(w, r, errors.New("binding the repository: no project"))
		return
	}
	v, change, err := svc.BindRepository(r.Context(), service.BindInput{
		Name: body.Name, RemoteURL: body.RemoteURL, BaseBranch: body.BaseBranch, MayChange: role.AllowsWrite(),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := http.StatusOK
	switch change {
	case service.BindAdded:
		status = http.StatusCreated
		s.logRepository(r, "repository added", v.ID)
	case service.BindCompleted:
		s.logRepository(r, "repository updated", v.ID)
	}
	s.writeJSON(w, r, status, v)
}

func (s *server) updateRepository(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	var body struct {
		Name       *string `json:"name"`
		RemoteURL  *string `json:"remote_url"`
		BaseBranch *string `json:"base_branch"`
	}
	id, ok := s.repositoryID(w, r)
	if !ok || !decodeJSON(w, r, &body) {
		return
	}
	svc, ok := s.adminService(w, r, a)
	if !ok {
		return
	}
	patch := service.RepositoryPatch{Name: body.Name, RemoteURL: body.RemoteURL, BaseBranch: body.BaseBranch}
	v, err := svc.UpdateRepository(r.Context(), id, patch)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if patch != (service.RepositoryPatch{}) {
		s.logRepository(r, "repository updated", v.ID)
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) setPrimaryRepository(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	id, ok := s.repositoryID(w, r)
	if !ok {
		return
	}
	svc, ok := s.adminService(w, r, a)
	if !ok {
		return
	}
	v, err := svc.SetPrimaryRepository(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.logRepository(r, "primary repository set", v.ID)
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) removeRepository(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	id, ok := s.repositoryID(w, r)
	if !ok {
		return
	}
	svc, ok := s.adminService(w, r, a)
	if !ok {
		return
	}
	if err := svc.RemoveRepository(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.logRepository(r, "repository removed", domain.FormatID(domain.KindRepository, id))
	w.WriteHeader(http.StatusNoContent)
}
