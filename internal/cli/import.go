package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/importer"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/progress"
	"github.com/bengearig/ralph/internal/service"
)

type importQueueResult struct {
	Queued   []service.ImportOutcome `json:"queued"`
	Skipped  []importer.Skipped      `json:"skipped"`
	Warnings []string                `json:"warnings"`
}

type importAsNewResult struct {
	Imported []service.AsNewOutcome `json:"imported"`
	Skipped  []importer.Skipped     `json:"skipped"`
	Warnings []string               `json:"warnings"`
}

func (b *builder) importCommand() *cobra.Command {
	var dirs, files []string
	var noProgress *bool
	var asNew, again bool
	var kind, initiative string
	cmd := &cobra.Command{
		Use:   "import",
		Short: "Queue files and directories for import as documents",
		Long: "Queues text files for integration into documents. In a git work tree, a directory contributes\n" +
			"its tracked and untracked files minus ignored ones. Files that are too large\n" +
			"(import.max_file_bytes), not UTF-8 text, symlinks, or outside the project are skipped with a\n" +
			"reason; skipped files do not change the exit status.\n\n" +
			"With --as-new each file becomes one new document and is marked done. Progress lines go to\n" +
			"standard error unless --no-progress or --json is given.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(dirs)+len(files) == 0 {
				return fmt.Errorf("%w: give at least one --dir or --file", domain.ErrInvalid)
			}
			f := cmd.Flags()
			if !asNew && (again || f.Changed("kind") || f.Changed("initiative")) {
				return fmt.Errorf("%w: --kind, --initiative and --again require --as-new", domain.ErrInvalid)
			}
			opts := service.AsNewOptions{Again: again}
			if asNew {
				k, err := domain.ParseDocKind(kind)
				if err != nil {
					return err
				}
				opts.Kind = k
				if initiative != "" {
					id, err := parseID(domain.KindInitiative, initiative)
					if err != nil {
						return err
					}
					opts.InitiativeID = id
				}
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.runImport(ctx, dirs, files, asNew, *noProgress, opts)
			})
		},
	}
	f := cmd.Flags()
	f.StringArrayVar(&dirs, "dir", nil, "directory to import (repeatable)")
	f.StringArrayVar(&files, "file", nil, "file to import (repeatable)")
	f.BoolVar(&asNew, "as-new", false, "import each file as one new document and mark it done")
	f.StringVar(&kind, "kind", string(domain.DocReference), "with --as-new: document kind")
	f.StringVar(&initiative, "initiative", "", "with --as-new: scope documents to this initiative (default: project-wide)")
	f.BoolVar(&again, "again", false, "with --as-new: create a new document even for files already imported")
	noProgress = addNoProgressFlag(cmd)
	return cmd
}

func (a *app) runImport(ctx context.Context, dirs, files []string, asNew, noProgress bool, opts service.AsNewOptions) error {
	given := map[string]string{}
	input := func(p string, dir bool) importer.Input {
		if !filepath.IsAbs(p) {
			abs := filepath.Join(a.rt.WorkDir, p)
			given[filepath.ToSlash(abs)] = filepath.ToSlash(p)
			p = abs
		}
		return importer.Input{Path: p, Dir: dir}
	}
	inputs := make([]importer.Input, 0, len(dirs)+len(files))
	for _, d := range dirs {
		inputs = append(inputs, input(d, true))
	}
	for _, f := range files {
		inputs = append(inputs, input(f, false))
	}
	collected, skipped, warnings, err := importer.Collect(ctx, a.projectDir, inputs, a.cfg.Import.MaxFileBytes, importer.GitLister{})
	if err != nil {
		return err
	}
	for i, s := range skipped {
		if orig, ok := given[s.Path]; ok {
			skipped[i].Path = orig
		}
	}
	if skipped == nil {
		skipped = []importer.Skipped{}
	}
	if warnings == nil {
		warnings = []string{}
	}
	toImport := make([]service.ImportFile, len(collected))
	for i, f := range collected {
		toImport[i] = service.ImportFile{Path: f.Path, Content: f.Content}
	}
	if !a.json {
		for _, w := range warnings {
			_, _ = fmt.Fprintf(a.rt.Err, "warning: %s\n", w)
		}
	}

	if asNew {
		rep := a.newReporter(noProgress)
		opts.Progress = importProgress(rep, "importing files")
		outcomes, err := func() ([]service.AsNewOutcome, error) {
			defer rep.Finish()
			return a.application.ImportAsNew(ctx, toImport, opts)
		}()
		if err != nil {
			return err
		}
		if outcomes == nil {
			outcomes = []service.AsNewOutcome{}
		}
		if a.json {
			err = writeJSON(a.rt.Out, importAsNewResult{Imported: outcomes, Skipped: skipped, Warnings: warnings})
		} else {
			err = writeAsNewText(a.rt.Out, outcomes, skipped)
		}
		if err != nil {
			return err
		}
		var refused, failed int
		for _, o := range outcomes {
			switch o.Outcome {
			case service.AsNewRefused:
				refused++
			case service.AsNewFailed:
				failed++
			}
		}
		if refused+failed > 0 {
			return fmt.Errorf("%w: %d file(s) refused and %d failed", errs.ErrNeedsHuman, refused, failed)
		}
		return nil
	}

	rep := a.newReporter(noProgress)
	outcomes, err := func() ([]service.ImportOutcome, error) {
		defer rep.Finish()
		return a.application.QueueImports(ctx, toImport, importProgress(rep, "queueing files"))
	}()
	if err != nil {
		return err
	}
	if outcomes == nil {
		outcomes = []service.ImportOutcome{}
	}
	if a.json {
		return writeJSON(a.rt.Out, importQueueResult{Queued: outcomes, Skipped: skipped, Warnings: warnings})
	}
	pending, err := a.application.ListImports(ctx, []domain.ImportStatus{domain.ImportPending})
	if err != nil {
		return err
	}
	return writeQueueText(a.rt.Out, outcomes, skipped, len(pending))
}

// importProgress adapts the service callback to the reporter.
func importProgress(rep *progress.Reporter, label string) service.ImportProgress {
	return func(done, total int, path string) {
		if done == 0 {
			rep.Start(label, total)
			return
		}
		rep.Step(path)
	}
}

// importGroups prints headed, indented groups separated by blank lines.
type importGroups struct {
	w       io.Writer
	printed bool
	err     error
}

func (g *importGroups) group(label string, lines []string) {
	if g.err != nil || len(lines) == 0 {
		return
	}
	if g.printed {
		_, g.err = fmt.Fprintln(g.w)
	}
	g.printed = true
	if g.err == nil {
		_, g.err = fmt.Fprintf(g.w, "%s (%d):\n", label, len(lines))
	}
	for _, l := range lines {
		if g.err != nil {
			return
		}
		_, g.err = fmt.Fprintf(g.w, "  %s\n", l)
	}
}

func skippedLines(skipped []importer.Skipped) []string {
	lines := make([]string, len(skipped))
	for i, s := range skipped {
		lines[i] = s.Path + ": " + s.Reason
	}
	return lines
}

func writeQueueText(w io.Writer, outcomes []service.ImportOutcome, skipped []importer.Skipped, pending int) error {
	g := &importGroups{w: w}
	for _, c := range []struct{ outcome, label string }{
		{service.OutcomeNew, "new"},
		{service.OutcomeChanged, "changed"},
		{service.OutcomeUnchanged, "unchanged"},
		{service.OutcomeQueued, "already queued"},
	} {
		var lines []string
		for _, o := range outcomes {
			if o.Outcome == c.outcome {
				lines = append(lines, o.Path)
			}
		}
		g.group(c.label, lines)
	}
	g.group("skipped", skippedLines(skipped))
	if g.err != nil {
		return g.err
	}
	if !g.printed {
		if _, err := fmt.Fprintln(w, "nothing to import"); err != nil {
			return err
		}
	}
	if pending > 0 {
		_, err := fmt.Fprintf(w, "\nnext: run /%s:import (Claude Code) or the %s MCP import prompt to integrate %d queued file(s)\n",
			names.CommandNamespace, names.MCPServerName, pending)
		return err
	}
	return nil
}

func writeAsNewText(w io.Writer, outcomes []service.AsNewOutcome, skipped []importer.Skipped) error {
	g := &importGroups{w: w}
	for _, label := range []string{service.AsNewCreated, service.AsNewSkipped, service.AsNewRefused, service.AsNewFailed} {
		var lines []string
		for _, o := range outcomes {
			if o.Outcome != label {
				continue
			}
			switch {
			case o.Document != "":
				lines = append(lines, o.Path+" -> "+o.Document)
			case o.Reason != "":
				lines = append(lines, o.Path+": "+o.Reason)
			default:
				lines = append(lines, o.Path)
			}
		}
		g.group(label, lines)
	}
	g.group("not imported", skippedLines(skipped))
	if g.err != nil {
		return g.err
	}
	if !g.printed {
		_, err := fmt.Fprintln(w, "nothing to import")
		return err
	}
	return nil
}
