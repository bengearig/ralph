package service

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

func newInitiative(t *testing.T, svc *Service, title string) int64 {
	t.Helper()
	v, err := svc.CreateInitiative(t.Context(), InitiativeInput{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return parseID(t, v.ID)
}

func newMilestone(t *testing.T, svc *Service, in MilestoneInput) MilestoneView {
	t.Helper()
	v, err := svc.CreateMilestone(t.Context(), in)
	if err != nil {
		t.Fatalf("CreateMilestone(%+v): %v", in, err)
	}
	return v
}

func milestoneID(t *testing.T, v MilestoneView) int64 {
	t.Helper()
	id, err := domain.ParseID(domain.KindMilestone, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCreateMilestone(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	a := newInitiative(t, svc, "A")
	b := newInitiative(t, svc, "B")

	v := newMilestone(t, svc, MilestoneInput{InitiativeID: a, Title: "  Build Core  ", Description: "\n  text  \n"})
	if v.ID != "M-1" || v.Title != "Build Core" || v.Slug != "build-core" || v.Description != "text" || v.Position != 1 {
		t.Errorf("view = %+v", v)
	}
	if v.InitiativeID != "I-1" || v.CreatedAt == "" || v.Archived {
		t.Errorf("view = %+v", v)
	}
	if dup := newMilestone(t, svc, MilestoneInput{InitiativeID: a, Title: "Build Core"}); dup.Slug != "build-core-2" || dup.Position != 2 {
		t.Errorf("duplicate = %+v", dup)
	}
	if other := newMilestone(t, svc, MilestoneInput{InitiativeID: b, Title: "Build Core"}); other.Slug != "build-core" {
		t.Errorf("other initiative slug = %q", other.Slug)
	}
	if blank := newMilestone(t, svc, MilestoneInput{InitiativeID: b, Title: "!!!"}); blank.Slug != "milestone" {
		t.Errorf("fallback slug = %q", blank.Slug)
	}
	if last := newMilestone(t, svc, MilestoneInput{InitiativeID: a, Title: "Third"}); last.Position != 3 {
		t.Errorf("position 0 = %d, want 3", last.Position)
	}
	if kept := newMilestone(t, svc, MilestoneInput{InitiativeID: a, Title: "Kept", Position: 9}); kept.Position != 9 {
		t.Errorf("explicit position = %d", kept.Position)
	}

	for name, in := range map[string]MilestoneInput{
		"negative position": {InitiativeID: a, Title: "X", Position: -1},
		"blank title":       {InitiativeID: a, Title: "  "},
	} {
		if _, err := svc.CreateMilestone(ctx, in); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	if _, err := svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: 999, Title: "X"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown initiative: err = %v, want ErrNotFound", err)
	}
	if err := st.SetInitiativeArchived(ctx, b, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: b, Title: "X"}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived initiative: err = %v, want ErrArchived", err)
	}
}

func TestMilestoneStatusAndCounts(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	in := newInitiative(t, svc, "A")
	v := newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "M"})
	if v.Status != domain.MilestoneEmpty || len(v.TaskCounts) != 0 {
		t.Errorf("empty milestone = %q %v", v.Status, v.TaskCounts)
	}
	mid := milestoneID(t, v)
	var tasks []domain.Task
	for i, status := range []domain.Status{domain.StatusProposed, domain.StatusTodo, domain.StatusDone} {
		task := domain.Task{MilestoneID: mid, Title: "T", Status: status, Position: i + 1}
		mustCreate(t, st.CreateTask(ctx, &task))
		tasks = append(tasks, task)
	}
	got, err := svc.GetMilestone(ctx, mid)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"PROPOSED": 1, "TODO": 1, "DONE": 1}
	if !reflect.DeepEqual(got.TaskCounts, want) {
		t.Errorf("task_counts = %v, want %v", got.TaskCounts, want)
	}
	if got.Status != domain.MilestoneStatus(tasks) {
		t.Errorf("status = %q, want %q", got.Status, domain.MilestoneStatus(tasks))
	}
	if _, err := svc.GetMilestone(ctx, 999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown milestone: err = %v", err)
	}
}

func TestListMilestones(t *testing.T) {
	t.Parallel()
	st, wa, wb := twoWorlds(t)
	svc := newService(t, st, wa.project.ID)
	ctx := t.Context()
	a := wa.initiative.ID
	second := newInitiative(t, svc, "Second")
	late := newMilestone(t, svc, MilestoneInput{InitiativeID: a, Title: "Late", Position: 5})
	early := newMilestone(t, svc, MilestoneInput{InitiativeID: a, Title: "Early", Position: 2})
	inSecond := newMilestone(t, svc, MilestoneInput{InitiativeID: second, Title: "Elsewhere"})

	ids := func(vs []MilestoneView) []string {
		out := []string{}
		for _, v := range vs {
			out = append(out, v.ID)
		}
		return out
	}
	vs, err := svc.ListMilestones(ctx, a, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	seeded := domain.FormatID(domain.KindMilestone, wa.milestone.ID)
	if want := []string{seeded, early.ID, late.ID}; !reflect.DeepEqual(ids(vs), want) {
		t.Errorf("initiative list = %v, want %v", ids(vs), want)
	}
	all, err := svc.ListMilestones(ctx, 0, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{seeded, early.ID, late.ID, inSecond.ID}; !reflect.DeepEqual(ids(all), want) {
		t.Errorf("all = %v, want %v (the other project's %d must not appear)", ids(all), want, wb.milestone.ID)
	}

	if err := st.SetInitiativeArchived(ctx, second, time.Now()); err != nil {
		t.Fatal(err)
	}
	hidden, _ := svc.ListMilestones(ctx, 0, ListOptions{})
	if len(hidden) != 3 {
		t.Errorf("archived hidden: got %v", ids(hidden))
	}
	shown, err := svc.ListMilestones(ctx, 0, ListOptions{IncludeArchived: true})
	if err != nil || len(shown) != 4 || !shown[3].Archived {
		t.Errorf("archived shown: %+v, %v", shown, err)
	}
	if _, err := svc.ListMilestones(ctx, wb.initiative.ID, ListOptions{}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project's initiative: err = %v", err)
	}
	if _, err := svc.ListMilestones(ctx, 999, ListOptions{}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown initiative: err = %v", err)
	}
}

func TestUpdateMilestoneUnchanged(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	ctx := t.Context()
	in := newInitiative(t, svc, "A")
	first := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "First"}))
	second := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "Second"}))
	target := newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "Target", Description: "d", DependsOn: []int64{first, second}})
	id := milestoneID(t, target)
	newTask(t, svc, TaskInput{MilestoneID: id, Title: "One"})
	bare := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "Bare"}))

	for name, c := range map[string]struct {
		id    int64
		patch MilestonePatch
	}{
		"empty":                {id, MilestonePatch{}},
		"stored values":        {id, MilestonePatch{Title: strPtr("  Target "), Description: strPtr("\n d \n"), Position: &target.Position}},
		"same dependencies":    {id, MilestonePatch{DependsOn: &[]int64{first, second}}},
		"reordered":            {id, MilestonePatch{DependsOn: &[]int64{second, first}}},
		"empty against none":   {bare, MilestonePatch{DependsOn: &[]int64{}}},
		"nil slice, none held": {bare, MilestonePatch{DependsOn: new([]int64)}},
	} {
		before, err := svc.GetMilestone(ctx, c.id)
		mustCreate(t, err)
		row, err := st.GetMilestone(ctx, c.id)
		mustCreate(t, err)
		events := len(eventsOf(t, st, p.ID))
		got, err := svc.UpdateMilestone(ctx, c.id, c.patch)
		if err != nil || !reflect.DeepEqual(got, before) {
			t.Errorf("%s: view = %+v, %v; want %+v", name, got, err, before)
		}
		after, err := st.GetMilestone(ctx, c.id)
		mustCreate(t, err)
		if !after.UpdatedAt.Equal(row.UpdatedAt) {
			t.Errorf("%s: updated_at moved from %v to %v", name, row.UpdatedAt, after.UpdatedAt)
		}
		requireTypes(t, eventsAfter(t, st, p.ID, events))
	}

	for _, c := range []struct {
		name  string
		patch MilestonePatch
	}{
		{"title", MilestonePatch{Title: strPtr("Renamed")}},
		{"description", MilestonePatch{Description: strPtr("")}},
		{"position", MilestonePatch{Position: new(9)}},
		{"dependency removed", MilestonePatch{DependsOn: &[]int64{first}}},
		{"dependency added", MilestonePatch{DependsOn: &[]int64{second, first}}},
		{"dependencies cleared", MilestonePatch{DependsOn: &[]int64{}}},
	} {
		row, err := st.GetMilestone(ctx, id)
		mustCreate(t, err)
		events := len(eventsOf(t, st, p.ID))
		_, err = svc.UpdateMilestone(ctx, id, c.patch)
		mustCreate(t, err)
		after, err := st.GetMilestone(ctx, id)
		mustCreate(t, err)
		if !after.UpdatedAt.After(row.UpdatedAt) {
			t.Errorf("%s: updated_at stayed at %v", c.name, row.UpdatedAt)
		}
		requireTypes(t, eventsAfter(t, st, p.ID, events), event.MilestoneUpdated)
	}

	_, err := svc.UpdateMilestone(ctx, first, MilestonePatch{DependsOn: &[]int64{second}})
	mustCreate(t, err)
	events := len(eventsOf(t, st, p.ID))
	for name, c := range map[string]struct {
		id   int64
		deps []int64
	}{
		"duplicate": {first, []int64{second, second}},
		"cycle":     {second, []int64{first}},
		"self":      {first, []int64{first}},
		"unknown":   {first, []int64{999}},
	} {
		if _, err := svc.UpdateMilestone(ctx, c.id, MilestonePatch{DependsOn: &c.deps}); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	requireTypes(t, eventsAfter(t, st, p.ID, events))

	mustCreate(t, st.SetInitiativeArchived(ctx, in, time.Now()))
	if _, err := svc.UpdateMilestone(ctx, id, MilestonePatch{}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: err = %v, want ErrArchived", err)
	}
}

func TestUpdateMilestone(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	in := newInitiative(t, svc, "A")
	dep := newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "Dep"})
	m := newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "Target", Description: "d", DependsOn: []int64{milestoneID(t, dep)}})
	id := milestoneID(t, m)
	str := func(s string) *string { return &s }
	pos := func(p int) *int { return &p }

	v, err := svc.UpdateMilestone(ctx, id, MilestonePatch{Title: str("  New  ")})
	if err != nil || v.Title != "New" || v.Description != "d" || v.Position != 2 || !reflect.DeepEqual(v.DependsOn, []string{dep.ID}) {
		t.Errorf("title: %+v, %v", v, err)
	}
	if v, err = svc.UpdateMilestone(ctx, id, MilestonePatch{Description: str(" other ")}); err != nil || v.Description != "other" || v.Title != "New" {
		t.Errorf("description: %+v, %v", v, err)
	}
	if v, err = svc.UpdateMilestone(ctx, id, MilestonePatch{Position: pos(7)}); err != nil || v.Position != 7 || v.Description != "other" {
		t.Errorf("position: %+v, %v", v, err)
	}
	if v, err = svc.UpdateMilestone(ctx, id, MilestonePatch{}); err != nil || len(v.DependsOn) != 1 {
		t.Errorf("nil DependsOn leaves them: %+v, %v", v, err)
	}
	if v, err = svc.UpdateMilestone(ctx, id, MilestonePatch{DependsOn: &[]int64{}}); err != nil || len(v.DependsOn) != 0 {
		t.Errorf("clear: %+v, %v", v, err)
	}
	if got, _ := svc.GetMilestone(ctx, id); len(got.DependsOn) != 0 {
		t.Errorf("cleared dependencies persisted as %v", got.DependsOn)
	}
	if v, err = svc.UpdateMilestone(ctx, id, MilestonePatch{DependsOn: &[]int64{milestoneID(t, dep)}}); err != nil || len(v.DependsOn) != 1 {
		t.Errorf("set: %+v, %v", v, err)
	}

	if _, err := svc.UpdateMilestone(ctx, id, MilestonePatch{Position: pos(0)}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("position 0: err = %v", err)
	}
	if _, err := svc.UpdateMilestone(ctx, id, MilestonePatch{Title: str(" ")}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("blank title: err = %v", err)
	}
	if _, err := svc.UpdateMilestone(ctx, 999, MilestonePatch{}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown: err = %v", err)
	}

	_, err = svc.UpdateMilestone(ctx, id, MilestonePatch{Title: str("Rolled back"), Position: pos(3), DependsOn: &[]int64{id}})
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("self dependency: err = %v", err)
	}
	got, _ := svc.GetMilestone(ctx, id)
	if got.Title != "New" || got.Position != 7 || len(got.DependsOn) != 1 {
		t.Errorf("update was not rolled back: %+v", got)
	}

	if err := st.SetInitiativeArchived(ctx, in, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateMilestone(ctx, id, MilestonePatch{Title: str("x")}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: err = %v", err)
	}
}
