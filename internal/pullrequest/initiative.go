package pullrequest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/stalebase"
)

// InitiativeResult reports what OpenInitiative did, or in a dry run what it
// would do.
type InitiativeResult struct {
	Initiative string `json:"initiative"`
	// Milestones are those the pull request contains.
	Milestones []string `json:"milestones"`
	// NotIncluded are the unfinished milestones.
	NotIncluded []string `json:"not_included"`
	Provider    string   `json:"provider"`
	Branch      string   `json:"branch"`
	Remote      string   `json:"remote"`
	// Outcome is "opened", "adopted", "updated" or "exists"; it is empty in a
	// dry run.
	Outcome     string                   `json:"outcome,omitempty"`
	DryRun      bool                     `json:"dry_run"`
	Pushed      bool                     `json:"pushed"`
	Request     pr.Request               `json:"request"`
	PullRequest *service.PullRequestView `json:"pull_request,omitempty"`
	// Recorded are the milestones this call recorded the pull request on.
	Recorded           []string `json:"recorded"`
	ValidationError    string   `json:"validation_error,omitempty"`
	BaseWarnings       []string `json:"base_warnings,omitempty"`
	DependencyWarnings []string `json:"dependency_warnings,omitempty"`
	ReadinessWarnings  []string `json:"readiness_warnings,omitempty"`
}

// initiativeMilestones splits an initiative's milestones that are not yet in
// the repository base.
type initiativeMilestones struct {
	// contained are DONE and merged into the initiative branch.
	contained  []service.MilestoneView
	unfinished []service.MilestoneView
	// reasons says why each unfinished milestone is not finished.
	reasons []string
}

// OpenInitiative pushes an initiative's branch, opens its pull request or
// adopts an open one, and records it on every milestone it contains. When a
// contained milestone already records it, the others are given the same record.
// When recording fails the error is returned together with the result holding
// the pull request.
func OpenInitiative(ctx context.Context, d Deps, initiativeID int64, opts Options) (InitiativeResult, error) {
	svc, cfg := d.Service, d.Config
	res := InitiativeResult{
		Milestones:  []string{},
		NotIncluded: []string{},
		Recorded:    []string{},
		Remote:      cfg.Git.Remote,
		DryRun:      opts.DryRun,
	}
	if err := svc.CheckInitiativeWritable(ctx, initiativeID); err != nil {
		return res, err
	}
	i, err := svc.GetInitiative(ctx, initiativeID)
	if err != nil {
		return res, err
	}
	res.Initiative, res.Branch = i.ID, i.Branch
	if i.Branch == "" {
		return res, fmt.Errorf("%w: %s has no initiative branch to open a pull request from; %s loop --initiative %s --merge creates one",
			errs.ErrNeedsHuman, i.ID, names.Binary, i.ID)
	}
	primary, err := primaryRepository(ctx, svc, cfg)
	if err != nil {
		return res, err
	}
	repo, err := git.Open(ctx, d.ProjectDir)
	if err != nil {
		return res, err
	}
	exists, err := repo.BranchExists(ctx, i.Branch)
	if err != nil {
		return res, err
	}
	if !exists {
		return res, fmt.Errorf("%w: initiative branch %s of %s does not exist locally; restore it, or run: %s initiative drop-branch %s",
			errs.ErrNeedsHuman, i.Branch, i.ID, names.Binary, i.ID)
	}

	// Before the milestones are judged: in sync mode this moves the base.
	base, err := stalebase.Ensure(ctx, stalebase.Input{
		Repo:   repo,
		Remote: cfg.Git.Remote,
		Branch: primary.BaseBranch,
		Mode:   cfg.Git.StaleBase,
	}, stalebase.Options{Force: opts.Force, DryRun: opts.DryRun})
	if err != nil {
		return res, err
	}
	res.BaseWarnings = base.Warnings

	ms, err := splitMilestones(ctx, d, initiativeID, i.Branch, opts.DryRun)
	if err != nil {
		return res, err
	}
	sections := make([]Section, 0, len(ms.contained))
	for _, m := range ms.contained {
		id, err := domain.ParseID(domain.KindMilestone, m.ID)
		if err != nil {
			return res, err
		}
		tasks, err := svc.ListTasks(ctx, service.TaskFilter{MilestoneID: id, IncludeArchived: true})
		if err != nil {
			return res, err
		}
		sections = append(sections, Section{Milestone: m, Tasks: tasks})
		res.Milestones = append(res.Milestones, m.ID)
	}
	for _, m := range ms.unfinished {
		res.NotIncluded = append(res.NotIncluded, m.ID)
	}

	// blocking are the reasons --force does not skip.
	var blocking []string
	if len(ms.contained) == 0 {
		blocking = append(blocking, fmt.Sprintf("no finished milestone is merged into %s and not yet into %s, so there is nothing to review", i.Branch, primary.BaseBranch))
	}
	recorded, conflict := recordedPullRequest(ms.contained)
	if conflict != "" {
		blocking = append(blocking, conflict)
	}
	reasons := slices.Clone(blocking)
	if !opts.Force {
		reasons = append(reasons, ms.reasons...)
		local, err := localReasons(ctx, repo, config.LoopLockPath(d.ProjectDir, cfg), i.Branch)
		if err == nil {
			var claimed []string
			claimed, err = initiativeClaimReasons(ctx, d, initiativeID)
			local = append(claimed, local...)
		}
		switch {
		case err != nil && !opts.DryRun:
			return res, err
		case err != nil:
			reasons = append(reasons, "readiness check failed: "+err.Error())
		default:
			reasons = append(reasons, local...)
		}
		unmet, err := externalDependencies(ctx, d, i.ID, ms.contained)
		switch {
		case err != nil && !opts.DryRun:
			return res, err
		case err != nil:
			res.DependencyWarnings = []string{"dependency check failed: " + err.Error()}
		default:
			res.DependencyWarnings = unmet
		}
	}
	res.ReadinessWarnings = reasons
	if all := append(slices.Clone(reasons), res.DependencyWarnings...); len(all) > 0 && !opts.DryRun {
		hint := ""
		if len(blocking) == 0 {
			hint = fmt.Sprintf("\nresolve them and rerun: %s pr create --initiative %s, or pass --force to open it anyway", names.Binary, i.ID)
		}
		return res, fmt.Errorf("%w: initiative %s is not ready for a pull request:\n  - %s%s",
			errs.ErrNeedsHuman, i.ID, strings.Join(all, "\n  - "), hint)
	}

	var source *service.SourceView
	if cfg.IssueTracker.WritesBack() {
		sv, ok, err := svc.GetSource(ctx, initiativeID)
		if err != nil {
			return res, err
		}
		if ok {
			source = &sv
		}
	}
	res.Request = BuildInitiativeRequest(cfg, primary.BaseBranch, i, sections, ms.unfinished, i.Branch, source)

	newProvider := d.Provider
	if newProvider == nil {
		newProvider = pr.Open
	}
	provider, err := newProvider(cfg, primary.RemoteURL)
	if err != nil {
		return res, err
	}
	res.Provider = provider.Name()
	if recorded != nil {
		v := *recorded
		if u, ok := pr.Link(v.Provider, v.Namespace, v.Repository, v.Number); ok && v.URL == "" {
			v.URL = u
		}
		res.PullRequest = &v
	}
	if opts.DryRun {
		if err := provider.Validate(); err != nil {
			res.ValidationError = err.Error()
		}
		return res, nil
	}

	pushed, err := repo.Push(ctx, cfg.Git.Remote, i.Branch)
	if err != nil {
		return res, fmt.Errorf("%w: pushing %s to %s failed: %w; fix the push, then rerun: %s pr create --initiative %s",
			errs.ErrNeedsHuman, i.Branch, cfg.Git.Remote, err, names.Binary, i.ID)
	}
	res.Pushed = pushed.Pushed

	if res.PullRequest == nil {
		found, ok, err := provider.FindOpen(ctx, i.Branch, primary.BaseBranch)
		if err != nil {
			return res, err
		}
		res.Outcome = OutcomeAdopted
		if !ok {
			res.Outcome = OutcomeOpened
			if found, err = provider.Create(ctx, res.Request); err != nil {
				return res, err
			}
		}
		view := service.PullRequestView{Provider: provider.Name(), Namespace: found.Namespace, Repository: found.Repository, Number: found.Number, URL: found.URL}
		if u, ok := pr.Link(view.Provider, view.Namespace, view.Repository, view.Number); ok {
			view.URL = u
		}
		res.PullRequest = &view
	}

	rec := domain.PullRequestRecord{Provider: res.PullRequest.Provider, Namespace: res.PullRequest.Namespace, Repository: res.PullRequest.Repository, Number: res.PullRequest.Number}
	for _, m := range ms.contained {
		if m.PullRequest != nil {
			continue
		}
		id, err := domain.ParseID(domain.KindMilestone, m.ID)
		if err != nil {
			return res, err
		}
		if err := svc.RecordMilestonePullRequest(ctx, id, rec); err != nil {
			return res, fmt.Errorf("the pull request exists (%s); it could not be recorded on %s, and rerunning pr create --initiative %s completes it: %w",
				res.PullRequest.URL, m.ID, i.ID, err)
		}
		res.Recorded = append(res.Recorded, m.ID)
	}
	if res.Outcome == "" {
		res.Outcome = OutcomeExists
		if res.Pushed || len(res.Recorded) > 0 {
			res.Outcome = OutcomeUpdated
		}
	}
	return res, nil
}

// primaryRepository is the repository of an initiative's pull request, which
// only its own work tree can open.
func primaryRepository(ctx context.Context, svc application.Application, cfg *config.Config) (service.RepositoryView, error) {
	r, err := drift.InitiativeRepository(ctx, svc, cfg)
	if err == nil && strings.TrimSpace(r.BaseBranch) == "" {
		err = fmt.Errorf("%w: the project has no primary repository with a base branch", domain.ErrInvalid)
	}
	return r, err
}

// splitMilestones judges each milestone against the repository base and the
// local initiative branch. Cancelled milestones and those already in the
// repository base are in neither list.
func splitMilestones(ctx context.Context, d Deps, initiativeID int64, branch string, dryRun bool) (initiativeMilestones, error) {
	var out initiativeMilestones
	ms, err := d.Service.ListMilestones(ctx, initiativeID, service.ListOptions{})
	if err != nil {
		return out, err
	}
	unfinished := func(m service.MilestoneView, format string, args ...any) {
		out.unfinished = append(out.unfinished, m)
		out.reasons = append(out.reasons, m.ID+" "+fmt.Sprintf(format, args...))
	}
	for _, m := range ms {
		if m.Status == domain.MilestoneCancelled || m.MergedAt != "" {
			continue
		}
		if m.Status != domain.MilestoneDone {
			unfinished(m, "is %s, not DONE", m.Status)
			continue
		}
		id, err := domain.ParseID(domain.KindMilestone, m.ID)
		if err != nil {
			return out, err
		}
		in, err := drift.NewInput(ctx, d.Service, d.Config, d.ProjectDir, id)
		if err != nil {
			return out, err
		}
		onBase, err := drift.Check(ctx, in.OnRepositoryBase())
		if err != nil {
			return out, err
		}
		if onBase.State == drift.StateMerged {
			continue
		}
		in.BaseRef = "refs/heads/" + branch
		if _, err := in.Fetch(ctx, drift.FetchPreview); err != nil {
			if _, refused := errors.AsType[*drift.BranchError](err); !refused && !dryRun {
				return out, err
			}
			unfinished(m, "is DONE, but its branch cannot be judged: %v", err)
			continue
		}
		r, err := drift.Check(ctx, in)
		if err != nil {
			return out, err
		}
		switch r.State {
		case drift.StateMerged:
			out.contained = append(out.contained, m)
		case drift.StateUnrecorded, drift.StateBranchMissing:
			unfinished(m, "is DONE, but its merge into %s cannot be confirmed (%s); run: %s milestone reconcile %s", branch, r.Summary(), names.Binary, m.ID)
		default:
			unfinished(m, "is DONE but not merged into %s; run: %s milestone merge %s", branch, names.Binary, m.ID)
		}
	}
	return out, nil
}

// recordedPullRequest returns the pull request the milestones record, or why
// there is no single one.
func recordedPullRequest(ms []service.MilestoneView) (*service.PullRequestView, string) {
	var first *service.PullRequestView
	var listed []string
	differ := false
	for _, m := range ms {
		p := m.PullRequest
		if p == nil {
			continue
		}
		listed = append(listed, fmt.Sprintf("%s records %s/%s#%d", m.ID, p.Namespace, p.Repository, p.Number))
		switch {
		case first == nil:
			first = p
		case p.Provider != first.Provider || p.Namespace != first.Namespace || p.Repository != first.Repository || p.Number != first.Number:
			differ = true
		}
	}
	if differ {
		return nil, fmt.Sprintf("the milestones record different pull requests (%s); clear them with %s pr unlink --milestone M-n",
			strings.Join(listed, ", "), names.Binary)
	}
	return first, ""
}

// localReasons lists what in this work tree holds back a pull request of branch.
func localReasons(ctx context.Context, repo git.Repo, lockPath, branch string) ([]string, error) {
	var out []string
	locked, err := lockReason(lockPath)
	if err != nil {
		return nil, err
	}
	dirty, err := dirtyReason(ctx, repo, branch)
	if err != nil {
		return nil, err
	}
	for _, r := range []string{locked, dirty} {
		if r != "" {
			out = append(out, r)
		}
	}
	return out, nil
}

// initiativeClaimReasons is claimReasons of the initiative's milestones.
func initiativeClaimReasons(ctx context.Context, d Deps, initiativeID int64) ([]string, error) {
	ms, err := d.Service.ListMilestones(ctx, initiativeID, service.ListOptions{})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(ms))
	for i, m := range ms {
		if ids[i], err = domain.ParseID(domain.KindMilestone, m.ID); err != nil {
			return nil, err
		}
	}
	return claimReasons(ctx, d, ids...)
}

// externalDependencies returns the messages for the unsatisfied dependencies
// the milestones have on other initiatives.
func externalDependencies(ctx context.Context, d Deps, initiative string, ms []service.MilestoneView) ([]string, error) {
	var out []string
	for _, m := range ms {
		for _, ref := range m.DependsOn {
			id, err := domain.ParseID(domain.KindMilestone, ref)
			if err != nil {
				return nil, err
			}
			dep, err := d.Service.GetMilestone(ctx, id)
			if err != nil {
				return nil, err
			}
			if dep.InitiativeID == initiative {
				continue
			}
			f, err := loop.CheckDependency(ctx, d.Service, d.Config, d.ProjectDir, m, id)
			if err != nil {
				return nil, err
			}
			if !f.Satisfied {
				out = append(out, f.Message(m.ID))
			}
		}
	}
	return out, nil
}

// Unlinked is a milestone's cleared pull request.
type Unlinked struct {
	Milestone   string                  `json:"milestone"`
	PullRequest service.PullRequestView `json:"pull_request"`
}

// Unlink clears a milestone's recorded pull request and returns it. A connected
// clone refuses a milestone of another repository.
func Unlink(ctx context.Context, svc application.Application, cfg *config.Config, milestoneID int64) (domain.PullRequestRecord, error) {
	current, err := drift.CurrentRepository(cfg)
	if err != nil {
		return domain.PullRequestRecord{}, err
	}
	// A local project's unlink needs no work tree, so it takes any repository.
	if current != drift.PrimaryRepository {
		if _, err := drift.CheckRepository(ctx, svc, milestoneID, current); err != nil {
			return domain.PullRequestRecord{}, err
		}
	}
	return svc.ClearMilestonePullRequest(ctx, milestoneID)
}

// UnlinkInitiative clears the pull request from the initiative's milestones
// that are not recorded as merged, in a connected clone only from those of its
// repository. On error it returns those already cleared.
func UnlinkInitiative(ctx context.Context, svc application.Application, cfg *config.Config, initiativeID int64) ([]Unlinked, error) {
	out := []Unlinked{}
	if err := svc.CheckInitiativeWritable(ctx, initiativeID); err != nil {
		return out, err
	}
	ms, err := svc.ListMilestones(ctx, initiativeID, service.ListOptions{})
	if err != nil {
		return out, err
	}
	for _, m := range ms {
		if m.PullRequest == nil || m.MergedAt != "" {
			continue
		}
		id, err := domain.ParseID(domain.KindMilestone, m.ID)
		if err != nil {
			return out, err
		}
		removed, err := Unlink(ctx, svc, cfg, id)
		if _, other := errors.AsType[*drift.OtherRepositoryError](err); other {
			continue
		}
		if err != nil {
			return out, err
		}
		v := service.PullRequestView{Provider: removed.Provider, Namespace: removed.Namespace, Repository: removed.Repository, Number: removed.Number}
		if u, ok := pr.Link(v.Provider, v.Namespace, v.Repository, v.Number); ok {
			v.URL = u
		}
		out = append(out, Unlinked{Milestone: m.ID, PullRequest: v})
	}
	return out, nil
}
