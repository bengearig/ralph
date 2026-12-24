package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

var (
	tasks = resource[service.TaskView]{domain.KindTask, (*service.Service).GetTask}
	// A note has no GET, so its route must not accept If-Match.
	notes = resource[service.NoteView]{kind: domain.KindNote}
)

func (s *server) taskRoutes() {
	const all, one = "/tasks", "/tasks/{id}"
	s.handleProject(http.MethodGet, all, domain.RoleRead, taskListParams(), false, s.serviced(s.listTasks("tasks")))
	s.handleProject(http.MethodPost, all, domain.RoleWrite, nil, true, s.serviced(s.createTask))
	s.handleProject(http.MethodGet, "/milestones/{id}/next-task", domain.RoleRead, nil, false, s.serviced(s.nextTask))
	s.handleProject(http.MethodGet, one, domain.RoleRead, nil, false, s.serviced(tasks.read(s)))
	s.handleProject(http.MethodPatch, one, domain.RoleWrite, nil, true, s.serviced(s.updateTask), acceptsIfMatch)
	s.handleProject(http.MethodDelete, one, domain.RoleWrite, queryParams{"force": single, "dry_run": single}, false,
		s.serviced(tasks.remove(s, (*service.Service).DeleteTask)), acceptsIfMatch)
	s.handleProject(http.MethodPost, one+"/status", domain.RoleWrite, nil, true, s.serviced(s.setTaskStatus))
	s.handleProject(http.MethodPost, one+"/notes", domain.RoleWrite, nil, true, s.serviced(s.addTaskNote))
	s.handleProject(http.MethodDelete, "/notes/{id}", domain.RoleWrite, queryParams{"dry_run": single}, false,
		s.serviced(notes.remove(s,
			func(tx *service.Service, ctx context.Context, id int64, _ bool) (service.DeleteView, error) {
				return tx.DeleteNote(ctx, id)
			})))
}

func taskListParams() queryParams {
	params := pageParams("initiative_id", "milestone_id", "include_archived", "origin_ids")
	params["statuses"] = repeatable
	return params
}

func (s *server) listTasks(list string) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		s.writeTasks(w, r, svc, list)
	}
}

func (s *server) writeTasks(w http.ResponseWriter, r *http.Request, svc *service.Service, list string) {
	p, err := parsePage(r, list)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	filter, err := taskFilter(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views, err := svc.ListTasks(r.Context(), filter)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.TaskView) string { return v.ID })
}

func taskFilter(r *http.Request) (service.TaskFilter, error) {
	var f service.TaskFilter
	var err error
	if f.InitiativeID, err = queryID(r, "initiative_id", domain.KindInitiative); err != nil {
		return f, err
	}
	if f.MilestoneID, err = queryID(r, "milestone_id", domain.KindMilestone); err != nil {
		return f, err
	}
	for _, raw := range r.URL.Query()["statuses"] {
		status, err := domain.ParseStatus(raw)
		if err != nil {
			return f, err
		}
		f.Statuses = append(f.Statuses, status)
	}
	if f.IncludeArchived, err = boolParam(r, "include_archived"); err != nil {
		return f, err
	}
	f.WithOriginIDs, err = boolParam(r, "origin_ids")
	return f, err
}

// nextTask sends the same representation as a GET of the task, so its tag
// serves an If-Match on the task.
func (s *server) nextTask(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindMilestone)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := svc.NextTask(r.Context(), id)
	if err == nil && v == nil {
		err = fmt.Errorf("%s has no next task: %w", domain.FormatID(domain.KindMilestone, id), store.ErrNotFound)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeTagged(w, r, http.StatusOK, v)
}

func (s *server) createTask(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		MilestoneID        bodyID `json:"milestone_id"`
		Title              string `json:"title"`
		Description        string `json:"description"`
		AcceptanceCriteria string `json:"acceptance_criteria"`
		Position           int    `json:"position"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.MilestoneID == "" {
		s.fail(w, r, errRequired("milestone_id"))
		return
	}
	if body.Title == "" {
		s.fail(w, r, errRequired("title"))
		return
	}
	milestone, err := domain.ParseID(domain.KindMilestone, string(body.MilestoneID))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in := service.TaskInput{
		MilestoneID: milestone, Title: body.Title, Description: body.Description,
		AcceptanceCriteria: body.AcceptanceCriteria, Position: body.Position,
	}
	tasks.create(s, w, r, svc, func(tx *service.Service) (string, error) {
		v, err := tx.CreateTask(r.Context(), in)
		return v.ID, err
	})
}

func (s *server) updateTask(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Title              *string `json:"title"`
		Description        *string `json:"description"`
		AcceptanceCriteria *string `json:"acceptance_criteria"`
		Position           *int    `json:"position"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	patch := service.TaskPatch{
		Title: body.Title, Description: body.Description,
		AcceptanceCriteria: body.AcceptanceCriteria, Position: body.Position,
	}
	tasks.update(s, w, r, svc, func(tx *service.Service, id int64) error {
		_, err := tx.UpdateTask(r.Context(), id, patch)
		return err
	})
}

func (s *server) setTaskStatus(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindTask)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Status == "" {
		s.fail(w, r, errRequired("status"))
		return
	}
	to, err := domain.ParseStatus(body.Status)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := svc.SetTaskStatus(r.Context(), id, to, body.Reason)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) addTaskNote(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindTask)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		Body string  `json:"body"`
		Kind *string `json:"kind"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Body == "" {
		s.fail(w, r, errRequired("body"))
		return
	}
	kind := domain.NoteGeneral
	if body.Kind != nil {
		if kind, err = domain.ParseNoteKind(*body.Kind); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	v, err := svc.AddTaskNote(r.Context(), id, kind, body.Body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusCreated, v)
}
