package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// initiativeDetail is an initiative with its milestones and their summed task counts.
type initiativeDetail struct {
	service.InitiativeView
	TaskCounts map[string]int          `json:"task_counts"`
	Milestones []service.MilestoneView `json:"milestones"`
}

func (b *builder) initiativeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "initiative",
		Short: "Manage initiatives",
	}
	cmd.AddCommand(
		b.initiativeCreateCommand(), b.initiativeListCommand(), b.initiativeShowCommand(),
		b.initiativeUpdateCommand(), b.initiativeArchiveCommand(), b.initiativeUnarchiveCommand(),
		b.initiativeDeleteCommand(),
	)
	return cmd
}

func (b *builder) initiativeCreateCommand() *cobra.Command {
	var slug, brief, briefFile string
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
				v, err := a.svc.CreateInitiative(ctx, service.InitiativeInput{Title: args[0], Slug: slug, Brief: text})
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
	return cmd
}

func (b *builder) initiativeListCommand() *cobra.Command {
	var archived bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List initiatives",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				views, err := a.svc.ListInitiatives(ctx, service.ListOptions{IncludeArchived: archived})
				if err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, views)
				}
				rows := make([][]string, len(views))
				for i, v := range views {
					state := "active"
					if v.ArchivedAt != "" {
						state = "archived"
					}
					rows[i] = []string{v.ID, state, v.Slug, v.Title}
				}
				return writeTable(a.rt.Out, []string{"ID", "STATE", "SLUG", "TITLE"}, rows)
			})
		},
	}
	cmd.Flags().BoolVar(&archived, "archived", false, "include archived initiatives")
	return cmd
}

func (b *builder) initiativeShowCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show an initiative and its progress",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindInitiative, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.svc.GetInitiative(ctx, id)
				if err != nil {
					return err
				}
				ms, err := a.svc.ListMilestones(ctx, id, service.ListOptions{IncludeArchived: true})
				if err != nil {
					return err
				}
				detail := initiativeDetail{InitiativeView: v, TaskCounts: map[string]int{}, Milestones: ms}
				for _, m := range ms {
					for status, n := range m.TaskCounts {
						detail.TaskCounts[status] += n
					}
				}
				if a.json {
					return writeJSON(a.rt.Out, detail)
				}
				if err := writeKeyValues(a.rt.Out, append(initiativePairs(v),
					keyValue{"Tasks", orNone(formatCounts(detail.TaskCounts))})); err != nil {
					return err
				}
				if v.Brief != "" {
					if _, err := fmt.Fprintf(a.rt.Out, "\n%s\n", v.Brief); err != nil {
						return err
					}
				}
				if len(ms) == 0 {
					return nil
				}
				if _, err := fmt.Fprintln(a.rt.Out, "\nMilestones:"); err != nil {
					return err
				}
				return writeMilestoneTable(a.rt.Out, ms)
			})
		},
	}
}

func (b *builder) initiativeUpdateCommand() *cobra.Command {
	var title, brief, briefFile string
	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Edit an initiative's title or brief",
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
			if patch.Title == nil && patch.Brief == nil {
				return fmt.Errorf("%w: pass --title, --brief or --brief-file", domain.ErrInvalid)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.svc.UpdateInitiative(ctx, id, patch)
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
				v, err := a.svc.ArchiveInitiative(ctx, id, choice)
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
				v, err := a.svc.UnarchiveInitiative(ctx, id)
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
				return runDelete(ctx, a, domain.KindInitiative, id, opts, a.svc.DeleteInitiative)
			})
		},
	}
	opts.addFlags(cmd.Flags())
	return cmd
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
	if v.ArchivedAt != "" {
		pairs = append(pairs, keyValue{"Archived", v.ArchivedAt})
	}
	if len(v.PromotedDocuments) > 0 {
		pairs = append(pairs, keyValue{"Promoted", strings.Join(v.PromotedDocuments, ", ")})
	}
	return pairs
}

func (a *app) writeInitiative(v service.InitiativeView) error {
	a.warnIndex(v.IndexWarning)
	if a.json {
		return writeJSON(a.rt.Out, v)
	}
	return writeKeyValues(a.rt.Out, initiativePairs(v))
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
