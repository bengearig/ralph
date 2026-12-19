package sqlite

import (
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func TestPromotedDocumentKeepsExistingOnOriginDelete(t *testing.T) {
	t.Parallel()
	s, p, i := planningFixture(t)
	d := domain.Document{ProjectID: p.ID, OriginInitiativeID: &i.ID, Kind: domain.DocDesign, Slug: "promoted", Title: "Promoted"}
	if err := s.CreateDocument(t.Context(), &d); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteInitiative(t.Context(), i.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetDocument(t.Context(), d.ID)
	if err != nil {
		t.Fatalf("GetDocument after origin delete: %v", err)
	}
	if got.OriginInitiativeID != nil {
		t.Errorf("OriginInitiativeID = %d, want nil", *got.OriginInitiativeID)
	}
}

func TestTaskOrderAcrossMilestones(t *testing.T) {
	t.Parallel()
	s, p, i := planningFixture(t)
	first := createMilestone(t, s, i.ID, "first", 1)
	second := createMilestone(t, s, i.ID, "second", 2)
	titles := map[int64]string{}
	for _, c := range []struct {
		milestone int64
		position  int
		title     string
	}{
		{second.ID, 2, "second-2"},
		{second.ID, 1, "second-1"},
		{first.ID, 2, "first-2"},
		{first.ID, 1, "first-1"},
	} {
		task := domain.Task{MilestoneID: c.milestone, Title: c.title, Status: domain.StatusProposed, Position: c.position}
		if err := s.CreateTask(t.Context(), &task); err != nil {
			t.Fatal(err)
		}
		titles[task.ID] = c.title
	}
	got, err := s.ListTasks(t.Context(), store.TaskFilter{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"first-1", "first-2", "second-1", "second-2"}
	if len(got) != len(want) {
		t.Fatalf("listed %d tasks, want %d", len(got), len(want))
	}
	for n, task := range got {
		if task.Title != want[n] {
			t.Errorf("task %d = %q, want %q", n, task.Title, want[n])
		}
	}
}

func TestStatusCheckConstraint(t *testing.T) {
	t.Parallel()
	s, _, i := planningFixture(t)
	m := createMilestone(t, s, i.ID, "m", 1)
	_, err := s.db.ExecContext(t.Context(),
		`INSERT INTO tasks (stable_id, milestone_id, title, status, position, created_at, updated_at)
		 VALUES ('abc', ?, 't', 'WAITING', 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, m.ID)
	if err == nil {
		t.Fatal("inserting an unknown status succeeded, want a constraint error")
	}
}
