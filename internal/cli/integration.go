package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/integration"
	"github.com/bengearig/ralph/internal/names"
)

// freshness is the outcome of the integration freshness check.
type freshness struct {
	// notices are for the person: one line each.
	notices []string
	// warning reports a failed check or update; it never fails a command.
	warning string
}

// skipsFreshness reports whether cmd is exempt from the freshness hook: the
// commands that do not open a project, and the ones that run their own check.
func skipsFreshness(cmd *cobra.Command) bool {
	for c := cmd; c.HasParent(); c = c.Parent() {
		if c.Parent().HasParent() {
			continue
		}
		switch c.Name() {
		case "init", "connect", "version", "config", "doctor", "help", "mcp", "serve", "server", "remote", "db", "update", "completion",
			cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
			return true
		}
	}
	return false
}

// preRun runs before every command.
func (b *builder) preRun(cmd *cobra.Command, args []string) error {
	if err := b.checkFreshness(cmd, args); err != nil {
		return err
	}
	return b.refuseInConnectedClone(cmd)
}

// checkFreshness runs the hook before every command that opens a project.
func (b *builder) checkFreshness(cmd *cobra.Command, _ []string) error {
	if skipsFreshness(cmd) {
		return nil
	}
	f := b.freshness(cmd)
	for _, n := range f.notices {
		_, _ = fmt.Fprintln(b.rt.Err, n)
	}
	if f.warning != "" {
		_, _ = fmt.Fprintln(b.rt.Err, f.warning)
	}
	return nil
}

// freshness checks the project's integration files and ignore lines, updating
// them when init.update is auto. A project without one, or a configuration that
// does not load, yields nothing: the command reports those itself.
func (b *builder) freshness(cmd *cobra.Command) freshness {
	flagDir, err := cmd.Flags().GetString("project-dir")
	if err != nil {
		return freshness{}
	}
	root, err := findProjectDir(b.rt, flagDir)
	if err != nil {
		return freshness{}
	}
	loaded, err := loadConfig(b.rt, root, cmd.Flags())
	if err != nil {
		return freshness{}
	}
	return evaluateFreshness(cmd, root, loaded.Config)
}

func evaluateFreshness(cmd *cobra.Command, root string, cfg *config.Config) freshness {
	var f freshness
	prefix := names.Binary + ": "
	res, err := integration.Check(cmd.Context(), root, cfg)
	if err != nil {
		f.warning = fmt.Sprintf("%swarning: could not check the integration files: %v", prefix, err)
		return f
	}
	if len(res.Stale) > 0 {
		if cfg.Init.Update == config.InitUpdateAuto {
			changes, err := integration.Update(cmd.Context(), root, cfg)
			files := len(changes)
			ignore := slices.ContainsFunc(changes, func(c harness.Change) bool { return c.Path == integration.GitignoreFile })
			if ignore {
				files--
			}
			if files > 0 {
				f.notices = append(f.notices, fmt.Sprintf("%supdated %d integration file(s) for this version", prefix, files))
			}
			if ignore {
				f.notices = append(f.notices, fmt.Sprintf("%sadded ralph's lines to %s; commit it", prefix, integration.GitignoreFile))
			}
			if err != nil {
				f.warning = fmt.Sprintf("%swarning: could not update the integration files: %v", prefix, err)
			}
		} else {
			f.notices = append(f.notices, fmt.Sprintf("%sintegration files are out of date; run %q", prefix, names.Binary+" init"))
		}
	}
	if n := len(res.Customized); n > 0 {
		f.notices = append(f.notices, fmt.Sprintf("%s%d integration file(s) are customized; run %q to replace them, or list them in init.ignore",
			prefix, n, names.Binary+" init --force"))
	}
	return f
}

// instructionNotice joins notices into the text added to the server instructions.
func instructionNotice(f freshness) string { return strings.Join(f.notices, "\n") }
