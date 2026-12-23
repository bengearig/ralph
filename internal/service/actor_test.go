package service

import (
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

func TestEventsCarryTheActor(t *testing.T) {
	t.Parallel()
	for name, hosted := range map[string]bool{"with an actor": true, "local": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := openTestStore(t)
			implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
			if err != nil {
				t.Fatal(err)
			}
			var actor Actor
			if hosted {
				p := domain.Principal{Name: "alice", Kind: domain.PrincipalAPIKey}
				if err := st.CreatePrincipal(t.Context(), &p); err != nil {
					t.Fatal(err)
				}
				actor = Actor{ID: p.ID, Name: p.Name}
			}
			svc, err := New(st, Options{ProjectID: implicit.Project.ID, Actor: actor})
			if err != nil {
				t.Fatal(err)
			}

			initiative, milestone := taskMilestone(t, svc)
			if _, err := svc.CreateDocument(t.Context(), DocumentInput{InitiativeID: initiative, Kind: domain.DocDesign, Title: "D"}); err != nil {
				t.Fatal(err)
			}
			task := readyTask(t, svc, milestone, "T")
			if _, err := svc.UpdateTask(t.Context(), task, TaskPatch{Title: strPtr("U")}); err != nil {
				t.Fatal(err)
			}
			for _, status := range []domain.Status{domain.StatusTodo, domain.StatusInProgress} {
				if _, err := svc.SetTaskStatus(t.Context(), task, status, ""); err != nil {
					t.Fatal(err)
				}
			}
			before := len(eventsOf(t, st, implicit.Project.ID))
			if _, err := svc.DeleteInitiative(t.Context(), initiative, true); err != nil {
				t.Fatal(err)
			}

			requireTypes(t, eventsAfter(t, st, implicit.Project.ID, before),
				event.TaskDeleted, event.MilestoneDeleted, event.DocumentDeleted, event.InitiativeDeleted)
			all := eventsOf(t, st, implicit.Project.ID)
			types := typesOf(all)
			for _, want := range []event.Type{
				event.InitiativeCreated, event.MilestoneCreated, event.DocumentCreated, event.TaskCreated,
				event.TaskUpdated, event.TaskStatusChanged, event.MilestoneStatusChanged,
			} {
				if !slices.Contains(types, want) {
					t.Errorf("no %s among %v", want, types)
				}
			}
			for _, e := range all {
				if e.ActorID != actor.ID || e.Actor != actor.Name {
					t.Errorf("%s: actor %d %q, want %d %q", e.Type, e.ActorID, e.Actor, actor.ID, actor.Name)
				}
			}
		})
	}
}
