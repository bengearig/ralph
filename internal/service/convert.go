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

// ConvertOneOff clears the implicit marker of a one-off's initiative, making
// it and its milestone ordinary. It returns store.ErrNotFound for an unknown
// task, an error wrapping domain.ErrInvalid when the task is not a one-off,
// and ErrArchived when its initiative is archived. Nothing else changes.
func (s *Service) ConvertOneOff(ctx context.Context, taskID int64) (ConvertedOneOff, error) {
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
			if err := tx.loopGuard(ctx, "convert", what, []int64{m.ID}); err != nil {
				return err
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

		plain := *tx
		plain.implicitOK = false
		if out.Initiative, err = plain.GetInitiative(ctx, i.ID); err != nil {
			return err
		}
		if out.Milestone, err = plain.GetMilestone(ctx, m.ID); err != nil {
			return err
		}
		if out.Task, err = plain.GetTask(ctx, t.ID); err != nil {
			return err
		}
		if err := tx.record(ctx, event.InitiativeCreated, domain.KindInitiative, i.ID, out.Initiative, event.Change{}); err != nil {
			return err
		}
		if err := tx.record(ctx, event.MilestoneCreated, domain.KindMilestone, m.ID, out.Milestone, event.Change{}); err != nil {
			return err
		}
		return tx.record(ctx, event.TaskUpdated, domain.KindTask, t.ID, out.Task, event.Change{})
	})
	if err != nil {
		return ConvertedOneOff{}, err
	}
	return out, nil
}
