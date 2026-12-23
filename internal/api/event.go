package api

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/service"
)

func (s *server) eventRoutes() {
	const all, one = "/events", "/events/{id}"
	params := pageParams("kind", "resource_id")
	params["type"] = repeatable
	s.handleProject(http.MethodGet, all, domain.RoleRead, params, false, s.serviced(s.listEvents))
	s.handleProject(http.MethodGet, one, domain.RoleRead, nil, false, s.serviced(s.getEvent))
}

func (s *server) listEvents(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "events")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f, err := eventFilter(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// One more than the page shows that there is a next one.
	f.Limit = p.limit + 1
	if p.after != nil {
		id, ok := parseNumber(*p.after)
		if !ok {
			s.fail(w, r, errCursor())
			return
		}
		// The listing starts with the cursor's event, so that one which is not of
		// this project or does not pass the filters is refused.
		f.AfterID = id - 1
		f.Limit++
	}
	views, err := svc.ListEvents(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.EventView) string { return strconv.FormatInt(v.ID, 10) })
}

// eventFilter reads the filters of the event list.
func eventFilter(r *http.Request) (event.Filter, error) {
	query := r.URL.Query()
	var f event.Filter
	for _, t := range query["type"] {
		f.Types = append(f.Types, event.Type(t))
	}
	var err error
	if query.Has("kind") {
		if f.Kind, err = domain.ParseKind(query.Get("kind")); err != nil {
			return event.Filter{}, err
		}
	}
	if query.Has("resource_id") {
		if f.Kind == "" {
			return event.Filter{}, fmt.Errorf("%w: resource_id needs kind", domain.ErrInvalid)
		}
		if f.ResourceID, err = queryID(r, "resource_id", f.Kind); err != nil {
			return event.Filter{}, err
		}
	}
	return f, nil
}

// parseNumber reads a number of 1 or more, as an ID with no prefix is.
func parseNumber(s string) (int64, bool) {
	id, err := strconv.ParseUint(s, 10, 63)
	return int64(id), err == nil && id > 0
}

func (s *server) getEvent(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, ok := parseNumber(r.PathValue("id"))
	if !ok {
		s.fail(w, r, errEventID(r.PathValue("id")))
		return
	}
	v, err := svc.GetEvent(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeTagged(w, r, http.StatusOK, v)
}

func errEventID(s string) error {
	return fmt.Errorf("%w: %q is not an event ID (want a number of 1 or more)", domain.ErrInvalid, s)
}
