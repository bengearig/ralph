// Package loop plans a milestone's loop and renders the prompt for each
// iteration.
package loop

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/gitnaming"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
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
	Project        string             `json:"project"`
	Initiative     Ref                `json:"initiative"`
	Milestone      Ref                `json:"milestone"`
	Branch         string             `json:"branch"`
	BaseBranch     string             `json:"base_branch"`
	Harness        string             `json:"harness"`
	Model          string             `json:"model,omitempty"`
	Command        []string           `json:"command"`
	Tasks          []service.TaskView `json:"tasks"`
	MaxIterations  int                `json:"max_iterations"`
	StallThreshold int                `json:"stall_threshold"`
	CommitPerTask  bool               `json:"commit_per_task"`
	CommitTrailer  bool               `json:"commit_trailer"`
	Warnings       []string           `json:"warnings,omitempty"`
	FirstPrompt    string             `json:"first_prompt,omitempty"`
}

// Planner builds loop plans.
type Planner struct {
	Service    *service.Service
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
	var warnings []string
	if !p.Force && p.Dependencies != nil {
		unmet, err := p.Dependencies(ctx, milestoneID)
		if err != nil {
			return Plan{}, err
		}
		if len(unmet) > 0 {
			if !p.WarnOnly {
				return Plan{}, fmt.Errorf("%w: milestone %s depends on unfinished work:\n- %s",
					errs.ErrNeedsHuman, domain.FormatID(domain.KindMilestone, milestoneID), strings.Join(unmet, "\n- "))
			}
			warnings = unmet
		}
	}

	m, err := p.Service.GetMilestone(ctx, milestoneID)
	if err != nil {
		return Plan{}, err
	}
	iID, err := domain.ParseID(domain.KindInitiative, m.InitiativeID)
	if err != nil {
		return Plan{}, err
	}
	i, err := p.Service.GetInitiative(ctx, iID)
	if err != nil {
		return Plan{}, err
	}
	cfg := p.Config
	plan := Plan{
		Project:        cfg.ProjectName(p.ProjectDir),
		Initiative:     Ref{ID: i.ID, Slug: i.Slug, Title: i.Title},
		Milestone:      Ref{ID: m.ID, Slug: m.Slug, Title: m.Title},
		MaxIterations:  cfg.Loop.MaxIterations,
		StallThreshold: cfg.Loop.StallThreshold,
		CommitPerTask:  cfg.Loop.CommitPerTask,
		CommitTrailer:  cfg.Git.CommitTrailer,
		Warnings:       warnings,
	}
	plan.Branch, err = gitnaming.LookupMilestoneBranch(ctx, p.Service, cfg.Git.BranchTemplate,
		gitnaming.Ref{ID: i.ID, Slug: i.Slug, Title: i.Title},
		gitnaming.Ref{ID: m.ID, Slug: m.Slug, Title: m.Title}, m.Branch)
	if err != nil {
		return Plan{}, err
	}

	mID, err := domain.ParseID(domain.KindMilestone, m.ID)
	if err != nil {
		return Plan{}, err
	}
	st := p.Service.Store()
	dm, err := st.GetMilestone(ctx, mID)
	if err != nil {
		return Plan{}, err
	}
	repo, err := store.MilestoneRepository(ctx, st, dm)
	if err != nil {
		return Plan{}, err
	}
	plan.BaseBranch = repo.BaseBranch

	res, err := cfg.ResolveStep(config.StepLoop)
	if err != nil {
		return Plan{}, err
	}
	plan.Harness, plan.Model = res.Harness, res.Model
	if p.Harness != nil {
		plan.Command = p.Harness.Command(harness.Request{Step: string(config.StepLoop), Model: res.Model, WorkDir: p.ProjectDir})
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
			proposed, names.CommandNamespace, m.ID))
	}
	if blocked > 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("%d BLOCKED task(s) will not be looped; unblock them", blocked))
	}
	if len(plan.Tasks) > plan.MaxIterations {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("%d loopable tasks exceed loop.max_iterations (%d)", len(plan.Tasks), plan.MaxIterations))
	}
	if len(plan.Tasks) == 0 {
		if p.WarnOnly {
			return plan, nil
		}
		return Plan{}, ErrNothingToLoop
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
