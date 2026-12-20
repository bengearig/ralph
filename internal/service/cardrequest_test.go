package service

import (
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func TestCardRequestInitiative(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 3)
	v, err := svc.CreateInitiative(t.Context(), InitiativeInput{Title: "Init", Brief: "The brief"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.CardRequest(t.Context(), domain.KindInitiative, parseID(t, v.ID))
	if err != nil {
		t.Fatal(err)
	}
	r := got.Request
	if r.Kind != domain.KindInitiative || r.ID != v.ID || r.Title != "Init" || r.Description != "The brief" || r.Status != "" || r.ParentKey != "" {
		t.Errorf("request = %+v", r)
	}
	if got.Parent != nil {
		t.Errorf("parent = %+v, want none", got.Parent)
	}
}

func TestCardRequestMilestone(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 3)
	in := newInitiative(t, svc, "Init")
	ms := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "M", Description: "About M"}))
	a := readyTask(t, svc, ms, "A")
	b := readyTask(t, svc, ms, "B")
	mustSet(t, svc, a, domain.StatusTodo, "")
	mustSet(t, svc, b, domain.StatusTodo, "")

	check := func(want string) {
		t.Helper()
		got, err := svc.CardRequest(t.Context(), domain.KindMilestone, ms)
		if err != nil {
			t.Fatal(err)
		}
		view, err := svc.GetMilestone(t.Context(), ms)
		if err != nil {
			t.Fatal(err)
		}
		r := got.Request
		if r.Status != want || r.Status != view.Status {
			t.Errorf("status = %q, view %q, want %q", r.Status, view.Status, want)
		}
		if r.Kind != domain.KindMilestone || r.ID != view.ID || r.Title != "M" || r.Description != "About M" || r.ParentKey != "" {
			t.Errorf("request = %+v", r)
		}
		if got.Parent == nil || *got.Parent != (CardParent{Kind: domain.KindInitiative, ID: in}) {
			t.Errorf("parent = %+v", got.Parent)
		}
	}
	check(domain.MilestoneReady)
	mustSet(t, svc, a, domain.StatusInProgress, "")
	check(domain.MilestoneInProgress)
	mustSet(t, svc, a, domain.StatusDone, "")
	mustSet(t, svc, b, domain.StatusInProgress, "")
	mustSet(t, svc, b, domain.StatusDone, "")
	check(domain.MilestoneDone)
}

func TestCardRequestTask(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 3)
	_, ms := taskMilestone(t, svc)
	plain, plainID := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "Plain", Description: "Do it"})
	full, fullID := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "Full", Description: "Do it", AcceptanceCriteria: "1. works"})
	mustSet(t, svc, fullID, domain.StatusTodo, "")

	for _, tc := range []struct {
		view         TaskView
		id           int64
		desc, status string
	}{
		{plain, plainID, "Do it", "PROPOSED"},
		{full, fullID, "Do it\n\n## Acceptance criteria\n\n1. works", "TODO"},
	} {
		got, err := svc.CardRequest(t.Context(), domain.KindTask, tc.id)
		if err != nil {
			t.Fatal(err)
		}
		r := got.Request
		if r.Kind != domain.KindTask || r.ID != tc.view.ID || r.Title != tc.view.Title || r.Description != tc.desc || r.Status != tc.status || r.ParentKey != "" {
			t.Errorf("request = %+v, want description %q status %q", r, tc.desc, tc.status)
		}
		if got.Parent == nil || *got.Parent != (CardParent{Kind: domain.KindMilestone, ID: ms}) {
			t.Errorf("parent = %+v", got.Parent)
		}
	}
}

func TestCardRequestNotFound(t *testing.T) {
	t.Parallel()
	st, a, b := twoWorlds(t)
	svc := newService(t, st, a.project.ID)

	for _, tc := range []struct {
		kind       domain.Kind
		own, other int64
	}{
		{domain.KindInitiative, a.initiative.ID, b.initiative.ID},
		{domain.KindMilestone, a.milestone.ID, b.milestone.ID},
		{domain.KindTask, a.task.ID, b.task.ID},
	} {
		if _, err := svc.CardRequest(t.Context(), tc.kind, tc.own); err != nil {
			t.Errorf("%s own: %v", tc.kind, err)
		}
		if _, err := svc.CardRequest(t.Context(), tc.kind, tc.other); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s of another project: err = %v, want ErrNotFound", tc.kind, err)
		}
	}

	if _, err := svc.DeleteTask(t.Context(), a.task.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CardRequest(t.Context(), domain.KindTask, a.task.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleted task: err = %v, want ErrNotFound", err)
	}

	for _, kind := range []domain.Kind{domain.KindDocument, domain.KindNote} {
		if _, err := svc.CardRequest(t.Context(), kind, a.projectDoc.ID); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", kind, err)
		}
	}
}

func TestCardRequestHashChangesWithStatus(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 3)
	_, ms := taskMilestone(t, svc)
	id := readyTask(t, svc, ms, "T")

	hash := func() string {
		t.Helper()
		got, err := svc.CardRequest(t.Context(), domain.KindTask, id)
		if err != nil {
			t.Fatal(err)
		}
		return got.Request.Hash()
	}
	before := hash()
	if again := hash(); again != before {
		t.Errorf("hash changed across reads: %s != %s", again, before)
	}
	mustSet(t, svc, id, domain.StatusTodo, "")
	if after := hash(); after == before {
		t.Error("hash did not change with the status")
	}
}

func TestCardRequestInitiativeParent(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 3)
	with, err := svc.CreateInitiative(t.Context(), InitiativeInput{Title: "With", ParentCard: "PROJ-7"})
	if err != nil {
		t.Fatal(err)
	}
	without, err := svc.CreateInitiative(t.Context(), InitiativeInput{Title: "Without"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ id, want string }{{with.ID, "PROJ-7"}, {without.ID, ""}} {
		got, err := svc.CardRequest(t.Context(), domain.KindInitiative, parseID(t, tt.id))
		if err != nil {
			t.Fatal(err)
		}
		if got.Request.ParentKey != tt.want {
			t.Errorf("%s ParentKey = %q, want %q", tt.id, got.Request.ParentKey, tt.want)
		}
	}
}
