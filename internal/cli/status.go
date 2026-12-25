package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/plansync"
	"github.com/bengearig/ralph/internal/service"
)

func (b *builder) statusCommand() *cobra.Command {
	var initiative string
	var archived bool
	var lw *listWatch
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Summarize initiatives, milestones, and task progress",
		Long: "Summarize initiatives, milestones, and task progress. When the plan directory exists, a last line\n" +
			"says how the whole plan differs from the plan files; see \"" + names.Binary + " plan status\".\n\n" + listWatchHelp("overview"),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := lw.check(cmd); err != nil {
				return err
			}
			var initiativeID int64
			scope := ""
			if initiative != "" {
				id, err := parseID(domain.KindInitiative, initiative)
				if err != nil {
					return err
				}
				initiativeID = id
				scope = domain.FormatID(domain.KindInitiative, id)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return runList(ctx, a, lw, scope, fetchStatus(a, initiativeID, archived), writeStatus)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&initiative, "initiative", "", "only this initiative")
	f.BoolVar(&archived, "archived", false, "include archived initiatives and documents, and their contents")
	lw = addListWatchFlags(cmd)
	return cmd
}

// statusMilestone is a milestone in the status output, with the dependencies it is waiting on.
type statusMilestone struct {
	service.MilestoneView
	WaitingOn []string `json:"waiting_on,omitempty"`
}

type statusInitiative struct {
	service.InitiativeStatus
	Milestones []statusMilestone `json:"milestones"`
}

type statusDetail struct {
	Initiatives []statusInitiative `json:"initiatives"`
	OneOffTasks []service.TaskView `json:"one_off_tasks"`
	Plan        *statusPlanSummary `json:"plan,omitempty"`
}

type statusPlanSummary struct {
	InSync   bool                  `json:"in_sync"`
	ToExport int                   `json:"to_export"`
	ToImport int                   `json:"to_import"`
	Diverged int                   `json:"diverged"`
	Stale    []plansync.StaleStore `json:"stale"`
}

func fetchStatus(a *app, initiativeID int64, archived bool) func(context.Context) (statusDetail, error) {
	waiting := a.newWaitingChecker()
	plan := a.newPlanSummary()
	return func(ctx context.Context) (statusDetail, error) {
		v, err := a.application.Status(ctx, initiativeID, service.ListOptions{IncludeArchived: archived})
		if err != nil {
			return statusDetail{}, err
		}
		out := statusDetail{Initiatives: make([]statusInitiative, len(v.Initiatives)), OneOffTasks: v.OneOffTasks}
		if out.OneOffTasks == nil {
			out.OneOffTasks = []service.TaskView{}
		}
		for i, in := range v.Initiatives {
			ms := make([]statusMilestone, len(in.Milestones))
			for j, m := range in.Milestones {
				ms[j] = statusMilestone{MilestoneView: m}
				if unmet := loop.Unsatisfied(waiting.findings(ctx, m)); len(unmet) > 0 {
					ms[j].WaitingOn = findingIDs(unmet)
				}
			}
			out.Initiatives[i] = statusInitiative{InitiativeStatus: in, Milestones: ms}
		}
		if out.Plan, err = plan(ctx); err != nil {
			return statusDetail{}, err
		}
		return out, nil
	}
}

// newPlanSummary returns a function that compares the plan files with the
// database, giving nil without a plan directory. Files that cannot be read only
// warn, once per message, so that status still reports the database.
func (a *app) newPlanSummary() func(context.Context) (*statusPlanSummary, error) {
	warned := ""
	return func(ctx context.Context) (*statusPlanSummary, error) {
		local, refused := a.localOnly()
		if refused != nil {
			return nil, nil
		}
		dir := config.PlanDir(a.projectDir, a.cfg)
		info, err := os.Stat(dir)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
			return nil, nil
		}
		var r plansync.StatusReport
		if err == nil {
			r, err = plansync.Status(ctx, local.st, local.project.Project.ID, dir)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			if msg := err.Error(); msg != warned {
				warned = msg
				a.warn("comparing the plan files: " + msg)
			}
			return nil, nil
		}
		return &statusPlanSummary{InSync: r.InSync, ToExport: r.ToExport, ToImport: r.ToImport, Diverged: r.Diverged, Stale: r.Stale}, nil
	}
}

func writeStatus(w io.Writer, v statusDetail) error {
	if err := writeStatusWork(w, v); err != nil || v.Plan == nil {
		return err
	}
	line := "in sync"
	switch {
	case len(v.Plan.Stale) > 0:
		line = fmt.Sprintf("the files are older than the last sync; see %s plan status", names.Binary)
	case !v.Plan.InSync:
		line = planDifferences(v.Plan.ToExport, v.Plan.ToImport, v.Plan.Diverged)
	}
	_, err := fmt.Fprintf(w, "plan: %s\n", line)
	return err
}

func writeStatusWork(w io.Writer, v statusDetail) error {
	if len(v.Initiatives) == 0 && len(v.OneOffTasks) == 0 {
		_, err := fmt.Fprintln(w, "no initiatives")
		return err
	}
	for _, i := range v.Initiatives {
		if _, err := fmt.Fprintf(w, "%s %s  (%s)\n", i.ID, i.Title, taskSummary(i.TaskCounts)); err != nil {
			return err
		}
		for _, m := range i.Milestones {
			line := fmt.Sprintf("  %s [%s]", m.ID, m.Status)
			if len(m.WaitingOn) > 0 {
				line += "  waiting on " + strings.Join(m.WaitingOn, ", ")
			}
			line += " " + m.Title
			if len(m.DependsOn) > 0 {
				line += "  depends on " + strings.Join(m.DependsOn, ", ")
			}
			line += "  (" + taskSummary(m.TaskCounts) + ")"
			if _, err := fmt.Fprintln(w, line); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "  documents: %d\n", i.Documents); err != nil {
			return err
		}
	}
	if len(v.OneOffTasks) == 0 {
		return nil
	}
	if len(v.Initiatives) > 0 {
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, oneOffHeading); err != nil {
		return err
	}
	for _, t := range v.OneOffTasks {
		if _, err := fmt.Fprintf(w, "  %s [%s] %s\n", t.ID, t.Status, t.Title); err != nil {
			return err
		}
	}
	return nil
}

// taskSummary renders "N tasks: 3 DONE, 2 TODO", or "0 tasks" when there are none.
func taskSummary(counts map[string]int) string {
	total := 0
	for _, n := range counts {
		total += n
	}
	if total == 0 {
		return "0 tasks"
	}
	return fmt.Sprintf("%d tasks: %s", total, formatCounts(counts))
}
