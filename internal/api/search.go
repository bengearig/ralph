package api

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func (s *server) searchRoutes() {
	s.handleProject(http.MethodGet, "/search", domain.RoleRead, queryParams{
		"query": single, "kinds": repeatable, "initiative_id": single, "limit": single, "include_archived": single,
	}, false, s.serviced(s.search))
	s.handleProject(http.MethodGet, "/index", domain.RoleRead, nil, false, s.serviced(s.indexStatus))
}

func (s *server) search(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	in, err := searchInput(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := svc.Search(r.Context(), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func searchInput(r *http.Request) (service.SearchInput, error) {
	query := r.URL.Query()
	in := service.SearchInput{Query: query.Get("query")}
	for _, name := range query["kinds"] {
		kind, err := domain.ParseKind(name)
		if err != nil {
			return service.SearchInput{}, err
		}
		in.Kinds = append(in.Kinds, kind)
	}
	var err error
	if in.InitiativeID, err = queryID(r, "initiative_id", domain.KindInitiative); err != nil {
		return service.SearchInput{}, err
	}
	if query.Has("limit") {
		if in.Limit, err = strconv.Atoi(query.Get("limit")); err != nil || in.Limit < 1 {
			return service.SearchInput{}, fmt.Errorf("%w: limit must be a positive number", domain.ErrInvalid)
		}
	}
	if in.IncludeArchived, err = boolParam(r, "include_archived"); err != nil {
		return service.SearchInput{}, err
	}
	return in, nil
}

func (s *server) indexStatus(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	v, err := svc.IndexStatus(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}
