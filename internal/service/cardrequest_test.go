package service

import (
	"errors"
	"sync"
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

func storeIDSvc(t *testing.T, opts Options) (*Service, store.Store) {
	t.Helper()
	st := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	opts.ProjectID = implicit.Project.ID
	svc, err := New(st, opts)
	if err != nil {
		t.Fatal(err)
	}
	return svc, st
}

func TestStoreID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	t.Run("setting wins", func(t *testing.T) {
		t.Parallel()
		svc, st := storeIDSvc(t, Options{StoreID: "ab"})
		if _, err := st.SetMetaIfAbsent(ctx, store.StoreIDMetaKey, "k7f"); err != nil {
			t.Fatal(err)
		}
		for _, create := range []bool{false, true} {
			if id, src, err := svc.StoreID(ctx, create); err != nil || id != "ab" || src != "config" {
				t.Errorf("StoreID(%v) = %q, %q, %v", create, id, src, err)
			}
		}
	})
	t.Run("stored value", func(t *testing.T) {
		t.Parallel()
		svc, st := storeIDSvc(t, Options{})
		if _, err := st.SetMetaIfAbsent(ctx, store.StoreIDMetaKey, "k7f"); err != nil {
			t.Fatal(err)
		}
		if id, src, err := svc.StoreID(ctx, false); err != nil || id != "k7f" || src != "store" {
			t.Errorf("StoreID = %q, %q, %v", id, src, err)
		}
	})
	t.Run("none without create", func(t *testing.T) {
		t.Parallel()
		svc, st := storeIDSvc(t, Options{})
		if id, src, err := svc.StoreID(ctx, false); err != nil || id != "" || src != "none" {
			t.Errorf("StoreID = %q, %q, %v", id, src, err)
		}
		if _, err := st.GetMeta(ctx, store.StoreIDMetaKey); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("GetMeta err = %v, want ErrNotFound", err)
		}
	})
	t.Run("create keeps", func(t *testing.T) {
		t.Parallel()
		svc, st := storeIDSvc(t, Options{})
		id, src, err := svc.StoreID(ctx, true)
		if err != nil || id == "" || src != "store" {
			t.Fatalf("StoreID = %q, %q, %v", id, src, err)
		}
		if kept, err := st.GetMeta(ctx, store.StoreIDMetaKey); err != nil || kept != id {
			t.Errorf("kept = %q, %v; want %q", kept, err, id)
		}
		if again, src, err := svc.StoreID(ctx, false); err != nil || again != id || src != "store" {
			t.Errorf("second call = %q, %q, %v; want %q", again, src, err, id)
		}
	})
	t.Run("concurrent calls agree", func(t *testing.T) {
		t.Parallel()
		svc, _ := storeIDSvc(t, Options{})
		const n = 8
		ids := make([]string, n)
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() { ids[i], _, errs[i] = svc.StoreID(ctx, true) })
		}
		wg.Wait()
		for i := range n {
			if errs[i] != nil || ids[i] == "" || ids[i] != ids[0] {
				t.Errorf("call %d = %q, %v; first %q", i, ids[i], errs[i], ids[0])
			}
		}
	})
}

func TestCardRequestCarriesStoreID(t *testing.T) {
	t.Parallel()
	for name, provider := range map[string]string{"provider": "jira", "no provider": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, st := storeIDSvc(t, Options{CardProvider: provider})
			in := newInitiative(t, svc, "Init")
			got, err := svc.CardRequest(t.Context(), domain.KindInitiative, in)
			if err != nil {
				t.Fatal(err)
			}
			_, metaErr := st.GetMeta(t.Context(), store.StoreIDMetaKey)
			if provider == "" {
				if got.Request.StoreID != "" || !errors.Is(metaErr, store.ErrNotFound) {
					t.Errorf("StoreID = %q, meta err = %v; want none generated", got.Request.StoreID, metaErr)
				}
				return
			}
			kept, _ := st.GetMeta(t.Context(), store.StoreIDMetaKey)
			if got.Request.StoreID == "" || got.Request.StoreID != kept {
				t.Errorf("StoreID = %q, kept %q", got.Request.StoreID, kept)
			}
		})
	}
}

func TestCardRequestStoreIDAvoidsIDFiles(t *testing.T) {
	t.Parallel()
	for name, inTx := range map[string]bool{"direct": false, "in a transaction": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			generated := []string{"aaa", "bbb"}
			calls := 0
			svc, st := storeIDSvc(t, Options{
				CardProvider:  "jira",
				TakenStoreIDs: func() (map[string]bool, error) { return map[string]bool{"aaa": true}, nil },
				GenerateStoreID: func() (string, error) {
					calls++
					return generated[min(calls, len(generated))-1], nil
				},
			})
			in := newInitiative(t, svc, "Init")

			var got CardSource
			var err error
			if inTx {
				err = svc.InTx(ctx, func(tx *Service) error {
					got, err = tx.CardRequest(ctx, domain.KindInitiative, in)
					return err
				})
			} else {
				got, err = svc.CardRequest(ctx, domain.KindInitiative, in)
			}

			if err != nil || got.Request.StoreID != "bbb" || calls != 2 {
				t.Errorf("StoreID = %q, %v after %d generations; want bbb after 2", got.Request.StoreID, err, calls)
			}
			if kept, err := store.StoreID(ctx, st); err != nil || kept != "bbb" {
				t.Errorf("kept = %q, %v; want bbb", kept, err)
			}
		})
	}
}

func TestCardRequestStoreIDTakenError(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	boom := errors.New("boom")
	svc, st := storeIDSvc(t, Options{
		CardProvider:  "jira",
		TakenStoreIDs: func() (map[string]bool, error) { return nil, boom },
	})
	in := newInitiative(t, svc, "Init")
	if got, err := svc.CardRequest(ctx, domain.KindInitiative, in); !errors.Is(err, boom) || got != (CardSource{}) {
		t.Errorf("CardRequest = %+v, %v; want %v", got, err, boom)
	}
	if id, err := store.StoreID(ctx, st); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("StoreID = %q, %v; want nothing stored", id, err)
	}
}

func TestCardRequestConfiguredStoreIDReadsNothing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, st := storeIDSvc(t, Options{
		CardProvider: "jira",
		StoreID:      "ab",
		TakenStoreIDs: func() (map[string]bool, error) {
			t.Error("the taken identifiers were read")
			return nil, nil
		},
		GenerateStoreID: func() (string, error) {
			t.Error("an identifier was generated")
			return "cd", nil
		},
	})
	in := newInitiative(t, svc, "Init")
	if got, err := svc.CardRequest(ctx, domain.KindInitiative, in); err != nil || got.Request.StoreID != "ab" {
		t.Errorf("StoreID = %q, %v; want ab", got.Request.StoreID, err)
	}
	if id, err := store.StoreID(ctx, st); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("StoreID = %q, %v; want nothing stored", id, err)
	}
}

func TestCardRequestSprintOnlyForMilestones(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 3)
	v, err := svc.CreateInitiative(t.Context(), InitiativeInput{Title: "Init", Sprint: "Sprint 42"})
	if err != nil {
		t.Fatal(err)
	}
	in := parseID(t, v.ID)
	ms := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "M"}))
	task := readyTask(t, svc, ms, "A")
	for _, tt := range []struct {
		kind domain.Kind
		id   int64
		want string
	}{
		{domain.KindInitiative, in, ""},
		{domain.KindMilestone, ms, "Sprint 42"},
		{domain.KindTask, task, ""},
	} {
		got, err := svc.CardRequest(t.Context(), tt.kind, tt.id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Request.Sprint != tt.want {
			t.Errorf("%s Sprint = %q, want %q", tt.kind, got.Request.Sprint, tt.want)
		}
	}
}
