// Package integration keeps a project's installed agent harness files and
// .gitignore lines current.
package integration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/names"
)

// CheckResult reports which files a newer ralph would change.
type CheckResult struct {
	// Installed is false when the project has no integration, in which case
	// nothing else is reported.
	Installed bool
	// Stale entries would be created or updated by init, GitignoreFile among
	// them.
	Stale []harness.Change
	// Customized entries differ locally and need init --force.
	Customized []harness.Change
}

// Check dry-runs the harness installer and the ignore lines. It never opens the
// database, never uses the network and never writes.
func Check(_ context.Context, root string, cfg *config.Config) (CheckResult, error) {
	var res CheckResult
	if !installed(root) {
		return res, nil
	}
	inst, err := harness.NewInstaller(cfg.Harness.Default, cfg)
	if err != nil {
		return res, err
	}
	res.Installed = true
	changes, err := inst.Install(root, harness.InstallOptions{DryRun: true, KeepMCPCommand: true, Ignore: cfg.Init.Ignore})
	if err != nil {
		return res, err
	}
	for _, c := range changes {
		switch c.Action {
		case harness.Created, harness.Updated:
			res.Stale = append(res.Stale, c)
		case harness.Skipped:
			res.Customized = append(res.Customized, c)
		}
	}
	ignore, err := ignoreChange(root, cfg, true)
	if err != nil {
		return res, err
	}
	if ignore.Action != harness.Unchanged {
		res.Stale = append(res.Stale, ignore)
	}
	return res, nil
}

// Update runs the installer for real, adds the missing ignore lines and returns
// the files it created or updated. Customized files are left alone.
func Update(_ context.Context, root string, cfg *config.Config) ([]harness.Change, error) {
	inst, err := harness.NewInstaller(cfg.Harness.Default, cfg)
	if err != nil {
		return nil, err
	}
	changes, err := inst.Install(root, harness.InstallOptions{KeepMCPCommand: true, Ignore: cfg.Init.Ignore})
	var done []harness.Change
	for _, c := range changes {
		if c.Action == harness.Created || c.Action == harness.Updated {
			done = append(done, c)
		}
	}
	if err != nil {
		return done, err
	}
	ignore, err := ignoreChange(root, cfg, false)
	if ignore.Action != harness.Unchanged {
		done = append(done, ignore)
	}
	return done, err
}

// installed reports whether any managed integration file exists. Unreadable
// or invalid files do not count.
func installed(root string) bool {
	if data, err := os.ReadFile(filepath.Join(root, ".mcp.json")); err == nil {
		var f struct {
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
		}
		if json.Unmarshal(data, &f) == nil {
			if _, ok := f.MCPServers[names.MCPServerName]; ok {
				return true
			}
		}
	}
	if info, err := os.Stat(filepath.Join(root, ".claude", "commands", names.CommandNamespace)); err == nil && info.IsDir() {
		return true
	}
	data, err := os.ReadFile(filepath.Join(root, "CLAUDE.md"))
	return err == nil && strings.Contains(string(data), names.ClaudeMDBegin)
}
