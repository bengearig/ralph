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
	var noSession, asTask bool
	cmd := &cobra.Command{
		Use:   "receive",
		Short: "Create an initiative, or with --task a one-off, from an issue",
		Long: "Read an issue from the issue tracker and create an initiative from it, its brief the issue's title and body, linked to the issue.\n\n" +
			"The issue is a URL or namespace/repository#number. issue_tracker.provider names the tracker.\n\n" +
			"--task creates a one-off task instead, a PROPOSED task whose description is the issue's title and body, linked to the issue.\n\n" +
			"When the harness supports interactive sessions and standard input and output are terminals, the Receive session then starts for the new initiative, or the Articulate session for the new task, and the command exits with the session's exit code. --no-session prints the next step instead.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if issue == "" && asTask {
				return fmt.Errorf("%w: --task needs --issue", domain.ErrInvalid)
			}
			if issue == "" {
				return fmt.Errorf("%w: --issue is required: give an issue URL or namespace/repository#number", domain.ErrInvalid)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.receiveIssue(ctx, issue, noSession, asTask)
			})
		},
	}
	cmd.Flags().StringVar(&issue, "issue", "", "issue to receive: its URL or namespace/repository#number")
	cmd.Flags().BoolVar(&asTask, "task", false, "create a one-off task from the issue instead of an initiative; needs --issue")
	cmd.Flags().BoolVar(&noSession, "no-session", false, "do not start the session; print the next step")
	return cmd
}

// issueTracker is the tracker issues are read with. A connected clone has none,
// as its server reads them.
func (a *app) issueTracker() (issuetracker.Tracker, error) {
	if connected(a.cfg) {
		return nil, nil
	}
	if a.tracker != nil {
		return a.tracker, nil
	}
	return issuetracker.Require(a.cfg, a.lookupEnv)
}

func (a *app) receiveIssue(ctx context.Context, raw string, noSession, asTask bool) error {
	if err := a.application.CheckReceive(asTask); err != nil {
		return err
	}
	ref, issue, err := a.readIssue(ctx, raw)
	if err != nil {
		return err
	}
	if asTask {
		return a.receiveIssueTask(ctx, ref, issue, noSession)
	}
	v, err := a.application.CreateInitiativeFromIssue(ctx, issue)
	if err != nil {
		return err
	}
	id, err := domain.ParseID(domain.KindInitiative, v.ID)
	if err != nil {
		return err
	}
	src, ok, err := a.application.GetSource(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the new initiative has no source link")
	}
	if a.json {
		return writeJSON(a.rt.Out, receiveResult{Initiative: v, Source: src})
	}
	if connected(a.cfg) {
		ref, issue = linkedIssue(src)
	}
	return a.handOff(ctx, createdLine(v.ID, ref, issue), receivePrompt(v.ID), "initiative", v.ID, noSession)
}

// readIssue reads the issue raw names. In a connected clone the server reads
// it, so the issue only names it and the ref is zero.
func (a *app) readIssue(ctx context.Context, raw string) (issuetracker.Ref, issuetracker.Issue, error) {
	var (
		noRef issuetracker.Ref
		none  issuetracker.Issue
	)
	if connected(a.cfg) {
		return noRef, issuetracker.Issue{URL: raw}, nil
	}
	tracker, err := a.issueTracker()
	if err != nil {
		return noRef, none, err
	}
	ref, err := tracker.ParseRef(raw)
	if err != nil {
		return noRef, none, err
	}
	issue, err := tracker.Read(ctx, ref)
	if err != nil {
		return noRef, none, err
	}
	return ref, issue, nil
}

// linkedIssue is the issue of a source link, which does not say its state.
func linkedIssue(src service.SourceView) (issuetracker.Ref, issuetracker.Issue) {
	ref := issuetracker.Ref{Provider: src.Provider, Namespace: src.Namespace, Repository: src.Repository, Number: src.Number}
	return ref, issuetracker.Issue{URL: src.URL}
}

func (a *app) receiveIssueTask(ctx context.Context, ref issuetracker.Ref, issue issuetracker.Issue, noSession bool) error {
	v, err := a.application.CreateOneOffFromIssue(ctx, issue)
	if err != nil {
		return err
	}
	if a.json {
		return writeJSON(a.rt.Out, v)
	}
	if connected(a.cfg) {
		if v.Source == nil {
			return errors.New("the new task has no source link")
		}
		ref, issue = linkedIssue(*v.Source)
	}
	return a.handOff(ctx, createdLine(v.ID, ref, issue), articulatePrompt(v.ID), "task", v.ID, noSession)
}

func createdLine(id string, ref issuetracker.Ref, issue issuetracker.Issue) string {
	line := fmt.Sprintf("created %s from %s", id, ref)
	switch {
	case issue.URL != "" && issue.State == issuetracker.StateClosed:
		line += fmt.Sprintf(" (%s, closed)", issue.URL)
	case issue.URL != "":
		line += fmt.Sprintf(" (%s)", issue.URL)
	case issue.State == issuetracker.StateClosed:
		line += " (closed)"
	}
	return line
}

// handOff starts the interactive session with the prompt when one can start
// here, and otherwise prints the next step. noun and id name what was created.
func (a *app) handOff(ctx context.Context, line, prompt, noun, id string, noSession bool) error {
	next := "next: " + prompt
	if noSession {
		_, err := fmt.Fprintf(a.rt.Out, "%s\n%s\n", line, next)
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
		if _, werr := fmt.Fprintf(a.rt.Err, "harness exited with code %d; the %s %s was created\n", code, noun, id); werr != nil {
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

// articulatePrompt is the Articulate command for a task, as the harness names it.
func articulatePrompt(id string) string {
	return fmt.Sprintf("/%s:articulate %s", names.CommandNamespace, id)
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
