package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// sourceHandler handles a request about the source link of the initiative or
// one-off task in the path.
type sourceHandler func(http.ResponseWriter, *http.Request, *service.Service, service.SourceTarget)

func (s *server) sourceRoutes() {
	s.handleProject(http.MethodPost, "/initiatives/from-issue", domain.RoleWrite, nil, true,
		s.serviced(s.createInitiativeFromIssue))
	s.handleProject(http.MethodPost, "/one-off-tasks/from-issue", domain.RoleWrite, nil, true,
		s.serviced(s.createOneOffFromIssue))
	for _, of := range []struct {
		path string
		kind domain.Kind
	}{
		{"/initiatives/{id}/source", domain.KindInitiative},
		{"/tasks/{id}/source", domain.KindTask},
	} {
		handle := func(method, action string, access domain.Role, h sourceHandler) {
			s.handleProject(method, of.path+action, access, nil, false, s.serviced(s.sourced(of.kind, h)))
		}
		handle(http.MethodGet, "", domain.RoleRead, s.getSource)
		handle(http.MethodPost, "/check", domain.RoleWrite, s.checkSource)
		handle(http.MethodPost, "/accept", domain.RoleWrite, s.acceptSource)
		handle(http.MethodPost, "/refresh", domain.RoleWrite, s.refreshSource)
	}
	for _, of := range []struct {
		action string
		h      sourceHandler
	}{
		{"/check", s.checkSource},
		{"/accept", s.acceptSource},
		{"/refresh", s.refreshSource},
	} {
		s.handleProject(http.MethodPost, "/work/initiatives/{id}/source"+of.action, domain.RoleWrite, nil, false,
			s.serviced(implicitly(s.sourced(domain.KindInitiative, of.h))))
	}
	s.handleProject(http.MethodGet, "/sources/initiatives", domain.RoleRead, pageParams("include_archived"), false,
		s.serviced(s.listSourceInitiatives))
	s.handleProject(http.MethodGet, "/sources/one-off-tasks", domain.RoleRead, pageParams(), false,
		s.serviced(s.listSourceOneOffs))
	s.handleProject(http.MethodGet, "/sources/{id}", domain.RoleRead, nil, false, s.serviced(s.resolveSource))
}

func (s *server) sourced(kind domain.Kind, h sourceHandler) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		id, err := pathID(r, kind)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		target, err := svc.ResolveSource(r.Context(), domain.FormatID(kind, id))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		// A one-off's link is on its hidden initiative.
		if target.TaskID != 0 {
			svc = svc.WithImplicit()
		}
		h(w, r, svc, target)
	}
}

// issueInBody reads the issue the body names. When it returns false it has
// already written the error response.
func (s *server) issueInBody(w http.ResponseWriter, r *http.Request) (issuetracker.Issue, bool) {
	var body struct {
		Issue string `json:"issue"`
	}
	if !decodeJSON(w, r, &body) {
		return issuetracker.Issue{}, false
	}
	issue, err := func() (issuetracker.Issue, error) {
		if body.Issue == "" {
			return issuetracker.Issue{}, errRequired("issue")
		}
		tracker, err := s.tracker()
		if err != nil {
			return issuetracker.Issue{}, err
		}
		ref, err := tracker.ParseRef(body.Issue)
		if err != nil {
			return issuetracker.Issue{}, err
		}
		return tracker.Read(r.Context(), ref)
	}()
	if err != nil {
		s.fail(w, r, err)
		return issuetracker.Issue{}, false
	}
	return issue, true
}

func (s *server) createInitiativeFromIssue(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	issue, ok := s.issueInBody(w, r)
	if !ok {
		return
	}
	initiatives.create(s, w, r, svc, func(tx *service.Service) (string, error) {
		v, err := tx.CreateInitiativeFromIssue(r.Context(), issue)
		return v.ID, err
	})
}

func (s *server) createOneOffFromIssue(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	issue, ok := s.issueInBody(w, r)
	if !ok {
		return
	}
	tasks.create(s, w, r, svc, func(tx *service.Service) (string, error) {
		v, err := tx.CreateOneOffFromIssue(r.Context(), issue)
		return v.ID, err
	})
}

func (s *server) getSource(w http.ResponseWriter, r *http.Request, svc *service.Service, target service.SourceTarget) {
	v, ok, err := svc.GetSource(r.Context(), target.InitiativeID)
	if err == nil && !ok {
		err = fmt.Errorf("%s has no source: %w", target.Display, store.ErrNotFound)
	}
	if err != nil {
		s.fail(w, r, target.Rename(err))
		return
	}
	s.writeTagged(w, r, http.StatusOK, v)
}

// oneOffCheck is service.CheckResult naming the task rather than an initiative.
type oneOffCheck struct {
	Task           string    `json:"task"`
	Ref            string    `json:"ref"`
	State          string    `json:"state"`
	CheckedAt      time.Time `json:"checked_at"`
	DriftFlaggedAt time.Time `json:"drift_flagged_at,omitzero"`
}

func (s *server) checkSource(w http.ResponseWriter, r *http.Request, svc *service.Service, target service.SourceTarget) {
	tracker, err := s.tracker()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := svc.CheckSource(r.Context(), target.InitiativeID, tracker, s.now())
	if err != nil {
		s.fail(w, r, target.Rename(err))
		return
	}
	if target.TaskID != 0 {
		s.writeJSON(w, r, http.StatusOK, oneOffCheck{
			Task: target.Display, Ref: res.Ref, State: res.State,
			CheckedAt: res.CheckedAt, DriftFlaggedAt: res.DriftFlaggedAt,
		})
		return
	}
	s.writeJSON(w, r, http.StatusOK, res)
}

func (s *server) acceptSource(w http.ResponseWriter, r *http.Request, svc *service.Service, target service.SourceTarget) {
	tracker, err := s.tracker()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := svc.AcceptSource(r.Context(), target.InitiativeID, tracker, s.now())
	if err != nil {
		s.fail(w, r, target.Rename(err))
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) refreshSource(w http.ResponseWriter, r *http.Request, svc *service.Service, target service.SourceTarget) {
	tracker, err := s.tracker()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := svc.RefreshSourceKeepingBrief(r.Context(), target.InitiativeID, tracker, s.now())
	if err != nil {
		s.fail(w, r, target.Rename(err))
		return
	}
	s.writeJSON(w, r, http.StatusOK, res)
}

// sourceTargetView is service.SourceTarget.
type sourceTargetView struct {
	InitiativeID string `json:"initiative_id"`
	TaskID       string `json:"task_id,omitempty"`
	Display      string `json:"display"`
}

func newSourceTargetView(t service.SourceTarget) sourceTargetView {
	v := sourceTargetView{InitiativeID: domain.FormatID(domain.KindInitiative, t.InitiativeID), Display: t.Display}
	if t.TaskID != 0 {
		v.TaskID = domain.FormatID(domain.KindTask, t.TaskID)
	}
	return v
}

func (s *server) resolveSource(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	target, err := svc.ResolveSource(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, newSourceTargetView(target))
}

func (s *server) listSourceInitiatives(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "source-initiatives")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	archived, err := boolParam(r, "include_archived")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ids, err := svc.SourceInitiatives(r.Context(), service.ListOptions{IncludeArchived: archived})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views := make([]sourceTargetView, 0, len(ids))
	for _, id := range ids {
		views = append(views, newSourceTargetView(service.SourceTarget{
			InitiativeID: id, Display: domain.FormatID(domain.KindInitiative, id),
		}))
	}
	writePage(s, w, r, p, views, sourceTargetKey)
}

func (s *server) listSourceOneOffs(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "source-one-off-tasks")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	targets, err := svc.SourceOneOffs(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views := make([]sourceTargetView, 0, len(targets))
	for _, t := range targets {
		views = append(views, newSourceTargetView(t))
	}
	writePage(s, w, r, p, views, sourceTargetKey)
}

func sourceTargetKey(v sourceTargetView) string { return v.Display }
