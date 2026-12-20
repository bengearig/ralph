package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/progress"
)

const noProgressUsage = "do not show progress on standard error"

// addNoProgressFlag registers --no-progress on cmd and returns its value.
func addNoProgressFlag(cmd *cobra.Command) *bool {
	return cmd.Flags().Bool("no-progress", false, noProgressUsage)
}

// newReporter returns a progress reporter on standard error, in the mode the
// flag, --json, the setting and the terminal call for.
func (a *app) newReporter(noProgress bool) *progress.Reporter {
	getenv := a.getenv
	mode := progress.Plain
	switch {
	case a.json || noProgress || a.cfg.UI.Progress == config.UIProgressNever:
		mode = progress.Off
	case a.rt.ErrIsTerminal && getenv("TERM") != "dumb":
		mode = progress.Live
	}
	return progress.New(a.rt.Err, mode, progress.WidthFromEnv(getenv))
}

// getenv looks a name up in the runtime's environment.
func (a *app) getenv(name string) string {
	for i := len(a.rt.Environ) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(a.rt.Environ[i], name+"="); ok {
			return v
		}
	}
	return ""
}
