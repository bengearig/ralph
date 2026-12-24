package loop

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// Dispositions of a milestone within an initiative's chain.
const (
	DispositionMerged       = "merged"
	DispositionCancelled    = "cancelled"
	DispositionDoneUnmerged = "done_unmerged"
	DispositionReady        = "ready"
	DispositionNotReady     = "not_ready"
	DispositionBlocked      = "blocked"
	DispositionWaiting      = "waiting"
)

// Actions NextStep can choose.
const (
	ActionRun      = "run"
	ActionMerge    = "merge"
	ActionStop     = "stop"
	ActionComplete = "complete"
)

// ChainEntry is one milestone of an initiative and what the chain can do with it.
type ChainEntry struct {
	Milestone   string `json:"milestone"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	Disposition string `json:"disposition"`
	Reason      string `json:"reason,omitempty"`
	Fix         string `json:"fix,omitempty"`
	// noCommits marks a done_unmerged milestone with nothing to merge.
	noCommits bool
}

// ChainStep is the next thing to do for an initiative. Entry is nil for complete.
type ChainStep struct {
	Action string      `json:"action"`
	Entry  *ChainEntry `json:"entry,omitempty"`
}

// Overview classifies the initiative's milestones in position order. With
// force, unmerged dependencies do not hold a milestone back.
func Overview(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, initiativeID int64, force bool) ([]ChainEntry, error) {
	if err := svc.CheckInitiativeWritable(ctx, initiativeID); err != nil {
		return nil, err
	}
	ms, err := svc.ListMilestones(ctx, initiativeID, service.ListOptions{})
	if err != nil {
		return nil, err
	}
	current, err := drift.CurrentRepository(cfg)
	if err != nil {
		return nil, err
	}
	entries := make([]ChainEntry, 0, len(ms))
	for _, m := range ms {
		e := ChainEntry{Milestone: m.ID, Title: m.Title, Status: m.Status}
		id, err := domain.ParseID(domain.KindMilestone, m.ID)
		if err != nil {
			return nil, err
		}
		var other *drift.OtherRepositoryError
		if m.Status != domain.MilestoneCancelled {
			_, err := drift.CheckRepository(ctx, svc, id, current)
			if err != nil && !errors.As(err, &other) {
				return nil, err
			}
		}
		if other != nil {
			e.Disposition = DispositionMerged
			// Git here cannot judge it, so only the record can say it is merged.
			if m.MergedAt == "" {
				e.Disposition = DispositionWaiting
				e.Reason, e.Fix = elsewhere(m, other)
			}
			entries = append(entries, e)
			continue
		}
		switch m.Status {
		case domain.MilestoneCancelled:
			e.Disposition = DispositionCancelled
		case domain.MilestoneDone:
			in, err := drift.NewInput(ctx, svc, cfg, projectDir, id)
			if err != nil {
				return nil, err
			}
			// Judging moves no branch; the merge step fetches for real.
			if _, err := in.Fetch(ctx, drift.FetchPreview); err != nil {
				return nil, err
			}
			r, err := drift.Check(ctx, in)
			if err != nil {
				return nil, err
			}
			if r.State == drift.StateMerged {
				e.Disposition = DispositionMerged
				break
			}
			e.Disposition = DispositionDoneUnmerged
			e.Reason = r.Summary()
			e.Fix = names.Binary + " milestone merge " + m.ID
			if !cfg.Loop.CommitPerTask && r.State == drift.StateUnchanged && r.Recorded.HeadCommit == r.Recorded.BaseCommit {
				e.noCommits = true
				e.Reason = "has no commits on its branch"
				e.Fix = fmt.Sprintf("commit its work, then run %s milestone reconcile %s --accept", names.Binary, m.ID)
			}
		case domain.MilestoneReady, domain.MilestoneInProgress:
			e.Disposition = DispositionReady
			if force {
				break
			}
			fs, err := DependencyCheck(ctx, svc, cfg, projectDir, id)
			if err != nil {
				return nil, err
			}
			if un := Unsatisfied(fs); len(un) > 0 {
				e.Disposition = DispositionWaiting
				e.Reason = un[0].Message(m.ID)
				e.Fix = un[0].Fix
			}
		case domain.MilestoneBlocked:
			e.Disposition = DispositionBlocked
			e.Reason = "has BLOCKED tasks"
			e.Fix = "unblock them, then rerun"
		default:
			e.Disposition = DispositionNotReady
			e.Reason = "has no TODO tasks"
			if m.Status == domain.MilestoneArticulating {
				e.Reason = "has PROPOSED tasks"
			}
			e.Fix = "/" + names.CommandNamespace + ":articulate " + m.ID
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// elsewhere says why the chain waits at a milestone of another repository, and
// what moves it on.
func elsewhere(m service.MilestoneView, other *drift.OtherRepositoryError) (reason, fix string) {
	if other.Current == drift.PrimaryRepository {
		return fmt.Sprintf("belongs to repository %q, not the primary repository", other.Repository),
			fmt.Sprintf("if it belongs here, run %s milestone update %s --repo \"\"", names.Binary, m.ID)
	}
	reason = fmt.Sprintf("belongs to repository %q, not this clone's repository %q", other.Repository, other.Current)
	if m.Status == domain.MilestoneDone {
		return reason, fmt.Sprintf("in a clone of %q, run %s milestone merge %s, or %[2]s sync once its pull request is merged",
			other.Repository, names.Binary, m.ID)
	}
	return reason, fmt.Sprintf("run %s loop --initiative %s in a clone of %q", names.Binary, m.InitiativeID, other.Repository)
}

// NextStep picks what to do next: the first entry that is neither merged nor
// cancelled decides. With merge, a finished milestone is merged rather than
// stopped at, unless it has nothing to merge.
func NextStep(entries []ChainEntry, merge bool) ChainStep {
	for i := range entries {
		e := &entries[i]
		switch e.Disposition {
		case DispositionMerged, DispositionCancelled:
			continue
		case DispositionReady:
			return ChainStep{Action: ActionRun, Entry: e}
		case DispositionDoneUnmerged:
			if merge && !e.noCommits {
				return ChainStep{Action: ActionMerge, Entry: e}
			}
			stop := *e
			if !stop.noCommits {
				stop.Reason = "needs a merge"
			}
			return ChainStep{Action: ActionStop, Entry: &stop}
		}
		return ChainStep{Action: ActionStop, Entry: e}
	}
	return ChainStep{Action: ActionComplete}
}
