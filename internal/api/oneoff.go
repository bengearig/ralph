package api

import (
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// A one-off is read and changed through the task routes.
func (s *server) oneOffRoutes() {
	const all = "/one-off-tasks"
	s.handleProject(http.MethodGet, all, domain.RoleRead, pageParams("include_archived"), false,
		s.serviced(s.listOneOffTasks))
	s.handleProject(http.MethodPost, all, domain.RoleWrite, nil, true, s.serviced(s.createOneOffTask))
	s.handleProject(http.MethodPost, "/tasks/{id}/convert", domain.RoleWrite, nil, true,
		s.serviced(s.convertOneOffTask))
}

func (s *server) listOneOffTasks(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "one-off-tasks")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	archived, err := boolParam(r, "include_archived")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views, err := svc.ListOneOffTasks(r.Context(), service.ListOptions{IncludeArchived: archived})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.TaskView) string { return v.ID })
}

func (s *server) createOneOffTask(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Title              string `json:"title"`
		Description        string `json:"description"`
		AcceptanceCriteria string `json:"acceptance_criteria"`
		Repository         string `json:"repository"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Title == "" {
		s.fail(w, r, errRequired("title"))
		return
	}
	in := service.OneOffInput{
		Title: body.Title, Description: body.Description, AcceptanceCriteria: body.AcceptanceCriteria,
		Repository: body.Repository,
	}
	tasks.create(s, w, r, svc, func(tx *service.Service) (string, error) {
		v, err := tx.CreateOneOff(r.Context(), in)
		return v.ID, err
	})
}

func (s *server) convertOneOffTask(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindTask)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The body is optional, unlike that of other routes that take one.
	var body struct {
		Repository *string `json:"repository"`
	}
	hasBody, err := peekBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if hasBody && !decodeJSON(w, r, &body) {
		return
	}
	in := service.ConvertInput{Repository: body.Repository}
	v, err := svc.ConvertOneOff(r.Context(), id, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}
