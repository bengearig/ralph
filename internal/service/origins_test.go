package service

import (
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func saveOrigins(t *testing.T, st store.Store, kind domain.Kind, id int64) {
	t.Helper()
	err := st.SaveOriginIDs(t.Context(), []store.OriginID{
		{Kind: kind, EntityID: id, StoreID: "zzz", Display: 9},
		{Kind: kind, EntityID: id, StoreID: "k7q2", Display: 12},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func wantOrigins(t *testing.T, kind domain.Kind) []OriginIDView {
	t.Helper()
	return []OriginIDView{{Store: "k7q2", ID: domain.FormatID(kind, 12)}, {Store: "zzz", ID: domain.FormatID(kind, 9)}}
}

func viewID(t *testing.T, kind domain.Kind, s string) int64 {
	t.Helper()
	id, err := domain.ParseID(kind, s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func originService(t *testing.T) (*Service, store.Store) {
	t.Helper()
	st := openTestStore(t)
	p := domain.Project{Slug: "origins", Name: "Origins"}
	if err := st.CreateProject(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	return newService(t, st, p.ID), st
}

func TestViewsCarryOriginIDs(t *testing.T) {
	t.Parallel()
	svc, st := originService(t)
	ctx := t.Context()
	i, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Initiative"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: viewID(t, domain.KindInitiative, i.ID), Title: "Milestone"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, TaskInput{MilestoneID: viewID(t, domain.KindMilestone, m.ID), Title: "Task"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := svc.CreateDocument(ctx, DocumentInput{Kind: domain.DocDesign, Title: "Document"})
	if err != nil {
		t.Fatal(err)
	}

	gets := []struct {
		kind domain.Kind
		id   string
		get  func(int64) ([]OriginIDView, error)
	}{
		{domain.KindInitiative, i.ID, func(id int64) ([]OriginIDView, error) {
			v, err := svc.GetInitiative(ctx, id)
			return v.OriginIDs, err
		}},
		{domain.KindMilestone, m.ID, func(id int64) ([]OriginIDView, error) {
			v, err := svc.GetMilestone(ctx, id)
			return v.OriginIDs, err
		}},
		{domain.KindTask, task.ID, func(id int64) ([]OriginIDView, error) {
			v, err := svc.GetTask(ctx, id)
			return v.OriginIDs, err
		}},
		{domain.KindDocument, d.ID, func(id int64) ([]OriginIDView, error) {
			v, err := svc.GetDocument(ctx, id)
			return v.OriginIDs, err
		}},
	}
	for _, g := range gets {
		t.Run(string(g.kind), func(t *testing.T) {
			id := viewID(t, g.kind, g.id)
			if got, err := g.get(id); err != nil || got != nil {
				t.Fatalf("without rows: %+v, %v", got, err)
			}
			saveOrigins(t, st, g.kind, id)
			got, err := g.get(id)
			if err != nil || !slices.Equal(got, wantOrigins(t, g.kind)) {
				t.Errorf("origin IDs = %+v, %v", got, err)
			}
		})
	}
}

func TestNoHiddenOriginIDs(t *testing.T) {
	t.Parallel()
	svc, st := originService(t)
	ctx := t.Context()
	v, err := svc.CreateOneOff(ctx, OneOffInput{Title: "One off"})
	if err != nil {
		t.Fatal(err)
	}
	id := viewID(t, domain.KindTask, v.ID)
	task, err := st.GetTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.GetMilestone(ctx, task.MilestoneID)
	if err != nil {
		t.Fatal(err)
	}
	saveOrigins(t, st, domain.KindMilestone, m.ID)
	saveOrigins(t, st, domain.KindInitiative, m.InitiativeID)

	got, err := svc.GetTask(ctx, id)
	if err != nil || got.OriginIDs != nil {
		t.Errorf("one-off task carries %+v of its parents, %v", got.OriginIDs, err)
	}
	for name, call := range map[string]func() error{
		"initiative " + strconv.FormatInt(m.InitiativeID, 10): func() error { _, err := svc.GetInitiative(ctx, m.InitiativeID); return err },
		"milestone " + strconv.FormatInt(m.ID, 10):            func() error { _, err := svc.GetMilestone(ctx, m.ID); return err },
	} {
		if err := call(); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	hi, err := svc.WithImplicit().GetInitiative(ctx, m.InitiativeID)
	if err != nil || hi.OriginIDs != nil {
		t.Errorf("hidden initiative carries %+v, %v", hi.OriginIDs, err)
	}
	hm, err := svc.WithImplicit().GetMilestone(ctx, m.ID)
	if err != nil || hm.OriginIDs != nil {
		t.Errorf("hidden milestone carries %+v, %v", hm.OriginIDs, err)
	}
}
