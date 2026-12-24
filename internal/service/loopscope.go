package service

import (
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
)

// LoopScope is what a loop's agent session works on. Such a session creates no
// initiatives, milestones or one-off tasks, and tasks only in MilestoneID, or
// none at all when OneOff.
type LoopScope struct {
	MilestoneID int64
	OneOff      bool
}

// Refuse refuses creating what in a loop session. A nil scope refuses nothing.
func (l *LoopScope) Refuse(what string) error {
	switch {
	case l == nil:
		return nil
	case l.OneOff:
		return fmt.Errorf("%w: it cannot create %s; this loop runs a one-off task, so fix required work that fits now, mark that task BLOCKED if it cannot be finished without the rest, and record anything else as a SUGGESTION note with task_add_note",
			ErrOutsideLoop, what)
	}
	m := domain.FormatID(domain.KindMilestone, l.MilestoneID)
	return fmt.Errorf("%w: it cannot create %s; fix required work that fits now, add required work that does not to %s with task_create, mark the current task BLOCKED if it cannot be finished without it, and record anything else as a SUGGESTION note with task_add_note",
		ErrOutsideLoop, what, m)
}

// RefuseTask refuses a task in a milestone the loop session is not looping. A
// one-off's milestone holds its one task, so it takes no other.
func (l *LoopScope) RefuseTask(milestoneID int64) error {
	switch {
	case l == nil:
		return nil
	case l.OneOff:
		return l.Refuse("a task")
	case l.MilestoneID == milestoneID:
		return nil
	}
	return l.Refuse("a task in another milestone")
}

// RefuseReceive refuses receiving an issue, as a one-off task or as an
// initiative.
func (l *LoopScope) RefuseReceive(asTask bool) error {
	if asTask {
		return l.Refuse("a one-off task")
	}
	return l.Refuse("an initiative")
}

// CheckReceive reports whether receiving an issue, as a one-off task or as an
// initiative, is allowed, so that a caller can refuse before reading it.
func (s *Service) CheckReceive(asTask bool) error {
	return s.loopScope.RefuseReceive(asTask)
}
