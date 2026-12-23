package api

import (
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func (s *server) cardRoutes() {
	s.handleProject(http.MethodGet, "/cards", domain.RoleRead, pageParams("kind"), false, s.serviced(s.listCards))
	for _, of := range []struct {
		path string
		kind domain.Kind
	}{
		{"/initiatives/{id}/cards", domain.KindInitiative},
		{"/milestones/{id}/cards", domain.KindMilestone},
		{"/tasks/{id}/cards", domain.KindTask},
	} {
		s.handleProject(http.MethodGet, of.path, domain.RoleRead, pageParams(), false,
			s.serviced(s.listResourceCards(of.kind)))
	}
}

func (s *server) listCards(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "cards")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var kind domain.Kind
	if query := r.URL.Query(); query.Has("kind") {
		if kind, err = domain.ParseKind(query.Get("kind")); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	views, err := svc.ListCardRecords(r.Context(), kind)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, cardKey)
}

func (s *server) listResourceCards(kind domain.Kind) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		p, err := parsePage(r, "resource-cards")
		if err != nil {
			s.fail(w, r, err)
			return
		}
		id, err := pathID(r, kind)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		views, err := svc.ResourceCardRecords(r.Context(), kind, id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writePage(s, w, r, p, views, cardKey)
	}
}

func cardKey(v service.CardRecordView) string {
	return v.ResourceID + cursorSeparator + v.Provider
}
