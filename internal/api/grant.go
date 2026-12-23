package api

import (
	"fmt"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
)

const grantPath = "/grants/{principal}/{project}"

func (s *server) grantRoutes() {
	s.handleAdmin(http.MethodGet, "/grants", pageParams("principal", "project"), false, s.administered(s.listGrants))
	s.handleAdmin(http.MethodPut, grantPath, nil, true, s.administered(s.setGrant))
	s.handleAdmin(http.MethodDelete, grantPath, nil, false, s.administered(s.removeGrant))
}

func (s *server) listGrants(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	p, err := parsePage(r, "grants")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	query := r.URL.Query()
	for _, filter := range []string{"principal", "project"} {
		// An empty filter would otherwise list every grant.
		if query.Has(filter) && query.Get(filter) == "" {
			s.fail(w, r, fmt.Errorf("%w: %s must not be empty", domain.ErrInvalid, filter))
			return
		}
	}
	views, err := a.ListGrants(r.Context(), query.Get("principal"), query.Get("project"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v identity.Grant) string { return v.Principal + cursorSeparator + v.Project })
}

func (s *server) setGrant(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	var body struct {
		Role domain.Role `json:"role"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Role == "" {
		s.fail(w, r, errRequired("role"))
		return
	}
	v, err := a.SetGrant(r.Context(), r.PathValue("principal"), r.PathValue("project"), body.Role)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) removeGrant(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	if err := a.RemoveGrant(r.Context(), r.PathValue("principal"), r.PathValue("project")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
