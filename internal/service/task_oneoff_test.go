package service

import (
	"context"
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

func implicitRows(t *testing.T, st store.Store, projectID int64) ([]domain.Initiative, []domain.Milestone) {
	t.Helper()
	is, err := st.ListInitiatives(t.Context(), store.InitiativeFilter{ProjectID: projectID, Implicit: store.ImplicitOnly})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := st.ListMilestones(t.Context(), store.MilestoneFilter{ProjectID: projectID, Implicit: store.ImplicitOnly})
	if err != nil {
		t.Fatal(err)
	}
	return is, ms
}

func taskIDOf(t *testing.T, v TaskView) int64 {
	t.Helper()
	id, err := domain.ParseID(domain.KindTask, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCreateOneOffTodo(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	ctx := t.Context()
	pid := env.svc.projectID

	v, err := env.svc.CreateOneOff(ctx, OneOffInput{Title: "  Fix typo ", Description: " In the readme ", AcceptanceCriteria: " Typo gone "})
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != string(domain.StatusTodo) || !v.OneOff || v.MilestoneID != "" || v.Title != "Fix typo" || v.Position != 1 {
		t.Errorf("view = %+v, want a TODO one-off without a milestone ID", v)
	}

	is, ms := implicitRows(t, env.st, pid)
	if len(is) != 1 || is[0].Title != "Fix typo" || is[0].Brief != "In the readme" || !is[0].Implicit {
		t.Fatalf("implicit initiatives = %+v", is)
	}
	if len(ms) != 1 || ms[0].Position != 1 || ms[0].InitiativeID != is[0].ID || ms[0].Title != "Fix typo" || ms[0].Description != "" {
		t.Fatalf("implicit milestones = %+v", ms)
	}

	es := eventsOf(t, env.st, pid)
	requireTypes(t, es, event.TaskCreated)
	if got := resourceField(t, decodeEvent(t, es[0]), "status"); got != "TODO" {
		t.Errorf("event status = %v, want TODO", got)
	}

	owners := []store.Owner{{Kind: domain.KindInitiative, ID: is[0].ID}, {Kind: domain.KindMilestone, ID: ms[0].ID}}
	for _, o := range owners {
		cs, err := env.st.OwnerChunks(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		if len(cs) != 0 {
			t.Errorf("%s %d has %d chunks, want none", o.Kind, o.ID, len(cs))
		}
	}
	cs, err := env.st.OwnerChunks(ctx, store.Owner{Kind: domain.KindTask, ID: taskIDOf(t, v)})
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) == 0 {
		t.Error("the task has no chunks")
	}
}

func TestCreateOneOffProposed(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)

	v, err := svc.CreateOneOff(t.Context(), OneOffInput{Title: "Idea"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != string(domain.StatusProposed) || !v.OneOff {
		t.Errorf("view = %+v, want a PROPOSED one-off", v)
	}
	is, ms := implicitRows(t, st, p.ID)
	if len(is) != 1 || len(ms) != 1 {
		t.Errorf("implicit rows = %d initiatives, %d milestones, want one each", len(is), len(ms))
	}
}

func TestCreateOneOffNeedsBothOrNeither(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   OneOffInput
	}{
		{"only description", OneOffInput{Title: "T", Description: "d"}},
		{"only criteria", OneOffInput{Title: "T", AcceptanceCriteria: "c"}},
		{"blank title", OneOffInput{Title: "  ", Description: "d", AcceptanceCriteria: "c"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, st, p := projectService(t)
			if _, err := svc.CreateOneOff(t.Context(), tc.in); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("error = %v, want domain.ErrInvalid", err)
			}
			is, ms := implicitRows(t, st, p.ID)
			ts, err := st.ListTasks(t.Context(), store.TaskFilter{ProjectID: p.ID})
			if err != nil {
				t.Fatal(err)
			}
			if len(is)+len(ms)+len(ts) != 0 || len(eventsOf(t, st, p.ID)) != 0 {
				t.Errorf("rows were created: %d initiatives, %d milestones, %d tasks", len(is), len(ms), len(ts))
			}
		})
	}
}

func TestCreateOneOffSameTitleTwice(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	for range 2 {
		if _, err := svc.CreateOneOff(t.Context(), OneOffInput{Title: "Same"}); err != nil {
			t.Fatal(err)
		}
	}
	is, ms := implicitRows(t, st, p.ID)
	if len(is) != 2 || len(ms) != 2 {
		t.Fatalf("implicit rows = %d initiatives, %d milestones, want two each", len(is), len(ms))
	}
	if is[0].Slug == is[1].Slug {
		t.Errorf("both initiatives have slug %q", is[0].Slug)
	}
}

type failTaskStore struct{ store.Store }

func (f failTaskStore) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(inner store.Store) error {
		return fn(failTaskStore{Store: inner})
	})
}

func (failTaskStore) CreateTask(context.Context, *domain.Task) error { return errInjected }

func TestCreateOneOffIsAtomic(t *testing.T) {
	t.Parallel()
	_, st, p := projectService(t)
	svc := newService(t, failTaskStore{Store: st}, p.ID)

	if _, err := svc.CreateOneOff(t.Context(), OneOffInput{Title: "Lost"}); !errors.Is(err, errInjected) {
		t.Fatalf("error = %v, want the injected failure", err)
	}
	is, err := st.ListInitiatives(t.Context(), store.InitiativeFilter{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := st.ListMilestones(t.Context(), store.MilestoneFilter{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(is) != 0 || len(ms) != 0 || len(eventsOf(t, st, p.ID)) != 0 {
		t.Errorf("left %d initiatives, %d milestones, %d events", len(is), len(ms), len(eventsOf(t, st, p.ID)))
	}
}

func TestDeleteOneOffRemovesParents(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	ctx := t.Context()
	v, err := svc.CreateOneOff(ctx, OneOffInput{Title: "Gone", Description: "d", AcceptanceCriteria: "c"})
	if err != nil {
		t.Fatal(err)
	}
	base := len(eventsOf(t, st, p.ID))

	if _, err := svc.DeleteTask(ctx, taskIDOf(t, v), false); err != nil {
		t.Fatal(err)
	}
	is, ms := implicitRows(t, st, p.ID)
	if len(is) != 0 || len(ms) != 0 {
		t.Errorf("left %d implicit initiatives, %d milestones", len(is), len(ms))
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base), event.TaskDeleted)
}

func TestDeleteOneOffNeedsForceWhenDone(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	ctx := t.Context()
	v, err := svc.CreateOneOff(ctx, OneOffInput{Title: "Busy", Description: "d", AcceptanceCriteria: "c"})
	if err != nil {
		t.Fatal(err)
	}
	id := taskIDOf(t, v)
	wide := svc.WithImplicit()
	for _, to := range []domain.Status{domain.StatusInProgress, domain.StatusDone} {
		if _, err := wide.SetTaskStatus(ctx, id, to, ""); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := svc.DeleteTask(ctx, id, false); !errors.Is(err, ErrNeedsForce) {
		t.Fatalf("error = %v, want ErrNeedsForce", err)
	}
	if is, ms := implicitRows(t, st, p.ID); len(is) != 1 || len(ms) != 1 {
		t.Fatalf("a refused delete left %d initiatives, %d milestones", len(is), len(ms))
	}
	if _, err := svc.DeleteTask(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if is, ms := implicitRows(t, st, p.ID); len(is) != 0 || len(ms) != 0 {
		t.Errorf("left %d initiatives, %d milestones after a forced delete", len(is), len(ms))
	}
}

func TestDeleteNormalTaskKeepsParents(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	_, ms := taskMilestone(t, svc)
	_, id := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "Task"})

	if _, err := svc.DeleteTask(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	is, err := st.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	mrows, err := st.ListMilestones(ctx, store.MilestoneFilter{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(is) != 1 || len(mrows) != 1 {
		t.Errorf("rows = %d initiatives, %d milestones, want one each", len(is), len(mrows))
	}
}

func TestCreateOneOffThenListsHideParents(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	ctx := t.Context()
	v, err := svc.CreateOneOff(ctx, OneOffInput{Title: "Hidden parents"})
	if err != nil {
		t.Fatal(err)
	}
	is, err := svc.ListInitiatives(ctx, ListOptions{IncludeArchived: true})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := svc.ListMilestones(ctx, 0, ListOptions{IncludeArchived: true})
	if err != nil {
		t.Fatal(err)
	}
	ts, err := svc.ListTasks(ctx, TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(is) != 0 || len(ms) != 0 {
		t.Errorf("lists show %d initiatives, %d milestones, want none", len(is), len(ms))
	}
	if len(ts) != 1 || ts[0].ID != v.ID || !ts[0].OneOff {
		t.Errorf("tasks = %+v, want the one-off", ts)
	}
}
