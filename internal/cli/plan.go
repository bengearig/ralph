package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/plansync"
)

func (b *builder) planCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Share the plan between clones as files",
	}
	cmd.AddCommand(b.planExportCommand())
	return cmd
}

func (b *builder) planExportCommand() *cobra.Command {
	var opts plansync.ExportOptions
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Write the plan into the plan files",
		Long: "Write the plan into the plan directory, one file per resource, and record what was written as the\n" +
			"base for later imports. A file that holds a change the database has not imported is not replaced:\n" +
			"the export refuses and writes nothing, unless --force replaces those files with this clone's state.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.planExport(ctx, opts)
			})
		},
	}
	f := cmd.Flags()
	f.BoolVar(&opts.DryRun, "dry-run", false, "report what would change without writing")
	f.BoolVar(&opts.Force, "force", false, "replace files that hold changes the database has not imported")
	return cmd
}

func (a *app) planExport(ctx context.Context, opts plansync.ExportOptions) error {
	dir := config.PlanDir(a.projectDir, a.cfg)
	report, err := plansync.Export(ctx, a.st, a.project.Project.ID, dir, opts)
	if err != nil {
		return err
	}
	if a.json {
		if err := writeJSON(a.rt.Out, report); err != nil {
			return err
		}
	} else if !report.Refused {
		if err := a.writePlanExport(report); err != nil {
			return err
		}
	}
	if report.Refused {
		return planExportRefusal(report)
	}
	return nil
}

func (a *app) displayPlanDir(dir string) string {
	if rel, err := filepath.Rel(a.projectDir, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return dir
}

func (a *app) writePlanExport(r plansync.ExportReport) error {
	head, total := "exported", r.Added.Count+r.Changed.Count+r.Unchanged.Count
	labels := [3]string{"added", "changed", "removed"}
	if r.DryRun {
		head, labels = "would export", [3]string{"would add", "would change", "would remove"}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d files to %s (%d added, %d changed, %d removed, %d unchanged)\n",
		head, total, a.displayPlanDir(r.Dir), r.Added.Count, r.Changed.Count, r.Removed.Count, r.Unchanged.Count)
	for i, set := range []plansync.ExportSet{r.Added, r.Changed, r.Removed} {
		for _, p := range set.Paths() {
			fmt.Fprintf(&b, "  %s %s\n", labels[i], p)
		}
	}
	if !r.DryRun && r.Added.Count+r.Changed.Count+r.Removed.Count > 0 {
		b.WriteString("next: commit the plan files\n")
	}
	_, err := fmt.Fprint(a.rt.Out, b.String())
	return err
}

func planExportRefusal(r plansync.ExportReport) error {
	var b strings.Builder
	b.WriteString("the plan files hold changes the database has not imported:")
	for _, u := range r.Unimported {
		fmt.Fprintf(&b, "\n  %s (%s)", u.Path, u.Reason)
	}
	fmt.Fprintf(&b, "\nrun: %s plan import first (or --force to replace them with this clone's state)", names.Binary)
	return fmt.Errorf("%w: %s", errs.ErrNeedsHuman, b.String())
}
