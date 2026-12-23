package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrInvalidTransition marks a status change the task lifecycle does not allow.
var ErrInvalidTransition = errors.New("invalid status transition")

// ErrMissingRequirement marks a transition the lifecycle allows but that lacks
// what it needs. Such an error matches ErrInvalidTransition too.
var ErrMissingRequirement = errors.New("missing requirement")

type missingRequirement struct{ error }

func (e missingRequirement) Unwrap() []error { return []error{e.error, ErrMissingRequirement} }

// Derived milestone statuses; a milestone's status is computed from its tasks.
const (
	MilestoneEmpty        = "EMPTY"
	MilestoneArticulating = "ARTICULATING"
	MilestoneReady        = "READY"
	MilestoneInProgress   = "IN_PROGRESS"
	MilestoneBlocked      = "BLOCKED"
	MilestoneDone         = "DONE"
	MilestoneCancelled    = "CANCELLED"
)

var transitions = map[Status][]Status{
	StatusProposed:   {StatusTodo, StatusCancelled},
	StatusTodo:       {StatusInProgress, StatusProposed, StatusCancelled},
	StatusInProgress: {StatusDone, StatusTodo, StatusBlocked, StatusProposed},
	StatusBlocked:    {StatusTodo, StatusProposed, StatusCancelled},
	StatusCancelled:  nil,
	StatusDone:       nil,
}

// Statuses returns every status in lifecycle order.
func Statuses() []Status {
	return []Status{StatusProposed, StatusTodo, StatusInProgress, StatusBlocked, StatusCancelled, StatusDone}
}

// MilestoneStatuses returns every derived milestone status.
func MilestoneStatuses() []string {
	return []string{MilestoneEmpty, MilestoneArticulating, MilestoneReady, MilestoneInProgress, MilestoneBlocked, MilestoneDone, MilestoneCancelled}
}

// ParseStatus accepts a status case-insensitively, with dashes or spaces in
// place of underscores.
func ParseStatus(s string) (Status, error) {
	norm := strings.ToUpper(strings.TrimSpace(s))
	norm = strings.NewReplacer("-", "_", " ", "_").Replace(norm)
	st := Status(norm)
	if _, ok := transitions[st]; !ok {
		return "", fmt.Errorf("%w: unknown status %q (expected one of %s)", ErrInvalid, s, joinStatuses(Statuses()))
	}
	return st, nil
}

func joinStatuses(ss []Status) string {
	names := make([]string, len(ss))
	for i, s := range ss {
		names[i] = string(s)
	}
	return strings.Join(names, ", ")
}

// Terminal reports whether no further transitions are possible.
func (s Status) Terminal() bool { return len(transitions[s]) == 0 }

// AllowedNext lists the statuses reachable from s.
func (s Status) AllowedNext() []Status { return slices.Clone(transitions[s]) }

// CanTransition reports whether the state machine permits from to to.
func CanTransition(from, to Status) bool {
	return slices.Contains(transitions[from], to)
}

// CheckTransition validates moving t to status to, including the guards that
// make TODO mean ready to loop and BLOCKED mean explained.
func (t Task) CheckTransition(to Status, reason string) error {
	id := FormatID(KindTask, t.ID)
	if !CanTransition(t.Status, to) {
		next := "none; it is terminal"
		if allowed := transitions[t.Status]; len(allowed) > 0 {
			next = joinStatuses(allowed)
		}
		return fmt.Errorf("%w: %s cannot move from %s to %s (allowed: %s)",
			ErrInvalidTransition, id, t.Status, to, next)
	}
	switch to {
	case StatusTodo:
		var missing []string
		if strings.TrimSpace(t.Description) == "" {
			missing = append(missing, "description")
		}
		if strings.TrimSpace(t.AcceptanceCriteria) == "" {
			missing = append(missing, "acceptance criteria")
		}
		if len(missing) > 0 {
			return missingRequirement{fmt.Errorf("%w: %s is not articulated enough for TODO; add %s first",
				ErrInvalidTransition, id, strings.Join(missing, " and "))}
		}
	case StatusBlocked:
		if strings.TrimSpace(reason) == "" {
			return missingRequirement{fmt.Errorf("%w: moving %s to BLOCKED requires a reason", ErrInvalidTransition, id)}
		}
	}
	return nil
}

// ApplyTransition mutates t for a move to the given status without validating
// it. A failed iteration (IN_PROGRESS to TODO) counts toward the stall
// threshold; reaching DONE resets the count.
func (t *Task) ApplyTransition(to Status, reason string) {
	from := t.Status
	t.Status = to
	switch {
	case to == StatusBlocked:
		t.BlockedReason = strings.TrimSpace(reason)
	case from == StatusBlocked:
		t.BlockedReason = ""
	}
	switch {
	case from == StatusInProgress && to == StatusTodo:
		t.FailureCount++
	case to == StatusDone:
		t.FailureCount = 0
	}
}

// TransitionNoteKind classifies the note recorded alongside a transition.
func TransitionNoteKind(from, to Status) NoteKind {
	switch {
	case to == StatusBlocked, to == StatusProposed && from != StatusTodo:
		return NoteKickback
	case from == StatusInProgress:
		return NoteIteration
	}
	return NoteGeneral
}

// Stalled reports whether t has failed at least threshold iterations. A
// threshold of zero or less disables the check.
func (t Task) Stalled(threshold int) bool {
	return threshold > 0 && t.FailureCount >= threshold
}

// MilestoneStatus derives a milestone's status from its tasks.
func MilestoneStatus(tasks []Task) string {
	if len(tasks) == 0 {
		return MilestoneEmpty
	}
	count := map[Status]int{}
	for _, t := range tasks {
		count[t.Status]++
	}
	n := len(tasks)
	switch {
	case count[StatusCancelled] == n:
		return MilestoneCancelled
	case count[StatusDone]+count[StatusCancelled] == n:
		return MilestoneDone
	case count[StatusBlocked] > 0:
		return MilestoneBlocked
	case count[StatusInProgress] > 0 || count[StatusDone] > 0:
		return MilestoneInProgress
	case count[StatusProposed] > 0:
		return MilestoneArticulating
	}
	return MilestoneReady
}
