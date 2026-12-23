package api

import (
	"fmt"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
)

func (s *server) principalRoutes() {
	s.handleAdmin(http.MethodGet, "/principals", pageParams(), false, s.administered(s.listPrincipals))
	s.handleAdmin(http.MethodPost, "/principals", nil, true, s.administered(s.createPrincipal))
	s.handleAdmin(http.MethodGet, "/principals/{name}", nil, false, s.administered(s.getPrincipal))
	s.handleAdmin(http.MethodPatch, "/principals/{name}", nil, true, s.administered(s.updatePrincipal), acceptsIfMatch)
	s.handleAdmin(http.MethodPost, "/principals/{name}/disable", nil, false, s.administered(s.setDisabled(true)))
	s.handleAdmin(http.MethodPost, "/principals/{name}/enable", nil, false, s.administered(s.setDisabled(false)))
}

func (s *server) listPrincipals(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	p, err := parsePage(r, "principals")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views, err := a.ListPrincipals(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v identity.Principal) string { return v.Name })
}

func (s *server) createPrincipal(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	var body struct {
		Name  string `json:"name"`
		Admin bool   `json:"admin"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Name == "" {
		s.fail(w, r, errRequired("name"))
		return
	}
	v, err := a.CreatePrincipal(r.Context(), body.Name, body.Admin)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeTagged(w, r, http.StatusCreated, v)
}

func (s *server) getPrincipal(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	v, err := a.GetPrincipal(r.Context(), r.PathValue("name"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeTagged(w, r, http.StatusOK, v)
}

func (s *server) updatePrincipal(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	var body struct {
		Admin *bool `json:"admin"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	v, err := a.UpdatePrincipal(r.Context(), r.PathValue("name"), body.Admin,
		func(current identity.Principal) error { return checkIfMatch(r, current) })
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeTagged(w, r, http.StatusOK, v)
}

func (s *server) setDisabled(disabled bool) func(http.ResponseWriter, *http.Request, *identity.Admin) {
	return func(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
		v, err := a.SetDisabled(r.Context(), r.PathValue("name"), disabled)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.writeJSON(w, r, http.StatusOK, v)
	}
}

func errRequired(field string) error {
	return fmt.Errorf("%w: %s is required", domain.ErrInvalid, field)
}
