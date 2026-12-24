package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/basebranch"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/watch"
)

// initiativeDetail is an initiative with its progress under status.
type initiativeDetail struct {
	service.InitiativeView
	Status service.InitiativeStatus `json:"status"`
}

func (b *builder) initiativeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "initiative",
		Short: "Manage initiatives",
	}
	cmd.AddCommand(
		b.initiativeCreateCommand(), b.initiativeListCommand(), b.initiativeShowCommand(),
		b.initiativeUpdateCommand(), b.initiativeArchiveCommand(), b.initiativeUnarchiveCommand(),
		b.initiativeDeleteCommand(), b.initiativeDropBranchCommand(),
	)
	return cmd
}

func (b *builder) initiativeCreateCommand() *cobra.Command {
	var slug, brief, briefFile, parentCard, sprint string
	cmd := &cobra.Command{
		Use:   "create <title>",
		Short: "Record newly received instructions as an initiative",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			text, _, err := b.readBrief(cmd, brief, briefFile)
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.CreateInitiative(ctx, service.InitiativeInput{Title: args[0], Slug: slug, Brief: text, ParentCard: parentCard, Sprint: sprint})
				if err != nil {
					return err
				}
				return a.writeInitiative(v)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&slug, "slug", "", "slug (default: derived from title)")
	f.StringVar(&brief, "brief", "", "the instructions as received")
	f.StringVar(&briefFile, "brief-file", "", "read the brief from a file, or - for stdin")
	f.StringVar(&parentCard, "parent-card", "", "key of an existing card the initiative's card goes under, such as PROJ-123")
	f.StringVar(&sprint, "sprint", "", "name of the sprint its milestone cards go to")
	return cmd
}

func (b *builder) initiativeListCommand() *cobra.Command {
	var archived bool
	var lw *listWatch
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List initiatives",
		Long:  "List initiatives.\n\n" + listWatchHelp("list"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := lw.check(cmd); err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				fetch := func(ctx context.Context) ([]service.InitiativeView, error) {
					views, err := a.application.ListInitiatives(ctx, service.ListOptions{IncludeArchived: archived})
					if views == nil {
						views = []service.InitiativeView{}
					}
					return views, err
				}
				return runList(ctx, a, lw, "", fetch, func(w io.Writer, views []service.InitiativeView) error {
					return renderInitiativeList(w, views, a.cardColumn())
				})
			})
		},
	}
	cmd.Flags().BoolVar(&archived, "archived", false, "include archived initiatives")
	lw = addListWatchFlags(cmd)
	return cmd
}

func renderInitiativeList(w io.Writer, views []service.InitiativeView, card bool) error {
	rows := make([][]string, len(views))
	cards := make([]*service.CardView, len(views))
	for i, v := range views {
		cards[i] = v.Card
		state := "active"
		if v.ArchivedAt != "" {
			state = "archived"
		}
		rows[i] = []string{v.ID, state, v.Slug, v.Title}
	}
	header := []string{"ID", "STATE", "SLUG", "TITLE"}
	if card {
		header, rows = withCardColumn(header, rows, cards)
	}
	return writeTable(w, header, rows)
}

func (b *builder) initiativeShowCommand() *cobra.Command {
	var sw *showWatch
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Show an initiative and its progress",
		Long: "Show an initiative and its progress.\n\n" +
			showWatchHelp("initiative", "every milestone is DONE or CANCELLED and at least one is DONE",
				"any task of any milestone is BLOCKED"),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := sw.check(cmd); err != nil {
				return err
			}
			id, err := parseID(domain.KindInitiative, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				fetch := fetchInitiative(a, id)
				if sw.Watch {
					return a.watch(ctx, sw, watchSource(fetch, renderInitiative, initiativeState,
						func(d initiativeDetail) string { return d.ID }))
				}
				detail, err := fetch(ctx)
				if err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, detail)
				}
				return renderInitiative(a.rt.Out, detail)
			})
		},
	}
	sw = addShowWatchFlags(cmd)
	return cmd
}

func fetchInitiative(a *app, id int64) func(context.Context) (initiativeDetail, error) {
	return func(ctx context.Context) (initiativeDetail, error) {
		v, err := a.application.GetInitiative(ctx, id)
		if err != nil {
			return initiativeDetail{}, err
		}
		st, err := a.application.Status(ctx, id, service.ListOptions{IncludeArchived: true})
		if err != nil {
			return initiativeDetail{}, err
		}
		if len(st.Initiatives) == 0 {
			return initiativeDetail{}, fmt.Errorf("initiative %s: no status", v.ID)
		}
		return initiativeDetail{InitiativeView: v, Status: st.Initiatives[0]}, nil
	}
}

func renderInitiative(w io.Writer, d initiativeDetail) error {
	if err := writeResourceFields(w, append(initiativePairs(d.InitiativeView),
		keyValue{"Tasks", orNone(formatCounts(d.Status.TaskCounts))}), d.OriginIDs); err != nil {
		return err
	}
	if err := writeCardFields(w, d.InitiativeView); err != nil {
		return err
	}
	if err := writeCardLine(w, d.Card); err != nil {
		return err
	}
	if err := writeSourceLines(w, d.ID, d.Source); err != nil {
		return err
	}
	if d.Brief != "" {
		if _, err := fmt.Fprintf(w, "\n%s\n", d.Brief); err != nil {
			return err
		}
	}
	if len(d.Status.Milestones) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w, "\nMilestones:"); err != nil {
		return err
	}
	return writeMilestoneTable(w, d.Status.Milestones, false)
}

func initiativeState(d initiativeDetail) watch.State {
	if d.Status.TaskCounts[string(domain.StatusBlocked)] > 0 {
		return watch.Stuck
	}
	done := false
	for _, m := range d.Status.Milestones {
		switch m.Status {
		case domain.MilestoneDone:
			done = true
		case domain.MilestoneCancelled:
		default:
			return watch.NotDone
		}
	}
	if done {
		return watch.Done
	}
	return watch.NotDone
}

func (b *builder) initiativeUpdateCommand() *cobra.Command {
	var title, brief, briefFile, parentCard, sprint string
	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Edit an initiative's title, brief, parent card or sprint",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindInitiative, args[0])
			if err != nil {
				return err
			}
			var patch service.InitiativePatch
			if cmd.Flags().Changed("title") {
				patch.Title = &title
			}
			text, set, err := b.readBrief(cmd, brief, briefFile)
			if err != nil {
				return err
			}
			if set {
				patch.Brief = &text
			}
			if cmd.Flags().Changed("parent-card") {
				patch.ParentCard = &parentCard
			}
			if cmd.Flags().Changed("sprint") {
				patch.Sprint = &sprint
			}
			if patch.Title == nil && patch.Brief == nil && patch.ParentCard == nil && patch.Sprint == nil {
				return fmt.Errorf("%w: pass --title, --brief, --brief-file, --parent-card or --sprint", domain.ErrInvalid)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.UpdateInitiative(ctx, id, patch)
				if err != nil {
					return err
				}
				return a.writeInitiative(v)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&title, "title", "", "new title")
	f.StringVar(&brief, "brief", "", "new brief")
	f.StringVar(&briefFile, "brief-file", "", "read the new brief from a file, or - for stdin")
	f.StringVar(&parentCard, "parent-card", "", "new parent card key; an empty value removes it")
	f.StringVar(&sprint, "sprint", "", "new sprint name; an empty value removes it")
	return cmd
}

func (b *builder) initiativeArchiveCommand() *cobra.Command {
	var promote string
	cmd := &cobra.Command{
		Use:   "archive <id>",
		Short: "Archive an initiative, hiding it and making it and its contents read-only",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindInitiative, args[0])
			if err != nil {
				return err
			}
			var choice service.DocumentChoice
			if cmd.Flags().Changed("promote") {
				var items []string
				for _, item := range strings.Split(promote, ",") {
					if item = strings.TrimSpace(item); item != "" {
						items = append(items, item)
					}
				}
				if choice, err = service.ParseDocumentChoice(items); err != nil {
					return err
				}
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.ArchiveInitiative(ctx, id, choice)
				if err != nil {
					return err
				}
				return a.writeInitiative(v)
			})
		},
	}
	cmd.Flags().StringVar(&promote, "promote", "",
		"documents to promote to project-wide: comma-separated IDs (D-1,D-2), all, or none; required when the initiative has documents")
	return cmd
}

func (b *builder) initiativeUnarchiveCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "unarchive <id>",
		Short: "Make an archived initiative and its contents editable again",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindInitiative, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.UnarchiveInitiative(ctx, id)
				if err != nil {
					return err
				}
				return a.writeInitiative(v)
			})
		},
	}
}

func (b *builder) initiativeDeleteCommand() *cobra.Command {
	var opts deleteOptions
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete an initiative; with --force its milestones and documents go too",
		Long: "Delete an initiative. Without --force it must have no milestones or documents; with --force they are deleted too.\n\n" +
			"To drop work you may want back, prefer \"task status <id> CANCELLED\"; delete is for mistakes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindInitiative, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return runDelete(ctx, a, domain.KindInitiative, id, opts, a.application.DeleteInitiative)
			})
		},
	}
	opts.addFlags(cmd.Flags())
	return cmd
}

func (b *builder) initiativeDropBranchCommand() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "drop-branch <id>",
		Short: "Forget an initiative's branch, keeping the git branch",
		Long: fmt.Sprintf(`Clears the record of an initiative's branch, so its milestones work from the
repository's base branch again. The git branch is kept.

Without --force, the branch is dropped only when it holds no work that the local
base branch lacks: it has not moved from where it started, the base branch
contains it, or every finished milestone that added commits to it is merged into
the base branch, squash and rebase merges included. It is also refused while a
milestone not recorded as merged has a pull request (%[1]s pr unlink
--initiative clears it). It takes no action while a loop is running.

A finished milestone without commits of its own (with loop.commit_per_task on)
leaves nothing a squash or rebase merge could show. When the branch holds such
milestones and the base branch has the work of the others, they are recorded as
merged before the branch is dropped, with --force too. A failure to do so keeps
the branch, or with --force is only a warning.

Initiative branches are kept in the primary repository only, so a connected clone
of another one refuses (exit code 3).

The milestones left unmerged are listed. Their branches build on one another, so
a pull request for one of them includes earlier commits.

Dropping is a person's action, so there is no MCP tool for it.

Exit codes: 0 when dropped or the initiative has no branch, 3 when it needs a
person, 1 on errors. See %[1]s loop --initiative --merge for how a branch is
created.`, names.Binary),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindInitiative, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.dropInitiativeBranch(ctx, id, force)
			})
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "drop the branch even when it holds work the base branch lacks")
	return cmd
}

func (a *app) dropInitiativeBranch(ctx context.Context, id int64, force bool) error {
	res, err := basebranch.DropInitiativeBranch(ctx, a.application, a.cfg, a.projectDir, id, force)
	for _, w := range res.Warnings {
		a.warn(w)
	}
	if err != nil {
		return err
	}
	if a.json {
		return writeJSON(a.rt.Out, res)
	}
	if !res.Dropped {
		_, err := fmt.Fprintf(a.rt.Out, "%s has no initiative branch\n", res.Initiative)
		return err
	}
	kept := "the git branch is kept"
	if !res.BranchExists {
		kept = "it does not exist locally"
	}
	if _, err := fmt.Fprintf(a.rt.Out, "dropped initiative branch %s of %s; %s\n", res.Branch, res.Initiative, kept); err != nil {
		return err
	}
	if len(res.RecordedMerged) > 0 {
		if _, err := fmt.Fprintf(a.rt.Out, "recorded merged: %s\n", strings.Join(res.RecordedMerged, ", ")); err != nil {
			return err
		}
	}
	if len(res.Unmerged) == 0 {
		return nil
	}
	_, err = fmt.Fprintf(a.rt.Out, "now unmerged: %s\ntheir branches build on one another, so per-milestone pull requests will include earlier commits\n",
		strings.Join(res.Unmerged, ", "))
	return err
}

// readBrief returns the brief given by --brief or --brief-file and whether either was passed.
func (b *builder) readBrief(cmd *cobra.Command, brief, file string) (string, bool, error) {
	return b.readText(cmd, "brief", brief, "brief-file", file)
}

// readText returns the text given by the inline flag or by the file flag (a path, or - for stdin)
// and whether either was passed. Passing both is a usage error.
func (b *builder) readText(cmd *cobra.Command, name, text, fileName, file string) (string, bool, error) {
	f := cmd.Flags()
	textSet, fileSet := f.Changed(name), f.Changed(fileName)
	switch {
	case textSet && fileSet:
		return "", false, fmt.Errorf("%w: --%s and --%s cannot be used together", domain.ErrInvalid, name, fileName)
	case textSet:
		return text, true, nil
	case !fileSet:
		return "", false, nil
	}
	var data []byte
	var err error
	if file == "-" {
		data, err = io.ReadAll(b.rt.In)
	} else {
		path := file
		if !filepath.IsAbs(path) {
			path = filepath.Join(b.rt.WorkDir, path)
		}
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return "", false, fmt.Errorf("reading the %s: %w", name, err)
	}
	return string(data), true, nil
}

func initiativePairs(v service.InitiativeView) []keyValue {
	pairs := []keyValue{{"ID", v.ID}, {"Title", v.Title}, {"Slug", v.Slug}}
	if v.Branch != "" {
		pairs = append(pairs, keyValue{"Branch", v.Branch})
	}
	if v.ArchivedAt != "" {
		pairs = append(pairs, keyValue{"Archived", v.ArchivedAt})
	}
	if len(v.PromotedDocuments) > 0 {
		pairs = append(pairs, keyValue{"Promoted", strings.Join(v.PromotedDocuments, ", ")})
	}
	return pairs
}

func (a *app) writeInitiative(v service.InitiativeView) error {
	if a.json {
		return writeJSON(a.rt.Out, v)
	}
	if err := writeResourceFields(a.rt.Out, initiativePairs(v), v.OriginIDs); err != nil {
		return err
	}
	return writeCardFields(a.rt.Out, v)
}

// writeCardFields prints the parent card and sprint lines of the fields that are set.
func writeCardFields(w io.Writer, v service.InitiativeView) error {
	if v.ParentCard != "" {
		if _, err := fmt.Fprintf(w, "parent card: %s\n", v.ParentCard); err != nil {
			return err
		}
	}
	if v.Sprint != "" {
		if _, err := fmt.Fprintf(w, "sprint: %s\n", v.Sprint); err != nil {
			return err
		}
	}
	return nil
}

// writeSourceLines prints the source line and, while drift is flagged, the
// drift line; nothing for an initiative without a source.
func writeSourceLines(w io.Writer, id string, src *service.SourceView) error {
	if src == nil {
		return nil
	}
	line := fmt.Sprintf("source: %s/%s#%d", src.Namespace, src.Repository, src.Number)
	if src.URL != "" {
		line += " " + src.URL
	}
	if !src.CheckedAt.IsZero() {
		line += " (checked " + src.CheckedAt.UTC().Format(time.RFC3339) + ")"
	}
	if _, err := fmt.Fprintln(w, line); err != nil {
		return err
	}
	if !src.Drift {
		return nil
	}
	_, err := fmt.Fprintf(w, "drift: flagged since %s; run `%s source accept %s` or `%s source refresh %s`\n",
		src.DriftFlaggedAt.UTC().Format(time.RFC3339), names.Binary, id, names.Binary, id)
	return err
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
