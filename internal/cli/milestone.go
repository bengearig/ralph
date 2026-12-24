package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/watch"
)

// milestoneDetail is a milestone with its tasks.
type milestoneDetail struct {
	service.MilestoneView
	Tasks     []service.TaskView       `json:"tasks"`
	WaitingOn []loop.DependencyFinding `json:"waiting_on,omitempty"`
	// deps holds a finding per dependency, when they could be checked.
	deps []loop.DependencyFinding
}

func (b *builder) milestoneCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "milestone",
		Short: "Manage milestones",
	}
	cmd.AddCommand(
		b.milestoneCreateCommand(), b.milestoneListCommand(), b.milestoneShowCommand(),
		b.milestoneUpdateCommand(), b.milestoneDeleteCommand(), b.milestoneReconcileCommand(),
		b.milestoneMergeCommand(),
	)
	return cmd
}

func (b *builder) milestoneCreateCommand() *cobra.Command {
	var slug, description, repository string
	var position int
	var dependsOn []string
	cmd := &cobra.Command{
		Use:   "create <initiative> <title>",
		Short: "Add a milestone to an initiative",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			initiative, err := parseID(domain.KindInitiative, args[0])
			if err != nil {
				return err
			}
			deps, err := parseMilestoneIDs(dependsOn)
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.CreateMilestone(ctx, service.MilestoneInput{
					InitiativeID: initiative, Title: args[1], Slug: slug, Description: description,
					Position: position, DependsOn: deps, Repository: repository,
				})
				if err != nil {
					return err
				}
				return a.writeMilestone(v)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&slug, "slug", "", "slug (default: derived from title)")
	f.StringVar(&description, "description", "", "what this milestone delivers")
	f.IntVar(&position, "position", 0, "order within the initiative (default: last)")
	f.StringSliceVar(&dependsOn, "depends-on", nil, "milestones this one depends on, e.g. M-15,M-16 (repeatable)")
	f.StringVar(&repository, "repo", "", "repository the milestone belongs to, by name (default: the primary)")
	return cmd
}

func (b *builder) milestoneListCommand() *cobra.Command {
	var initiative string
	var archived bool
	var lw *listWatch
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List milestones with derived status",
		Long:  "List milestones with derived status.\n\n" + listWatchHelp("list"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := lw.check(cmd); err != nil {
				return err
			}
			var initiativeID int64
			scope := ""
			if cmd.Flags().Changed("initiative") {
				id, err := parseID(domain.KindInitiative, initiative)
				if err != nil {
					return err
				}
				initiativeID = id
				scope = domain.FormatID(domain.KindInitiative, id)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				fetch := func(ctx context.Context) ([]service.MilestoneView, error) {
					views, err := a.application.ListMilestones(ctx, initiativeID, service.ListOptions{IncludeArchived: archived})
					if views == nil {
						views = []service.MilestoneView{}
					}
					return views, err
				}
				return runList(ctx, a, lw, scope, fetch, func(w io.Writer, views []service.MilestoneView) error {
					return writeMilestoneTable(w, views, a.cardColumn())
				})
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&initiative, "initiative", "", "only this initiative")
	f.BoolVar(&archived, "archived", false, "include archived initiatives and documents, and their contents")
	lw = addListWatchFlags(cmd)
	return cmd
}

func (b *builder) milestoneShowCommand() *cobra.Command {
	var sw *showWatch
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Show a milestone and its tasks",
		Long: "Show a milestone and its tasks.\n\n" +
			showWatchHelp("milestone", "DONE", "the milestone or any of its tasks is BLOCKED"),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := sw.check(cmd); err != nil {
				return err
			}
			id, err := parseID(domain.KindMilestone, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				fetch := fetchMilestone(a, id)
				if sw.Watch {
					return a.watch(ctx, sw, watchSource(fetch, renderMilestone, milestoneState,
						func(d milestoneDetail) string { return d.ID }))
				}
				detail, err := fetch(ctx)
				if err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, detail)
				}
				return renderMilestone(a.rt.Out, detail)
			})
		},
	}
	sw = addShowWatchFlags(cmd)
	return cmd
}

func fetchMilestone(a *app, id int64) func(context.Context) (milestoneDetail, error) {
	waiting := a.newWaitingChecker()
	return func(ctx context.Context) (milestoneDetail, error) {
		v, err := a.application.GetMilestone(ctx, id)
		if err != nil {
			return milestoneDetail{}, err
		}
		tasks, err := a.application.ListTasks(ctx, service.TaskFilter{MilestoneID: id, IncludeArchived: true})
		if err != nil {
			return milestoneDetail{}, err
		}
		if tasks == nil {
			tasks = []service.TaskView{}
		}
		withPullRequestURL(v.PullRequest)
		deps := waiting.findings(ctx, v)
		return milestoneDetail{MilestoneView: v, Tasks: tasks, WaitingOn: loop.Unsatisfied(deps), deps: deps}, nil
	}
}

func renderMilestone(w io.Writer, d milestoneDetail) error {
	if err := writeResourceFields(w, milestonePairs(d.MilestoneView, d.deps), d.OriginIDs); err != nil {
		return err
	}
	if err := writeCardLine(w, d.Card); err != nil {
		return err
	}
	if d.Description != "" {
		if _, err := fmt.Fprintf(w, "\n%s\n", d.Description); err != nil {
			return err
		}
	}
	if len(d.Tasks) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w, "\nTasks:"); err != nil {
		return err
	}
	rows := make([][]string, len(d.Tasks))
	for i, t := range d.Tasks {
		rows[i] = []string{t.ID, fmt.Sprint(t.Position), t.Status, t.Title}
	}
	return writeTable(w, []string{"ID", "POS", "STATUS", "TITLE"}, rows)
}

func milestoneState(d milestoneDetail) watch.State {
	blocked := string(domain.StatusBlocked)
	if d.Status == domain.MilestoneBlocked {
		return watch.Stuck
	}
	for _, t := range d.Tasks {
		if t.Status == blocked {
			return watch.Stuck
		}
	}
	if d.Status == domain.MilestoneDone {
		return watch.Done
	}
	return watch.NotDone
}

func (b *builder) milestoneUpdateCommand() *cobra.Command {
	var title, description, repository string
	var position int
	var dependsOn []string
	var noDependsOn bool
	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Edit a milestone",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindMilestone, args[0])
			if err != nil {
				return err
			}
			f := cmd.Flags()
			var patch service.MilestonePatch
			if f.Changed("title") {
				patch.Title = &title
			}
			if f.Changed("description") {
				patch.Description = &description
			}
			if f.Changed("position") {
				patch.Position = &position
			}
			if f.Changed("repo") {
				patch.Repository = &repository
			}
			if f.Changed("depends-on") && noDependsOn {
				return fmt.Errorf("%w: --depends-on and --no-depends-on cannot be used together", domain.ErrInvalid)
			}
			if f.Changed("depends-on") || noDependsOn {
				deps, err := parseMilestoneIDs(dependsOn)
				if err != nil {
					return err
				}
				if deps == nil {
					deps = []int64{}
				}
				patch.DependsOn = &deps
			}
			if patch == (service.MilestonePatch{}) {
				return fmt.Errorf("%w: pass at least one of --title, --description, --position, --repo, --depends-on or --no-depends-on",
					domain.ErrInvalid)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.UpdateMilestone(ctx, id, patch)
				if err != nil {
					return err
				}
				return a.writeMilestone(v)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&title, "title", "", "new title")
	f.StringVar(&description, "description", "", "new description")
	f.IntVar(&position, "position", 0, "new position")
	f.StringSliceVar(&dependsOn, "depends-on", nil, "replace the milestones this one depends on, e.g. M-15,M-16 (repeatable)")
	f.BoolVar(&noDependsOn, "no-depends-on", false, "remove all dependencies")
	f.StringVar(&repository, "repo", "", `repository the milestone belongs to, by name ("" returns it to the primary)`)
	return cmd
}

func (b *builder) milestoneDeleteCommand() *cobra.Command {
	var opts deleteOptions
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a milestone; with --force its tasks go too",
		Long: "Delete a milestone. Without --force it must have no tasks; with --force its tasks and their notes are deleted too.\n\n" +
			"To drop work you may want back, prefer \"task status <id> CANCELLED\"; delete is for mistakes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindMilestone, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return runDelete(ctx, a, domain.KindMilestone, id, opts, a.application.DeleteMilestone)
			})
		},
	}
	opts.addFlags(cmd.Flags())
	return cmd
}

// parseMilestoneIDs parses milestone IDs, ignoring blank entries.
func parseMilestoneIDs(items []string) ([]int64, error) {
	var ids []int64
	for _, item := range items {
		if strings.TrimSpace(item) == "" {
			continue
		}
		id, err := parseID(domain.KindMilestone, item)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func milestonePairs(v service.MilestoneView, findings []loop.DependencyFinding) []keyValue {
	pairs := []keyValue{
		{"ID", v.ID}, {"Initiative", v.InitiativeID}, {"Title", v.Title}, {"Slug", v.Slug},
		{"Position", fmt.Sprint(v.Position)}, {"Status", v.Status},
		{"Tasks", orNone(formatCounts(v.TaskCounts))},
	}
	if v.Repository != "" {
		pairs = append(pairs, keyValue{"Repository", v.Repository})
	}
	if len(v.DependsOn) > 0 {
		pairs = append(pairs, keyValue{"Depends on", dependsOnLine(v.DependsOn, findings)})
	}
	if v.Branch != "" {
		pairs = append(pairs, keyValue{"Branch", v.Branch})
	}
	if v.PullRequest != nil {
		pairs = append(pairs, keyValue{"Pull request", pullRequestLine(*v.PullRequest)})
	}
	if v.MergedAt != "" {
		pairs = append(pairs, keyValue{"Merged", v.MergedAt})
	}
	if v.Archived {
		pairs = append(pairs, keyValue{"Archived", "yes"})
	}
	return pairs
}

func (a *app) writeMilestone(v service.MilestoneView) error {
	if a.json {
		return writeJSON(a.rt.Out, v)
	}
	return writeResourceFields(a.rt.Out, milestonePairs(v, nil), v.OriginIDs)
}

func writeMilestoneTable(w io.Writer, views []service.MilestoneView, card bool) error {
	rows := make([][]string, len(views))
	cards := make([]*service.CardView, len(views))
	for i, v := range views {
		cards[i] = v.Card
		rows[i] = []string{v.ID, v.InitiativeID, fmt.Sprint(v.Position), v.Status, strings.Join(v.DependsOn, ","), v.Title}
	}
	header := []string{"ID", "INITIATIVE", "POS", "STATUS", "DEPENDS ON", "TITLE"}
	if card {
		header, rows = withCardColumn(header, rows, cards)
	}
	return writeTable(w, header, rows)
}
