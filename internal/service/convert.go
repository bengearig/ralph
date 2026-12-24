package service

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

// ConvertedOneOff is a one-off task with the initiative and milestone that
// became real when it was converted.
type ConvertedOneOff struct {
	Task       TaskView       `json:"task"`
	Initiative InitiativeView `json:"initiative"`
	Milestone  MilestoneView  `json:"milestone"`
}

// ConvertInput is the optional input of ConvertOneOff. A nil Repository keeps
// the one-off's; an empty one returns it to the primary repository.
type ConvertInput struct {
	Repository *string
}

// ConvertOneOff clears the implicit marker of a one-off's initiative, making
// it and its milestone ordinary. It returns store.ErrNotFound for an unknown
// task, an error wrapping domain.ErrInvalid when the task is not a one-off,
// and ErrArchived when its initiative is archived. A Repository is applied as
// UpdateMilestone applies one; nothing else changes.
func (s *Service) ConvertOneOff(ctx context.Context, taskID int64, in ConvertInput) (ConvertedOneOff, error) {
	if err := s.loopScope.Refuse("an initiative from a one-off task"); err != nil {
		return ConvertedOneOff{}, err
	}
	var out ConvertedOneOff
	err := s.WithImplicit().InTx(ctx, func(tx *Service) error {
		t, m, i, err := tx.ownTask(ctx, taskID)
		if err != nil {
			return err
		}
		what := domain.FormatID(domain.KindTask, taskID)
		if !i.Implicit {
			return fmt.Errorf("%w: %s is not a one-off task", domain.ErrInvalid, what)
		}
		if err := tx.requireWritable(ctx, domain.KindInitiative, i.ID); err != nil {
			return err
		}
		if tx.loopGuard != nil {
			if err := tx.loopGuard(ctx, tx.store, "convert", what, []int64{m.ID}); err != nil {
				return err
			}
		}
		if in.Repository != nil {
			before := m
			if err := tx.setRepository(ctx, &m, *in.Repository, what); err != nil {
				return err
			}
			if m != before {
				if err := tx.store.UpdateMilestone(ctx, &m); err != nil {
					return err
				}
			}
		}
		if err := tx.store.ClearInitiativeImplicit(ctx, i.ID); err != nil {
			return err
		}
		i.Implicit = false
		if err := tx.chunk(ctx, initiativeItem(i)); err != nil {
			return err
		}
		if err := tx.chunk(ctx, milestoneItem(m)); err != nil {
			return err
		}
		body := fmt.Sprintf("Converted from a one-off task to initiative %s, milestone %s.",
			domain.FormatID(domain.KindInitiative, i.ID), domain.FormatID(domain.KindMilestone, m.ID))
		if _, err := tx.AddTaskNote(ctx, t.ID, domain.NoteGeneral, body); err != nil {
			return err
		}

		out, err = tx.recordConversion(ctx, i.ID, m.ID, t.ID)
		return err
	})
	if err != nil {
		return ConvertedOneOff{}, err
	}
	return out, nil
}

// recordConversion records the events of a one-off that has become ordinary:
// its initiative and milestone created, its task updated.
func (s *Service) recordConversion(ctx context.Context, initiativeID, milestoneID, taskID int64) (ConvertedOneOff, error) {
	plain := *s
	plain.implicitOK = false
	var out ConvertedOneOff
	var err error
	if out.Initiative, err = plain.GetInitiative(ctx, initiativeID); err != nil {
		return ConvertedOneOff{}, err
	}
	if out.Milestone, err = plain.GetMilestone(ctx, milestoneID); err != nil {
		return ConvertedOneOff{}, err
	}
	if out.Task, err = plain.GetTask(ctx, taskID); err != nil {
		return ConvertedOneOff{}, err
	}
	if err := s.record(ctx, event.InitiativeCreated, domain.KindInitiative, initiativeID, out.Initiative, event.Change{}); err != nil {
		return ConvertedOneOff{}, err
	}
	if err := s.record(ctx, event.MilestoneCreated, domain.KindMilestone, milestoneID, out.Milestone, event.Change{}); err != nil {
		return ConvertedOneOff{}, err
	}
	return out, s.record(ctx, event.TaskUpdated, domain.KindTask, taskID, out.Task, event.Change{})
}
