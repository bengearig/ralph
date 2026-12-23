package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

var initiatives = resource[service.InitiativeView]{domain.KindInitiative, (*service.Service).GetInitiative}

func (s *server) initiativeRoutes() {
	const all, one = "/initiatives", "/initiatives/{id}"
	s.handleProject(http.MethodGet, all, domain.RoleRead, pageParams("include_archived"), false,
		s.serviced(s.listInitiatives))
	s.handleProject(http.MethodPost, all, domain.RoleWrite, nil, true, s.serviced(s.createInitiative))
	s.handleProject(http.MethodGet, one, domain.RoleRead, nil, false, s.serviced(initiatives.read(s)))
	s.handleProject(http.MethodPatch, one, domain.RoleWrite, nil, true, s.serviced(s.updateInitiative), acceptsIfMatch)
	s.handleProject(http.MethodDelete, one, domain.RoleWrite, queryParams{"force": single, "dry_run": single}, false,
		s.serviced(initiatives.remove(s, (*service.Service).DeleteInitiative)), acceptsIfMatch)
	s.handleProject(http.MethodPost, one+"/archive", domain.RoleWrite, nil, true, s.serviced(s.archiveInitiative))
	s.handleProject(http.MethodPost, one+"/unarchive", domain.RoleWrite, nil, false, s.serviced(s.unarchiveInitiative))
}

func (s *server) listInitiatives(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "initiatives")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	archived, err := boolParam(r, "include_archived")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views, err := svc.ListInitiatives(r.Context(), service.ListOptions{IncludeArchived: archived})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.InitiativeView) string { return v.ID })
}

func (s *server) createInitiative(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Title      string  `json:"title"`
		Slug       *string `json:"slug"`
		Brief      string  `json:"brief"`
		ParentCard string  `json:"parent_card"`
		Sprint     string  `json:"sprint"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Title == "" {
		s.fail(w, r, errRequired("title"))
		return
	}
	in := service.InitiativeInput{
		Title: body.Title, Brief: body.Brief, ParentCard: body.ParentCard, Sprint: body.Sprint,
	}
	if body.Slug != nil {
		if in.Slug = *body.Slug; in.Slug == "" {
			s.fail(w, r, fmt.Errorf("%w: slug must not be empty", domain.ErrInvalid))
			return
		}
	}
	initiatives.create(s, w, r, svc, func(tx *service.Service) (string, error) {
		v, err := tx.CreateInitiative(r.Context(), in)
		return v.ID, err
	})
}

func (s *server) updateInitiative(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Title      *string `json:"title"`
		Brief      *string `json:"brief"`
		ParentCard *string `json:"parent_card"`
		Sprint     *string `json:"sprint"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	patch := service.InitiativePatch{
		Title: body.Title, Brief: body.Brief, ParentCard: body.ParentCard, Sprint: body.Sprint,
	}
	initiatives.update(s, w, r, svc, func(tx *service.Service, id int64) error {
		_, err := tx.UpdateInitiative(r.Context(), id, patch)
		return err
	})
}

// promoteChoice is "all", "none" or an array of document IDs, as the items
// service.ParseDocumentChoice reads.
type promoteChoice []string

func (p *promoteChoice) UnmarshalJSON(data []byte) error {
	refused := errors.New(`promote must be "all", "none" or an array of document IDs`)
	var word string
	if err := json.Unmarshal(data, &word); err == nil && string(data) != "null" {
		if w := strings.TrimSpace(word); !strings.EqualFold(w, "all") && !strings.EqualFold(w, "none") {
			return refused
		}
		*p = promoteChoice{word}
		return nil
	}
	var ids []bodyID
	if err := json.Unmarshal(data, &ids); err != nil {
		return refused
	}
	for _, id := range ids {
		*p = append(*p, string(id))
	}
	return nil
}

func (s *server) archiveInitiative(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindInitiative)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		Promote promoteChoice `json:"promote"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	choice, err := service.ParseDocumentChoice(body.Promote)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := svc.ArchiveInitiative(r.Context(), id, choice)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) unarchiveInitiative(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindInitiative)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := svc.UnarchiveInitiative(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}
