package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres"
	"github.com/bengearig/ralph/internal/storeopen"
)

func (b *builder) dbCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "db",
		Short: "Administer a Postgres database",
	}
	cmd.AddCommand(b.dbMigrateCommand(), b.dbCopyCommand())
	return cmd
}

func (b *builder) dbMigrateCommand() *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Create or upgrade the Postgres database",
		Long: "Create or upgrade the Postgres database that the settings select: install the vector extension when it\n" +
			"is missing, apply the pending schema migrations, create a vector index for each length in\n" +
			"storage.postgres.vector_dimensions and drop " + names.Binary + "'s indexes for lengths no longer listed. Running\n" +
			"it again changes nothing. Writes wait while the database is being changed, and fail if that takes\n" +
			"more than a few seconds.\n\n" +
			"storage.driver must be postgres; a SQLite database is upgraded when " + names.Binary + " opens it. No project is\n" +
			"needed; inside one, its settings apply.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.dbMigrate(cmd, dryRun)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "report what would change without changing anything")
	return cmd
}

type dbMigrateResult struct {
	DryRun  bool     `json:"dry_run"`
	Applied []string `json:"applied"`
	Created []string `json:"created"`
	Dropped []string `json:"dropped"`
}

func (b *builder) dbMigrate(cmd *cobra.Command, dryRun bool) error {
	flags := cmd.Flags()
	asJSON, err := flags.GetBool("json")
	if err != nil {
		return err
	}
	loaded, baseDir, err := b.loadOptionalProject(cmd)
	if err != nil {
		return err
	}
	cfg := loaded.Config
	if cfg.Storage.Driver != config.StorageDriverPostgres {
		return fmt.Errorf("%s needs storage.driver %s; a SQLite database upgrades itself when %s opens it",
			cmd.CommandPath(), config.StorageDriverPostgres, names.Binary)
	}
	url, err := storeopen.PostgresURL(b.rt.openOptions(baseDir, cfg))
	if err != nil {
		return err
	}
	changes, err := postgres.Upgrade(cmd.Context(), url, cfg.Storage.Postgres.VectorDimensions, dryRun)
	// What was committed before an error is still reported.
	if err != nil && len(changes.Applied) == 0 {
		return err
	}
	res := dbMigrateResult{
		DryRun:  dryRun,
		Applied: append([]string{}, changes.Applied...),
		Created: append([]string{}, changes.Created...),
		Dropped: append([]string{}, changes.Dropped...),
	}
	if asJSON {
		return errors.Join(err, writeJSON(b.rt.Out, res))
	}
	return errors.Join(err, writeDBMigrate(b.rt.Out, res))
}

// loadOptionalProject loads the settings, with those of the project when run
// inside one, and returns the directory relative paths start from.
func (b *builder) loadOptionalProject(cmd *cobra.Command) (*config.Loaded, string, error) {
	flagDir, err := cmd.Flags().GetString("project-dir")
	if err != nil {
		return nil, "", err
	}
	baseDir, projectFile := b.rt.WorkDir, ""
	switch dir, err := findProjectDir(b.rt, flagDir); {
	case err == nil:
		baseDir, projectFile = dir, config.ProjectPath(dir)
	case !errors.Is(err, store.ErrNotFound):
		return nil, "", err
	}
	loaded, err := loadLayers(b.rt, projectFile, cmd.Flags())
	if err != nil {
		return nil, "", err
	}
	return loaded, baseDir, nil
}

func writeDBMigrate(w io.Writer, r dbMigrateResult) error {
	applied, created, dropped := "applied", "created", "dropped"
	if r.DryRun {
		applied, created, dropped = "would apply", "would create", "would drop"
	}
	var lines []string
	for _, group := range []struct {
		what  string
		names []string
	}{
		{applied + " migration", r.Applied},
		{dropped + " index", r.Dropped},
		{created + " index", r.Created},
	} {
		for _, name := range group.names {
			lines = append(lines, group.what+" "+name)
		}
	}
	if len(lines) == 0 {
		lines = []string{"the database is up to date"}
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}
