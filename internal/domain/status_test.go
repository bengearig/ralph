package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestStatusesAndParse(t *testing.T) {
	t.Parallel()
	want := []Status{StatusProposed, StatusTodo, StatusInProgress, StatusBlocked, StatusCancelled, StatusDone}
	if got := Statuses(); !slices.Equal(got, want) {
		t.Fatalf("Statuses() = %v, want %v", got, want)
	}
	for in, exp := range map[string]Status{
		"in-progress": StatusInProgress,
		"IN PROGRESS": StatusInProgress,
		" done ":      StatusDone,
	} {
		got, err := ParseStatus(in)
		if err != nil || got != exp {
			t.Errorf("ParseStatus(%q) = %q, %v; want %q", in, got, err, exp)
		}
	}
	_, err := ParseStatus("later")
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	for _, s := range want {
		if !strings.Contains(err.Error(), string(s)) {
			t.Errorf("error %q does not list %s", err, s)
		}
	}
}

func TestTransitionTable(t *testing.T) {
	t.Parallel()
	allowed := map[Status][]Status{
		StatusProposed:   {StatusTodo, StatusCancelled},
		StatusTodo:       {StatusInProgress, StatusProposed, StatusCancelled},
		StatusInProgress: {StatusDone, StatusTodo, StatusBlocked, StatusProposed},
		StatusBlocked:    {StatusTodo, StatusProposed, StatusCancelled},
	}
	cases := 0
	for _, from := range Statuses() {
		for _, to := range Statuses() {
			cases++
			want := slices.Contains(allowed[from], to)
			if got := CanTransition(from, to); got != want {
				t.Errorf("CanTransition(%s, %s) = %v, want %v", from, to, got, want)
			}
		}
		if got := from.AllowedNext(); !slices.Equal(got, allowed[from]) && len(got)+len(allowed[from]) > 0 {
			t.Errorf("AllowedNext(%s) = %v, want %v", from, got, allowed[from])
		}
		wantTerm := from == StatusCancelled || from == StatusDone
		if from.Terminal() != wantTerm {
			t.Errorf("Terminal(%s) = %v, want %v", from, from.Terminal(), wantTerm)
		}
	}
	if cases != 36 {
		t.Fatalf("cases = %d, want 36", cases)
	}

	next := StatusTodo.AllowedNext()
	next[0] = StatusDone
	if got := StatusTodo.AllowedNext()[0]; got != StatusInProgress {
		t.Fatalf("AllowedNext shares storage with the table: first = %s", got)
	}
}

func TestCheckTransitionGuards(t *testing.T) {
	t.Parallel()
	task := func(status Status, desc, ac string) Task {
		return Task{ID: 7, Status: status, Description: desc, AcceptanceCriteria: ac}
	}

	err := task(StatusProposed, " ", "").CheckTransition(StatusTodo, "")
	if !errors.Is(err, ErrInvalidTransition) || !errors.Is(err, ErrMissingRequirement) ||
		!strings.Contains(err.Error(), "description and acceptance criteria") {
		t.Errorf("both blank: err = %v", err)
	}
	err = task(StatusProposed, "", "ac").CheckTransition(StatusTodo, "")
	if err == nil || !strings.Contains(err.Error(), "add description first") {
		t.Errorf("missing description: err = %v", err)
	}
	err = task(StatusProposed, "d", "").CheckTransition(StatusTodo, "")
	if err == nil || !strings.Contains(err.Error(), "add acceptance criteria first") {
		t.Errorf("missing criteria: err = %v", err)
	}
	if err := task(StatusProposed, "d", "ac").CheckTransition(StatusTodo, ""); err != nil {
		t.Errorf("articulated task: err = %v", err)
	}

	inProgress := task(StatusInProgress, "d", "ac")
	if err := inProgress.CheckTransition(StatusBlocked, "  "); !errors.Is(err, ErrInvalidTransition) ||
		!errors.Is(err, ErrMissingRequirement) {
		t.Errorf("blank reason: err = %v", err)
	}
	if err := inProgress.CheckTransition(StatusBlocked, "need help"); err != nil {
		t.Errorf("with reason: err = %v", err)
	}

	err = task(StatusDone, "d", "ac").CheckTransition(StatusTodo, "")
	if !errors.Is(err, ErrInvalidTransition) || errors.Is(err, ErrMissingRequirement) || !strings.Contains(err.Error(), "T-7") || !strings.Contains(err.Error(), "none; it is terminal") {
		t.Errorf("DONE to TODO: err = %v", err)
	}
	err = task(StatusProposed, "d", "ac").CheckTransition(StatusDone, "")
	if err == nil || !strings.Contains(err.Error(), "TODO, CANCELLED") {
		t.Errorf("PROPOSED to DONE: err = %v", err)
	}
}

func TestApplyTransition(t *testing.T) {
	t.Parallel()
	task := Task{Status: StatusInProgress}
	task.ApplyTransition(StatusTodo, "")
	task.Status = StatusInProgress
	task.ApplyTransition(StatusTodo, "")
	if task.FailureCount != 2 {
		t.Fatalf("FailureCount = %d, want 2", task.FailureCount)
	}
	task.Status = StatusInProgress
	task.ApplyTransition(StatusDone, "")
	if task.FailureCount != 0 || task.Status != StatusDone {
		t.Fatalf("after DONE: %+v", task)
	}

	task = Task{Status: StatusInProgress}
	task.ApplyTransition(StatusBlocked, "  stuck  ")
	if task.BlockedReason != "stuck" || task.Status != StatusBlocked {
		t.Fatalf("after BLOCKED: %+v", task)
	}
	task.ApplyTransition(StatusTodo, "")
	if task.BlockedReason != "" || task.FailureCount != 0 {
		t.Fatalf("after leaving BLOCKED: %+v", task)
	}
}

func TestTransitionNoteKind(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		from, to Status
		want     NoteKind
	}{
		{StatusInProgress, StatusBlocked, NoteKickback},
		{StatusInProgress, StatusProposed, NoteKickback},
		{StatusBlocked, StatusProposed, NoteKickback},
		{StatusTodo, StatusProposed, NoteGeneral},
		{StatusInProgress, StatusDone, NoteIteration},
		{StatusInProgress, StatusTodo, NoteIteration},
		{StatusProposed, StatusTodo, NoteGeneral},
	} {
		if got := TransitionNoteKind(c.from, c.to); got != c.want {
			t.Errorf("TransitionNoteKind(%s, %s) = %s, want %s", c.from, c.to, got, c.want)
		}
	}
}

func TestStalled(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		failures, threshold int
		want                bool
	}{
		{5, 0, false},
		{5, -1, false},
		{2, 3, false},
		{3, 3, true},
		{4, 3, true},
	} {
		if got := (Task{FailureCount: c.failures}).Stalled(c.threshold); got != c.want {
			t.Errorf("Stalled(failures=%d, threshold=%d) = %v, want %v", c.failures, c.threshold, got, c.want)
		}
	}
}

func TestMilestoneStatus(t *testing.T) {
	t.Parallel()
	mk := func(ss ...Status) []Task {
		tasks := make([]Task, len(ss))
		for i, s := range ss {
			tasks[i] = Task{Status: s}
		}
		return tasks
	}
	if got := MilestoneStatuses(); !slices.Equal(got, []string{"EMPTY", "ARTICULATING", "READY", "IN_PROGRESS", "BLOCKED", "DONE", "CANCELLED"}) {
		t.Fatalf("MilestoneStatuses() = %v", got)
	}
	for _, c := range []struct {
		name  string
		tasks []Task
		want  string
	}{
		{"no tasks", nil, MilestoneEmpty},
		{"only cancelled", mk(StatusCancelled, StatusCancelled), MilestoneCancelled},
		{"done and cancelled", mk(StatusDone, StatusCancelled), MilestoneDone},
		{"all done", mk(StatusDone), MilestoneDone},
		{"blocked and in progress", mk(StatusBlocked, StatusInProgress), MilestoneBlocked},
		{"blocked and proposed", mk(StatusBlocked, StatusProposed), MilestoneBlocked},
		{"in progress", mk(StatusInProgress, StatusTodo), MilestoneInProgress},
		{"done and proposed", mk(StatusDone, StatusProposed), MilestoneInProgress},
		{"proposed and todo", mk(StatusProposed, StatusTodo), MilestoneArticulating},
		{"cancelled and proposed", mk(StatusCancelled, StatusProposed), MilestoneArticulating},
		{"todo only", mk(StatusTodo, StatusCancelled), MilestoneReady},
	} {
		if got := MilestoneStatus(c.tasks); got != c.want {
			t.Errorf("%s: MilestoneStatus = %s, want %s", c.name, got, c.want)
		}
	}
}
