package service

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

const testProvider = "fake"

// listCounter counts ListCards calls per kind.
type listCounter struct {
	store.Store
	calls map[domain.Kind]*atomic.Int64
}

func (c listCounter) ListCards(ctx context.Context, provider string, kind domain.Kind) ([]taskmanager.Record, error) {
	c.calls[kind].Add(1)
	return c.Store.ListCards(ctx, provider, kind)
}

func cardSvc(t *testing.T, provider string, kinds ...string) (*Service, store.Store) {
	t.Helper()
	st := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(st, Options{ProjectID: implicit.Project.ID, CardProvider: provider, CardKinds: kinds})
	if err != nil {
		t.Fatal(err)
	}
	return svc, st
}

func saveCard(t *testing.T, st store.Store, kind domain.Kind, id int64, key, hash string) {
	t.Helper()
	rec := taskmanager.Record{Kind: kind, EntityID: id, Provider: testProvider, Key: key, ContentHash: hash}
	if key != "" {
		rec.URL = "https://jira.example/browse/" + key
	}
	if err := st.SaveCard(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
}

func requestHash(t *testing.T, svc *Service, kind domain.Kind, id int64, parentKey string) string {
	t.Helper()
	src, err := svc.CardRequest(t.Context(), kind, id)
	if err != nil {
		t.Fatal(err)
	}
	src.Request.ParentKey = parentKey
	return src.Request.Hash()
}

func TestCardViewNilWithoutProvider(t *testing.T) {
	t.Parallel()
	svc, st := cardSvc(t, "", "initiative", "milestone", "task")
	in, ms := taskMilestone(t, svc)
	task := readyTask(t, svc, ms, "A")
	saveCard(t, st, domain.KindInitiative, in, "PROJ-1", "")
	saveCard(t, st, domain.KindMilestone, ms, "PROJ-2", "")
	saveCard(t, st, domain.KindTask, task, "PROJ-3", "")

	i, err := svc.GetInitiative(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	m, err := svc.GetMilestone(t.Context(), ms)
	if err != nil {
		t.Fatal(err)
	}
	tv, err := svc.GetTask(t.Context(), task)
	if err != nil {
		t.Fatal(err)
	}
	if i.Card != nil || m.Card != nil || tv.Card != nil {
		t.Errorf("cards = %+v %+v %+v, want none", i.Card, m.Card, tv.Card)
	}
}

func TestCardViewNilWithoutRecord(t *testing.T) {
	t.Parallel()
	svc, _ := cardSvc(t, testProvider, "initiative", "milestone", "task")
	in, ms := taskMilestone(t, svc)
	task := readyTask(t, svc, ms, "A")

	i, err := svc.GetInitiative(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	m, err := svc.GetMilestone(t.Context(), ms)
	if err != nil {
		t.Fatal(err)
	}
	tv, err := svc.GetTask(t.Context(), task)
	if err != nil {
		t.Fatal(err)
	}
	if i.Card != nil || m.Card != nil || tv.Card != nil {
		t.Errorf("cards = %+v %+v %+v, want none", i.Card, m.Card, tv.Card)
	}
}

func TestCardViewPending(t *testing.T) {
	t.Parallel()
	svc, st := cardSvc(t, testProvider, "initiative", "milestone")
	in, ms := taskMilestone(t, svc)
	task := readyTask(t, svc, ms, "A")

	// A keyless record of a listed kind is a create.
	saveCard(t, st, domain.KindInitiative, in, "", "")
	i, err := svc.GetInitiative(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if i.Card == nil || i.Card.Key != "" || i.Card.Pending != "create" {
		t.Errorf("keyless listed card = %+v, want pending create", i.Card)
	}

	// A keyless record of an unlisted kind is not shown.
	saveCard(t, st, domain.KindTask, task, "", "")
	tv, err := svc.GetTask(t.Context(), task)
	if err != nil {
		t.Fatal(err)
	}
	if tv.Card != nil {
		t.Errorf("keyless unlisted card = %+v, want none", tv.Card)
	}

	// A keyed record with a matching hash is not pending, until the title changes.
	saveCard(t, st, domain.KindInitiative, in, "PROJ-1", requestHash(t, svc, domain.KindInitiative, in, ""))
	i, err = svc.GetInitiative(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if i.Card == nil || i.Card.Key != "PROJ-1" || i.Card.URL != "https://jira.example/browse/PROJ-1" || i.Card.Pending != "" {
		t.Errorf("synced card = %+v, want no pending", i.Card)
	}
	title := "Renamed"
	if _, err := svc.UpdateInitiative(t.Context(), in, InitiativePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	i, err = svc.GetInitiative(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if i.Card == nil || i.Card.Pending != "update" {
		t.Errorf("edited card = %+v, want pending update", i.Card)
	}

	// A milestone hashed under another parent key is an update.
	saveCard(t, st, domain.KindInitiative, in, "PROJ-1", "")
	saveCard(t, st, domain.KindMilestone, ms, "PROJ-2", requestHash(t, svc, domain.KindMilestone, ms, "PROJ-1"))
	m, err := svc.GetMilestone(t.Context(), ms)
	if err != nil {
		t.Fatal(err)
	}
	if m.Card == nil || m.Card.Pending != "" {
		t.Errorf("milestone card = %+v, want no pending", m.Card)
	}
	saveCard(t, st, domain.KindInitiative, in, "PROJ-9", "")
	m, err = svc.GetMilestone(t.Context(), ms)
	if err != nil {
		t.Fatal(err)
	}
	if m.Card == nil || m.Card.Pending != "update" {
		t.Errorf("milestone card with a new parent key = %+v, want pending update", m.Card)
	}
}

func TestCardViewShowsLastError(t *testing.T) {
	t.Parallel()
	svc, st := cardSvc(t, testProvider, "initiative")
	in := newInitiative(t, svc, "Init")
	rec := taskmanager.Record{Kind: domain.KindInitiative, EntityID: in, Provider: testProvider, LastError: "jira is down"}
	if err := st.SaveCard(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	i, err := svc.GetInitiative(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if i.Card == nil || i.Card.LastError != "jira is down" || i.Card.Pending != "create" {
		t.Errorf("card = %+v", i.Card)
	}
}

func TestCardViewListUsesOneReadPerKind(t *testing.T) {
	t.Parallel()
	st := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	counter := listCounter{Store: st, calls: map[domain.Kind]*atomic.Int64{}}
	for _, k := range domain.Kinds() {
		counter.calls[k] = new(atomic.Int64)
	}
	svc, err := New(counter, Options{ProjectID: implicit.Project.ID, CardProvider: testProvider, CardKinds: []string{"initiative", "milestone", "task"}})
	if err != nil {
		t.Fatal(err)
	}
	_, ms := taskMilestone(t, svc)
	var ids []int64
	for _, title := range []string{"A", "B", "C", "D", "E"} {
		id := readyTask(t, svc, ms, title)
		ids = append(ids, id)
		saveCard(t, st, domain.KindTask, id, "PROJ-"+title, "stale")
	}
	saveCard(t, st, domain.KindMilestone, ms, "PROJ-M", "")

	views, err := svc.ListTasks(t.Context(), TaskFilter{MilestoneID: ms})
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != len(ids) {
		t.Fatalf("listed %d tasks, want %d", len(views), len(ids))
	}
	for _, v := range views {
		if v.Card == nil || v.Card.Pending != "update" {
			t.Errorf("%s card = %+v, want pending update", v.ID, v.Card)
		}
	}
	if got := counter.calls[domain.KindTask].Load(); got != 1 {
		t.Errorf("task ListCards calls = %d, want 1", got)
	}
	if got := counter.calls[domain.KindMilestone].Load(); got != 1 {
		t.Errorf("milestone ListCards calls = %d, want 1", got)
	}
}
