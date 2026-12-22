package api

import "net/http"

type projectView struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

func (s *server) getProject(w http.ResponseWriter, r *http.Request) {
	p, _, _ := requestProject(r.Context())
	s.writeJSON(w, r, http.StatusOK, projectView{Slug: p.Slug, Name: p.Name})
}
