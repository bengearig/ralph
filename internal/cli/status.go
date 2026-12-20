package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func (b *builder) statusCommand() *cobra.Command {
	var initiative string
	var archived bool
	var lw *listWatch
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Summarize initiatives, milestones, and task progress",
		Long:  "Summarize initiatives, milestones, and task progress.\n\n" + listWatchHelp("overview"),
		Args:  cobra.NoArgs,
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
				fetch := func(ctx context.Context) (service.StatusView, error) {
					return a.svc.Status(ctx, initiativeID, service.ListOptions{IncludeArchived: archived})
				}
				return runList(ctx, a, lw, scope, fetch, writeStatus)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&initiative, "initiative", "", "only this initiative")
	f.BoolVar(&archived, "archived", false, "include archived initiatives and documents, and their contents")
	lw = addListWatchFlags(cmd)
	return cmd
}

func writeStatus(w io.Writer, v service.StatusView) error {
	if len(v.Initiatives) == 0 {
		_, err := fmt.Fprintln(w, "no initiatives")
		return err
	}
	for _, i := range v.Initiatives {
		if _, err := fmt.Fprintf(w, "%s %s  (%s)\n", i.ID, i.Title, taskSummary(i.TaskCounts)); err != nil {
			return err
		}
		for _, m := range i.Milestones {
			line := fmt.Sprintf("  %s [%s] %s", m.ID, m.Status, m.Title)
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
