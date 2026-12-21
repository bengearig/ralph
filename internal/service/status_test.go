package service

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func TestStatusOverview(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	ctx := t.Context()
	a := newInitiative(t, svc, "Alpha")
	b := newInitiative(t, svc, "Beta")

	m1 := newMilestone(t, svc, MilestoneInput{InitiativeID: a, Title: "One"})
	m2 := newMilestone(t, svc, MilestoneInput{InitiativeID: a, Title: "Two", DependsOn: []int64{milestoneID(t, m1)}})
	newMilestone(t, svc, MilestoneInput{InitiativeID: a, Title: "Three"})
	m4 := newMilestone(t, svc, MilestoneInput{InitiativeID: b, Title: "Four"})

	for range 2 {
		id := readyTask(t, svc, milestoneID(t, m1), "done")
		mustSet(t, svc, id, domain.StatusTodo, "")
		mustSet(t, svc, id, domain.StatusInProgress, "")
		mustSet(t, svc, id, domain.StatusDone, "")
	}
	mustSet(t, svc, readyTask(t, svc, milestoneID(t, m2), "todo"), domain.StatusTodo, "")
	doing := readyTask(t, svc, milestoneID(t, m2), "doing")
	mustSet(t, svc, doing, domain.StatusTodo, "")
	mustSet(t, svc, doing, domain.StatusInProgress, "")
	newTask(t, svc, TaskInput{MilestoneID: milestoneID(t, m4), Title: "idea"})

	newDocument(t, svc, DocumentInput{InitiativeID: a, Kind: domain.DocDesign, Title: "D1"})
	newDocument(t, svc, DocumentInput{InitiativeID: a, Kind: domain.DocNote, Title: "D2"})
	newDocument(t, svc, DocumentInput{Kind: domain.DocReference, Title: "Project wide"})

	got, err := svc.Status(ctx, 0, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Initiatives) != 2 {
		t.Fatalf("initiatives = %d, want 2", len(got.Initiatives))
	}
	ia, ib := got.Initiatives[0], got.Initiatives[1]
	if ia.ID != "I-1" || ia.Title != "Alpha" || ib.ID != "I-2" || ib.Title != "Beta" {
		t.Errorf("order = %s %s, want I-1 I-2", ia.ID, ib.ID)
	}
	if ia.Documents != 2 || ib.Documents != 0 {
		t.Errorf("documents = %d, %d, want 2, 0", ia.Documents, ib.Documents)
	}
	if len(ia.Milestones) != 3 || len(ib.Milestones) != 1 {
		t.Fatalf("milestones = %d, %d, want 3, 1", len(ia.Milestones), len(ib.Milestones))
	}
	wantStatus := []string{domain.MilestoneDone, domain.MilestoneInProgress, domain.MilestoneEmpty}
	for i, m := range ia.Milestones {
		if m.Status != wantStatus[i] || m.Position != i+1 {
			t.Errorf("milestone %d = %s position %d, want %s position %d", i, m.Status, m.Position, wantStatus[i], i+1)
		}
	}
	if !reflect.DeepEqual(ia.Milestones[1].DependsOn, []string{"M-1"}) || ia.Milestones[0].DependsOn != nil {
		t.Errorf("depends_on = %v, %v", ia.Milestones[0].DependsOn, ia.Milestones[1].DependsOn)
	}
	if want := map[string]int{"DONE": 2}; !reflect.DeepEqual(ia.Milestones[0].TaskCounts, want) {
		t.Errorf("M-1 counts = %v, want %v", ia.Milestones[0].TaskCounts, want)
	}
	if ib.Milestones[0].Status != domain.MilestoneArticulating {
		t.Errorf("M-4 status = %s", ib.Milestones[0].Status)
	}
	sum := map[string]int{}
	for _, m := range ia.Milestones {
		for k, n := range m.TaskCounts {
			sum[k] += n
		}
	}
	if want := map[string]int{"DONE": 2, "TODO": 1, "IN_PROGRESS": 1}; !reflect.DeepEqual(ia.TaskCounts, want) || !reflect.DeepEqual(sum, want) {
		t.Errorf("task_counts = %v, milestone sum = %v, want %v", ia.TaskCounts, sum, want)
	}
	if want := map[string]int{"PROPOSED": 1}; !reflect.DeepEqual(ib.TaskCounts, want) {
		t.Errorf("beta task_counts = %v, want %v", ib.TaskCounts, want)
	}
}

func TestStatusFilterAndArchive(t *testing.T) {
	t.Parallel()
	st, wa, wb := twoWorlds(t)
	ctx := t.Context()
	svc := newService(t, st, wa.project.ID)
	second := newInitiative(t, svc, "Second")
	newDocument(t, svc, DocumentInput{InitiativeID: second, Kind: domain.DocNote, Title: "Live"})
	gone := newDocument(t, svc, DocumentInput{InitiativeID: second, Kind: domain.DocNote, Title: "Gone"})
	if _, err := svc.ArchiveDocument(ctx, docID(t, gone)); err != nil {
		t.Fatal(err)
	}

	got, err := svc.Status(ctx, second, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Initiatives) != 1 || got.Initiatives[0].ID != domain.FormatID(domain.KindInitiative, second) || got.Initiatives[0].Documents != 1 {
		t.Errorf("filtered = %+v", got)
	}
	if got, err = svc.Status(ctx, second, ListOptions{IncludeArchived: true}); err != nil || got.Initiatives[0].Documents != 2 {
		t.Errorf("with archived documents = %+v, %v; want 2 documents", got, err)
	}

	for name, id := range map[string]int64{"unknown": 999, "other project": wb.initiative.ID} {
		if _, err := svc.Status(ctx, id, ListOptions{}); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: err = %v, want ErrNotFound", name, err)
		}
	}

	if _, err := svc.ArchiveInitiative(ctx, wa.initiative.ID, DocumentChoice{None: true}); err != nil {
		t.Fatal(err)
	}
	if got, err = svc.Status(ctx, 0, ListOptions{}); err != nil || len(got.Initiatives) != 1 || got.Initiatives[0].Title != "Second" {
		t.Errorf("default after archive = %+v, %v", got, err)
	}
	if got, err = svc.Status(ctx, 0, ListOptions{IncludeArchived: true}); err != nil || len(got.Initiatives) != 2 {
		t.Fatalf("with archived = %+v, %v", got, err)
	}
	first := got.Initiatives[0]
	if first.ID != domain.FormatID(domain.KindInitiative, wa.initiative.ID) || first.Documents != 1 || len(first.Milestones) != 1 || !first.Milestones[0].Archived {
		t.Errorf("archived initiative = %+v", first)
	}
}

func TestStatusEmpty(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	got, err := svc.Status(t.Context(), 0, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Initiatives == nil || len(got.Initiatives) != 0 {
		t.Errorf("initiatives = %#v, want empty non-nil", got.Initiatives)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"initiatives":[],"one_off_tasks":[]}` {
		t.Errorf("json = %s", raw)
	}
}

func TestStatusScopedToProject(t *testing.T) {
	t.Parallel()
	st, wa, wb := twoWorlds(t)
	ctx := t.Context()
	for _, w := range []world{wa, wb} {
		got, err := newService(t, st, w.project.ID).Status(ctx, 0, ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Initiatives) != 1 {
			t.Fatalf("project %s: initiatives = %d, want 1", w.project.Name, len(got.Initiatives))
		}
		i := got.Initiatives[0]
		if i.ID != domain.FormatID(domain.KindInitiative, w.initiative.ID) || i.Documents != 1 ||
			len(i.Milestones) != 1 || !reflect.DeepEqual(i.TaskCounts, map[string]int{"PROPOSED": 1}) {
			t.Errorf("project %s: status = %+v", w.project.Name, i)
		}
	}
}
