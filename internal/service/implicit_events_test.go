package service

import (
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

func TestRecordSkipsImplicitInitiativeAndMilestone(t *testing.T) {
	t.Parallel()
	w := newImplicitWorld(t)
	ctx := t.Context()
	st := w.env.st
	pid := w.env.svc.projectID
	wide := w.env.svc.WithImplicit()
	title := "Renamed"

	base := len(eventsOf(t, st, pid))
	if _, err := wide.UpdateInitiative(ctx, w.implicitI.ID, InitiativePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if _, err := wide.UpdateMilestone(ctx, w.implicitM.ID, MilestonePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if _, err := wide.ArchiveInitiative(ctx, w.implicitI.ID, DocumentChoice{None: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := wide.UnarchiveInitiative(ctx, w.implicitI.ID); err != nil {
		t.Fatal(err)
	}
	requireTypes(t, eventsAfter(t, st, pid, base))

	if _, err := wide.UpdateInitiative(ctx, w.normalI.ID, InitiativePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if _, err := wide.UpdateMilestone(ctx, w.normalM.ID, MilestonePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	requireTypes(t, eventsAfter(t, st, pid, base), event.InitiativeUpdated, event.MilestoneUpdated)
}

func TestTaskChangeOfOneOffRecordsOnlyTaskEvents(t *testing.T) {
	t.Parallel()
	w := newImplicitWorld(t)
	ctx := t.Context()
	st := w.env.st
	pid := w.env.svc.projectID
	wide := w.env.svc.WithImplicit()

	tk := w.implicitT
	tk.Description, tk.AcceptanceCriteria = "d", "c"
	if err := st.UpdateTask(ctx, &tk); err != nil {
		t.Fatal(err)
	}
	for _, to := range []domain.Status{domain.StatusTodo, domain.StatusInProgress} {
		base := len(eventsOf(t, st, pid))
		if _, err := wide.SetTaskStatus(ctx, tk.ID, to, ""); err != nil {
			t.Fatal(err)
		}
		requireTypes(t, eventsAfter(t, st, pid, base), event.TaskStatusChanged)
	}

	base := len(eventsOf(t, st, pid))
	title := "Retitled"
	if _, err := wide.UpdateTask(ctx, tk.ID, TaskPatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	requireTypes(t, eventsAfter(t, st, pid, base), event.TaskUpdated)
}

func TestImplicitParentsAreNotIndexed(t *testing.T) {
	t.Parallel()
	w := newImplicitWorld(t)
	ctx := t.Context()
	st := w.env.st
	wide := w.env.svc.WithImplicit()
	title := "Renamed"

	if _, err := wide.UpdateInitiative(ctx, w.implicitI.ID, InitiativePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if _, err := wide.UpdateMilestone(ctx, w.implicitM.ID, MilestonePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if _, err := wide.UpdateTask(ctx, w.implicitT.ID, TaskPatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if _, err := wide.CreateMilestone(ctx, MilestoneInput{InitiativeID: w.implicitI.ID, Title: "Extra", Slug: "extra"}); err != nil {
		t.Fatal(err)
	}

	check := func(stage string) {
		t.Helper()
		if n := len(chunksOf(t, st, domain.KindInitiative, w.implicitI.ID)); n != 0 {
			t.Errorf("%s: implicit initiative has %d chunks, want 0", stage, n)
		}
		if n := len(chunksOf(t, st, domain.KindMilestone, w.implicitM.ID)); n != 0 {
			t.Errorf("%s: implicit milestone has %d chunks, want 0", stage, n)
		}
		if n := len(chunksOf(t, st, domain.KindTask, w.implicitT.ID)); n == 0 {
			t.Errorf("%s: task of the implicit milestone has no chunks", stage)
		}
	}
	check("after changes")
	if _, err := w.env.svc.Reindex(ctx, true, nil); err != nil {
		t.Fatal(err)
	}
	check("after reindex")
	if n := len(chunksOf(t, st, domain.KindInitiative, w.normalI.ID)); n == 0 {
		t.Error("normal initiative has no chunks after reindex")
	}
}
