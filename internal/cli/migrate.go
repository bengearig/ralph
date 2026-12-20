package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/migrate"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
)

func (b *builder) migrateCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Migrate a plan from another version",
	}
	cmd.AddCommand(b.migratePocCommand())
	return cmd
}

func (b *builder) migratePocCommand() *cobra.Command {
	var from string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "poc",
		Short: "Copy the proof of concept's plan into this project",
		Long: "Copy the proof of concept's plan into this project, keeping its display IDs, statuses, times, notes,\n" +
			"documents, milestone git records, pull request records and imports.\n\n" +
			"The project must be initialised and hold no initiatives, documents or imports. The source database is\n" +
			"opened read-only. A source that holds card data is refused. The search index is not built; run \"" +
			names.Binary + " index --rebuild\" afterwards.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			src, err := migrate.Read(cmd.Context(), from)
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.migratePoc(ctx, src, dryRun)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&from, "from", "", "the proof of concept database file (required)")
	f.BoolVar(&dryRun, "dry-run", false, "read, map and check the target, then print the report without writing")
	_ = cmd.MarkFlagRequired("from")
	return cmd
}

func (a *app) migratePoc(ctx context.Context, src *migrate.Source, dryRun bool) error {
	mapping, err := migrate.Map(src, migrate.Options{
		ProjectID: a.project.Project.ID, PrimaryRepositoryID: a.project.Repository.ID,
	})
	if err != nil {
		return err
	}
	if err := a.checkRestoreTarget(ctx); err != nil {
		return err
	}
	if !dryRun {
		err := a.st.InTx(ctx, func(tx store.Store) error {
			restorer, ok := tx.(store.Restorer)
			if !ok {
				return errors.New("this store cannot restore a plan")
			}
			return restorer.RestorePlan(ctx, mapping.Snapshot)
		})
		if err != nil {
			return err
		}
	}
	report := migrate.NewReport(src, mapping, a.project.Project.Name, dryRun)
	if a.json {
		return writeJSON(a.rt.Out, report)
	}
	if err := renderMigrateReport(a.rt.Out, report); err != nil {
		return err
	}
	if dryRun {
		return nil
	}
	_, err = fmt.Fprintf(a.rt.Out, "next: run \"%s index --rebuild\" to build the search index; search finds nothing until then\n", names.Binary)
	return err
}

// checkRestoreTarget fails the way RestorePlan does when the project already holds a plan.
func (a *app) checkRestoreTarget(ctx context.Context) error {
	id := a.project.Project.ID
	initiatives, err := a.st.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: id})
	if err != nil {
		return err
	}
	documents, err := a.st.ListDocuments(ctx, store.DocumentFilter{ProjectID: id})
	if err != nil {
		return err
	}
	imports, err := a.st.ListImports(ctx, id, nil)
	if err != nil {
		return err
	}
	return store.RestoreTargetError(len(initiatives), len(documents), len(imports))
}

func renderMigrateReport(w io.Writer, r migrate.Report) error {
	if _, err := fmt.Fprintf(w, "source: %s (schema version %d)\ntarget: %s\n", r.Source, r.SchemaVersion, r.TargetProject); err != nil {
		return err
	}
	if r.DryRun {
		if _, err := fmt.Fprintln(w, "dry run: nothing was written"); err != nil {
			return err
		}
	}
	rows := make([][]string, len(r.Tables))
	for i, t := range r.Tables {
		rows[i] = []string{t.Name, fmt.Sprint(t.Source), fmt.Sprint(t.Target)}
	}
	if err := writeTable(w, []string{"TABLE", "SOURCE", "TARGET"}, rows); err != nil {
		return err
	}
	if len(r.Warnings) > 0 {
		if _, err := fmt.Fprintf(w, "warnings (%d):\n", len(r.Warnings)); err != nil {
			return err
		}
		for _, x := range r.Warnings {
			if _, err := fmt.Fprintf(w, "  %s %d: %s\n", x.Table, x.ID, x.Message); err != nil {
				return err
			}
		}
	}
	if len(r.Differences) > 0 {
		if _, err := fmt.Fprintf(w, "differences (%d):\n", len(r.Differences)); err != nil {
			return err
		}
		for _, d := range r.Differences {
			if _, err := fmt.Fprintf(w, "  %s %d %s: source %q, target %q\n", d.Table, d.ID, d.Field, d.Source, d.Target); err != nil {
				return err
			}
		}
	}
	result := "ok"
	if !r.OK {
		result = "differences found"
	}
	_, err := fmt.Fprintf(w, "result: %s\n", result)
	return err
}
