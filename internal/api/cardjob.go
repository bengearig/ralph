package api

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func (s *server) cardJobRoutes() {
	const all = "/card-jobs"
	s.handleProject(http.MethodPost, all+"/sync", domain.RoleWrite, nil, true, s.serviced(s.queueCardSync))
	s.handleProject(http.MethodPost, all+"/reconcile", domain.RoleWrite, nil, true, s.serviced(s.queueCardReconcile))
	s.handleProject(http.MethodGet, all, domain.RoleRead, pageParams(), false, s.serviced(s.listCardJobs))
	s.handleProject(http.MethodGet, all+"/{id}", domain.RoleRead, nil, false, s.serviced(s.getCardJob))
}

func (s *server) queueCardSync(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		InitiativeID    *bodyID `json:"initiative_id"`
		IncludeArchived bool    `json:"include_archived"`
		IncludeInSync   bool    `json:"include_in_sync"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	in := service.CardSyncInput{IncludeArchived: body.IncludeArchived, IncludeInSync: body.IncludeInSync}
	if body.InitiativeID != nil {
		var err error
		if in.InitiativeID, err = domain.ParseID(domain.KindInitiative, string(*body.InitiativeID)); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	v, err := svc.QueueCardSync(r.Context(), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusAccepted, v)
}

func (s *server) queueCardReconcile(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		CreatedAfter string `json:"created_after"`
		Apply        bool   `json:"apply"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	v, err := svc.QueueCardReconcile(r.Context(), service.CardReconcileInput{CreatedAfter: body.CreatedAfter, Apply: body.Apply})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusAccepted, v)
}

func (s *server) listCardJobs(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "card-jobs")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// One more than the page shows that there is a next one.
	limit := p.limit + 1
	var from int64
	if p.after != nil {
		var ok bool
		if from, ok = parseNumber(*p.after); !ok {
			s.fail(w, r, errCursor())
			return
		}
		// The listing starts with the cursor's job, so that one which is not of
		// this project is refused.
		limit++
	}
	views, err := svc.ListCardJobs(r.Context(), from, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.CardJobView) string { return strconv.FormatInt(v.ID, 10) })
}

func (s *server) getCardJob(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, ok := parseNumber(r.PathValue("id"))
	if !ok {
		s.fail(w, r, fmt.Errorf("%w: %q is not a card job ID (want a number of 1 or more)", domain.ErrInvalid, r.PathValue("id")))
		return
	}
	v, err := svc.GetCardJob(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeTagged(w, r, http.StatusOK, v)
}
