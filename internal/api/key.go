package api

import (
	"net/http"

	"github.com/bengearig/ralph/internal/identity"
)

func (s *server) keyRoutes() {
	s.handleAdmin(http.MethodGet, "/principals/{name}/keys", pageParams(), false,
		s.administered(s.listKeys("principal-keys")))
	s.handleAdmin(http.MethodPost, "/principals/{name}/keys", nil, true, s.administered(s.createKey))
	s.handleAdmin(http.MethodGet, "/keys", pageParams(), false, s.administered(s.listKeys("keys")))
	s.handleAdmin(http.MethodPost, "/keys/{prefix}/revoke", nil, false, s.administered(s.revokeKey))
}

// listKeys lists the keys of the principal in the path, or every key on a route
// that names none.
func (s *server) listKeys(list string) func(http.ResponseWriter, *http.Request, *identity.Admin) {
	return func(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
		p, err := parsePage(r, list)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		views, err := a.ListKeys(r.Context(), r.PathValue("name"))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writePage(s, w, r, p, views, func(v identity.Key) string { return v.Prefix })
	}
}

func (s *server) createKey(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	var body struct {
		Name    string `json:"name"`
		Expires string `json:"expires"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Name == "" {
		s.fail(w, r, errRequired("name"))
		return
	}
	v, err := a.CreateKey(r.Context(), r.PathValue("name"), body.Name, body.Expires)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, r, http.StatusCreated, v)
}

func (s *server) revokeKey(w http.ResponseWriter, r *http.Request, a *identity.Admin) {
	v, err := a.RevokeKey(r.Context(), r.PathValue("prefix"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}
