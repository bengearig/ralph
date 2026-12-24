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

// ignoreLine keeps the database and its WAL files out of git.
var ignoreLine = "/" + names.ProjectDir + "/ralph.db*"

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
			"database in .gitignore, and wires the configured agent harness into the project (--no-harness skips\n" +
			"that). Safe to rerun; existing config.yaml and integration files are left alone unless --force is\n" +
			"given. Paths in init.ignore are never touched. With --dry-run nothing is written and the table says\n" +
			"what would happen. A database on a network or virtual file system is refused unless\n" +
			"storage.allow_unsafe_path is true.\n\n" +
			"With storage.driver postgres there is no database file: storage.postgres.project names the\n" +
			"checkout's project, which is created in the database when it is missing. The database must have\n" +
			"been prepared with " + names.Binary + " db migrate.\n\n" +
			"In a connected clone (remote.url is set, see " + names.Binary + " connect) no database is made or opened, the\n" +
			"files of this clone are ignored in .gitignore instead, and --force keeps config.yaml.",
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
	cmd.Flags().BoolVar(&opts.force, "force", false, "overwrite an existing config.yaml and customized integration files")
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
	// The config file is read for init.ignore only after it exists, so an
	// ignore list in an existing file protects the file itself.
	existing, err := loadConfig(rt, dir, cmd.Flags())
	if err != nil {
		return nil, err
	}
	ignored := func(path string) bool {
		return slices.Contains(existing.Config.Init.Ignore, filepath.ToSlash(path))
	}
	switch {
	case ignored(cfgRow.Path):
		cfgRow.Action, cfgRow.Note = label(actionUnchanged), ignoredNote
	case force && connected(existing.Config):
		cfgRow.Action, cfgRow.Note = label(actionUnchanged), "kept: it holds the connection to the server"
	default:
		if action, err = initConfigFile(cfgPath, force, dryRun); err != nil {
			return nil, err
		}
		cfgRow.Action = label(action)
	}
	rows = append(rows, cfgRow)

	loaded, err := loadConfig(rt, dir, cmd.Flags())
	if err != nil {
		return nil, err
	}
	ignored = func(path string) bool {
		return slices.Contains(loaded.Config.Init.Ignore, filepath.ToSlash(path))
	}
	// A connected clone has no database, only files of its own to ignore.
	ignoreLines := cloneIgnoreLines
	if !connected(loaded.Config) {
		ignoreLines = []string{ignoreLine}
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

	ignorePath := filepath.Join(dir, ".gitignore")
	giRow := initRow{Path: relPath(dir, ignorePath)}
	if ignored(giRow.Path) {
		giRow.Action, giRow.Note = label(actionUnchanged), ignoredNote
	} else {
		if action, err = initGitignore(ignorePath, dryRun, ignoreLines...); err != nil {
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

func initConfigFile(path string, force, dryRun bool) (string, error) {
	want := config.Template()
	have, err := os.ReadFile(path)
	action := actionCreated
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return "", err
	case !force || bytes.Equal(have, want):
		return actionUnchanged, nil
	default:
		action = actionUpdated
	}
	if !dryRun {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, want, 0o644); err != nil {
			return "", err
		}
	}
	return action, nil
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

// initGitignore appends the lines the file at path does not have yet.
func initGitignore(path string, dryRun bool, lines ...string) (string, error) {
	have, err := os.ReadFile(path)
	action := actionUpdated
	switch {
	case errors.Is(err, fs.ErrNotExist):
		action = actionCreated
	case err != nil:
		return "", err
	}
	present := map[string]bool{}
	for _, line := range strings.Split(string(have), "\n") {
		present[strings.TrimSpace(line)] = true
	}
	var add string
	for _, line := range lines {
		if !present[line] {
			add += line + "\n"
		}
	}
	if add == "" {
		return actionUnchanged, nil
	}
	if !dryRun {
		if len(have) > 0 && !bytes.HasSuffix(have, []byte("\n")) {
			add = "\n" + add
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return "", err
		}
		if _, err := f.WriteString(add); err != nil {
			return "", errors.Join(err, f.Close())
		}
		if err := f.Close(); err != nil {
			return "", err
		}
	}
	return action, nil
}
