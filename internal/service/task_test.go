package service

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

func taskSvc(t *testing.T, threshold int) (*Service, store.Store, domain.Project) {
	t.Helper()
	st := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(st, Options{ProjectID: implicit.Project.ID, StallThreshold: threshold})
	if err != nil {
		t.Fatal(err)
	}
	return svc, st, implicit.Project
}

func taskMilestone(t *testing.T, svc *Service) (initiative, milestone int64) {
	t.Helper()
	initiative = newInitiative(t, svc, "Init")
	return initiative, milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: initiative, Title: "M"}))
}

func newTask(t *testing.T, svc *Service, in TaskInput) (TaskView, int64) {
	t.Helper()
	v, err := svc.CreateTask(t.Context(), in)
	if err != nil {
		t.Fatalf("CreateTask(%+v): %v", in, err)
	}
	id, err := domain.ParseID(domain.KindTask, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	return v, id
}

func readyTask(t *testing.T, svc *Service, ms int64, title string) int64 {
	t.Helper()
	_, id := newTask(t, svc, TaskInput{MilestoneID: ms, Title: title, Description: "d", AcceptanceCriteria: "a"})
	return id
}

func mustSet(t *testing.T, svc *Service, id int64, to domain.Status, reason string) TaskView {
	t.Helper()
	v, err := svc.SetTaskStatus(t.Context(), id, to, reason)
	if err != nil {
		t.Fatalf("SetTaskStatus(%d, %s): %v", id, to, err)
	}
	return v
}

func TestCreateTask(t *testing.T) {
	t.Parallel()
	svc, st, _ := taskSvc(t, 0)
	ctx := t.Context()
	in, ms := taskMilestone(t, svc)

	v, _ := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "  First  ", Description: " d ", AcceptanceCriteria: " a "})
	if v.ID != "T-1" || v.Title != "First" || v.Description != "d" || v.AcceptanceCriteria != "a" ||
		v.Status != "PROPOSED" || v.Position != 1 || v.MilestoneID != "M-1" || v.Archived {
		t.Errorf("view = %+v", v)
	}
	if second, _ := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "Second"}); second.Position != 2 {
		t.Errorf("appended position = %d", second.Position)
	}
	if kept, _ := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "Kept", Position: 9}); kept.Position != 9 {
		t.Errorf("explicit position = %d", kept.Position)
	}
	if last, _ := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "Last"}); last.Position != 10 {
		t.Errorf("position after 9 = %d", last.Position)
	}

	for name, task := range map[string]TaskInput{
		"blank title":       {MilestoneID: ms, Title: " "},
		"negative position": {MilestoneID: ms, Title: "X", Position: -1},
	} {
		if _, err := svc.CreateTask(ctx, task); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}

	other := domain.Project{Slug: "other", Name: "Other"}
	mustCreate(t, st.CreateProject(ctx, &other))
	w := seedWorld(t, st, other)
	if _, err := svc.CreateTask(ctx, TaskInput{MilestoneID: w.milestone.ID, Title: "X"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another project's milestone: err = %v, want ErrNotFound", err)
	}
	if _, err := svc.CreateTask(ctx, TaskInput{MilestoneID: 999, Title: "X"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown milestone: err = %v, want ErrNotFound", err)
	}

	mustCreate(t, st.SetInitiativeArchived(ctx, in, time.Now()))
	if _, err := svc.CreateTask(ctx, TaskInput{MilestoneID: ms, Title: "X"}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived initiative: err = %v, want ErrArchived", err)
	}
}

func TestUpdateTaskUnchanged(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	in, ms := taskMilestone(t, svc)

	_, id := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "T", Description: "d", AcceptanceCriteria: "a"})
	mustSet(t, svc, id, domain.StatusTodo, "ready")
	stored := mustGetTask(t, svc, id)

	for name, patch := range map[string]TaskPatch{
		"empty":         {},
		"stored values": {Title: strPtr(" T "), Description: strPtr("\n d \n"), AcceptanceCriteria: strPtr(" a "), Position: &stored.Position},
	} {
		row, err := st.GetTask(ctx, id)
		mustCreate(t, err)
		events := len(eventsOf(t, st, p.ID))
		got, err := svc.UpdateTask(ctx, id, patch)
		// An update's view has no notes.
		want := stored
		want.Notes = nil
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: view = %+v, %v; want %+v", name, got, err, want)
		}
		after, err := st.GetTask(ctx, id)
		mustCreate(t, err)
		if !after.UpdatedAt.Equal(row.UpdatedAt) {
			t.Errorf("%s: updated_at moved from %v to %v", name, row.UpdatedAt, after.UpdatedAt)
		}
		requireTypes(t, eventsAfter(t, st, p.ID, events))
	}

	row, err := st.GetTask(ctx, id)
	mustCreate(t, err)
	events := len(eventsOf(t, st, p.ID))
	_, err = svc.UpdateTask(ctx, id, TaskPatch{AcceptanceCriteria: strPtr("b")})
	mustCreate(t, err)
	after, err := st.GetTask(ctx, id)
	mustCreate(t, err)
	if !after.UpdatedAt.After(row.UpdatedAt) {
		t.Errorf("a change left updated_at at %v", row.UpdatedAt)
	}
	requireTypes(t, eventsAfter(t, st, p.ID, events), event.TaskUpdated)

	mustSet(t, svc, id, domain.StatusInProgress, "")
	mustSet(t, svc, id, domain.StatusDone, "")
	if _, err := svc.UpdateTask(ctx, id, TaskPatch{}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("DONE: err = %v, want ErrInvalid", err)
	}
	cancelled := readyTask(t, svc, ms, "Cancelled")
	mustSet(t, svc, cancelled, domain.StatusCancelled, "")
	if _, err := svc.UpdateTask(ctx, cancelled, TaskPatch{}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("CANCELLED: err = %v, want ErrInvalid", err)
	}
	open := readyTask(t, svc, ms, "Open")
	mustCreate(t, st.SetInitiativeArchived(ctx, in, time.Now()))
	if _, err := svc.UpdateTask(ctx, open, TaskPatch{}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: err = %v, want ErrArchived", err)
	}
}

func TestUpdateTask(t *testing.T) {
	t.Parallel()
	svc, st, _ := taskSvc(t, 0)
	ctx := t.Context()
	in, ms := taskMilestone(t, svc)
	str := func(s string) *string { return &s }
	pos := func(p int) *int { return &p }

	_, id := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "T"})
	v, err := svc.UpdateTask(ctx, id, TaskPatch{Title: str(" New "), Description: str(" desc "), AcceptanceCriteria: str(" crit "), Position: pos(4)})
	if err != nil || v.Title != "New" || v.Description != "desc" || v.AcceptanceCriteria != "crit" || v.Position != 4 {
		t.Fatalf("update = %+v, %v", v, err)
	}
	if v, err = svc.UpdateTask(ctx, id, TaskPatch{Description: str("")}); err != nil || v.Description != "" {
		t.Errorf("PROPOSED may clear the description: %+v, %v", v, err)
	}
	if _, err := svc.UpdateTask(ctx, id, TaskPatch{Title: str(" ")}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("blank title: err = %v", err)
	}
	if _, err := svc.UpdateTask(ctx, id, TaskPatch{Position: pos(0)}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("position 0: err = %v", err)
	}

	todo := readyTask(t, svc, ms, "Todo")
	mustSet(t, svc, todo, domain.StatusTodo, "")
	for name, p := range map[string]TaskPatch{
		"clear description": {Description: str("")},
		"clear criteria":    {AcceptanceCriteria: str("  ")},
	} {
		_, err := svc.UpdateTask(ctx, todo, p)
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "PROPOSED") {
			t.Errorf("TODO %s: err = %v", name, err)
		}
	}
	if v, err := svc.UpdateTask(ctx, todo, TaskPatch{Title: str("Renamed"), Description: str("other")}); err != nil || v.Title != "Renamed" || v.Description != "other" {
		t.Errorf("TODO edit = %+v, %v", v, err)
	}

	done := readyTask(t, svc, ms, "Done")
	mustSet(t, svc, done, domain.StatusTodo, "")
	mustSet(t, svc, done, domain.StatusInProgress, "")
	mustSet(t, svc, done, domain.StatusDone, "")
	if _, err := svc.UpdateTask(ctx, done, TaskPatch{Title: str("x")}); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "can no longer be edited") {
		t.Errorf("DONE: err = %v", err)
	}
	cancelled := readyTask(t, svc, ms, "Cancelled")
	mustSet(t, svc, cancelled, domain.StatusCancelled, "")
	if _, err := svc.UpdateTask(ctx, cancelled, TaskPatch{Title: str("x")}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("CANCELLED: err = %v", err)
	}

	mustCreate(t, st.SetInitiativeArchived(ctx, in, time.Now()))
	if _, err := svc.UpdateTask(ctx, id, TaskPatch{Title: str("x")}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: err = %v", err)
	}
	if _, err := svc.UpdateTask(ctx, 999, TaskPatch{}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown: err = %v", err)
	}
}

func TestSetTaskStatusTransitions(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	ctx := t.Context()
	_, ms := taskMilestone(t, svc)

	path := map[domain.Status][]domain.Status{
		domain.StatusProposed:   nil,
		domain.StatusTodo:       {domain.StatusTodo},
		domain.StatusInProgress: {domain.StatusTodo, domain.StatusInProgress},
		domain.StatusBlocked:    {domain.StatusTodo, domain.StatusInProgress, domain.StatusBlocked},
		domain.StatusCancelled:  {domain.StatusCancelled},
		domain.StatusDone:       {domain.StatusTodo, domain.StatusInProgress, domain.StatusDone},
	}
	for _, from := range domain.Statuses() {
		for _, to := range domain.Statuses() {
			id := readyTask(t, svc, ms, string(from)+">"+string(to))
			for _, step := range path[from] {
				mustSet(t, svc, id, step, "setup")
			}
			v, err := svc.SetTaskStatus(ctx, id, to, "because")
			if domain.CanTransition(from, to) {
				if err != nil || v.Status != string(to) {
					t.Errorf("%s -> %s: %+v, %v", from, to, v, err)
				}
				continue
			}
			if !errors.Is(err, domain.ErrInvalid) || !errors.Is(err, domain.ErrInvalidTransition) {
				t.Errorf("%s -> %s: err = %v, want ErrInvalid", from, to, err)
			}
		}
	}

	id := readyTask(t, svc, ms, "blocked")
	mustSet(t, svc, id, domain.StatusTodo, "")
	mustSet(t, svc, id, domain.StatusInProgress, "")
	if _, err := svc.SetTaskStatus(ctx, id, domain.StatusBlocked, "  "); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("BLOCKED without reason: err = %v", err)
	}
	v := mustSet(t, svc, id, domain.StatusBlocked, " waiting ")
	if v.BlockedReason != "waiting" || len(v.Notes) != 1 || v.Notes[0].Kind != "KICKBACK" || v.Notes[0].Body != "IN_PROGRESS → BLOCKED: waiting" {
		t.Errorf("blocked view = %+v", v)
	}
	v = mustSet(t, svc, id, domain.StatusTodo, "")
	if v.BlockedReason != "" || len(v.Notes) != 1 {
		t.Errorf("unblocked view = %+v", v)
	}
	v = mustSet(t, svc, id, domain.StatusInProgress, "go")
	if v.Notes[1].Kind != "NOTE" || v.Notes[1].Body != "TODO → IN_PROGRESS: go" {
		t.Errorf("note = %+v", v.Notes[1])
	}
	v = mustSet(t, svc, id, domain.StatusTodo, "retry")
	if v.Notes[2].Kind != "ITERATION" || v.Notes[2].Body != "IN_PROGRESS → TODO: retry" || v.FailureCount != 1 {
		t.Errorf("note = %+v, view = %+v", v.Notes[2], v)
	}

	_, bare := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "bare"})
	if _, err := svc.SetTaskStatus(ctx, bare, domain.StatusTodo, ""); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "description and acceptance criteria") {
		t.Errorf("PROPOSED -> TODO without either: err = %v", err)
	}
	text := "x"
	if _, err := svc.UpdateTask(ctx, bare, TaskPatch{Description: &text}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetTaskStatus(ctx, bare, domain.StatusTodo, ""); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "acceptance criteria") {
		t.Errorf("without criteria: err = %v", err)
	}
}

func TestStallStatute(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	svc, _, _ := taskSvc(t, 3)
	_, ms := taskMilestone(t, svc)
	id := readyTask(t, svc, ms, "stalls")
	mustSet(t, svc, id, domain.StatusTodo, "")
	for i := 1; i <= 2; i++ {
		mustSet(t, svc, id, domain.StatusInProgress, "")
		if v := mustSet(t, svc, id, domain.StatusTodo, "attempt failed"); v.Status != "TODO" || v.FailureCount != i {
			t.Fatalf("failure %d: %+v", i, v)
		}
	}
	mustSet(t, svc, id, domain.StatusInProgress, "")
	v := mustSet(t, svc, id, domain.StatusTodo, "tests red")
	want := "Stall Statute: 3 consecutive failed iterations; last: tests red"
	last := v.Notes[len(v.Notes)-1]
	if v.Status != "BLOCKED" || v.BlockedReason != want || v.FailureCount != 3 || last.Kind != "KICKBACK" || last.Body != "IN_PROGRESS → BLOCKED: "+want {
		t.Errorf("stalled = %+v", v)
	}

	bare := readyTask(t, svc, ms, "no reason")
	mustSet(t, svc, bare, domain.StatusTodo, "")
	for range 3 {
		mustSet(t, svc, bare, domain.StatusInProgress, "")
		v = mustSet(t, svc, bare, domain.StatusTodo, "")
	}
	if v.Status != "BLOCKED" || v.BlockedReason != "Stall Statute: 3 consecutive failed iterations" || len(v.Notes) != 1 {
		t.Errorf("no reason = %+v", v)
	}

	reset := readyTask(t, svc, ms, "resets")
	mustSet(t, svc, reset, domain.StatusTodo, "")
	for range 2 {
		mustSet(t, svc, reset, domain.StatusInProgress, "")
		mustSet(t, svc, reset, domain.StatusTodo, "")
	}
	mustSet(t, svc, reset, domain.StatusInProgress, "")
	if v = mustSet(t, svc, reset, domain.StatusDone, ""); v.FailureCount != 0 || v.Status != "DONE" {
		t.Errorf("done = %+v", v)
	}

	off, _, _ := taskSvc(t, 0)
	_, ms0 := taskMilestone(t, off)
	id0 := readyTask(t, off, ms0, "never")
	mustSet(t, off, id0, domain.StatusTodo, "")
	for range 5 {
		mustSet(t, off, id0, domain.StatusInProgress, "")
		v, err := off.SetTaskStatus(ctx, id0, domain.StatusTodo, "x")
		if err != nil || v.Status != "TODO" {
			t.Fatalf("threshold 0: %+v, %v", v, err)
		}
	}
	if v, _ := off.GetTask(ctx, id0); v.FailureCount != 5 {
		t.Errorf("failure count = %d", v.FailureCount)
	}
}

func TestListTasksOrderAndFilters(t *testing.T) {
	t.Parallel()
	svc, st, _ := taskSvc(t, 0)
	ctx := t.Context()
	a := newInitiative(t, svc, "A")
	b := newInitiative(t, svc, "B")
	m1 := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: a, Title: "One", Position: 2}))
	m2 := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: a, Title: "Two", Position: 1}))
	m3 := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: b, Title: "Three"}))

	_, t1 := newTask(t, svc, TaskInput{MilestoneID: m1, Title: "m1-p2", Position: 2})
	_, t2 := newTask(t, svc, TaskInput{MilestoneID: m1, Title: "m1-p1", Position: 1})
	_, t3 := newTask(t, svc, TaskInput{MilestoneID: m2, Title: "m2-p1"})
	_, t4 := newTask(t, svc, TaskInput{MilestoneID: m3, Title: "m3-p1"})
	mustSet(t, svc, t3, domain.StatusCancelled, "")

	ids := func(f TaskFilter) []string {
		t.Helper()
		vs, err := svc.ListTasks(ctx, f)
		if err != nil {
			t.Fatalf("ListTasks(%+v): %v", f, err)
		}
		out := make([]string, 0, len(vs))
		for _, v := range vs {
			if len(v.Notes) != 0 {
				t.Errorf("%s has notes in a list", v.ID)
			}
			out = append(out, v.ID)
		}
		return out
	}
	idStr := func(ids ...int64) []string {
		var out []string
		for _, id := range ids {
			out = append(out, domain.FormatID(domain.KindTask, id))
		}
		return out
	}
	check := func(name string, got, want []string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	check("all", ids(TaskFilter{}), idStr(t3, t2, t1, t4))
	check("milestone", ids(TaskFilter{MilestoneID: m1}), idStr(t2, t1))
	check("initiative", ids(TaskFilter{InitiativeID: a}), idStr(t3, t2, t1))
	check("statuses", ids(TaskFilter{Statuses: []domain.Status{domain.StatusCancelled}}), idStr(t3))
	check("several statuses", ids(TaskFilter{InitiativeID: a, Statuses: []domain.Status{domain.StatusCancelled, domain.StatusProposed}}), idStr(t3, t2, t1))

	if _, err := svc.ListTasks(ctx, TaskFilter{MilestoneID: 999}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown milestone: %v", err)
	}
	if _, err := svc.ListTasks(ctx, TaskFilter{InitiativeID: 999}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown initiative: %v", err)
	}

	mustCreate(t, st.SetInitiativeArchived(ctx, b, time.Now()))
	check("hidden", ids(TaskFilter{}), idStr(t3, t2, t1))
	check("shown", ids(TaskFilter{IncludeArchived: true}), idStr(t3, t2, t1, t4))
	vs, err := svc.ListTasks(ctx, TaskFilter{IncludeArchived: true})
	if err != nil || vs[0].Archived || !vs[3].Archived {
		t.Errorf("archived flags: %+v, %v", vs, err)
	}
}

func TestNextTask(t *testing.T) {
	t.Parallel()
	svc, st, _ := taskSvc(t, 0)
	ctx := t.Context()
	in, ms := taskMilestone(t, svc)

	next := func() *TaskView {
		t.Helper()
		v, err := svc.NextTask(ctx, ms)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	newTask(t, svc, TaskInput{MilestoneID: ms, Title: "proposed", Position: 1})
	if next() != nil {
		t.Error("only PROPOSED: want nil")
	}
	late := readyTask(t, svc, ms, "late")
	early := readyTask(t, svc, ms, "early")
	if _, err := svc.UpdateTask(ctx, early, TaskPatch{Position: new(int)}); err == nil {
		t.Fatal("position 0 should fail")
	}
	one := 1
	if _, err := svc.UpdateTask(ctx, early, TaskPatch{Position: &one}); err != nil {
		t.Fatal(err)
	}
	mustSet(t, svc, late, domain.StatusTodo, "")
	mustSet(t, svc, early, domain.StatusTodo, "")
	if v := next(); v == nil || v.ID != domain.FormatID(domain.KindTask, early) {
		t.Errorf("first TODO by position = %+v", v)
	}
	mustSet(t, svc, late, domain.StatusInProgress, "")
	if v := next(); v == nil || v.ID != domain.FormatID(domain.KindTask, late) || len(v.AllowedNext) == 0 {
		t.Errorf("IN_PROGRESS first = %+v", v)
	}
	mustSet(t, svc, late, domain.StatusDone, "")
	mustSet(t, svc, early, domain.StatusInProgress, "")
	mustSet(t, svc, early, domain.StatusDone, "")
	if next() != nil {
		t.Error("only DONE and PROPOSED: want nil")
	}
	if _, err := svc.NextTask(ctx, 999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown milestone: %v", err)
	}
	mustCreate(t, st.SetInitiativeArchived(ctx, in, time.Now()))
	if _, err := svc.NextTask(ctx, ms); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: %v", err)
	}
}

func TestAddTaskNote(t *testing.T) {
	t.Parallel()
	svc, st, _ := taskSvc(t, 0)
	ctx := t.Context()
	in, ms := taskMilestone(t, svc)
	id := readyTask(t, svc, ms, "noted")

	if _, err := svc.AddTaskNote(ctx, id, domain.NoteGeneral, "first"); err != nil {
		t.Fatal(err)
	}
	v, err := svc.AddTaskNote(ctx, id, domain.NoteIteration, "  second  ")
	if err != nil || len(v.Notes) != 2 {
		t.Fatalf("view = %+v, %v", v, err)
	}
	if v.Notes[0].ID != "N-1" || v.Notes[0].Kind != "NOTE" || v.Notes[0].Body != "first" ||
		v.Notes[1].ID != "N-2" || v.Notes[1].Kind != "ITERATION" || v.Notes[1].Body != "second" {
		t.Errorf("notes = %+v", v.Notes)
	}
	if _, err := svc.AddTaskNote(ctx, id, domain.NoteSuggestion, "third"); err != nil {
		t.Fatal(err)
	}
	read, err := svc.GetTask(ctx, id)
	if err != nil || len(read.Notes) != 3 || read.Notes[2].Kind != "SUGGESTION" || read.Notes[2].Body != "third" {
		t.Errorf("read = %+v, %v", read.Notes, err)
	}
	if _, err := svc.AddTaskNote(ctx, id, domain.NoteGeneral, " \n"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("blank body: %v", err)
	}
	if _, err := svc.AddTaskNote(ctx, 999, domain.NoteGeneral, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown task: %v", err)
	}
	mustCreate(t, st.SetInitiativeArchived(ctx, in, time.Now()))
	if _, err := svc.AddTaskNote(ctx, id, domain.NoteGeneral, "x"); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: %v", err)
	}
}
