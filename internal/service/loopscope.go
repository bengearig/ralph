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

// refuseInLoop refuses creating what in a loop session.
func (s *Service) refuseInLoop(what string) error {
	switch {
	case s.loopScope == nil:
		return nil
	case s.loopScope.OneOff:
		return fmt.Errorf("%w: it cannot create %s; this loop runs a one-off task, so fix required work that fits now, mark that task BLOCKED if it cannot be finished without the rest, and record anything else as a SUGGESTION note with task_add_note",
			ErrOutsideLoop, what)
	}
	m := domain.FormatID(domain.KindMilestone, s.loopScope.MilestoneID)
	return fmt.Errorf("%w: it cannot create %s; fix required work that fits now, add required work that does not to %s with task_create, mark the current task BLOCKED if it cannot be finished without it, and record anything else as a SUGGESTION note with task_add_note",
		ErrOutsideLoop, what, m)
}

// refuseTaskInLoop refuses a task in a milestone the loop session is not
// looping. A one-off's milestone holds its one task, so it takes no other.
func (s *Service) refuseTaskInLoop(milestoneID int64) error {
	switch {
	case s.loopScope == nil:
		return nil
	case s.loopScope.OneOff:
		return s.refuseInLoop("a task")
	case s.loopScope.MilestoneID == milestoneID:
		return nil
	}
	return s.refuseInLoop("a task in another milestone")
}

// CheckReceive reports whether receiving an issue, as a one-off task or as an
// initiative, is allowed, so that a caller can refuse before reading it.
func (s *Service) CheckReceive(asTask bool) error {
	if asTask {
		return s.refuseInLoop("a one-off task")
	}
	return s.refuseInLoop("an initiative")
}
