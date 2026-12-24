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
		{"/initiatives/{id}", domain.KindInitiative},
		{"/milestones/{id}", domain.KindMilestone},
		{"/tasks/{id}", domain.KindTask},
	} {
		s.handleProject(http.MethodGet, of.path+"/cards", domain.RoleRead, pageParams(), false,
			s.serviced(s.listResourceCards(of.kind)))
		s.handleProject(http.MethodGet, of.path+"/card-key", domain.RoleRead, nil, false,
			s.serviced(s.cardKeyOf(of.kind)))
		s.handleProject(http.MethodGet, of.path+"/card-request", domain.RoleRead, nil, false,
			s.serviced(s.cardRequestOf(of.kind)))
	}
	s.handleProject(http.MethodGet, "/store-id", domain.RoleRead, nil, false, s.serviced(s.storeID))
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

type cardKeyView struct {
	Key string `json:"key"`
}

func (s *server) cardKeyOf(kind domain.Kind) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		id, err := pathID(r, kind)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		key, err := svc.CardKey(r.Context(), kind, id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.writeJSON(w, r, http.StatusOK, cardKeyView{Key: key})
	}
}

type cardParentView struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// cardRequestView is service.CardSource.
type cardRequestView struct {
	Kind        string          `json:"kind"`
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	ParentKey   string          `json:"parent_key,omitempty"`
	Status      string          `json:"status,omitempty"`
	StoreID     string          `json:"store_id,omitempty"`
	Sprint      string          `json:"sprint,omitempty"`
	Parent      *cardParentView `json:"parent,omitempty"`
}

func (s *server) cardRequestOf(kind domain.Kind) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		id, err := pathID(r, kind)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		src, err := svc.CardRequest(r.Context(), kind, id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		req := src.Request
		v := cardRequestView{
			Kind: string(req.Kind), ID: req.ID, Title: req.Title, Description: req.Description,
			ParentKey: req.ParentKey, Status: req.Status, StoreID: req.StoreID, Sprint: req.Sprint,
		}
		if p := src.Parent; p != nil {
			v.Parent = &cardParentView{Kind: string(p.Kind), ID: domain.FormatID(p.Kind, p.ID)}
		}
		s.writeJSON(w, r, http.StatusOK, v)
	}
}

type storeIDView struct {
	StoreID string `json:"store_id"`
	Source  string `json:"source"`
}

// storeID never creates the identifier.
func (s *server) storeID(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, source, err := svc.StoreID(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, storeIDView{StoreID: id, Source: source})
}
