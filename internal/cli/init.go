package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

const (
	actionCreated   = "created"
	actionUpdated   = "updated"
	actionUnchanged = "unchanged"
	dryRunPrefix    = "would be "
)

// ignoreLine keeps the database and its WAL files out of git.
var ignoreLine = "/" + names.ProjectDir + "/ralph.db*"

// initRow is one reported step of init.
type initRow struct {
	Path   string `json:"path"`
	Action string `json:"action"`
}

func (b *builder) initCommand() *cobra.Command {
	var dryRun, force bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up " + names.Binary + " in a directory",
		Long: "Creates " + names.ProjectDir + "/ with a commented config.yaml and the database, and ignores the\n" +
			"database in .gitignore. Safe to rerun; an existing config.yaml is left alone unless --force is given.\n" +
			"With --dry-run nothing is written and the table says what would happen.",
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
			rows, err := runInit(cmd.Context(), b.rt, cmd, dir, force, dryRun)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(b.rt.Out, rows)
			}
			table := make([][]string, len(rows))
			for i, r := range rows {
				table[i] = []string{r.Path, r.Action}
			}
			return writeTable(b.rt.Out, []string{"PATH", "ACTION"}, table)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show what would change without writing anything")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite an existing config.yaml")
	return cmd
}

func runInit(ctx context.Context, rt Runtime, cmd *cobra.Command, dir string, force, dryRun bool) ([]initRow, error) {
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
	rows = append(rows, initRow{names.ProjectDir + "/", label(action)})

	cfgPath := config.ProjectPath(dir)
	action, err = initConfigFile(cfgPath, force, dryRun)
	if err != nil {
		return nil, err
	}
	rows = append(rows, initRow{relPath(dir, cfgPath), label(action)})

	loaded, err := loadConfig(rt, dir, cmd.Flags())
	if err != nil {
		return nil, err
	}
	dbPath := config.StoragePath(dir, loaded.Config)
	action, err = initDatabase(ctx, dbPath, loaded.Config.ProjectName(dir), dryRun)
	if err != nil {
		return nil, err
	}
	rows = append(rows, initRow{relPath(dir, dbPath), label(action)})

	ignorePath := filepath.Join(dir, ".gitignore")
	action, err = initGitignore(ignorePath, dryRun)
	if err != nil {
		return nil, err
	}
	rows = append(rows, initRow{relPath(dir, ignorePath), label(action)})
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

func initDatabase(ctx context.Context, path, project string, dryRun bool) (string, error) {
	action := actionUnchanged
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		action = actionCreated
	} else if err != nil {
		return "", err
	}
	if dryRun {
		return action, nil
	}
	st, err := sqlite.Open(ctx, path)
	if err != nil {
		return "", err
	}
	if _, err := store.EnsureImplicitProject(ctx, st, project); err != nil {
		return "", errors.Join(err, st.Close())
	}
	if err := st.Close(); err != nil {
		return "", err
	}
	return action, nil
}

func initGitignore(path string, dryRun bool) (string, error) {
	have, err := os.ReadFile(path)
	action := actionUpdated
	switch {
	case errors.Is(err, fs.ErrNotExist):
		action = actionCreated
	case err != nil:
		return "", err
	}
	for _, line := range strings.Split(string(have), "\n") {
		if strings.TrimSpace(line) == ignoreLine {
			return actionUnchanged, nil
		}
	}
	if !dryRun {
		add := ignoreLine + "\n"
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
