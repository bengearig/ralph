package api

import (
	"context"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func (s *server) gitRoutes() {
	const initiativeGit = "/initiatives/{id}/git"
	s.handleProject(http.MethodGet, initiativeGit, domain.RoleRead, nil, false, s.serviced(s.getInitiativeGit))
	s.handleProject(http.MethodPut, initiativeGit, domain.RoleWrite, nil, true, s.serviced(s.recordInitiativeGit))
	s.handleProject(http.MethodDelete, initiativeGit, domain.RoleWrite, nil, false, s.serviced(s.clearInitiativeGit))
	s.handleProject(http.MethodGet, "/milestones/{id}/pull-request-link", domain.RoleRead, nil, false,
		s.serviced(s.pullRequestLink))
	s.handleProject(http.MethodGet, "/writable", domain.RoleRead, nil, false, s.serviced(s.projectWritable))
	s.handleProject(http.MethodGet, "/initiatives/{id}/writable", domain.RoleRead, nil, false,
		s.serviced(s.writable(domain.KindInitiative, (*service.Service).CheckInitiativeWritable)))
	s.handleProject(http.MethodGet, "/milestones/{id}/writable", domain.RoleRead, nil, false,
		s.serviced(s.writable(domain.KindMilestone, (*service.Service).CheckMilestoneWritable)))
}

// initiativeGitView is domain.InitiativeGit, both empty when none is recorded.
type initiativeGitView struct {
	Branch     string `json:"branch"`
	BaseCommit string `json:"base_commit"`
}

func (s *server) writeInitiativeGit(w http.ResponseWriter, r *http.Request, g domain.InitiativeGit, err error) {
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, initiativeGitView(g))
}

func (s *server) getInitiativeGit(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindInitiative)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := svc.InitiativeGit(r.Context(), id)
	s.writeInitiativeGit(w, r, g, err)
}

func (s *server) milestoneInitiativeGit(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindMilestone)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := svc.MilestoneInitiativeGit(r.Context(), id)
	s.writeInitiativeGit(w, r, g, err)
}

func (s *server) recordInitiativeGit(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindInitiative)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		Branch     string `json:"branch"`
		BaseCommit string `json:"base_commit"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Branch == "" {
		s.fail(w, r, errRequired("branch"))
		return
	}
	if body.BaseCommit == "" {
		s.fail(w, r, errRequired("base_commit"))
		return
	}
	g := domain.InitiativeGit{Branch: body.Branch, BaseCommit: body.BaseCommit}
	s.writeInitiativeGit(w, r, g, svc.RecordInitiativeGit(r.Context(), id, g))
}

func (s *server) clearInitiativeGit(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindInitiative)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := svc.ClearInitiativeGit(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type pullRequestLinkView struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// milestonePullRequestLink has no link when no pull request is recorded, which
// a 404 would not tell apart from a missing milestone.
type milestonePullRequestLink struct {
	Link *pullRequestLinkView `json:"link,omitempty"`
}

func (s *server) pullRequestLink(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindMilestone)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	link, ok, err := svc.PullRequestLink(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var v milestonePullRequestLink
	if ok {
		view := pullRequestLinkView(link)
		v.Link = &view
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) projectWritable(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	if err := svc.CheckProjectWritable(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writable answers 204 when check allows changes to the resource in the path,
// and the error it refuses them with otherwise.
func (s *server) writable(kind domain.Kind, check func(*service.Service, context.Context, int64) error) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		id, err := pathID(r, kind)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if err := check(svc, r.Context(), id); err != nil {
			s.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
