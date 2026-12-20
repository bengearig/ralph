package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// receiveResult is the JSON of a received issue.
type receiveResult struct {
	Initiative service.InitiativeView `json:"initiative"`
	Source     service.SourceView     `json:"source"`
}

func (b *builder) receiveCommand() *cobra.Command {
	var issue string
	var noSession bool
	cmd := &cobra.Command{
		Use:   "receive",
		Short: "Create an initiative from an issue",
		Long: "Read an issue from the issue tracker and create an initiative from it, its brief the issue's title and body, linked to the issue.\n\n" +
			"The issue is a URL or namespace/repository#number. issue_tracker.provider names the tracker.\n\n" +
			"When the harness supports interactive sessions and standard input and output are terminals, the Receive session then starts for the new initiative and the command exits with the session's exit code. --no-session prints the next step instead.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if issue == "" {
				return fmt.Errorf("%w: --issue is required: give an issue URL or namespace/repository#number", domain.ErrInvalid)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.receiveIssue(ctx, issue, noSession)
			})
		},
	}
	cmd.Flags().StringVar(&issue, "issue", "", "issue to receive: its URL or namespace/repository#number")
	cmd.Flags().BoolVar(&noSession, "no-session", false, "do not start the Receive session; print the next step")
	return cmd
}

func (a *app) issueTracker() (issuetracker.Tracker, error) {
	if a.tracker != nil {
		return a.tracker, nil
	}
	return issuetracker.Require(a.cfg, a.lookupEnv)
}

func (a *app) receiveIssue(ctx context.Context, raw string, noSession bool) error {
	tracker, err := a.issueTracker()
	if err != nil {
		return err
	}
	ref, err := tracker.ParseRef(raw)
	if err != nil {
		return err
	}
	issue, err := tracker.Read(ctx, ref)
	if err != nil {
		return err
	}
	v, err := a.svc.CreateInitiativeFromIssue(ctx, issue)
	if err != nil {
		return err
	}
	id, err := domain.ParseID(domain.KindInitiative, v.ID)
	if err != nil {
		return err
	}
	src, ok, err := a.svc.GetSource(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the new initiative has no source link")
	}
	if a.json {
		return writeJSON(a.rt.Out, receiveResult{Initiative: v, Source: src})
	}
	line := fmt.Sprintf("created %s from %s", v.ID, ref)
	switch {
	case issue.URL != "" && issue.State == issuetracker.StateClosed:
		line += fmt.Sprintf(" (%s, closed)", issue.URL)
	case issue.URL != "":
		line += fmt.Sprintf(" (%s)", issue.URL)
	case issue.State == issuetracker.StateClosed:
		line += " (closed)"
	}
	prompt := receivePrompt(v.ID)
	next := "next: " + prompt
	if noSession {
		_, err = fmt.Fprintf(a.rt.Out, "%s\n%s\n", line, next)
		return err
	}
	h, reason := a.interactiveHarness()
	if h == nil {
		return a.printNext(line, next, reason)
	}
	if _, err := fmt.Fprintln(a.rt.Out, line); err != nil {
		return err
	}
	code, err := h.Launch(ctx, harness.LaunchRequest{
		Prompt: prompt, WorkDir: a.projectDir,
		Stdin: a.rt.In, Stdout: a.rt.Out, Stderr: a.rt.Err,
	})
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		_, werr := fmt.Fprintln(a.rt.Out, next)
		if werr == nil {
			_, werr = fmt.Fprintf(a.rt.Err, "could not start the harness session: %v\n", err)
		}
		return werr
	case code != 0:
		if _, werr := fmt.Fprintf(a.rt.Err, "harness exited with code %d; the initiative %s was created\n", code, v.ID); werr != nil {
			return werr
		}
		return &errs.ExitError{Code: code}
	}
	return nil
}

// printNext prints the line and the next step, with the reason no session
// started on standard error when there is one.
func (a *app) printNext(line, next, reason string) error {
	if reason != "" {
		if _, err := fmt.Fprintln(a.rt.Err, reason); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(a.rt.Out, "%s\n%s\n", line, next)
	return err
}

// receivePrompt is the Receive command for an initiative, as the harness names it.
func receivePrompt(id string) string {
	return fmt.Sprintf("/%s:receive %s", names.CommandNamespace, id)
}

// interactiveHarness returns the configured harness when a session can start
// here; otherwise nil with the reason worth telling the user, if any.
func (a *app) interactiveHarness() (harness.Interactive, string) {
	isTerm := a.rt.IsTerminal
	if isTerm == nil {
		isTerm = isCharDevice
	}
	if !a.rt.OutIsTerminal || a.rt.In == nil || !isTerm(a.rt.In) {
		return nil, ""
	}
	lookup := a.lookupHarness
	if lookup == nil {
		lookup = newLoopHarness
	}
	h, _, err := lookup(a.cfg, config.StepLoop)
	if err != nil {
		return nil, "could not find the harness: " + err.Error()
	}
	i, ok := h.(harness.Interactive)
	if !ok {
		return nil, ""
	}
	return i, ""
}
