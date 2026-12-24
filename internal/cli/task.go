package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/watch"
)

func (b *builder) taskCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "task",
		Short: "Manage tasks",
	}
	cmd.AddCommand(
		b.taskCreateCommand(), b.taskQuickCommand(), b.taskConvertCommand(), b.taskListCommand(), b.taskNextCommand(), b.taskShowCommand(),
		b.taskUpdateCommand(), b.taskStatusCommand(), b.taskNoteCommand(), b.taskDeleteCommand(),
	)
	return cmd
}

func (b *builder) taskCreateCommand() *cobra.Command {
	var description, criteria string
	var position int
	cmd := &cobra.Command{
		Use:   "create <milestone> <title>",
		Short: "Add a task to a milestone",
		Long: "Add a task to a milestone. Tasks start PROPOSED. Promote one to TODO with " +
			"\"task status <id> TODO\" once it has a description and acceptance criteria.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			milestone, err := parseID(domain.KindMilestone, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.CreateTask(ctx, service.TaskInput{
					MilestoneID: milestone, Title: args[1], Description: description,
					AcceptanceCriteria: criteria, Position: position,
				})
				if err != nil {
					return err
				}
				return a.writeTask(v)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&description, "description", "", "what to do and how")
	f.StringVar(&criteria, "criteria", "", "acceptance criteria: how to tell it is done")
	f.IntVar(&position, "position", 0, "order within the milestone (default: last)")
	return cmd
}

func (b *builder) taskQuickCommand() *cobra.Command {
	var description, criteria, repository string
	cmd := &cobra.Command{
		Use:   "quick <title>",
		Short: "Create a one-off task",
		Long: "Create a one-off task, for work that does not need an initiative, such as a quick bugfix. " +
			"With both --description and --criteria the task is created TODO, ready for the loop; with neither " +
			"it is created PROPOSED. One flag alone is refused. Only the task ID is shown.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.CreateOneOff(ctx, service.OneOffInput{
					Title: args[0], Description: description, AcceptanceCriteria: criteria, Repository: repository,
				})
				if err != nil {
					return err
				}
				return a.writeTask(v)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&description, "description", "", "what to do and how")
	f.StringVar(&criteria, "criteria", "", "acceptance criteria: how to tell it is done")
	f.StringVar(&repository, "repo", "", "repository the task belongs to, by name (default: the primary)")
	return cmd
}

func (b *builder) taskConvertCommand() *cobra.Command {
	var repository string
	cmd := &cobra.Command{
		Use:   "convert <id>",
		Short: "Turn a one-off task into an initiative",
		Long: "Turn a one-off task into an initiative. The one-off's hidden initiative and milestone become real " +
			"and keep their titles and slugs, which copy the task's, so rename them afterwards with " +
			"\"initiative update\" and \"milestone update\". The task, its notes, status and git record are " +
			"unchanged. Conversion is one way, and is refused for a task that is not a one-off or while a loop " +
			"is running on it.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindTask, args[0])
			if err != nil {
				return err
			}
			var in service.ConvertInput
			if cmd.Flags().Changed("repo") {
				in.Repository = &repository
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.ConvertOneOff(ctx, id, in)
				if err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, v)
				}
				return renderConverted(a.rt.Out, v)
			})
		},
	}
	cmd.Flags().StringVar(&repository, "repo", "",
		`repository the milestone belongs to, by name ("" means the primary; default: the task's)`)
	return cmd
}

func renderConverted(w io.Writer, v service.ConvertedOneOff) error {
	if err := renderTask(w, v.Task); err != nil {
		return err
	}
	milestone := v.Milestone.Title
	if v.Milestone.Repository != "" {
		milestone += " (repository " + v.Milestone.Repository + ")"
	}
	_, err := fmt.Fprintf(w, "\nInitiative: %s %s\nMilestone: %s %s\n"+
		"Rename: ralph initiative update %s --title ..., ralph milestone update %s --title ...; "+
		"add work: ralph milestone create %s <title>.\n",
		v.Initiative.ID, v.Initiative.Title, v.Milestone.ID, milestone,
		v.Initiative.ID, v.Milestone.ID, v.Initiative.ID)
	return err
}

func (b *builder) taskListCommand() *cobra.Command {
	var milestone, initiative string
	var statuses []string
	var archived bool
	var lw *listWatch
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List tasks in loop order",
		Long:  "List tasks in loop order.\n\n" + listWatchHelp("list"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := lw.check(cmd); err != nil {
				return err
			}
			scope := ""
			filter := service.TaskFilter{IncludeArchived: archived}
			f := cmd.Flags()
			if f.Changed("milestone") {
				id, err := parseID(domain.KindMilestone, milestone)
				if err != nil {
					return err
				}
				filter.MilestoneID = id
				scope = domain.FormatID(domain.KindMilestone, id)
			}
			if f.Changed("initiative") {
				id, err := parseID(domain.KindInitiative, initiative)
				if err != nil {
					return err
				}
				filter.InitiativeID = id
				if scope == "" {
					scope = domain.FormatID(domain.KindInitiative, id)
				}
			}
			for _, s := range statuses {
				if strings.TrimSpace(s) == "" {
					continue
				}
				st, err := domain.ParseStatus(s)
				if err != nil {
					return err
				}
				filter.Statuses = append(filter.Statuses, st)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				fetch := func(ctx context.Context) ([]service.TaskView, error) {
					views, err := a.application.ListTasks(ctx, filter)
					if views == nil {
						views = []service.TaskView{}
					}
					return views, err
				}
				return runList(ctx, a, lw, scope, fetch, func(w io.Writer, views []service.TaskView) error {
					return writeTaskList(w, views, a.cardColumn())
				})
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&milestone, "milestone", "", "only this milestone")
	f.StringVar(&initiative, "initiative", "", "only this initiative")
	f.StringSliceVar(&statuses, "status", nil, "only these statuses, e.g. TODO,IN_PROGRESS")
	f.BoolVar(&archived, "archived", false, "include archived initiatives and documents, and their contents")
	lw = addListWatchFlags(cmd)
	return cmd
}

func (b *builder) taskNextCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "next <milestone>",
		Short: "Show the task the loop would pick next in a milestone",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			milestone, err := parseID(domain.KindMilestone, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.NextTask(ctx, milestone)
				if err != nil {
					return err
				}
				switch {
				case v == nil && a.json:
					return writeJSON(a.rt.Out, nil)
				case v == nil:
					_, err := fmt.Fprintln(a.rt.Out, "nothing to do")
					return err
				}
				return a.writeTask(*v)
			})
		},
	}
}

func (b *builder) taskShowCommand() *cobra.Command {
	var sw *showWatch
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Show a task with its notes and allowed next statuses",
		Long: "Show a task with its notes and allowed next statuses.\n\n" +
			showWatchHelp("task", "DONE or CANCELLED", "BLOCKED"),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := sw.check(cmd); err != nil {
				return err
			}
			id, err := parseID(domain.KindTask, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				if sw.Watch {
					return a.watch(ctx, sw, watchSource(fetchTask(a, id), renderTask, taskState,
						func(v service.TaskView) string { return v.ID }))
				}
				v, err := fetchTask(a, id)(ctx)
				if err != nil {
					return err
				}
				return a.writeTask(v)
			})
		},
	}
	sw = addShowWatchFlags(cmd)
	return cmd
}

func fetchTask(a *app, id int64) func(context.Context) (service.TaskView, error) {
	return func(ctx context.Context) (service.TaskView, error) { return a.application.GetTask(ctx, id) }
}

func taskState(v service.TaskView) watch.State {
	switch v.Status {
	case string(domain.StatusDone), string(domain.StatusCancelled):
		return watch.Done
	case string(domain.StatusBlocked):
		return watch.Stuck
	}
	return watch.NotDone
}

func (b *builder) taskUpdateCommand() *cobra.Command {
	var title, description, criteria string
	var position int
	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Edit a task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindTask, args[0])
			if err != nil {
				return err
			}
			f := cmd.Flags()
			var patch service.TaskPatch
			if f.Changed("title") {
				patch.Title = &title
			}
			if f.Changed("description") {
				patch.Description = &description
			}
			if f.Changed("criteria") {
				patch.AcceptanceCriteria = &criteria
			}
			if f.Changed("position") {
				patch.Position = &position
			}
			if patch == (service.TaskPatch{}) {
				return fmt.Errorf("%w: pass at least one of --title, --description, --criteria or --position", domain.ErrInvalid)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.UpdateTask(ctx, id, patch)
				if err != nil {
					return err
				}
				return a.writeTask(v)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&title, "title", "", "new title")
	f.StringVar(&description, "description", "", "new description")
	f.StringVar(&criteria, "criteria", "", "new acceptance criteria")
	f.IntVar(&position, "position", 0, "new position")
	return cmd
}

func (b *builder) taskStatusCommand() *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "status <id> <status>",
		Short: "Move a task through the lifecycle",
		Long: "Move a task through the lifecycle. Allowed moves:\n" + transitionTable() +
			"TODO requires a description and acceptance criteria; BLOCKED requires --reason.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindTask, args[0])
			if err != nil {
				return err
			}
			to, err := domain.ParseStatus(args[1])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.SetTaskStatus(ctx, id, to, reason)
				if err != nil {
					return err
				}
				if to == domain.StatusTodo && v.Status == string(domain.StatusBlocked) {
					if _, err := fmt.Fprintf(a.rt.Err, "%s was blocked by the Stall Statute: %s\n", v.ID, v.BlockedReason); err != nil {
						return err
					}
				}
				return a.writeTask(v)
			})
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why; recorded as a note")
	return cmd
}

func (b *builder) taskNoteCommand() *cobra.Command {
	var kind string
	cmd := &cobra.Command{
		Use:   "note <id> <text>",
		Short: "Add a note to a task",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindTask, args[0])
			if err != nil {
				return err
			}
			k, err := domain.ParseNoteKind(kind)
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.AddTaskNote(ctx, id, k, args[1])
				if err != nil {
					return err
				}
				return a.writeTask(v)
			})
		},
	}
	cmd.Flags().StringVar(&kind, "kind", string(domain.NoteGeneral),
		fmt.Sprintf("%s, %s, %s, or %s", domain.NoteGeneral, domain.NoteKickback, domain.NoteIteration, domain.NoteSuggestion))
	return cmd
}

func (b *builder) taskDeleteCommand() *cobra.Command {
	var opts deleteOptions
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a task and its notes",
		Long: "Delete a task and its notes. A task that was worked on (IN_PROGRESS or DONE) needs --force.\n\n" +
			"To drop work you may want back, prefer \"task status <id> CANCELLED\"; delete is for mistakes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindTask, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return runDelete(ctx, a, domain.KindTask, id, opts, a.application.DeleteTask)
			})
		},
	}
	opts.addFlags(cmd.Flags())
	return cmd
}

// transitionTable lists the allowed moves of every status, one line each.
func transitionTable() string {
	var sb strings.Builder
	for _, from := range domain.Statuses() {
		next := "none"
		if to := from.AllowedNext(); len(to) > 0 {
			parts := make([]string, len(to))
			for i, s := range to {
				parts[i] = string(s)
			}
			next = strings.Join(parts, ", ")
		}
		fmt.Fprintf(&sb, "  %-12s → %s\n", from, next)
	}
	return sb.String()
}

func taskPairs(v service.TaskView) []keyValue {
	pairs := []keyValue{{"ID", v.ID}}
	if v.MilestoneID != "" {
		pairs = append(pairs, keyValue{"Milestone", v.MilestoneID})
	}
	pairs = append(pairs,
		keyValue{"Title", v.Title}, keyValue{"Status", v.Status},
		keyValue{"Position", fmt.Sprint(v.Position)},
		keyValue{"Next", orNone(strings.Join(v.AllowedNext, ", "))},
	)
	if v.OneOff {
		pairs = append(pairs, keyValue{"One-off", "yes"})
	}
	if v.Repository != "" {
		pairs = append(pairs, keyValue{"Repository", v.Repository})
	}
	if v.FailureCount > 0 {
		pairs = append(pairs, keyValue{"Failures", fmt.Sprint(v.FailureCount)})
	}
	if v.BlockedReason != "" {
		pairs = append(pairs, keyValue{"Blocked", v.BlockedReason})
	}
	if v.Archived {
		pairs = append(pairs, keyValue{"Archived", "yes"})
	}
	return pairs
}

func (a *app) writeTask(v service.TaskView) error {
	if a.json {
		return writeJSON(a.rt.Out, v)
	}
	return renderTask(a.rt.Out, v)
}

func renderTask(w io.Writer, v service.TaskView) error {
	if err := writeResourceFields(w, taskPairs(v), v.OriginIDs); err != nil {
		return err
	}
	if err := writeCardLine(w, v.Card); err != nil {
		return err
	}
	if err := writeSourceLines(w, v.ID, v.Source); err != nil {
		return err
	}
	for _, s := range []struct{ heading, body string }{
		{"Description", v.Description}, {"Acceptance criteria", v.AcceptanceCriteria},
	} {
		if s.body == "" {
			continue
		}
		if _, err := fmt.Fprintf(w, "\n%s:\n%s\n", s.heading, s.body); err != nil {
			return err
		}
	}
	if len(v.Notes) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w, "\nNotes:"); err != nil {
		return err
	}
	for _, n := range v.Notes {
		if _, err := fmt.Fprintf(w, "  %s  %s  %s\n    %s\n", n.ID, n.CreatedAt, n.Kind,
			strings.ReplaceAll(n.Body, "\n", "\n    ")); err != nil {
			return err
		}
	}
	return nil
}

func writeTaskTable(w io.Writer, views []service.TaskView, card bool) error {
	rows := make([][]string, len(views))
	cards := make([]*service.CardView, len(views))
	for i, v := range views {
		cards[i] = v.Card
		rows[i] = []string{v.ID, v.MilestoneID, fmt.Sprint(v.Position), v.Status, v.Title}
	}
	header := []string{"ID", "MILESTONE", "POS", "STATUS", "TITLE"}
	if card {
		header, rows = withCardColumn(header, rows, cards)
	}
	return writeTable(w, header, rows)
}

func writeTaskList(w io.Writer, views []service.TaskView, card bool) error {
	var regular, oneOff []service.TaskView
	for _, v := range views {
		if v.OneOff {
			oneOff = append(oneOff, v)
		} else {
			regular = append(regular, v)
		}
	}
	if len(oneOff) == 0 || len(regular) > 0 {
		if err := writeTaskTable(w, regular, card); err != nil {
			return err
		}
	}
	if len(oneOff) == 0 {
		return nil
	}
	if len(regular) > 0 {
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, oneOffHeading); err != nil {
		return err
	}
	rows := make([][]string, len(oneOff))
	cards := make([]*service.CardView, len(oneOff))
	for i, v := range oneOff {
		cards[i] = v.Card
		rows[i] = []string{v.ID, v.Status, v.Title}
	}
	header := []string{"ID", "STATUS", "TITLE"}
	if card {
		header, rows = withCardColumn(header, rows, cards)
	}
	return writeTable(w, header, rows)
}

const oneOffHeading = "One-off tasks"
