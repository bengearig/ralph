package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

// RecordMilestoneGit replaces the recorded git state of a milestone of any
// work, a one-off's hidden one included. Recorded commits need a branch. It
// neither reindexes nor changes updated_at; only the loop and reconcile call
// it.
func (s *Service) RecordMilestoneGit(ctx context.Context, milestoneID int64, g domain.MilestoneGit) error {
	if err := domain.ValidCommit(g.BaseCommit); err != nil {
		return err
	}
	if err := domain.ValidCommit(g.HeadCommit); err != nil {
		return err
	}
	if strings.TrimSpace(g.Branch) == "" && (g.BaseCommit != "" || g.HeadCommit != "") {
		return fmt.Errorf("%w: recorded commits need a branch", domain.ErrInvalid)
	}
	return s.WithImplicit().InTx(ctx, func(tx *Service) error {
		if _, _, err := tx.ownMilestone(ctx, milestoneID); err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindMilestone, milestoneID); err != nil {
			return err
		}
		return tx.store.SetMilestoneGit(ctx, milestoneID, g)
	})
}

// RecordMilestoneHead replaces only the recorded head of a milestone's branch.
// A non-empty head needs a recorded branch.
func (s *Service) RecordMilestoneHead(ctx context.Context, milestoneID int64, head string) error {
	if err := domain.ValidCommit(head); err != nil {
		return err
	}
	return s.WithImplicit().InTx(ctx, func(tx *Service) error {
		m, _, err := tx.ownMilestone(ctx, milestoneID)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindMilestone, milestoneID); err != nil {
			return err
		}
		if strings.TrimSpace(m.Git.Branch) == "" && head != "" {
			return fmt.Errorf("%w: %s has no recorded branch to set a head on",
				domain.ErrInvalid, domain.FormatID(domain.KindMilestone, milestoneID))
		}
		g := m.Git
		g.HeadCommit = head
		return tx.store.SetMilestoneGit(ctx, milestoneID, g)
	})
}

// RecordInitiativeGit replaces an initiative's recorded branch and base commit,
// which are both set or both empty. It neither reindexes nor changes
// updated_at.
func (s *Service) RecordInitiativeGit(ctx context.Context, initiativeID int64, g domain.InitiativeGit) error {
	if err := domain.ValidCommit(g.BaseCommit); err != nil {
		return err
	}
	if (strings.TrimSpace(g.Branch) == "") != (g.BaseCommit == "") {
		return fmt.Errorf("%w: an initiative's branch and base commit are recorded together", domain.ErrInvalid)
	}
	return s.InTx(ctx, func(tx *Service) error {
		if _, err := tx.ownInitiative(ctx, initiativeID); err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindInitiative, initiativeID); err != nil {
			return err
		}
		return tx.store.SetInitiativeGit(ctx, initiativeID, g)
	})
}

// ClearInitiativeGit removes an initiative's recorded branch and base commit.
func (s *Service) ClearInitiativeGit(ctx context.Context, initiativeID int64) error {
	return s.RecordInitiativeGit(ctx, initiativeID, domain.InitiativeGit{})
}

// InitiativeGit returns an initiative's recorded branch and base commit, both
// empty when none is recorded.
func (s *Service) InitiativeGit(ctx context.Context, initiativeID int64) (domain.InitiativeGit, error) {
	i, err := s.ownInitiative(ctx, initiativeID)
	if err != nil {
		return domain.InitiativeGit{}, err
	}
	return i.Git, nil
}

// MilestoneInitiativeGit is InitiativeGit for the initiative of a milestone of
// any work, a one-off's hidden one included.
func (s *Service) MilestoneInitiativeGit(ctx context.Context, milestoneID int64) (domain.InitiativeGit, error) {
	_, i, err := s.WithImplicit().ownMilestone(ctx, milestoneID)
	if err != nil {
		return domain.InitiativeGit{}, err
	}
	return i.Git, nil
}

// RecordTaskCommit records the commit made for a task; an empty hash clears
// it. It neither reindexes nor changes updated_at.
func (s *Service) RecordTaskCommit(ctx context.Context, taskID int64, hash string) error {
	if err := domain.ValidCommit(hash); err != nil {
		return err
	}
	return s.InTx(ctx, func(tx *Service) error {
		if _, _, _, err := tx.ownTask(ctx, taskID); err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindTask, taskID); err != nil {
			return err
		}
		return tx.store.SetTaskCommit(ctx, taskID, hash)
	})
}

// ReopenTask sends a DONE task whose work was lost back to TODO. Only
// reconcile calls it; the transition table keeps DONE terminal. Repeating the
// reopen that left the task as it is changes nothing.
func (s *Service) ReopenTask(ctx context.Context, id int64, reason string) (TaskView, error) {
	if err := domain.RequireText("reason", reason); err != nil {
		return TaskView{}, err
	}
	reason = strings.TrimSpace(reason)
	body := "Reopened by reconcile: " + reason
	var view TaskView
	err := s.InTx(ctx, func(tx *Service) error {
		t, _, _, err := tx.ownTask(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindTask, id); err != nil {
			return err
		}
		if t.Status != domain.StatusDone {
			repeat, err := tx.reopenedWith(ctx, t, body)
			if err != nil {
				return err
			}
			if repeat {
				view, err = tx.GetTask(ctx, id)
				return err
			}
			return fmt.Errorf("%w: only a DONE task can be reopened; %s is %s",
				domain.ErrInvalid, domain.FormatID(domain.KindTask, id), t.Status)
		}
		before, err := tx.derivedStatus(ctx, t.MilestoneID)
		if err != nil {
			return err
		}
		t.Status = domain.StatusTodo
		t.FailureCount = 0
		t.BlockedReason = ""
		if err := tx.store.UpdateTask(ctx, &t); err != nil {
			return err
		}
		if err := tx.store.SetTaskCommit(ctx, id, ""); err != nil {
			return err
		}
		note := domain.TaskNote{TaskID: id, Kind: domain.NoteGeneral, Body: body}
		if err := tx.store.AddTaskNote(ctx, &note); err != nil {
			return err
		}
		if view, err = tx.GetTask(ctx, id); err != nil {
			return err
		}
		change := event.Change{From: string(domain.StatusDone), To: string(domain.StatusTodo)}
		if err := tx.record(ctx, event.TaskStatusChanged, domain.KindTask, id, view, change); err != nil {
			return err
		}
		return tx.recordMilestoneStatus(ctx, t.MilestoneID, before)
	})
	return view, err
}

// reopenedWith reports whether t is still as a reopen that noted body left it.
func (s *Service) reopenedWith(ctx context.Context, t domain.Task, body string) (bool, error) {
	if t.Status != domain.StatusTodo || t.FailureCount != 0 || t.Commit != "" {
		return false, nil
	}
	notes, err := s.store.ListTaskNotes(ctx, t.ID)
	if err != nil {
		return false, err
	}
	return len(notes) > 0 && notes[len(notes)-1].Body == body, nil
}

// DriftResolution is what a reconcile writes to a milestone and its tasks.
type DriftResolution struct {
	// Expected is the record the resolution was computed against.
	Expected domain.MilestoneGit
	// Record replaces the milestone's record; nil keeps it.
	Record *domain.MilestoneGit
	// Reopen lists DONE tasks to send back to TODO; it needs Reason.
	Reopen []int64
	Reason string
	// Commits replaces the recorded commits of tasks.
	Commits []DriftCommit
}

// DriftCommit is a task's commit in a DriftResolution.
type DriftCommit struct {
	TaskID int64
	// Commit is empty to clear the recorded one.
	Commit string
	// Note, when not empty, is added to the task.
	Note string
}

// ApplyDriftResolution writes a resolution to a milestone of any work, a
// one-off's hidden one included, in one transaction. It returns
// store.ErrConflict when the record is no longer the expected one.
func (s *Service) ApplyDriftResolution(ctx context.Context, milestoneID int64, r DriftResolution) error {
	return s.WithImplicit().InTx(ctx, func(tx *Service) error {
		m, i, err := tx.ownMilestone(ctx, milestoneID)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindMilestone, milestoneID); err != nil {
			return err
		}
		work, err := tx.workOfRows(ctx, m, i)
		if err != nil {
			return err
		}
		if m.Git != r.Expected {
			return fmt.Errorf("%w: the recorded branch, base or head of %s changed since the drift was checked",
				store.ErrConflict, work.DisplayID)
		}
		ids := slices.Clone(r.Reopen)
		for _, c := range r.Commits {
			ids = append(ids, c.TaskID)
		}
		for _, id := range ids {
			if err := tx.requireTaskOf(ctx, id, work); err != nil {
				return err
			}
		}

		if r.Record != nil {
			if err := tx.RecordMilestoneGit(ctx, milestoneID, *r.Record); err != nil {
				return fmt.Errorf("recording branch %s: %w", r.Record.Branch, err)
			}
		}
		for _, id := range r.Reopen {
			if _, err := tx.ReopenTask(ctx, id, r.Reason); err != nil {
				return fmt.Errorf("reopening %s: %w", domain.FormatID(domain.KindTask, id), err)
			}
		}
		for _, c := range r.Commits {
			task := domain.FormatID(domain.KindTask, c.TaskID)
			if err := tx.RecordTaskCommit(ctx, c.TaskID, c.Commit); err != nil {
				return fmt.Errorf("recording %s's commit: %w", task, err)
			}
			if c.Note != "" {
				if _, err := tx.AddTaskNote(ctx, c.TaskID, domain.NoteGeneral, c.Note); err != nil {
					return fmt.Errorf("noting %s: %w", task, err)
				}
			}
		}
		return nil
	})
}

// requireTaskOf refuses a task outside the milestone of work.
func (s *Service) requireTaskOf(ctx context.Context, taskID int64, work Work) error {
	t, m, i, err := s.ownTask(ctx, taskID)
	if err != nil {
		return err
	}
	if t.MilestoneID == work.MilestoneID {
		return nil
	}
	owner, err := s.workOfRows(ctx, m, i)
	if err != nil {
		return err
	}
	return fmt.Errorf("%w: %s belongs to %s, not %s",
		domain.ErrInvalid, domain.FormatID(domain.KindTask, taskID), owner.DisplayID, work.DisplayID)
}
