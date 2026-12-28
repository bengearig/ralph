package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	_ "github.com/bengearig/ralph/internal/harness/claudecode" // registers the claude_code installer
	"github.com/bengearig/ralph/internal/integration"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/storeopen"
)

const (
	actionCreated   = "created"
	actionUpdated   = "updated"
	actionUnchanged = "unchanged"
	dryRunPrefix    = "would be "
	ignoredNote     = "ignored by init.ignore"
)

// initRow is one reported step of init.
type initRow struct {
	Path   string `json:"path"`
	Action string `json:"action"`
	Note   string `json:"note,omitempty"`
}

// initOptions are the flags of init.
type initOptions struct {
	force, dryRun, noHarness bool
	ralphCommand             string
}

func (b *builder) initCommand() *cobra.Command {
	var opts initOptions
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up " + names.Binary + " in a directory",
		Long: "Creates " + names.ProjectDir + "/ with a commented config.yaml and the database, ignores the\n" +
			"database, loop transcripts and loop lock in .gitignore, and wires the configured agent harness into\n" +
			"the project (--no-harness skips that). Safe to rerun; an existing config.yaml is never overwritten,\n" +
			"and customized integration files are left alone unless --force is given. Paths in init.ignore are\n" +
			"never touched. With --dry-run nothing is written and the table says what would happen. A database\n" +
			"on a network or virtual file system is refused unless storage.allow_unsafe_path is true.\n\n" +
			"With storage.driver postgres there is no database file: storage.postgres.project names the\n" +
			"checkout's project, which is created in the database when it is missing. The database must have\n" +
			"been prepared with " + names.Binary + " db migrate.\n\n" +
			"In a connected clone (remote.url is set, see " + names.Binary + " connect) no database is made or opened, the\n" +
			"files of this clone are ignored in .gitignore instead.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := cmd.Flags().GetString("project-dir")
			if err != nil {
				return err
			}
			if dir == "" {
				dir = b.rt.WorkDir
			}
			if dir, err = filepath.Abs(dir); err != nil {
				return err
			}
			asJSON, err := cmd.Flags().GetBool("json")
			if err != nil {
				return err
			}
			rows, err := runInit(cmd.Context(), b.rt, cmd, dir, opts)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(b.rt.Out, rows)
			}
			return writeInitRows(b.rt.Out, rows)
		},
	}
	cmd.Flags().BoolVar(&opts.dryRun, "dry-run", false, "show what would change without writing anything")
	cmd.Flags().BoolVar(&opts.force, "force", false, "replace customized integration files; config.yaml is kept")
	cmd.Flags().BoolVar(&opts.noHarness, "no-harness", false, "skip wiring the agent harness into the project")
	cmd.Flags().StringVar(&opts.ralphCommand, "ralph-command", names.Binary,
		"command the harness runs to start the MCP server; use an absolute path if it is not on PATH")
	return cmd
}

func writeInitRows(w io.Writer, rows []initRow) error {
	headers := []string{"PATH", "ACTION"}
	withNote := slices.ContainsFunc(rows, func(r initRow) bool { return r.Note != "" })
	if withNote {
		headers = append(headers, "NOTE")
	}
	table := make([][]string, len(rows))
	for i, r := range rows {
		table[i] = []string{r.Path, r.Action}
		if withNote {
			table[i] = append(table[i], r.Note)
		}
	}
	return writeTable(w, headers, table)
}

func runInit(ctx context.Context, rt Runtime, cmd *cobra.Command, dir string, o initOptions) ([]initRow, error) {
	force, dryRun := o.force, o.dryRun
	label := func(action string) string {
		if dryRun {
			return dryRunPrefix + action
		}
		return action
	}
	var rows []initRow

	stateDir := filepath.Join(dir, names.ProjectDir)
	action, err := initDir(stateDir, dryRun)
	if err != nil {
		return nil, err
	}
	rows = append(rows, initRow{Path: names.ProjectDir + "/", Action: label(action)})

	cfgPath := config.ProjectPath(dir)
	cfgRow := initRow{Path: relPath(dir, cfgPath)}
	// Loaded before the file is created: the template sets nothing.
	loaded, err := loadConfig(rt, dir, cmd.Flags())
	if err != nil {
		return nil, err
	}
	ignored := func(path string) bool {
		return slices.Contains(loaded.Config.Init.Ignore, filepath.ToSlash(path))
	}
	if ignored(cfgRow.Path) {
		cfgRow.Action, cfgRow.Note = label(actionUnchanged), ignoredNote
	} else {
		action, edited, err := initConfigFile(cfgPath, dryRun)
		if err != nil {
			return nil, err
		}
		cfgRow.Action = label(action)
		switch {
		case !force || !edited:
		case connected(loaded.Config):
			cfgRow.Note = "kept: it holds the connection to the server"
		default:
			cfgRow.Note = "kept: --force replaces only integration files"
		}
	}
	rows = append(rows, cfgRow)

	// A connected clone has no database.
	if !connected(loaded.Config) {
		storeOpts := rt.openOptions(dir, loaded.Config)
		// After the config file, so a refused user has somewhere to set the override.
		if err := storeopen.Check(storeOpts); err != nil {
			return nil, err
		}
		if err := requireProjectSetting(loaded.Config); err != nil {
			return nil, err
		}
		action, err = initDatabase(ctx, storeOpts, loaded.Config.ProjectName(dir), dryRun)
		if err != nil {
			return nil, err
		}
		// A Postgres store has no database file to report.
		if loaded.Config.Storage.Driver == config.StorageDriverSQLite {
			rows = append(rows, initRow{Path: relPath(dir, config.StoragePath(dir, loaded.Config)), Action: label(action)})
		}
	}

	ignorePath := filepath.Join(dir, integration.GitignoreFile)
	giRow := initRow{Path: relPath(dir, ignorePath)}
	if ignored(giRow.Path) {
		giRow.Action, giRow.Note = label(actionUnchanged), ignoredNote
	} else {
		lines := integration.IgnoreLines(connected(loaded.Config))
		if action, err = integration.AppendIgnore(ignorePath, dryRun, lines...); err != nil {
			return nil, err
		}
		giRow.Action = label(action)
	}
	rows = append(rows, giRow)
	if o.noHarness {
		return rows, nil
	}

	inst, err := harness.NewInstaller(loaded.Config.Harness.Default, loaded.Config)
	if err != nil {
		return nil, err
	}
	changes, err := inst.Install(dir, harness.InstallOptions{
		RalphCommand: o.ralphCommand,
		Force:        force,
		DryRun:       dryRun,
		Ignore:       loaded.Config.Init.Ignore,
	})
	for _, c := range changes {
		action := label(c.Action)
		if c.Action == harness.Skipped {
			action = c.Action
		}
		rows = append(rows, initRow{Path: c.Path, Action: action, Note: c.Note})
	}
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func relPath(dir, path string) string {
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return rel
}

func initDir(path string, dryRun bool) (string, error) {
	info, err := os.Stat(path)
	switch {
	case err == nil && info.IsDir():
		return actionUnchanged, nil
	case err == nil:
		return "", fmt.Errorf("%s exists and is not a directory", path)
	case !errors.Is(err, fs.ErrNotExist):
		return "", err
	}
	if !dryRun {
		if err := os.MkdirAll(path, 0o755); err != nil {
			return "", err
		}
	}
	return actionCreated, nil
}

// initConfigFile creates a missing config file from the template and never
// rewrites one. edited reports an existing file that differs from the template.
func initConfigFile(path string, dryRun bool) (action string, edited bool, err error) {
	want := config.Template()
	have, err := os.ReadFile(path)
	switch {
	case err == nil:
		return actionUnchanged, !bytes.Equal(have, want), nil
	case !errors.Is(err, fs.ErrNotExist):
		return "", false, err
	}
	if !dryRun {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", false, err
		}
		if err := os.WriteFile(path, want, 0o644); err != nil {
			return "", false, err
		}
	}
	return actionCreated, false, nil
}

// initDatabase opens the store, unless dryRun, and gives it its project. The
// action says what happens to a SQLite database file.
func initDatabase(ctx context.Context, o storeopen.Options, project string, dryRun bool) (string, error) {
	action := actionUnchanged
	if o.Config.Storage.Driver == config.StorageDriverSQLite {
		if _, err := os.Stat(config.StoragePath(o.BaseDir, o.Config)); errors.Is(err, fs.ErrNotExist) {
			action = actionCreated
		} else if err != nil {
			return "", err
		}
	}
	if dryRun {
		return action, nil
	}
	st, err := storeopen.Open(ctx, o)
	if err != nil {
		return "", err
	}
	if o.Config.Storage.Driver == config.StorageDriverPostgres {
		_, err = store.EnsureProject(ctx, st, o.Config.Storage.Postgres.Project, project)
	} else {
		_, err = store.EnsureImplicitProject(ctx, st, project)
	}
	if err != nil {
		return "", errors.Join(err, st.Close())
	}
	if err := st.Close(); err != nil {
		return "", err
	}
	return action, nil
}
