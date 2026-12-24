package pullrequest

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/gitnaming"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/stalebase"
)

// Outcomes of a real Open.
const (
	OutcomeOpened  = "opened"
	OutcomeAdopted = "adopted"
	OutcomeExists  = "exists"
	// OutcomeUpdated is an initiative's recorded pull request that gained
	// commits or milestones.
	OutcomeUpdated = "updated"
)

// Deps is what Open and OpenInitiative work with.
type Deps struct {
	Service    application.Application
	Config     *config.Config
	ProjectDir string
	// Provider builds the pull request provider; nil means pr.Open.
	Provider func(cfg *config.Config, remoteURL string) (pr.Provider, error)
}

// Options selects how Open behaves.
type Options struct {
	// DryRun reports what would happen: nothing is pushed, no provider API is
	// called, and refusals become warnings.
	DryRun bool
	// Force skips the stale base, dependency and readiness checks.
	Force bool
}

// Result reports what Open did, or in a dry run what it would do.
type Result struct {
	Milestone string `json:"milestone"`
	// OneOff marks a one-off task's pull request; Milestone is then the task ID.
	OneOff   bool   `json:"one_off,omitempty"`
	Provider string `json:"provider"`
	Branch   string `json:"branch"`
	Remote   string `json:"remote"`
	// Outcome is "opened", "adopted" or "exists"; it is empty in a dry run.
	Outcome            string                   `json:"outcome,omitempty"`
	DryRun             bool                     `json:"dry_run"`
	Pushed             bool                     `json:"pushed"`
	Request            pr.Request               `json:"request"`
	PullRequest        *service.PullRequestView `json:"pull_request,omitempty"`
	Drift              *drift.Report            `json:"drift,omitempty"`
	DriftError         string                   `json:"drift_error,omitempty"`
	ValidationError    string                   `json:"validation_error,omitempty"`
	BaseWarnings       []string                 `json:"base_warnings,omitempty"`
	BranchWarnings     []string                 `json:"branch_warnings,omitempty"`
	DependencyWarnings []string                 `json:"dependency_warnings,omitempty"`
	ReadinessWarnings  []string                 `json:"readiness_warnings,omitempty"`
	InitiativeWarnings []string                 `json:"initiative_warnings,omitempty"`
}

// Open pushes a milestone's branch and opens its pull request, or adopts an
// open one, and records it on the milestone. A milestone that already records
// a pull request is left alone. When recording fails the error is returned
// together with the Result holding the pull request.
func Open(ctx context.Context, d Deps, milestoneID int64, opts Options) (Result, error) {
	svc, cfg := d.Service, d.Config
	if err := svc.CheckMilestoneWritable(ctx, milestoneID); err != nil {
		return Result{}, err
	}
	m, err := svc.GetMilestone(ctx, milestoneID)
	if err != nil {
		return Result{}, err
	}
	current, err := drift.CurrentRepository(cfg)
	if err != nil {
		return Result{}, err
	}
	repo, err := drift.CheckRepository(ctx, svc, milestoneID, current)
	if err != nil {
		return Result{}, err
	}
	iID, err := domain.ParseID(domain.KindInitiative, m.InitiativeID)
	if err != nil {
		return Result{}, err
	}
	i, err := svc.GetInitiative(ctx, iID)
	if err != nil {
		return Result{}, err
	}
	var initiativeWarnings []string
	if i.Branch != "" && repo.Primary {
		msg := fmt.Sprintf("%s has the branch %s, so its milestones are reviewed through the initiative's pull request; to open one for %s on its own, first run: %s initiative drop-branch %s",
			i.ID, i.Branch, m.ID, names.Binary, i.ID)
		if !opts.DryRun {
			return Result{}, fmt.Errorf("%w: %s", errs.ErrNeedsHuman, msg)
		}
		initiativeWarnings = []string{"would refuse: " + msg}
	}
	tasks, err := svc.ListTasks(ctx, service.TaskFilter{MilestoneID: milestoneID, IncludeArchived: true})
	if err != nil {
		return Result{}, err
	}
	in, err := drift.NewInput(ctx, svc, cfg, d.ProjectDir, milestoneID)
	if err != nil {
		return Result{}, err
	}
	work, err := svc.WorkOf(ctx, milestoneID)
	if err != nil {
		return Result{}, err
	}
	ref := work.DisplayID
	kindWord, flag := "milestone", "--milestone "+ref
	if work.OneOff {
		kindWord, flag = "task", "--task "+ref
	}
	iRef, mRef := work.NamingRefs()
	branch, err := gitnaming.LookupMilestoneBranch(ctx, svc, cfg.Git.BranchTemplate, iRef, mRef, m.Branch)
	if err != nil {
		return Result{}, err
	}
	var source *service.SourceView
	if cfg.IssueTracker.WritesBack() {
		sv, ok, err := svc.GetSource(ctx, iID)
		if err != nil {
			return Result{}, err
		}
		if ok {
			source = &sv
		}
	}
	res := Result{
		Milestone:          ref,
		OneOff:             work.OneOff,
		Branch:             branch,
		Remote:             cfg.Git.Remote,
		DryRun:             opts.DryRun,
		InitiativeWarnings: initiativeWarnings,
	}
	if work.OneOff {
		if len(tasks) != 1 {
			return Result{}, fmt.Errorf("one-off %s has %d tasks, want 1", ref, len(tasks))
		}
		res.Request = BuildOneOffRequest(cfg, in.RepositoryBase, work, tasks[0], branch, source)
	} else {
		res.Request = BuildRequest(cfg, in.RepositoryBase, i, m, tasks, branch, source)
	}

	base, err := stalebase.Ensure(ctx, stalebase.Input{
		Repo:   in.Repo,
		Remote: cfg.Git.Remote,
		Branch: in.RepositoryBase,
		Mode:   cfg.Git.StaleBase,
	}, stalebase.Options{Force: opts.Force, DryRun: opts.DryRun})
	if err != nil {
		return res, err
	}
	res.BaseWarnings = base.Warnings

	mode := drift.FetchApply
	if opts.DryRun {
		mode = drift.FetchPreview
	}
	if _, err := in.Fetch(ctx, mode); err != nil {
		if !opts.DryRun {
			return res, err
		}
		res.BranchWarnings = []string{"would refuse: " + strings.TrimPrefix(err.Error(), errs.ErrNeedsHuman.Error()+": ")}
	}

	report, driftErr := drift.Check(ctx, in)
	if !opts.DryRun {
		if driftErr != nil {
			return res, driftErr
		}
		if !report.Clean() {
			return res, fmt.Errorf("%w: %s; run: %s milestone reconcile %s", errs.ErrNeedsHuman, report.Summary(), names.Binary, ref)
		}
	}
	if driftErr != nil {
		res.DriftError = driftErr.Error()
	} else {
		res.Drift = &report
	}

	if !opts.Force && !work.OneOff {
		unmet, err := loop.UnmetDependencies(ctx, svc, cfg, d.ProjectDir, milestoneID)
		switch {
		case err != nil && !opts.DryRun:
			return res, err
		case err != nil:
			res.DependencyWarnings = []string{"dependency check failed: " + err.Error()}
		case len(unmet) > 0 && !opts.DryRun:
			return res, loop.DependencyRefusal(unmet)
		default:
			res.DependencyWarnings = unmet
		}
	}

	if !opts.Force && m.PullRequest == nil {
		rm := m
		rm.ID = ref
		reasons, err := Readiness(ctx, in.Repo, config.LoopLockPath(d.ProjectDir, cfg), cfg, rm, tasks, branch)
		if err == nil {
			var claimed []string
			claimed, err = claimReasons(ctx, d, milestoneID)
			reasons = append(claimed, reasons...)
		}
		switch {
		case err != nil && !opts.DryRun:
			return res, err
		case err != nil:
			res.ReadinessWarnings = []string{"readiness check failed: " + err.Error()}
		case len(reasons) > 0 && !opts.DryRun:
			return res, fmt.Errorf("%w: %s %s is not ready for a pull request:\n  - %s\nwait for the loop to finish and rerun: %s pr create %s, or pass --force to open it anyway",
				errs.ErrNeedsHuman, kindWord, ref, strings.Join(reasons, "\n  - "), names.Binary, flag)
		default:
			res.ReadinessWarnings = reasons
		}
	}

	newProvider := d.Provider
	if newProvider == nil {
		newProvider = pr.Open
	}
	provider, err := newProvider(cfg, repo.RemoteURL)
	if err != nil {
		return res, err
	}
	res.Provider = provider.Name()

	if m.PullRequest != nil {
		v := *m.PullRequest
		if v.URL == "" {
			if u, ok := pr.Link(v.Provider, v.Namespace, v.Repository, v.Number); ok {
				v.URL = u
			}
		}
		res.PullRequest = &v
	}

	if opts.DryRun {
		if err := provider.Validate(); err != nil {
			res.ValidationError = err.Error()
		}
		return res, nil
	}
	if res.PullRequest != nil {
		res.Outcome = OutcomeExists
		return res, nil
	}

	pushed, err := in.Repo.Push(ctx, cfg.Git.Remote, branch)
	if err != nil {
		return res, fmt.Errorf("%w: pushing %s to %s failed: %w; fix the push, then rerun: %s pr create %s",
			errs.ErrNeedsHuman, branch, cfg.Git.Remote, err, names.Binary, flag)
	}
	res.Pushed = pushed.Pushed

	found, ok, err := provider.FindOpen(ctx, branch, in.RepositoryBase)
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
	rec := domain.PullRequestRecord{Provider: view.Provider, Namespace: view.Namespace, Repository: view.Repository, Number: view.Number}
	if err := svc.RecordMilestonePullRequest(ctx, milestoneID, rec); err != nil {
		return res, fmt.Errorf("the pull request exists (%s); it could not be recorded, and rerunning pr create adopts it: %w", view.URL, err)
	}
	return res, nil
}
