package api

import (
	"fmt"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

var milestones = resource[service.MilestoneView]{domain.KindMilestone, (*service.Service).GetMilestone}

func (s *server) milestoneRoutes() {
	const all, one = "/milestones", "/milestones/{id}"
	s.handleProject(http.MethodGet, all, domain.RoleRead, pageParams("initiative_id", "include_archived"), false,
		s.serviced(s.listMilestones("milestones")))
	s.handleProject(http.MethodPost, all, domain.RoleWrite, nil, true, s.serviced(s.createMilestone))
	s.handleProject(http.MethodGet, one, domain.RoleRead, nil, false, s.serviced(milestones.read(s)))
	s.handleProject(http.MethodPatch, one, domain.RoleWrite, nil, true, s.serviced(s.updateMilestone), acceptsIfMatch)
	s.handleProject(http.MethodDelete, one, domain.RoleWrite, queryParams{"force": single, "dry_run": single}, false,
		s.serviced(milestones.remove(s, (*service.Service).DeleteMilestone)), acceptsIfMatch)
}

func (s *server) listMilestones(list string) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		s.writeMilestones(w, r, svc, list)
	}
}

func (s *server) writeMilestones(w http.ResponseWriter, r *http.Request, svc *service.Service, list string) {
	p, err := parsePage(r, list)
	if err != nil {
		s.fail(w, r, err)
		return
	}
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
	views, err := svc.ListMilestones(r.Context(), initiative, service.ListOptions{IncludeArchived: archived})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.MilestoneView) string { return v.ID })
}

func (s *server) createMilestone(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		InitiativeID bodyID   `json:"initiative_id"`
		Title        string   `json:"title"`
		Slug         *string  `json:"slug"`
		Description  string   `json:"description"`
		Position     int      `json:"position"`
		DependsOn    []bodyID `json:"depends_on"`
		Repository   string   `json:"repository"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.InitiativeID == "" {
		s.fail(w, r, errRequired("initiative_id"))
		return
	}
	if body.Title == "" {
		s.fail(w, r, errRequired("title"))
		return
	}
	in := service.MilestoneInput{
		Title: body.Title, Description: body.Description, Position: body.Position, Repository: body.Repository,
	}
	if body.Slug != nil {
		if in.Slug = *body.Slug; in.Slug == "" {
			s.fail(w, r, fmt.Errorf("%w: slug must not be empty", domain.ErrInvalid))
			return
		}
	}
	var err error
	if in.InitiativeID, err = domain.ParseID(domain.KindInitiative, string(body.InitiativeID)); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.DependsOn, err = parseBodyIDs(domain.KindMilestone, body.DependsOn); err != nil {
		s.fail(w, r, err)
		return
	}
	milestones.create(s, w, r, svc, func(tx *service.Service) (string, error) {
		v, err := tx.CreateMilestone(r.Context(), in)
		return v.ID, err
	})
}

func (s *server) updateMilestone(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Title       *string   `json:"title"`
		Description *string   `json:"description"`
		Position    *int      `json:"position"`
		DependsOn   *[]bodyID `json:"depends_on"`
		Repository  *string   `json:"repository"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	patch := service.MilestonePatch{
		Title: body.Title, Description: body.Description, Position: body.Position, Repository: body.Repository,
	}
	if body.DependsOn != nil {
		ids, err := parseBodyIDs(domain.KindMilestone, *body.DependsOn)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		patch.DependsOn = &ids
	}
	milestones.update(s, w, r, svc, func(tx *service.Service, id int64) error {
		_, err := tx.UpdateMilestone(r.Context(), id, patch)
		return err
	})
}
