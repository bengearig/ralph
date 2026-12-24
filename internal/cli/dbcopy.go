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
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/storeopen"
	"github.com/bengearig/ralph/internal/taskmanager"
)

func (b *builder) dbCopyCommand() *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "copy",
		Short: "Copy the SQLite database into Postgres",
		Long: "Copy the whole SQLite database at storage.path into the Postgres database whose URL is in the variable\n" +
			"that storage.postgres.url_env names, whatever storage.driver says. Every project is copied with its slug,\n" +
			"and IDs, stable IDs and times are kept.\n\n" +
			"The Postgres database must be migrated (run \"" + names.Binary + " db migrate\" with storage.driver postgres) and hold\n" +
			"no project or other data. The copy is verified before it is committed, and nothing is copied if anything\n" +
			"differs. The SQLite database is not changed, beyond the upgrade that opening it can apply, and no\n" +
			"configuration is edited. Events, delivery state, the plan sync base, the search index, milestone claims\n" +
			"and unfinished card jobs are left behind.\n\n" +
			"When the source is a server's database, stop \"" + names.Binary + " serve\" first: writes made during the copy are not\n" +
			"carried. The copy is refused while a loop holds the lock. Inside a project, its settings apply.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.dbCopy(cmd, dryRun)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "read and check both databases, then print the report without writing")
	return cmd
}

type dbCopyProject struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type dbCopyResult struct {
	DryRun             bool                       `json:"dry_run"`
	Source             string                     `json:"source"`
	Projects           []dbCopyProject            `json:"projects"`
	Counts             []store.TableCount         `json:"counts"`
	LeftBehind         []string                   `json:"left_behind"`
	UnfinishedCardJobs int                        `json:"unfinished_card_jobs"`
	Differences        []store.DatabaseDifference `json:"differences"`
	NextSteps          []string                   `json:"next_steps"`
}

func (b *builder) dbCopy(cmd *cobra.Command, dryRun bool) (err error) {
	ctx := cmd.Context()
	asJSON, err := cmd.Flags().GetBool("json")
	if err != nil {
		return err
	}
	loaded, baseDir, err := b.loadOptionalProject(cmd)
	if err != nil {
		return err
	}
	from, to := *loaded.Config, *loaded.Config
	from.Storage.Driver = config.StorageDriverSQLite
	to.Storage.Driver = config.StorageDriverPostgres

	path := config.StoragePath(baseDir, &from)
	// Opening a missing database would create an empty one.
	switch info, err := os.Stat(path); {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("no SQLite database at %s: set storage.path to the database to copy", path)
	case err != nil:
		return fmt.Errorf("the SQLite database: %w", err)
	case info.IsDir():
		return fmt.Errorf("storage.path: %s is a directory, not a SQLite database", path)
	}

	release, err := holdLoopLock(config.LoopLockPath(baseDir, &from), dryRun)
	if err != nil {
		return fmt.Errorf("cannot copy the database: %w", err)
	}
	defer func() { err = errors.Join(err, release()) }()

	target, err := storeopen.Open(ctx, b.rt.openOptions(baseDir, &to))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, target.Close()) }()
	source, err := storeopen.Open(ctx, b.rt.openOptions(baseDir, &from))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, source.Close()) }()

	snapshot, unfinished, err := readCopySource(ctx, source)
	if err != nil {
		return err
	}
	res := newDBCopyResult(path, dryRun, snapshot, unfinished)
	if dryRun {
		restorer, err := asCopyTarget(target)
		if err != nil {
			return err
		}
		if err := restorer.CheckDatabaseRestore(ctx, snapshot); err != nil {
			return err
		}
	} else {
		err := copyDatabase(ctx, target, snapshot, &res)
		if errors.Is(err, errVerificationFailed) {
			res.NextSteps = []string{}
			return errors.Join(b.writeDBCopy(res, asJSON), errors.New("verification failed: the target was not changed"))
		}
		if err != nil {
			return err
		}
	}
	return b.writeDBCopy(res, asJSON)
}

// holdLoopLock keeps a loop from starting until release is called. A dry run
// only looks, as taking the lock creates its file.
func holdLoopLock(path string, dryRun bool) (release func() error, err error) {
	if !dryRun {
		lock, err := looplock.Acquire(path, "db copy")
		if err != nil {
			return nil, err
		}
		return lock.Release, nil
	}
	_, held, err := looplock.Probe(path)
	if err != nil {
		return nil, err
	}
	if held {
		return nil, looplock.ErrLoopRunning
	}
	return func() error { return nil }, nil
}

// readCopySource reads the source and counts the card jobs a copy leaves
// behind, both at one point in time.
func readCopySource(ctx context.Context, source store.Store) (d store.DatabaseSnapshot, unfinished int, err error) {
	err = source.InTx(ctx, func(tx store.Store) error {
		var err error
		if d, err = store.ReadDatabase(ctx, tx); err != nil {
			return err
		}
		for _, p := range d.Projects {
			jobs, err := tx.ListCardJobs(ctx, p.ID, taskmanager.JobFilter{})
			if err != nil {
				return err
			}
			for _, j := range jobs {
				if j.State == taskmanager.JobQueued || j.State == taskmanager.JobRunning {
					unfinished++
				}
			}
		}
		return nil
	})
	return d, unfinished, err
}

func asCopyTarget(st store.Store) (store.Restorer, error) {
	restorer, ok := st.(store.Restorer)
	if !ok {
		return nil, errors.New("this store cannot restore a database")
	}
	return restorer, nil
}

// copyDatabase restores the snapshot and verifies it in one transaction, which
// errVerificationFailed rolls back, leaving the differences in res.
func copyDatabase(ctx context.Context, target store.Store, snapshot store.DatabaseSnapshot, res *dbCopyResult) error {
	return target.InTx(ctx, func(tx store.Store) error {
		restorer, err := asCopyTarget(tx)
		if err != nil {
			return err
		}
		if err := restorer.RestoreDatabase(ctx, snapshot); err != nil {
			return err
		}
		got, err := store.ReadDatabase(ctx, tx)
		if err != nil {
			return fmt.Errorf("verifying the copy: %w", err)
		}
		if res.Differences = store.DiffDatabases(snapshot, got); len(res.Differences) > 0 {
			return errVerificationFailed
		}
		return nil
	})
}

func newDBCopyResult(path string, dryRun bool, d store.DatabaseSnapshot, unfinished int) dbCopyResult {
	res := dbCopyResult{
		DryRun:             dryRun,
		Source:             path,
		Projects:           []dbCopyProject{},
		Counts:             d.Counts(),
		LeftBehind:         store.LeftBehindTables,
		UnfinishedCardJobs: unfinished,
		Differences:        []store.DatabaseDifference{},
		NextSteps:          []string{},
	}
	slugs := make([]string, len(d.Projects))
	for i, p := range d.Projects {
		slugs[i] = p.Slug
		res.Projects = append(res.Projects, dbCopyProject{Slug: p.Slug, Name: p.Name})
	}
	if dryRun {
		return res
	}
	res.NextSteps = append(res.NextSteps, "set storage.driver to "+config.StorageDriverPostgres)
	switch len(slugs) {
	case 0:
		return res
	case 1:
		res.NextSteps = append(res.NextSteps, "set storage.postgres.project to "+slugs[0])
	default:
		res.NextSteps = append(res.NextSteps,
			"set storage.postgres.project in each checkout to the slug of its project: "+strings.Join(slugs, ", "))
	}
	res.NextSteps = append(res.NextSteps, fmt.Sprintf(
		"run \"%[1]s index --rebuild\" (for a server, \"%[1]s server reindex --all\"); search finds nothing until then",
		names.Binary))
	return res
}

func (b *builder) writeDBCopy(r dbCopyResult, asJSON bool) error {
	if asJSON {
		return writeJSON(b.rt.Out, r)
	}
	return renderDBCopy(b.rt.Out, r)
}

func renderDBCopy(w io.Writer, r dbCopyResult) error {
	var head strings.Builder
	fmt.Fprintf(&head, "source: %s\n", r.Source)
	if r.DryRun {
		head.WriteString("dry run: nothing was written\n")
	}
	for _, p := range r.Projects {
		fmt.Fprintf(&head, "project: %s (%s)\n", p.Slug, p.Name)
	}
	if _, err := io.WriteString(w, head.String()); err != nil {
		return err
	}
	rows := make([][]string, len(r.Counts))
	for i, c := range r.Counts {
		rows[i] = []string{c.Table, fmt.Sprint(c.Rows)}
	}
	if err := writeTable(w, []string{"TABLE", "ROWS"}, rows); err != nil {
		return err
	}
	var tail strings.Builder
	fmt.Fprintf(&tail, "left behind: %s\nunfinished card jobs left behind: %d\n",
		strings.Join(r.LeftBehind, ", "), r.UnfinishedCardJobs)
	if len(r.Differences) > 0 {
		fmt.Fprintf(&tail, "differences (%d):\n", len(r.Differences))
		for _, d := range r.Differences {
			row := d.Table
			if d.Row != "" {
				row += " " + d.Row
			}
			fmt.Fprintf(&tail, "  %s: %s\n", row, d.Problem)
		}
	}
	for _, step := range r.NextSteps {
		fmt.Fprintf(&tail, "next: %s\n", step)
	}
	_, err := io.WriteString(w, tail.String())
	return err
}
