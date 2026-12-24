package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/migrate"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/storecheck"
)

func (b *builder) migrateCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Migrate a plan from another version",
	}
	cmd.AddCommand(b.migratePocCommand(), b.migrateVerifyCommand())
	return cmd
}

func (b *builder) migratePocCommand() *cobra.Command {
	var from string
	var dryRun bool
	cmd := &cobra.Command{
		Annotations: map[string]string{annotationNotConnected: "true"},
		Use:         "poc",
		Short:       "Copy the proof of concept's plan into this project",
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
	local, err := a.localOnly()
	if err != nil {
		return err
	}
	if err := a.application.CheckProjectWritable(ctx); err != nil {
		return err
	}
	mapping, err := migrate.Map(src, migrate.Options{
		ProjectID: local.project.Project.ID, PrimaryRepositoryID: local.project.Repository.ID,
	})
	if err != nil {
		return err
	}
	if err := store.CheckRestoreTarget(ctx, local.st, local.project.Project.ID); err != nil {
		return err
	}
	if err := store.CheckSnapshotMeta(ctx, local.st, mapping.Snapshot); err != nil {
		return err
	}
	report := migrate.NewReport(src, mapping, local.project.Project.Name, dryRun)
	// Returned only after the report: the migration is committed by then.
	var recordErr error
	if !dryRun {
		err := local.st.InTx(ctx, func(tx store.Store) error {
			// Again, as it may have been archived since.
			if err := projectWritable(ctx, tx, local.project.Project.ID); err != nil {
				return err
			}
			restorer, ok := tx.(store.Restorer)
			if !ok {
				return errors.New("this store cannot restore a plan")
			}
			if err := restorer.RestorePlan(ctx, mapping.Snapshot); err != nil {
				return err
			}
			var err error
			if report, err = migrate.Verify(ctx, tx, src, local.project.Project.ID); err != nil {
				return err
			}
			if !report.OK {
				return errVerificationFailed
			}
			return nil
		})
		if err != nil && !errors.Is(err, errVerificationFailed) {
			return err
		}
		if err != nil {
			if werr := a.writeMigrateReport(report); werr != nil {
				return werr
			}
			return errors.New("verification failed: the target was not changed")
		}
		recordErr = a.recordStoreID(ctx, local.st)
	}
	if err := a.writeMigrateReport(report); err != nil {
		return errors.Join(err, recordErr)
	}
	if dryRun || a.json {
		return recordErr
	}
	_, err = fmt.Fprintf(a.rt.Out, "next: run \"%s index --rebuild\" to build the search index; search finds nothing until then\n", names.Binary)
	return errors.Join(err, recordErr)
}

// recordStoreID updates the checkout's record after a migration replaced the
// database's identifier.
func (a *app) recordStoreID(ctx context.Context, st store.Store) error {
	stateDir := filepath.Join(a.projectDir, names.ProjectDir)
	id, err := store.StoreID(ctx, st)
	if err == nil {
		err = storecheck.Record(stateDir, id)
	}
	if err != nil {
		return fmt.Errorf("the plan was migrated, but its store identifier was not recorded; delete %s before the next command: %w",
			storecheck.Path(stateDir), err)
	}
	return nil
}

var errVerificationFailed = errors.New("verification failed")

func (a *app) writeMigrateReport(r migrate.Report) error {
	if a.json {
		return writeJSON(a.rt.Out, r)
	}
	return renderMigrateReport(a.rt.Out, r)
}

func (b *builder) migrateVerifyCommand() *cobra.Command {
	var from string
	cmd := &cobra.Command{
		Annotations: map[string]string{annotationNotConnected: "true"},
		Use:         "verify",
		Short:       "Compare the proof of concept's plan with this project",
		Long: "Compare the proof of concept's plan with this project, field by field, and print the differences. It\n" +
			"writes nothing and exits with an error when the plans differ; edits made in this project after the\n" +
			"migration show up as differences. A source that holds card data is refused.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			src, err := migrate.Read(cmd.Context(), from)
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				local, err := a.localOnly()
				if err != nil {
					return err
				}
				report, err := migrate.Verify(ctx, local.st, src, local.project.Project.ID)
				if err != nil {
					return err
				}
				if err := a.writeMigrateReport(report); err != nil {
					return err
				}
				if !report.OK {
					return errors.New("verification failed: the target differs from the source")
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "the proof of concept database file (required)")
	_ = cmd.MarkFlagRequired("from")
	return cmd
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

func projectWritable(ctx context.Context, st store.Store, projectID int64) error {
	p, err := st.GetProject(ctx, projectID)
	if err != nil {
		return err
	}
	return service.ProjectWritable(p)
}
