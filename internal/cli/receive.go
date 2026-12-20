package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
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
	cmd := &cobra.Command{
		Use:   "receive",
		Short: "Create an initiative from an issue",
		Long: "Read an issue from the issue tracker and create an initiative from it, its brief the issue's title and body, linked to the issue.\n\n" +
			"The issue is a URL or namespace/repository#number. issue_tracker.provider names the tracker.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if issue == "" {
				return fmt.Errorf("%w: --issue is required: give an issue URL or namespace/repository#number", domain.ErrInvalid)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.receiveIssue(ctx, issue)
			})
		},
	}
	cmd.Flags().StringVar(&issue, "issue", "", "issue to receive: its URL or namespace/repository#number")
	return cmd
}

func (a *app) issueTracker() (issuetracker.Tracker, error) {
	if a.tracker != nil {
		return a.tracker, nil
	}
	return issuetracker.Require(a.cfg, a.lookupEnv)
}

func (a *app) receiveIssue(ctx context.Context, raw string) error {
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
	_, err = fmt.Fprintf(a.rt.Out, "%s\nnext: /%s:receive %s\n", line, names.CommandNamespace, v.ID)
	return err
}
