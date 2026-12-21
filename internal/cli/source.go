package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// checkEntry is one initiative's outcome in the JSON of source check: the
// result, or the error that stopped the check.
type checkEntry struct {
	service.CheckResult
	Initiative string `json:"initiative"`
	Error      string `json:"error,omitempty"`
}

func (b *builder) sourceCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "source",
		Short: "Check and accept differences in an initiative's source issue",
	}
	cmd.AddCommand(b.sourceCheckCommand(), b.sourceAcceptCommand(), b.sourceRefreshCommand())
	return cmd
}

func (b *builder) now() time.Time {
	if b.clock != nil {
		return b.clock().UTC()
	}
	return time.Now().UTC()
}

func (b *builder) sourceCheckCommand() *cobra.Command {
	var includeArchived bool
	cmd := &cobra.Command{
		Use:   "check [I-n|T-n]",
		Short: "Check whether a source issue has changed since it was reviewed",
		Long: "Read the issue an initiative or one-off task was written from and compare its text with the text last reviewed. " +
			"A difference flags drift and leaves the brief alone; a flagged drift clears when the text matches again.\n\n" +
			"With no argument, every initiative that has a source is checked, archived ones only with --include-archived, " +
			"then every one-off task that has one. " +
			"A check that finds drift still exits 0; one that could not read an issue exits 1 after the rest are checked.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.sourceCheck(ctx, args, includeArchived, b.now())
			})
		},
	}
	cmd.Flags().BoolVar(&includeArchived, "include-archived", false, "also check archived initiatives when none is named")
	return cmd
}

func (b *builder) sourceAcceptCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "accept <I-n|T-n>",
		Short: "Accept the source issue's current text as reviewed",
		Long:  "Record the issue's current text as the reviewed text and clear the drift flag. The brief is unchanged.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				svc := a.svc.WithImplicit()
				target, err := a.svc.ResolveSource(ctx, args[0])
				if err != nil {
					return err
				}
				tracker, err := a.issueTracker()
				if err != nil {
					return err
				}
				v, err := svc.AcceptSource(ctx, target.InitiativeID, tracker, b.now())
				if err != nil {
					return targetError(target, err)
				}
				if a.json {
					return writeJSON(a.rt.Out, struct {
						Initiative string `json:"initiative"`
						service.SourceView
					}{target.Display, v})
				}
				_, err = fmt.Fprintf(a.rt.Out, "%s %s/%s#%d: accepted, the issue's current text is now the reviewed text; the brief is unchanged\n",
					target.Display, v.Namespace, v.Repository, v.Number)
				return err
			})
		},
	}
}

func (b *builder) sourceRefreshCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "refresh <I-n|T-n>",
		Short: "Replace the brief or description with the source issue's current text",
		Long: "Replace the initiative's brief with the issue's current text, keep the previous brief as a brief document on the initiative, " +
			"record the new text as reviewed and clear the drift flag. The previous brief is kept, so nothing is asked.\n\n" +
			"For a one-off task the task's description is replaced instead and the previous description is kept as a note; " +
			"its acceptance criteria are not changed.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				svc := a.svc.WithImplicit()
				target, err := a.svc.ResolveSource(ctx, args[0])
				if err != nil {
					return err
				}
				tracker, err := a.issueTracker()
				if err != nil {
					return err
				}
				res, err := svc.RefreshSourceKeepingBrief(ctx, target.InitiativeID, tracker, b.now())
				if err != nil {
					return targetError(target, err)
				}
				if target.TaskID != 0 {
					return a.printOneOffRefresh(ctx, target, res)
				}
				if a.json {
					return writeJSON(a.rt.Out, struct {
						service.SourceView
						PreviousBrief string `json:"previous_brief,omitempty"`
					}{res.Source, res.PreviousBrief})
				}
				kept := "; the previous brief was empty, so none is kept"
				if res.PreviousBrief != "" {
					kept = "; the previous brief is kept as " + res.PreviousBrief
				}
				_, err = fmt.Fprintf(a.rt.Out, "%s %s/%s#%d: brief replaced with the issue's current text%s\n",
					target.Display, res.Source.Namespace, res.Source.Repository, res.Source.Number, kept)
				return err
			})
		},
	}
}

func (a *app) printOneOffRefresh(ctx context.Context, target service.SourceTarget, res service.RefreshResult) error {
	if a.json {
		return writeJSON(a.rt.Out, struct {
			Task string `json:"task"`
			service.SourceView
		}{target.Display, res.Source})
	}
	v := res.Source
	_, err := fmt.Fprintf(a.rt.Out, "%s %s/%s#%d: description replaced with the issue's current text; the previous description is kept as a note\n",
		target.Display, v.Namespace, v.Repository, v.Number)
	if err != nil {
		return err
	}
	task, err := a.svc.WithImplicit().GetTask(ctx, target.TaskID)
	if err != nil {
		return err
	}
	if task.Status == string(domain.StatusProposed) {
		return nil
	}
	_, err = fmt.Fprintf(a.rt.Out, "its acceptance criteria were not changed; if they no longer fit, move it back to PROPOSED and run /%s:articulate %s\n",
		names.CommandNamespace, target.Display)
	return err
}

// targetError names a one-off by its task ID in place of the hidden
// initiative that holds its link.
func targetError(t service.SourceTarget, err error) error {
	if t.TaskID == 0 {
		return err
	}
	hidden := domain.FormatID(domain.KindInitiative, t.InitiativeID)
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), hidden, t.Display))
}

func (a *app) sourceCheck(ctx context.Context, args []string, includeArchived bool, now time.Time) error {
	svc := a.svc.WithImplicit()
	var targets []service.SourceTarget
	if len(args) == 1 {
		target, err := a.svc.ResolveSource(ctx, args[0])
		if err != nil {
			return err
		}
		targets = []service.SourceTarget{target}
	} else {
		ids, err := svc.SourceInitiatives(ctx, service.ListOptions{IncludeArchived: includeArchived})
		if err != nil {
			return err
		}
		for _, id := range ids {
			targets = append(targets, service.SourceTarget{InitiativeID: id, Display: domain.FormatID(domain.KindInitiative, id)})
		}
		oneOffs, err := svc.SourceOneOffs(ctx)
		if err != nil {
			return err
		}
		targets = append(targets, oneOffs...)
	}
	if len(targets) == 0 {
		if a.json {
			return writeJSON(a.rt.Out, []checkEntry{})
		}
		_, err := fmt.Fprintln(a.rt.Out, "no initiative has a source to check")
		return err
	}
	tracker, err := a.issueTracker()
	if err != nil {
		return err
	}
	entries := make([]checkEntry, 0, len(targets))
	failed := false
	for _, target := range targets {
		res, err := svc.CheckSource(ctx, target.InitiativeID, tracker, now)
		res.Initiative = target.Display
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			err = targetError(target, err)
			if len(args) == 1 {
				return err
			}
			failed = true
			entries = append(entries, checkEntry{Initiative: target.Display, Error: err.Error()})
			if !a.json {
				if _, werr := fmt.Fprintf(a.rt.Err, "%s: check failed: %v\n", target.Display, err); werr != nil {
					return werr
				}
			}
			continue
		}
		entries = append(entries, checkEntry{CheckResult: res, Initiative: res.Initiative})
		if !a.json {
			if _, err := fmt.Fprintln(a.rt.Out, checkLine(res)); err != nil {
				return err
			}
		}
	}
	if a.json {
		var out any = entries
		if len(args) == 1 {
			out = entries[0]
		}
		if err := writeJSON(a.rt.Out, out); err != nil {
			return err
		}
	}
	if failed {
		return &errs.ExitError{Code: 1}
	}
	return nil
}

func checkLine(r service.CheckResult) string {
	head := r.Initiative + " " + r.Ref + ": "
	since := r.DriftFlaggedAt.UTC().Format(time.RFC3339)
	switch r.State {
	case service.DriftFlagged:
		return head + fmt.Sprintf("drift flagged (since %s); accept it with `source accept %s` or take the new text with `source refresh %s`", since, r.Initiative, r.Initiative)
	case service.DriftStillFlagged:
		return head + "drift still flagged since " + since
	case service.DriftCleared:
		return head + "drift cleared, the issue matches again"
	default:
		return head + "no drift"
	}
}
