package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/doctor"
	"github.com/bengearig/ralph/internal/errs"
)

// exitCheckFailed is the status of a run with a failed check: it needs a person.
const exitCheckFailed = 3

func (b *builder) doctorCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check this checkout and say how to fix what is wrong",
		Long: `Checks that there is a project directory and that its configuration loads, and
checks git: that its version is recent enough, that the project is in a work
tree and that it knows who commits.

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
		LoadConfig: func(dir string) error {
			_, err := loadConfig(b.rt, dir, flags)
			return err
		},
		Git: doctor.ExecGit(b.rt.Environ),
	}
	report, err := doctor.Run(cmd.Context(), checkout.Specs())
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
