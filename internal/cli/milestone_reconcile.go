package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/names"
)

const shortHashLen = 12

func shortHash(h string) string { return h[:min(shortHashLen, len(h))] }

func (b *builder) milestoneReconcileCommand() *cobra.Command {
	var branch, reason string
	var reopen []string
	var accept bool
	cmd := &cobra.Command{
		Use:   "reconcile <milestone-or-task-id>",
		Short: "Compare a milestone's or one-off task's branch with its record and resolve drift",
		Long: `Checks how the branch of a milestone (M-n) or of a one-off task (T-n) differs
from its recorded git state and where each DONE task's work is now, and prints
the report. A task that belongs to a milestone is refused with the milestone to
use instead. Without flags it changes nothing.

A connected clone first fetches the recorded branch from git.remote, creating
the local branch or fast-forwarding it, never resetting it. When the two have
diverged, the recorded head is found neither here nor on the remote, or the
branch is checked out with uncommitted changes, the report is followed by the
reason (exit code 3); with flags that reason is a warning, so that they can
resolve it. A failed fetch stops the command. A record another clone changed in
the meantime is left as it is (exit code 3).

Flags apply in this order: --branch points the record at an existing local
branch; --reopen sends DONE tasks whose work was lost back to TODO (--reason
is required); --accept records the branch tip, the base and each DONE task's
matched commit. A task with no matching commit stays DONE without a commit.
Everything is validated first; if anything fails, nothing is changed.

Exit codes: 0 when the branch matches its record (state unchanged), 3 when
it still needs a person, 1 on errors.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			actions := drift.Actions{Reason: reason, Accept: accept}
			if cmd.Flags().Changed("branch") {
				if actions.Branch = strings.TrimSpace(branch); actions.Branch == "" {
					return fmt.Errorf("%w: --branch must not be empty", domain.ErrInvalid)
				}
			}
			for _, r := range reopen {
				if strings.TrimSpace(r) == "" {
					continue
				}
				tid, err := parseID(domain.KindTask, r)
				if err != nil {
					return fmt.Errorf("--reopen: %w", err)
				}
				if !slices.Contains(actions.Reopen, tid) {
					actions.Reopen = append(actions.Reopen, tid)
				}
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				w, wa, err := a.workArg(ctx, args[0])
				if err != nil {
					return err
				}
				return wa.reconcileMilestone(ctx, w.MilestoneID, actions)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&branch, "branch", "", "point the record at this existing local branch, e.g. after a rename")
	f.StringSliceVar(&reopen, "reopen", nil, "DONE tasks to send back to TODO, e.g. T-3,T-4 (repeatable)")
	f.StringVar(&reason, "reason", "", "why the tasks are reopened (required with --reopen)")
	f.BoolVar(&accept, "accept", false, "record the branch tip, base and matched task commits")
	return cmd
}

func (a *app) reconcileMilestone(ctx context.Context, id int64, actions drift.Actions) error {
	in, err := drift.NewInput(ctx, a.application, a.cfg, a.projectDir, id)
	if err != nil {
		return err
	}
	applied := !actions.Empty()
	mode := drift.FetchApply
	if applied {
		mode = drift.FetchResolve
	}
	done, fetchErr := in.Fetch(ctx, mode)
	var refused *drift.BranchError
	if fetchErr != nil && !errors.As(fetchErr, &refused) {
		return fetchErr
	}
	if done != "" {
		_, _ = fmt.Fprintln(a.rt.Err, done)
	}
	before, after, err := drift.Apply(ctx, in, actions)
	if err != nil {
		return err
	}
	final := before
	if applied {
		final = after
	}
	if a.json {
		out := struct {
			Before drift.Report  `json:"before"`
			After  *drift.Report `json:"after"`
		}{Before: before}
		if applied {
			out.After = &after
		}
		if err := writeJSON(a.rt.Out, out); err != nil {
			return err
		}
	} else {
		var sb strings.Builder
		writeDriftReport(&sb, before, a.cfg.Git.Remote)
		if applied {
			writeReconcileChanges(&sb, actions, after)
			sb.WriteString("\nafter:\n")
			writeDriftReport(&sb, after, a.cfg.Git.Remote)
		}
		if _, err := io.WriteString(a.rt.Out, sb.String()); err != nil {
			return err
		}
	}
	// The report is printed first: it is what the person resolves the refusal with.
	if fetchErr != nil && !applied {
		return fetchErr
	}
	if fetchErr != nil {
		a.warn(fetchErr.Error())
	}
	if final.Clean() {
		return nil
	}
	return fmt.Errorf("%w: %s; %s", errs.ErrNeedsHuman, final.Summary(), reconcileNext(final, a.cfg.Git.Remote))
}

// reconcileNext says what to do about a report that is not clean.
func reconcileNext(r drift.Report, remote string) string {
	cmd := names.Binary + " milestone reconcile " + r.Milestone
	switch r.State {
	case drift.StateBranchMissing:
		if r.RemoteBranchExists {
			return fmt.Sprintf("restore it with `git branch %s %s/%s`, or run: %s --branch <name>", r.Branch, remote, r.Branch, cmd)
		}
		return "run: " + cmd + " --branch <name>"
	case drift.StateMerged:
		return "its work is already in the base branch; there is nothing to reconcile or open a pull request for"
	}
	var missing []string
	for _, f := range r.Tasks {
		if f.Match == drift.MatchMissing {
			missing = append(missing, f.ID)
		}
	}
	next := "review the report, then run: " + cmd + " --accept"
	if len(missing) > 0 {
		next += fmt.Sprintf(" (add --reopen %s --reason \"<why>\" to send tasks without a commit back to the loop)", strings.Join(missing, ","))
	}
	return next
}

// writeDriftReport renders a drift report for people.
func writeDriftReport(w *strings.Builder, r drift.Report, remote string) {
	recorded := "nothing"
	if r.Recorded != (drift.Recorded{}) {
		recorded = fmt.Sprintf("%s %s..%s", r.Recorded.Branch, shortHash(r.Recorded.BaseCommit), shortHash(r.Recorded.HeadCommit))
	}
	tip := shortHash(r.Tip)
	if !r.BranchExists {
		tip = "(branch does not exist locally)"
		if r.RemoteBranchExists {
			tip = fmt.Sprintf("(branch does not exist locally; %s/%s does)", remote, r.Branch)
		}
	}
	fmt.Fprintf(w, "%s\nstate:    %s\n", r.Summary(), r.State)
	if r.State == drift.StateMerged {
		fmt.Fprintf(w, "merged by: %s\n", r.MergedBy)
	}
	fmt.Fprintf(w, "branch:   %s (base %s)\nrecorded: %s\ntip:      %s\n", r.Branch, r.BaseRef, recorded, tip)
	if r.ProposedBase != "" && r.ProposedBase != r.Recorded.BaseCommit {
		fmt.Fprintf(w, "proposed base: %s\n", shortHash(r.ProposedBase))
	}
	writeCommitList(w, "commits beyond the recorded head", r.ExtraCommits)
	writeCommitList(w, "recorded commits no longer on the branch", r.LostCommits)
	writeCommitList(w, "unattributed commits", r.UnattributedCommits)
	w.WriteString("\n")
	if len(r.Tasks) == 0 {
		w.WriteString("no DONE tasks\n")
		return
	}
	rows := make([][]string, 0, len(r.Tasks))
	for _, f := range r.Tasks {
		commit := "-"
		if f.Commit != "" {
			commit = shortHash(f.Commit)
		}
		rows = append(rows, []string{f.ID, string(f.Match), commit, f.Title})
	}
	_ = writeTable(w, []string{"TASK", "MATCH", "COMMIT", "TITLE"}, rows)
}

func writeCommitList(w *strings.Builder, label string, cs []drift.Commit) {
	if len(cs) == 0 {
		return
	}
	fmt.Fprintf(w, "\n%s:\n", label)
	for _, c := range cs {
		fmt.Fprintf(w, "  %s  %s\n", shortHash(c.Hash), strings.Join(strings.Fields(c.Subject), " "))
	}
}

// writeReconcileChanges lists what Apply changed, read from the report after.
func writeReconcileChanges(w *strings.Builder, actions drift.Actions, after drift.Report) {
	w.WriteString("\napplied:\n")
	if actions.Branch != "" {
		fmt.Fprintf(w, "  recorded branch %s\n", actions.Branch)
	}
	for _, id := range actions.Reopen {
		fmt.Fprintf(w, "  reopened %s (now TODO)\n", domain.FormatID(domain.KindTask, id))
	}
	if !actions.Accept {
		return
	}
	rec := after.Recorded
	fmt.Fprintf(w, "  accepted %s at %s", rec.Branch, shortHash(rec.HeadCommit))
	if rec.BaseCommit != "" {
		fmt.Fprintf(w, ", base %s", shortHash(rec.BaseCommit))
	}
	w.WriteString("\n")
	for _, f := range after.Tasks {
		if f.RecordedCommit == "" {
			fmt.Fprintf(w, "  %s kept DONE without a commit\n", f.ID)
		} else {
			fmt.Fprintf(w, "  %s commit %s\n", f.ID, shortHash(f.RecordedCommit))
		}
	}
}
