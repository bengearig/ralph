package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

// ImportTaskInput is the input of ImportTask. Position 0 places the task last
// in its milestone.
type ImportTaskInput struct {
	MilestoneID                            int64
	Title, Description, AcceptanceCriteria string
	Status                                 domain.Status
	Reason, Source                         string
	Position                               int
}

// ImportTask creates a task directly in Status, for importing existing
// trackers, and records why as a general note. It returns an error wrapping
// domain.ErrInvalid for a blank title or reason, a negative position, a status
// other than PROPOSED, TODO, BLOCKED, DONE or CANCELLED, or a TODO task
// without a description and acceptance criteria. An unknown milestone is
// store.ErrNotFound and one of an archived initiative is ErrArchived.
func (s *Service) ImportTask(ctx context.Context, in ImportTaskInput) (TaskView, error) {
	if err := s.loopScope.RefuseTask(in.MilestoneID); err != nil {
		return TaskView{}, err
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	in.AcceptanceCriteria = strings.TrimSpace(in.AcceptanceCriteria)
	in.Reason = strings.TrimSpace(in.Reason)
	in.Source = strings.TrimSpace(in.Source)
	if err := domain.RequireText("title", in.Title); err != nil {
		return TaskView{}, err
	}
	if err := domain.RequireText("reason", in.Reason); err != nil {
		return TaskView{}, err
	}
	if err := checkImportStatus(in); err != nil {
		return TaskView{}, err
	}
	if in.Position < 0 {
		return TaskView{}, fmt.Errorf("%w: position must not be negative", domain.ErrInvalid)
	}
	if in.MilestoneID == 0 {
		return TaskView{}, errNoMilestone()
	}
	var view TaskView
	err := s.InTx(ctx, func(tx *Service) error {
		if err := tx.CheckMilestoneWritable(ctx, in.MilestoneID); err != nil {
			return err
		}
		ms, mi, err := tx.ownMilestone(ctx, in.MilestoneID)
		if err != nil {
			return err
		}
		pos := in.Position
		if pos == 0 {
			if pos, err = tx.nextTaskPosition(ctx, in.MilestoneID); err != nil {
				return err
			}
		}
		t := domain.Task{
			MilestoneID:        in.MilestoneID,
			Title:              in.Title,
			Description:        in.Description,
			AcceptanceCriteria: in.AcceptanceCriteria,
			Status:             in.Status,
			Position:           pos,
		}
		if in.Status == domain.StatusBlocked {
			t.BlockedReason = in.Reason
		}
		before, err := tx.derivedStatus(ctx, in.MilestoneID)
		if err != nil {
			return err
		}
		if err := tx.store.CreateTask(ctx, &t); err != nil {
			return err
		}
		body := fmt.Sprintf("Imported as %s: %s", in.Status, in.Reason)
		if in.Source != "" {
			body += fmt.Sprintf(" (source: %s)", in.Source)
		}
		n := domain.TaskNote{TaskID: t.ID, Kind: domain.NoteGeneral, Body: body}
		if err := tx.store.AddTaskNote(ctx, &n); err != nil {
			return err
		}
		it := taskItem(t, ms.InitiativeID)
		if err := tx.chunk(ctx, it); err != nil {
			return err
		}
		view = taskView(t, []domain.TaskNote{n}, false, mi.Implicit)
		if err := tx.fillOneOff(ctx, &view, t); err != nil {
			return err
		}
		if err := tx.record(ctx, event.TaskCreated, domain.KindTask, t.ID, view, event.Change{}); err != nil {
			return err
		}
		return tx.recordMilestoneStatus(ctx, in.MilestoneID, before)
	})
	return view, err
}

func checkImportStatus(in ImportTaskInput) error {
	switch in.Status {
	case domain.StatusProposed, domain.StatusBlocked, domain.StatusDone, domain.StatusCancelled:
		return nil
	case domain.StatusTodo:
		var missing []string
		if in.Description == "" {
			missing = append(missing, "a description")
		}
		if in.AcceptanceCriteria == "" {
			missing = append(missing, "acceptance criteria")
		}
		if len(missing) > 0 {
			return fmt.Errorf("%w: a TODO task needs %s; import it as PROPOSED otherwise",
				domain.ErrInvalid, strings.Join(missing, " and "))
		}
		return nil
	case domain.StatusInProgress:
		return fmt.Errorf("%w: an imported task cannot be IN_PROGRESS because the loop resumes those first; import it as TODO or PROPOSED", domain.ErrInvalid)
	}
	return fmt.Errorf("%w: status %q is not importable; use PROPOSED, TODO, BLOCKED, DONE or CANCELLED", domain.ErrInvalid, in.Status)
}
