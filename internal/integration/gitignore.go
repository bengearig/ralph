package integration

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/names"
)

// GitignoreFile is the project's ignore file, relative to its root.
const GitignoreFile = ".gitignore"

// IgnoreLines are the lines that keep what belongs to one machine or run out of
// git, in a local project or a connected clone.
func IgnoreLines(connected bool) []string {
	dir := "/" + names.ProjectDir + "/"
	// The pattern covers the database's WAL files and names.StoreIDFile.
	lines := []string{dir + "ralph.db*"}
	if connected {
		lines = []string{dir + names.CloneIDFile, dir + names.UnreportedFile}
	}
	return append(lines, dir+"runs/", dir+"loop.lock")
}

// AppendIgnore appends the lines the file at path does not have yet, and returns
// the harness change action.
func AppendIgnore(path string, dryRun bool, lines ...string) (string, error) {
	have, err := os.ReadFile(path)
	action := harness.Updated
	switch {
	case errors.Is(err, fs.ErrNotExist):
		action = harness.Created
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
		return harness.Unchanged, nil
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

// ignoreChange brings the ignore file up to date, unless dryRun or init.ignore
// lists it.
func ignoreChange(root string, cfg *config.Config, dryRun bool) (harness.Change, error) {
	c := harness.Change{Path: GitignoreFile, Action: harness.Unchanged}
	if slices.Contains(cfg.Init.Ignore, GitignoreFile) {
		return c, nil
	}
	action, err := AppendIgnore(filepath.Join(root, GitignoreFile), dryRun, IgnoreLines(cfg.Remote.URL != "")...)
	if err != nil {
		return c, err
	}
	c.Action = action
	return c, nil
}
