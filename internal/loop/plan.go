// Package loop plans a milestone's loop and renders the prompt for each
// iteration.
package loop

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/gitnaming"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// ErrNothingToLoop means the milestone has no IN_PROGRESS or TODO tasks.
var ErrNothingToLoop = errors.New("nothing to loop: no IN_PROGRESS or TODO tasks")

// Ref names an entity in templates and plans.
type Ref struct {
	ID    string `json:"id"`
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

// Plan is everything a loop run would do, resolved from configuration and the
// store.
type Plan struct {
	Project    string `json:"project"`
	Initiative Ref    `json:"initiative"`
	Milestone  Ref    `json:"milestone"`
	// OneOff marks a task run on its own: both refs are the task's, and
	// MilestoneID is the hidden milestone that holds it.
	OneOff      bool   `json:"one_off,omitempty"`
	MilestoneID int64  `json:"-"`
	Branch      string `json:"branch"`
	BaseBranch  string `json:"base_branch"`
	// InitiativeBranch is the initiative's recorded branch, which is then
	// also BaseBranch.
	InitiativeBranch string             `json:"initiative_branch,omitempty"`
	Harness          string             `json:"harness"`
	Model            string             `json:"model,omitempty"`
	Command          []string           `json:"command"`
	Tasks            []service.TaskView `json:"tasks"`
	MaxIterations    int                `json:"max_iterations"`
	StallThreshold   int                `json:"stall_threshold"`
	CommitPerTask    bool               `json:"commit_per_task"`
	CommitTrailer    bool               `json:"commit_trailer"`
	Warnings         []string           `json:"warnings,omitempty"`
	// CatchUp is the warning among Warnings about the initiative branch.
	CatchUp     string `json:"-"`
	FirstPrompt string `json:"first_prompt,omitempty"`
}

// Planner builds loop plans.
type Planner struct {
	Service    application.Application
	Config     *config.Config
	ProjectDir string
	// Harness is used only to show the command.
	Harness harness.Harness
	// Force skips the dependency check; WarnOnly turns its refusal, and an
	// empty task list, into warnings.
	Force, WarnOnly bool
	// Dependencies returns a message per unmerged dependency of the milestone;
	// nil means no check.
	Dependencies func(ctx context.Context, milestoneID int64) ([]string, error)
}

// Plan resolves the loop for a milestone without changing anything.
func (p Planner) Plan(ctx context.Context, milestoneID int64) (Plan, error) {
	if err := p.Service.CheckMilestoneWritable(ctx, milestoneID); err != nil {
		return Plan{}, err
	}
	work, err := p.Service.WorkOf(ctx, milestoneID)
	if err != nil {
		return Plan{}, err
	}
	current, err := drift.CurrentRepository(p.Config)
	if err != nil {
		return Plan{}, err
	}
	repo, err := drift.CheckRepository(ctx, p.Service, milestoneID, current)
	if err != nil {
		return Plan{}, err
	}
	var warnings []string
	if !p.Force && p.Dependencies != nil {
		unmet, err := p.Dependencies(ctx, milestoneID)
		if err != nil {
			return Plan{}, err
		}
		if len(unmet) > 0 {
			if !p.WarnOnly {
				return Plan{}, fmt.Errorf("%w: milestone %s depends on unfinished work:\n- %s",
					errs.ErrNeedsHuman, work.DisplayID, strings.Join(unmet, "\n- "))
			}
			warnings = unmet
		}
	}

	m, err := p.Service.GetMilestone(ctx, milestoneID)
	if err != nil {
		return Plan{}, err
	}
	cfg := p.Config
	iRef, mRef := work.NamingRefs()
	plan := Plan{
		Project:        cfg.ProjectName(p.ProjectDir),
		Initiative:     Ref(work.Initiative),
		Milestone:      Ref(work.Milestone),
		OneOff:         work.OneOff,
		MilestoneID:    milestoneID,
		MaxIterations:  cfg.Loop.MaxIterations,
		StallThreshold: cfg.Loop.StallThreshold,
		CommitPerTask:  cfg.Loop.CommitPerTask,
		CommitTrailer:  cfg.Git.CommitTrailer,
		Warnings:       warnings,
	}
	plan.Branch, err = gitnaming.LookupMilestoneBranch(ctx, p.Service, cfg.Git.BranchTemplate,
		iRef, mRef, m.Branch)
	if err != nil {
		return Plan{}, err
	}

	initiative, err := drift.InitiativeGit(ctx, p.Service, milestoneID, repo)
	if err != nil {
		return Plan{}, err
	}
	plan.BaseBranch = drift.EffectiveBase(initiative, repo)
	plan.InitiativeBranch = initiative.Branch

	res, err := cfg.ResolveStep(config.StepLoop)
	if err != nil {
		return Plan{}, err
	}
	plan.Harness, plan.Model = res.Harness, res.Model
	if p.Harness != nil {
		plan.Command = p.Harness.Command(harness.Request{Step: string(config.StepLoop), Model: res.Model, WorkDir: p.ProjectDir})
	}

	box := newOutbox(cfg, p.ProjectDir)
	kept, keptErr := box.load()
	if p.WarnOnly {
		switch {
		case keptErr != nil:
			plan.Warnings = append(plan.Warnings, "would refuse: "+strings.TrimPrefix(keptErr.Error(), errs.ErrNeedsHuman.Error()+": "))
		case len(kept) > 0:
			plan.Warnings = append(plan.Warnings, "the run would first report the results in "+box.path)
		}
	}

	all, err := p.Service.ListTasks(ctx, service.TaskFilter{MilestoneID: milestoneID})
	if err != nil {
		return Plan{}, err
	}
	var todo []service.TaskView
	var proposed, blocked int
	for _, t := range all {
		switch domain.Status(t.Status) {
		case domain.StatusInProgress:
			plan.Tasks = append(plan.Tasks, t)
		case domain.StatusTodo:
			todo = append(todo, t)
		case domain.StatusProposed:
			proposed++
		case domain.StatusBlocked:
			blocked++
		}
	}
	plan.Tasks = append(plan.Tasks, todo...)
	if proposed > 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("%d PROPOSED task(s) will not be looped; run /%s:articulate %s to promote them",
			proposed, names.CommandNamespace, work.DisplayID))
	}
	if blocked > 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("%d BLOCKED task(s) will not be looped; unblock them", blocked))
	}
	if len(plan.Tasks) > plan.MaxIterations {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("%d loopable tasks exceed loop.max_iterations (%d)", len(plan.Tasks), plan.MaxIterations))
	}
	if len(plan.Tasks) == 0 {
		pending, err := p.unpushed(ctx, m)
		if err != nil {
			return Plan{}, err
		}
		if pending && p.WarnOnly {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("the run would push %s to %s", m.Branch, cfg.Git.Remote))
		}
		// A run with nothing to loop still retries a push that failed and
		// reports what an earlier one could not; Run explains a bad file.
		if pending || len(kept) > 0 || keptErr != nil || p.WarnOnly {
			return plan, nil
		}
		if work.OneOff && len(all) == 1 {
			return Plan{}, fmt.Errorf("%w: %s is %s", ErrNothingToLoop, work.DisplayID, all[0].Status)
		}
		return Plan{}, ErrNothingToLoop
	}

	if p.WarnOnly && plan.InitiativeBranch != "" {
		warning, err := p.previewCatchUp(ctx, plan, m, repo.BaseBranch)
		if err != nil {
			return Plan{}, err
		}
		if warning != "" {
			plan.Warnings = append(plan.Warnings, warning)
			plan.CatchUp = warning
		}
	}

	firstID, err := domain.ParseID(domain.KindTask, plan.Tasks[0].ID)
	if err != nil {
		return Plan{}, err
	}
	first, err := p.Service.GetTask(ctx, firstID)
	if err != nil {
		return Plan{}, err
	}
	plan.FirstPrompt, err = RenderPrompt(cfg, p.ProjectDir, PromptData{
		Project:        plan.Project,
		Server:         names.MCPServerName,
		Initiative:     plan.Initiative,
		Milestone:      plan.Milestone,
		OneOff:         plan.OneOff,
		Branch:         plan.Branch,
		Iteration:      1,
		MaxIterations:  plan.MaxIterations,
		StallThreshold: plan.StallThreshold,
		CommitPerTask:  plan.CommitPerTask,
		Task:           first,
	})
	if err != nil {
		return Plan{}, err
	}
	return plan, nil
}
