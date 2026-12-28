package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/doctor"
	"github.com/bengearig/ralph/internal/errs"
)

// exitCheckFailed is the status of a run with a failed check: it needs a person.
const exitCheckFailed = 3

func (b *builder) doctorCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check this checkout and say how to fix what is wrong",
		Long: `Checks that there is a project directory and that its configuration loads. It
checks git: that its version is recent enough, that the project is in a work
tree, that it knows who commits and that the base branch is ready for the loop,
judged by what was last fetched. It checks the database: that it is usable, its
schema matches this build, it holds this checkout's project and it is the one
the checkout last used. It checks that the loop can run: that the harness binary
and the command of the MCP server in .mcp.json are found, that the integration
files are current and that .gitignore has ralph's lines. Files listed in
init.ignore are not reported as stale, customized or lacking lines. It checks
the configured services: that the environment variables named for pull
requests, the issue tracker, the task manager and webhook secrets are set,
without showing their values, that Ollama answers and has the embedding model,
and that Vertex AI credentials give a token, without embedding anything. It
checks what is queued: that no delivery or index item has failed and, with
processor.auto false, that no event waits to be dispatched. It runs no
processing pass of its own.

With remote.url set, the server holds the plan, and the database checks are
skipped. The server is checked instead, with GET requests only: that the server
is approved on this machine and the API key is set, that the server answers and
takes the key, that remote.repository is the project's repository of the work
tree's git remote, and that no result waits to be reported. The base branch is
the one the server holds for that repository. Of the services only the pull
request one is checked, and of the queues only the failed webhook deliveries,
the rest being the server's.

Every check is listed with its status (ok, warning, failure or skipped), and
each problem with how to fix it. A check whose prerequisite failed is skipped.
It changes nothing.

Exit status:
  0  no check failed; warnings alone do not fail
  1  the checks could not be run or the report could not be written
  3  a check failed`,
		Args: cobra.NoArgs,
		RunE: b.runDoctor,
	}
}

func (b *builder) runDoctor(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	flagDir, err := flags.GetString("project-dir")
	if err != nil {
		return err
	}
	asJSON, err := flags.GetBool("json")
	if err != nil {
		return err
	}
	checkout := doctor.Checkout{
		ProjectDir: func() (string, error) { return findProjectDir(b.rt, flagDir) },
		LoadConfig: func(dir string) (*config.Config, error) {
			loaded, err := loadConfig(b.rt, dir, flags)
			if err != nil {
				return nil, err
			}
			return loaded.Config, nil
		},
		StoreOptions:  b.rt.openOptions,
		Git:           doctor.ExecGit(b.rt.Environ),
		LookupEnv:     func(name string) (string, bool) { return lookupEnviron(b.rt.Environ, name) },
		ConfigDir:     b.rt.ConfigDir,
		BuildVersion:  b.buildVersion,
		VertexOptions: b.vertexOptions,
	}
	report, err := checkout.Run(cmd.Context())
	if err != nil {
		return err
	}
	if asJSON {
		err = writeJSON(b.rt.Out, report)
	} else {
		err = writeDoctorReport(b.rt.Out, report)
	}
	if err != nil {
		return err
	}
	if report.Failures > 0 {
		return &errs.ExitError{Code: exitCheckFailed}
	}
	return nil
}

// writeDoctorReport prints a table of the checks, each fix under its check, and
// the counts.
func writeDoctorReport(w io.Writer, report doctor.Report) error {
	var rows [][]string
	for _, c := range report.Checks {
		lines := cellLines(c.Message)
		rows = append(rows, []string{string(c.Status), c.ID, lines[0]})
		lines = lines[1:]
		if c.Fix != "" {
			lines = append(lines, cellLines("fix: "+c.Fix)...)
		}
		for _, line := range lines {
			rows = append(rows, []string{"", "", "  " + line})
		}
	}
	if err := writeTable(w, []string{"STATUS", "CHECK", "MESSAGE"}, rows); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\n%d failure(s), %d warning(s)\n", report.Failures, report.Warnings)
	return err
}

// cellLines splits text into lines that keep a table aligned: no tabs, no blank
// lines, and at least one line.
func cellLines(text string) []string {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimRight(strings.ReplaceAll(l, "\t", " "), " \r"); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}
