package drift

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// Actions are the reconcile actions Apply performs, in field order.
type Actions struct {
	// Branch points the record at this existing local branch, keeping the
	// recorded base and head.
	Branch string
	// Reopen lists DONE tasks of the milestone to send back to TODO.
	Reopen []int64
	// Reason explains the reopen; required with Reopen.
	Reason string
	// Accept records the branch tip, the base and each DONE task's matched
	// commit as the milestone's new record.
	Accept bool
}

// Empty reports whether there is nothing to apply.
func (a Actions) Empty() bool {
	return a.Branch == "" && len(a.Reopen) == 0 && a.Reason == "" && !a.Accept
}

// Apply performs reconcile actions and returns the reports before and after
// them. Every action is validated before anything is written, and the writes
// are one service operation, so a failure leaves the store unchanged. It
// returns store.ErrConflict when the record changes while it runs.
// With no actions, after equals before.
func Apply(ctx context.Context, in Input, a Actions) (before, after Report, err error) {
	if before, err = Check(ctx, in); err != nil {
		return Report{}, Report{}, err
	}
	if a.Empty() {
		return before, before, nil
	}
	if err = in.Service.CheckMilestoneWritable(ctx, in.MilestoneID); err != nil {
		return before, Report{}, err
	}

	mid := before
	if a.Branch != "" {
		exists, err := in.Repo.BranchExists(ctx, a.Branch)
		if err != nil {
			return before, Report{}, err
		}
		if !exists {
			return before, Report{}, fmt.Errorf("%w: branch %q does not exist locally", domain.ErrInvalid, a.Branch)
		}
		if mid, err = check(ctx, in, a.Branch); err != nil {
			return before, Report{}, err
		}
	}
	reopen, err := reopenable(ctx, in, before.Milestone, a)
	if err != nil {
		return before, Report{}, err
	}
	if a.Accept {
		switch mid.State {
		case StateMerged:
			return before, Report{}, fmt.Errorf("%w: cannot accept: %s", domain.ErrInvalid, mid.Summary())
		case StateBranchMissing:
			return before, Report{}, fmt.Errorf("%w: cannot accept: %s; point the record at an existing branch with --branch first",
				domain.ErrInvalid, mid.Summary())
		}
	}

	res := service.DriftResolution{
		Expected: domain.MilestoneGit{
			Branch: before.Recorded.Branch, BaseCommit: before.Recorded.BaseCommit, HeadCommit: before.Recorded.HeadCommit,
		},
		Reopen: reopen,
		Reason: a.Reason,
	}
	if a.Branch != "" {
		g := res.Expected
		g.Branch = a.Branch
		res.Record = &g
	}
	if a.Accept {
		if err = accept(&res, mid); err != nil {
			return before, Report{}, err
		}
	}
	if err = in.Service.ApplyDriftResolution(ctx, in.MilestoneID, res); err != nil {
		if in.Connected && errors.Is(err, store.ErrConflict) {
			err = fmt.Errorf("%w: another clone changed the record; check again, then rerun: %w", errs.ErrNeedsHuman, err)
		}
		return before, Report{}, err
	}
	if after, err = Check(ctx, in); err != nil {
		return before, Report{}, fmt.Errorf("reconcile applied, but checking again failed: %w", err)
	}
	return before, after, nil
}

// reopenable validates the reopen request and returns its task IDs without
// duplicates.
func reopenable(ctx context.Context, in Input, milestone string, a Actions) ([]int64, error) {
	if len(a.Reopen) == 0 {
		if strings.TrimSpace(a.Reason) != "" {
			return nil, fmt.Errorf("%w: a reason is only used when reopening tasks", domain.ErrInvalid)
		}
		return nil, nil
	}
	if err := domain.RequireText("reason", a.Reason); err != nil {
		return nil, err
	}
	var ids []int64
	for _, id := range a.Reopen {
		if slices.Contains(ids, id) {
			continue
		}
		t, err := in.Service.GetTask(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("reopening %s: %w", domain.FormatID(domain.KindTask, id), err)
		}
		owner := t.MilestoneID
		if t.OneOff {
			owner = t.ID
		}
		if owner != milestone {
			return nil, fmt.Errorf("%w: %s belongs to %s, not %s", domain.ErrInvalid, t.ID, owner, milestone)
		}
		if t.Status != string(domain.StatusDone) {
			return nil, fmt.Errorf("%w: only DONE tasks can be reopened; %s is %s", domain.ErrInvalid, t.ID, t.Status)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// accept adds to res the report's tip, branch and proposed base, and each DONE
// task's matched commit, except for the tasks being reopened.
func accept(res *service.DriftResolution, r Report) error {
	res.Record = &domain.MilestoneGit{Branch: r.Branch, BaseCommit: r.ProposedBase, HeadCommit: r.Tip}
	for _, f := range r.Tasks {
		id, err := domain.ParseID(domain.KindTask, f.ID)
		if err != nil {
			return err
		}
		if slices.Contains(res.Reopen, id) {
			continue
		}
		c := service.DriftCommit{TaskID: id, Commit: f.Commit}
		if f.Match == MatchMissing {
			c.Note = fmt.Sprintf("reconcile: no commit found on %s at %s; kept DONE", r.Branch, short(r.Tip))
		}
		res.Commits = append(res.Commits, c)
	}
	return nil
}
