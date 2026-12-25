package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const projectPath = apiPath + "/projects/{slug}"

// ProjectStore finds the project a request names.
type ProjectStore interface {
	GetProjectBySlug(ctx context.Context, slug string) (domain.Project, error)
}

// ServiceFactory builds the application service of one project, acting for one
// principal.
type ServiceFactory interface {
	Service(projectID int64, by domain.Principal) (*service.Service, error)
}

type projectKey struct{}

type projectAccess struct {
	project domain.Project
	role    domain.Role
	service *service.Service
}

// requestProject returns the project of an authorized request and the role the
// principal holds on it.
func requestProject(ctx context.Context) (domain.Project, domain.Role, bool) {
	a, ok := ctx.Value(projectKey{}).(projectAccess)
	return a.project, a.role, ok
}

// requestService returns the service of an authorized request's project.
func requestService(ctx context.Context) (*service.Service, bool) {
	a, ok := ctx.Value(projectKey{}).(projectAccess)
	return a.service, ok
}

// handleProject registers a route of one project, at path below projectPath, for
// principals whose grant gives the required access. It panics unless that is
// domain.RoleRead or domain.RoleWrite.
func (s *server) handleProject(method, path string, access domain.Role, query queryParams, takesBody bool, h http.HandlerFunc,
	options ...routeOption,
) {
	pattern := method + " " + projectPath + path
	if access != domain.RoleRead && access != domain.RoleWrite {
		panic(fmt.Sprintf("api: route %q requires access %q, which is not a role", pattern, access))
	}
	if access.AllowsWrite() {
		h = s.refuseArchived(h)
	}
	s.register(pattern, s.withProject(access, validated(query, takesBody, h, options...)))
}

// refuseArchived stops a route that changes an archived project, whether or not
// its handler goes through the service.
func (s *server) refuseArchived(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		project, _, ok := requestProject(r.Context())
		if !ok {
			s.fail(w, r, errors.New("checking the project: no project"))
			return
		}
		if err := service.ProjectWritable(project); err != nil {
			s.fail(w, r, err)
			return
		}
		next(w, r)
	}
}

// withProject lets through the requests whose principal holds the required
// access on the project in the path. Nothing is cached, so a change of grant
// applies to the next request.
func (s *server) withProject(required domain.Role, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		slug := r.PathValue("slug")
		a, err := s.findAccess(r.Context(), slug)
		if err == nil && required.AllowsWrite() && !a.role.AllowsWrite() {
			err = fmt.Errorf("project %q needs write access: %w", slug, ErrForbidden)
		}
		if err == nil {
			p, _ := principal(r.Context())
			a.service, err = s.projectService(a.project.ID, p)
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), projectKey{}, a)))
	}
}

// findAccess returns the request principal's access to the project. A missing
// project and a missing grant are the same store.ErrNotFound, so that a
// principal cannot learn which projects exist.
func (s *server) findAccess(ctx context.Context, slug string) (projectAccess, error) {
	p, ok := principal(ctx)
	if !ok {
		return projectAccess{}, errors.New("authorizing: no principal")
	}
	if s.projects == nil {
		return projectAccess{}, errors.New("no project store configured")
	}
	project, err := s.projects.GetProjectBySlug(ctx, slug)
	var grant domain.Grant
	if err == nil {
		grant, err = s.identity.GetGrant(ctx, p.ID, project.ID)
	}
	if errors.Is(err, store.ErrNotFound) {
		// The store's error would tell the two apart.
		return projectAccess{}, fmt.Errorf("project %q: %w", apikey.Redact(slug), store.ErrNotFound)
	}
	if err != nil {
		return projectAccess{}, storeFailure("authorizing", err)
	}
	return projectAccess{project: project, role: grant.Role}, nil
}

func (s *server) projectService(projectID int64, by domain.Principal) (*service.Service, error) {
	if s.services == nil {
		return nil, errors.New("no service factory configured")
	}
	svc, err := s.services.Service(projectID, by)
	if err != nil {
		// Not wrapped: no sentinel here is the client's to answer for.
		return nil, errors.New("building the service: " + err.Error())
	}
	return svc, nil
}
