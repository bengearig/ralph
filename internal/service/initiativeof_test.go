package service

import (
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

func lastEventOf(t *testing.T, svc *Service, typ event.Type, id int64) event.Event {
	t.Helper()
	es := eventsOf(t, svc.store, svc.projectID)
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Type == typ && es[i].ResourceID == id {
			return es[i]
		}
	}
	t.Fatalf("no %s event for %d", typ, id)
	return event.Event{}
}

func requireInitiativeOf(t *testing.T, svc *Service, e event.Event, want int64, wantOK bool) {
	t.Helper()
	got, ok, err := svc.InitiativeOf(t.Context(), e)
	if err != nil || ok != wantOK || got != want {
		t.Errorf("InitiativeOf(%s %d) = %d, %t, %v; want %d, %t, nil", e.Type, e.ResourceID, got, ok, err, want, wantOK)
	}
}

func TestInitiativeOf(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	ctx := t.Context()
	in := newInitiative(t, svc, "Alpha")
	ms := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "One"}))
	task := readyTask(t, svc, ms, "a")
	mustSet(t, svc, task, domain.StatusTodo, "")

	requireInitiativeOf(t, svc, lastEventOf(t, svc, event.InitiativeCreated, in), in, true)
	requireInitiativeOf(t, svc, lastEventOf(t, svc, event.MilestoneCreated, ms), in, true)
	requireInitiativeOf(t, svc, lastEventOf(t, svc, event.TaskStatusChanged, task), in, true)

	doc := event.Event{Type: event.DocumentCreated, ResourceID: 1}
	requireInitiativeOf(t, svc, doc, 0, false)

	gone := readyTask(t, svc, ms, "gone")
	if _, err := svc.DeleteTask(ctx, gone, true); err != nil {
		t.Fatal(err)
	}
	requireInitiativeOf(t, svc, lastEventOf(t, svc, event.TaskDeleted, gone), in, true)

	if _, err := svc.DeleteMilestone(ctx, ms, true); err != nil {
		t.Fatal(err)
	}
	requireInitiativeOf(t, svc, lastEventOf(t, svc, event.MilestoneDeleted, ms), in, true)
	requireInitiativeOf(t, svc, lastEventOf(t, svc, event.TaskStatusChanged, task), 0, false)
	requireInitiativeOf(t, svc, lastEventOf(t, svc, event.TaskDeleted, gone), 0, false)

	if _, err := svc.DeleteInitiative(ctx, in, true); err != nil {
		t.Fatal(err)
	}
	requireInitiativeOf(t, svc, lastEventOf(t, svc, event.InitiativeCreated, in), 0, false)
	requireInitiativeOf(t, svc, lastEventOf(t, svc, event.MilestoneDeleted, ms), 0, false)
}
