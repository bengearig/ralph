package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/plansync"
)

func (b *builder) planCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Share the plan between clones as files",
		Long: "Share the plan between clones as files that you move with git.\n" +
			"See docs/guide/systems/plan-sharing.md.",
	}
	cmd.AddCommand(b.planExportCommand(), b.planImportCommand(), b.planRebuildCommand(), b.planStatusCommand())
	return cmd
}

func (b *builder) planExportCommand() *cobra.Command {
	var opts plansync.ExportOptions
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Write the plan into the plan files",
		Long: "Write the plan into the plan directory, one file per resource, and record what was written as the\n" +
			"base for later imports. A file that holds a change the database has not imported is not replaced:\n" +
			"the export refuses and writes nothing, unless --force replaces those files with this clone's state.\n" +
			"It refuses in the same way when the files are older than the last sync, as on an older branch or\n" +
			"commit.\n\n" +
			"A connected clone writes the server's plan and records no base, as it does not import: files that\n" +
			"differ are replaced or removed, with or without --force.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.planExport(ctx, opts)
			})
		},
	}
	f := cmd.Flags()
	f.BoolVar(&opts.DryRun, "dry-run", false, "report what would change without writing")
	f.BoolVar(&opts.Force, "force", false, "replace files that hold changes the database has not imported, or are older than the last sync")
	return cmd
}

func (a *app) planExport(ctx context.Context, opts plansync.ExportOptions) error {
	dir := config.PlanDir(a.projectDir, a.cfg)
	report, err := plansync.ExportFrom(ctx, a.planFiles.PlanFiles, a.planBase, dir, opts)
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

func (b *builder) planImportCommand() *cobra.Command {
	var opts plansync.ImportOptions
	var sides []string
	cmd := &cobra.Command{
		Annotations: map[string]string{annotationNotConnected: "true"},
		Use:         "import [--take theirs|ours ID]...",
		Short:       "Merge the plan files into the database",
		Long: "Merge the plan files into the database, one field at a time, against what was last synced. It never\n" +
			"writes the files. What changed on both sides is left as a conflict while everything else is applied,\n" +
			"and the command exits 3. Settle a conflict with --take and the side and ID, as in\n" +
			"\"--take theirs T-3\", or every conflict with --all.\n\n" +
			"Files older than the last sync, as on an older branch or commit, would undo newer work, so they are\n" +
			"refused as a whole with exit 3: update the checkout, or pass --allow-stale to import them anyway.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := pairTakes(&opts, sides, args); err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.planImport(ctx, opts)
			})
		},
	}
	f := cmd.Flags()
	f.BoolVar(&opts.DryRun, "dry-run", false, "report what would change without writing")
	f.BoolVar(&opts.AllowStale, "allow-stale", false, "import files that are older than the last sync")
	f.StringArrayVar(&sides, "take", nil, "settle the conflict of the ID that follows with theirs or ours; repeats")
	f.StringVar(&opts.All, "all", "", "settle every conflict with theirs or ours")
	return cmd
}

// pairTakes reads "--take SIDE ID": a flag holds one value, so the IDs are the
// arguments, in the order of the flags.
func pairTakes(opts *plansync.ImportOptions, sides, ids []string) error {
	if len(sides) != len(ids) {
		return fmt.Errorf("%w: every --take needs a side and an ID, as in --take %s T-1", domain.ErrInvalid, plansync.TakeTheirs)
	}
	for i, side := range sides {
		switch side {
		case plansync.TakeTheirs:
			opts.TakeTheirs = append(opts.TakeTheirs, ids[i])
		case plansync.TakeOurs:
			opts.TakeOurs = append(opts.TakeOurs, ids[i])
		default:
			return fmt.Errorf("%w: cannot take %q: want %s or %s", domain.ErrInvalid, side, plansync.TakeTheirs, plansync.TakeOurs)
		}
	}
	return nil
}

func (a *app) planImport(ctx context.Context, opts plansync.ImportOptions) error {
	local, err := a.localOnly()
	if err != nil {
		return err
	}
	dir := config.PlanDir(a.projectDir, a.cfg)
	report, err := plansync.Import(ctx, local.st, local.svc, local.project.Project.ID, dir, opts)
	if err != nil {
		return err
	}
	switch {
	case a.json:
		err = writeJSON(a.rt.Out, report)
	case !report.Refused || report.DryRun:
		err = a.writePlanImport(ctx, local, report)
	}
	if err != nil {
		return err
	}
	if report.Refused {
		return planStaleRefusal(report.Stale, fmt.Sprintf(
			"run %s plan import --allow-stale to import these files anyway", names.Binary))
	}
	if report.NeedsPerson() {
		return &errs.ExitError{Code: 3}
	}
	return nil
}

func (a *app) writePlanImport(ctx context.Context, local *localBackend, r plansync.ImportReport) error {
	if err := plansync.RenderImport(a.rt.Out, r, a.displayPlanDir(r.Dir)); err != nil {
		return err
	}
	if r.Refused {
		return nil
	}
	next := plansync.NextSteps(r)
	if next == "" && !r.DryRun {
		status, err := plansync.Status(ctx, local.st, local.project.Project.ID, r.Dir)
		if err != nil {
			return err
		}
		if status.ToExport > 0 && status.ToImport == 0 && status.Diverged == 0 {
			next = fmt.Sprintf("next: %s plan export, to publish the merged plan\n", names.Binary)
		}
	}
	_, err := fmt.Fprint(a.rt.Out, next)
	return err
}

func (b *builder) planStatusCommand() *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Annotations: map[string]string{annotationNotConnected: "true"},
		Use:         "status",
		Short:       "Report how the plan files and the database differ",
		Long: "Report what is to be exported to the plan files, what is to be imported from them, and what changed\n" +
			"on both sides since the last sync, or that the files are older than it. It writes nothing. With\n" +
			"--check it exits 3 unless everything is in sync and the plan directory holds a plan.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.planStatus(ctx, check)
			})
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "exit 3 when the plan files and the database are not in sync")
	return cmd
}

func (a *app) planStatus(ctx context.Context, check bool) error {
	local, err := a.localOnly()
	if err != nil {
		return err
	}
	report, err := plansync.Status(ctx, local.st, local.project.Project.ID, config.PlanDir(a.projectDir, a.cfg))
	if err != nil {
		return err
	}
	if a.json {
		err = writeJSON(a.rt.Out, report)
	} else {
		err = a.writePlanStatus(report)
	}
	if err != nil {
		return err
	}
	if check && (!report.Exists || !report.InSync) {
		return &errs.ExitError{Code: 3}
	}
	return nil
}

// planDifferences renders the totals of a plan that is not in sync.
func planDifferences(toExport, toImport, diverged int) string {
	return fmt.Sprintf("%d to export, %d to import, %d diverged", toExport, toImport, diverged)
}

func (a *app) writePlanStatus(r plansync.StatusReport) error {
	var b strings.Builder
	switch {
	case len(r.Stale) > 0:
		a.writeStalePlanStatus(&b, r)
	case !r.Exists:
		fmt.Fprintf(&b, "no plan files: run %s plan export\n", names.Binary)
	case r.InSync:
		fmt.Fprintf(&b, "plan files in %s: in sync\n", a.displayPlanDir(r.Dir))
	default:
		fmt.Fprintf(&b, "plan files in %s: %s\n", a.displayPlanDir(r.Dir), planDifferences(r.ToExport, r.ToImport, r.Diverged))
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		for _, i := range r.Items {
			cells := []string{"  " + string(i.Direction), string(i.Kind), cmp.Or(i.Title, "-"), cmp.Or(i.Path, "-")}
			if err := writeTabbed(tw, cells); err != nil {
				return err
			}
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		// Import comes first: an export is refused while the files hold changes.
		if r.ToImport > 0 {
			fmt.Fprintf(&b, "run: %s plan import\n", names.Binary)
		}
		if r.Diverged > 0 {
			fmt.Fprintf(&b, "run: %s plan import and settle the conflicts\n", names.Binary)
		}
		if r.ToExport > 0 {
			fmt.Fprintf(&b, "run: %s plan export\n", names.Binary)
		}
	}
	_, err := fmt.Fprint(a.rt.Out, b.String())
	return err
}

// writeStalePlanStatus lists what differs without the directions, which would
// advise undoing newer work.
func (a *app) writeStalePlanStatus(b *strings.Builder, r plansync.StatusReport) {
	override := fmt.Sprintf("override with %s plan export --force to keep the database", names.Binary)
	if r.Exists {
		override += fmt.Sprintf(", or %s plan import --allow-stale to take the files", names.Binary)
	}
	fmt.Fprintf(b, "plan files in %s: stale\n%s\n", a.displayPlanDir(r.Dir), plansync.StaleNotice(r.Stale, override))
	b.WriteString("differing:\n")
	for _, i := range r.Items {
		fmt.Fprintf(b, "  %s %s (%s)\n", i.Kind, cmp.Or(i.Title, "-"), cmp.Or(i.Path, "-"))
	}
}

func (b *builder) planRebuildCommand() *cobra.Command {
	var opts plansync.RebuildOptions
	cmd := &cobra.Command{
		Annotations: map[string]string{annotationNotConnected: "true"},
		Use:         "rebuild",
		Short:       "Load the plan files into an empty database",
		Long: "Load the plan files into this project, which must hold no plan, keeping the display IDs the ID files\n" +
			"record. Bind any non-primary repository the plan uses first. A slug that two files share gets a suffix,\n" +
			"with a warning, and files whose dependencies form a cycle are refused. The load is compared with the\n" +
			"files and rolled back when they differ. The search index is not built; run \"" + names.Binary + " index --rebuild\"\n" +
			"afterwards.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.planRebuild(ctx, opts)
			})
		},
	}
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "read and check the files and the target without writing")
	return cmd
}

func (a *app) planRebuild(ctx context.Context, opts plansync.RebuildOptions) error {
	local, err := a.localOnly()
	if err != nil {
		return err
	}
	dir := config.PlanDir(a.projectDir, a.cfg)
	report, err := plansync.Rebuild(ctx, local.st, local.project.Project.ID, local.project.Repository.ID, dir, opts)
	if err != nil {
		return err
	}
	if a.json {
		err = writeJSON(a.rt.Out, report)
	} else {
		err = a.writePlanRebuild(report)
	}
	if err != nil {
		return err
	}
	if !report.OK {
		return errors.New("verification failed: the target was not changed")
	}
	return nil
}

func (a *app) writePlanRebuild(r plansync.RebuildReport) error {
	var b strings.Builder
	fmt.Fprintf(&b, "plan files: %s\n", a.displayPlanDir(r.Dir))
	if r.DryRun {
		b.WriteString("dry run: nothing was written\n")
	}
	var rows [][]string
	for _, k := range planfile.Kinds() {
		if n, ok := r.Counts[k]; ok {
			rows = append(rows, []string{string(k), strconv.Itoa(n)})
		}
	}
	if err := writeTable(&b, []string{"KIND", "COUNT"}, rows); err != nil {
		return err
	}
	if len(r.Warnings) > 0 {
		fmt.Fprintf(&b, "warnings (%d):\n", len(r.Warnings))
		for _, w := range r.Warnings {
			fmt.Fprintf(&b, "  %s\n", w)
		}
	}
	if len(r.Differences) > 0 {
		fmt.Fprintf(&b, "differences (%d):\n", len(r.Differences))
		for _, d := range r.Differences {
			fmt.Fprintf(&b, "  %s: %s\n", d.Path, d.Reason)
		}
	}
	if r.OK && !r.DryRun {
		fmt.Fprintf(&b, "next: run \"%s index --rebuild\" to build the search index; search finds nothing until then\n", names.Binary)
	}
	_, err := fmt.Fprint(a.rt.Out, b.String())
	return err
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
	if !r.DryRun && (r.CounterWritten || r.Added.Count+r.Changed.Count+r.Removed.Count > 0) {
		b.WriteString("next: commit the plan files\n")
	}
	_, err := fmt.Fprint(a.rt.Out, b.String())
	return err
}

func planStaleRefusal(stale []plansync.StaleStore, override string) error {
	return fmt.Errorf("%w: %s", errs.ErrNeedsHuman, plansync.StaleNotice(stale, override))
}

func planExportRefusal(r plansync.ExportReport) error {
	if len(r.Stale) > 0 {
		return planStaleRefusal(r.Stale, fmt.Sprintf(
			"run %s plan export --force to replace them with this clone's state", names.Binary))
	}
	var b strings.Builder
	b.WriteString("the plan files hold changes the database has not imported:")
	for _, u := range r.Unimported {
		fmt.Fprintf(&b, "\n  %s (%s)", u.Path, u.Reason)
	}
	fmt.Fprintf(&b, "\nrun: %s plan import first (or --force to replace them with this clone's state)", names.Binary)
	return fmt.Errorf("%w: %s", errs.ErrNeedsHuman, b.String())
}
