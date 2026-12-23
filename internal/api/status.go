package api

import (
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func (s *server) statusRoutes() {
	s.handleProject(http.MethodGet, "/status", domain.RoleRead,
		queryParams{"initiative_id": single, "include_archived": single}, false, s.serviced(s.projectStatus))
}

func (s *server) projectStatus(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	initiative, err := queryID(r, "initiative_id", domain.KindInitiative)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	archived, err := boolParam(r, "include_archived")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := svc.Status(r.Context(), initiative, service.ListOptions{IncludeArchived: archived})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}
