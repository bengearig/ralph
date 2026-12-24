package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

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
	s.gitRecordRoutes()
}

// gitRecordRoutes are what a clone writes. The milestone ones are work routes,
// as a one-off task's branch is recorded on its hidden milestone.
func (s *server) gitRecordRoutes() {
	const milestone, task = "/work/milestones/{id}", "/tasks/{id}"
	record := func(method, path string, takesBody bool, h serviceHandler) {
		s.handleProject(method, path, domain.RoleWrite, nil, takesBody, s.serviced(h))
	}
	record(http.MethodPut, milestone+"/git", true, implicitly(s.recordMilestoneGit))
	record(http.MethodPut, milestone+"/head", true, implicitly(s.recordMilestoneHead))
	record(http.MethodPut, milestone+"/pull-request", true, implicitly(s.recordPullRequest))
	record(http.MethodDelete, milestone+"/pull-request", false, implicitly(s.clearPullRequest))
	record(http.MethodPut, milestone+"/merged", true, implicitly(s.recordMerged))
	record(http.MethodPost, milestone+"/drift-resolution", true, implicitly(s.applyDriftResolution))
	record(http.MethodPut, task+"/commit", true, s.recordTaskCommit)
	record(http.MethodPost, task+"/reopen", true, s.reopenTask)
}

// milestoneGitBody is a milestone's git record in a request. Every field is
// required, as an empty one replaces what was recorded.
type milestoneGitBody struct {
	Branch     *string `json:"branch"`
	BaseCommit *string `json:"base_commit"`
	HeadCommit *string `json:"head_commit"`
}

// record names a missing field after prefix.
func (b milestoneGitBody) record(prefix string) (domain.MilestoneGit, error) {
	switch {
	case b.Branch == nil:
		return domain.MilestoneGit{}, errRequired(prefix + "branch")
	case b.BaseCommit == nil:
		return domain.MilestoneGit{}, errRequired(prefix + "base_commit")
	case b.HeadCommit == nil:
		return domain.MilestoneGit{}, errRequired(prefix + "head_commit")
	}
	return domain.MilestoneGit{Branch: *b.Branch, BaseCommit: *b.BaseCommit, HeadCommit: *b.HeadCommit}, nil
}

// writeRecorded runs write and answers with the milestone as it then is.
func (s *server) writeRecorded(w http.ResponseWriter, r *http.Request, svc *service.Service,
	write func(tx *service.Service, id int64) error,
) {
	if v, ok := milestones.apply(s, w, r, svc, write); ok {
		s.writeJSON(w, r, http.StatusOK, v)
	}
}

func (s *server) recordMilestoneGit(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body milestoneGitBody
	if !decodeJSON(w, r, &body) {
		return
	}
	g, err := body.record("")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeRecorded(w, r, svc, func(tx *service.Service, id int64) error {
		return tx.RecordMilestoneGit(r.Context(), id, g)
	})
}

func (s *server) recordMilestoneHead(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		HeadCommit *string `json:"head_commit"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.HeadCommit == nil {
		s.fail(w, r, errRequired("head_commit"))
		return
	}
	s.writeRecorded(w, r, svc, func(tx *service.Service, id int64) error {
		return tx.RecordMilestoneHead(r.Context(), id, *body.HeadCommit)
	})
}

func (s *server) recordPullRequest(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Provider   string `json:"provider"`
		Namespace  string `json:"namespace"`
		Repository string `json:"repository"`
		Number     *int   `json:"number"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	for _, f := range []struct {
		name    string
		missing bool
	}{
		{"provider", body.Provider == ""},
		{"namespace", body.Namespace == ""},
		{"repository", body.Repository == ""},
		{"number", body.Number == nil},
	} {
		if f.missing {
			s.fail(w, r, errRequired(f.name))
			return
		}
	}
	rec := domain.PullRequestRecord{
		Provider: body.Provider, Namespace: body.Namespace, Repository: body.Repository, Number: *body.Number,
	}
	s.writeRecorded(w, r, svc, func(tx *service.Service, id int64) error {
		return tx.RecordMilestonePullRequest(r.Context(), id, rec)
	})
}

// pullRequestRemovalView has no removed pull request when none was recorded.
type pullRequestRemovalView struct {
	Removed   *service.PullRequestView `json:"removed,omitempty"`
	Milestone service.MilestoneView    `json:"milestone"`
}

func (s *server) clearPullRequest(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var v pullRequestRemovalView
	milestone, ok := milestones.apply(s, w, r, svc, func(tx *service.Service, id int64) error {
		removed, err := tx.ClearMilestonePullRequest(r.Context(), id)
		if err == nil && !removed.IsZero() {
			v.Removed = &service.PullRequestView{
				Provider: removed.Provider, Namespace: removed.Namespace,
				Repository: removed.Repository, Number: removed.Number,
			}
		}
		return err
	})
	if ok {
		v.Milestone = milestone
		s.writeJSON(w, r, http.StatusOK, v)
	}
}

// milestoneMergeView says whether this request recorded the merge.
type milestoneMergeView struct {
	Recorded  bool                  `json:"recorded"`
	Milestone service.MilestoneView `json:"milestone"`
}

func (s *server) recordMerged(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		MergedAt string `json:"merged_at"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.MergedAt == "" {
		s.fail(w, r, errRequired("merged_at"))
		return
	}
	at, err := time.Parse(time.RFC3339, body.MergedAt)
	if err != nil {
		s.fail(w, r, fmt.Errorf("%w: merged_at must be an RFC 3339 time", domain.ErrInvalid))
		return
	}
	var v milestoneMergeView
	milestone, ok := milestones.apply(s, w, r, svc, func(tx *service.Service, id int64) error {
		var err error
		v.Recorded, err = tx.RecordMilestoneMerged(r.Context(), id, at)
		return err
	})
	if ok {
		v.Milestone = milestone
		s.writeJSON(w, r, http.StatusOK, v)
	}
}

func (s *server) applyDriftResolution(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Expected *milestoneGitBody `json:"expected"`
		Record   *milestoneGitBody `json:"record"`
		Reopen   []bodyID          `json:"reopen"`
		Reason   string            `json:"reason"`
		Commits  []struct {
			TaskID bodyID  `json:"task_id"`
			Commit *string `json:"commit"`
			Note   string  `json:"note"`
		} `json:"commits"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Expected == nil {
		s.fail(w, r, errRequired("expected"))
		return
	}
	res := service.DriftResolution{Reason: body.Reason}
	var err error
	if res.Expected, err = body.Expected.record("expected."); err != nil {
		s.fail(w, r, err)
		return
	}
	if body.Record != nil {
		record, err := body.Record.record("record.")
		if err != nil {
			s.fail(w, r, err)
			return
		}
		res.Record = &record
	}
	if res.Reopen, err = parseBodyIDs(domain.KindTask, body.Reopen); err != nil {
		s.fail(w, r, err)
		return
	}
	for _, c := range body.Commits {
		if c.TaskID == "" {
			s.fail(w, r, errRequired("commits.task_id"))
			return
		}
		if c.Commit == nil {
			s.fail(w, r, errRequired("commits.commit"))
			return
		}
		id, err := domain.ParseID(domain.KindTask, string(c.TaskID))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		res.Commits = append(res.Commits, service.DriftCommit{TaskID: id, Commit: *c.Commit, Note: c.Note})
	}
	s.writeRecorded(w, r, svc, func(tx *service.Service, id int64) error {
		return tx.ApplyDriftResolution(r.Context(), id, res)
	})
}

func (s *server) recordTaskCommit(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Commit *string `json:"commit"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Commit == nil {
		s.fail(w, r, errRequired("commit"))
		return
	}
	v, ok := tasks.apply(s, w, r, svc, func(tx *service.Service, id int64) error {
		return tx.RecordTaskCommit(r.Context(), id, *body.Commit)
	})
	if ok {
		s.writeJSON(w, r, http.StatusOK, v)
	}
}

func (s *server) reopenTask(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Reason string `json:"reason"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Reason == "" {
		s.fail(w, r, errRequired("reason"))
		return
	}
	v, ok := tasks.apply(s, w, r, svc, func(tx *service.Service, id int64) error {
		_, err := tx.ReopenTask(r.Context(), id, body.Reason)
		return err
	})
	if ok {
		s.writeJSON(w, r, http.StatusOK, v)
	}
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
