package cards_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/taskmanager/fake"
)

const canceledStatus = "Cancelled"

var scope = time.Date(2030, 12, 1, 0, 0, 0, 0, time.UTC)

// reconciler returns a reconciler over the world's store and fake provider.
// storeID is task_manager.store_id as the service sees it.
func (w *world) reconciler(t *testing.T, storeID, canceled string) *cards.Reconciler {
	t.Helper()
	svc, err := service.New(w.st, service.Options{ProjectID: w.project, StoreID: storeID})
	if err != nil {
		t.Fatal(err)
	}
	cfg := w.n.Config
	cfg.Jira.CanceledStatus = canceled
	e, err := cards.NewEngine(cards.Engine{
		Store:        w.st,
		Source:       svc,
		ProviderName: providerName,
		Provider:     func() (taskmanager.Provider, error) { return w.fake, nil },
		Config:       cfg,
		Now:          w.clock.Now,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	return &cards.Reconciler{Engine: e, Finder: svc}
}

func (w *world) saveCard(t *testing.T, kind domain.Kind, id int64, key string) {
	t.Helper()
	rec := taskmanager.Record{Kind: kind, EntityID: id, Provider: providerName, Key: key}
	if err := w.st.SaveCard(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
}

func candidate(key, summary string) taskmanager.CardCandidate {
	return taskmanager.CardCandidate{Key: key, URL: "https://fake.example/browse/" + key, Summary: summary, Status: "To Do", Created: scope.Add(time.Hour)}
}

func (w *world) reconcile(t *testing.T, r *cards.Reconciler, o cards.ReconcileOptions) cards.ReconcileReport {
	t.Helper()
	rep, err := r.Reconcile(t.Context(), o)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	return rep
}

func wantReconcileCounts(t *testing.T, r cards.ReconcileReport, orphans, cancelled, skipped, failed int) {
	t.Helper()
	got := []int{r.Orphans, r.Cancelled, r.Skipped, r.Failed}
	want := []int{orphans, cancelled, skipped, failed}
	if !slices.Equal(got, want) {
		t.Errorf("orphans/cancelled/skipped/failed = %v, want %v", got, want)
	}
}

func wantItem(t *testing.T, it cards.ReconcileItem, outcome, key, id, stamp, reason string) {
	t.Helper()
	if it.Outcome != outcome || it.Key != key || it.ID != id || it.Store != stamp || it.Reason != reason {
		t.Errorf("item = %+v, want outcome %q key %q id %q store %q reason %q", it, outcome, key, id, stamp, reason)
	}
}

func TestReconcileClassification(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "One")
	archivedInit := w.initiative(t, "Old")
	archivedMile := w.milestone(t, archivedInit, "Old mile")
	cancelled := w.task(t, archivedMile, "Dropped")
	if _, err := w.svc.SetTaskStatus(t.Context(), cancelled, domain.StatusCancelled, "dropped"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.ArchiveInitiative(t.Context(), archivedInit, service.DocumentChoice{None: true}); err != nil {
		t.Fatal(err)
	}
	w.saveCard(t, domain.KindTask, task, "PROJ-1")
	w.fake.SetOpenCards([]taskmanager.CardCandidate{
		candidate("PROJ-1", "T-1: One"),
		candidate("PROJ-2", "Just a card"),
		candidate("PROJ-3", "[zz] T-9: Elsewhere"),
		candidate("PROJ-4", "I-2: Old"),
		candidate("PROJ-5", "T-2: Dropped"),
		candidate("PROJ-6", "M-99: Gone"),
	})

	rep := w.reconcile(t, w.reconciler(t, "ab", canceledStatus), cards.ReconcileOptions{})

	wantReconcileCounts(t, rep, 1, 0, 5, 0)
	if len(rep.Items) != 6 {
		t.Fatalf("items = %+v", rep.Items)
	}
	wantItem(t, rep.Items[0], cards.ReconcileSkipped, "PROJ-1", "T-1", "", "card of T-1")
	wantItem(t, rep.Items[1], cards.ReconcileSkipped, "PROJ-2", "", "", "summary has no ralph ID")
	wantItem(t, rep.Items[2], cards.ReconcileSkipped, "PROJ-3", "T-9", "zz", "belongs to store zz")
	wantItem(t, rep.Items[3], cards.ReconcileSkipped, "PROJ-4", "I-2", "", "I-2 exists in ralph without this card")
	wantItem(t, rep.Items[4], cards.ReconcileSkipped, "PROJ-5", "T-2", "", "T-2 exists in ralph without this card")
	wantItem(t, rep.Items[5], cards.ReconcileOrphan, "PROJ-6", "M-99", "", "")
	if it := rep.Items[5]; it.URL == "" || it.Summary != "M-99: Gone" || it.Status != "To Do" {
		t.Errorf("orphan item = %+v", it)
	}
}

func TestReconcileStampRules(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	w.initiative(t, "Init")
	w.fake.SetOpenCards([]taskmanager.CardCandidate{
		candidate("PROJ-1", "[ab] I-1: Own stamp, exists"),
		candidate("PROJ-2", "I-1: No stamp, exists"),
		candidate("PROJ-3", "[ab] I-7: Own stamp, orphan"),
		candidate("PROJ-4", "I-8: No stamp, orphan"),
	})

	rep := w.reconcile(t, w.reconciler(t, "ab", canceledStatus), cards.ReconcileOptions{})

	wantReconcileCounts(t, rep, 2, 0, 2, 0)
	wantItem(t, rep.Items[0], cards.ReconcileSkipped, "PROJ-1", "I-1", "ab", "I-1 exists in ralph without this card")
	wantItem(t, rep.Items[1], cards.ReconcileSkipped, "PROJ-2", "I-1", "", "I-1 exists in ralph without this card")
	wantItem(t, rep.Items[2], cards.ReconcileOrphan, "PROJ-3", "I-7", "ab", "")
	wantItem(t, rep.Items[3], cards.ReconcileOrphan, "PROJ-4", "I-8", "", "")

	// With no identifier of this store, every stamp is another store's, and
	// none is generated.
	rep = w.reconcile(t, w.reconciler(t, "", canceledStatus), cards.ReconcileOptions{})

	wantReconcileCounts(t, rep, 1, 0, 3, 0)
	wantItem(t, rep.Items[0], cards.ReconcileSkipped, "PROJ-1", "I-1", "ab", "belongs to store ab")
	wantItem(t, rep.Items[2], cards.ReconcileSkipped, "PROJ-3", "I-7", "ab", "belongs to store ab")
	wantItem(t, rep.Items[3], cards.ReconcileOrphan, "PROJ-4", "I-8", "", "")
	if _, err := store.StoreID(t.Context(), w.st); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("StoreID after reconcile = %v, want not found", err)
	}
}

func TestReconcileDryRunChangesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	w.fake.SetOpenCards([]taskmanager.CardCandidate{candidate("PROJ-1", "T-8: Orphan"), candidate("PROJ-2", "I-9: Orphan")})

	rep := w.reconcile(t, w.reconciler(t, "ab", canceledStatus), cards.ReconcileOptions{})

	wantReconcileCounts(t, rep, 2, 0, 0, 0)
	if calls := w.fake.Calls(); len(calls) != 0 {
		t.Errorf("provider calls = %v, want none", ops(calls))
	}
	for _, k := range []domain.Kind{domain.KindInitiative, domain.KindMilestone, domain.KindTask} {
		recs, err := w.st.ListCards(t.Context(), providerName, k)
		if err != nil || len(recs) != 0 {
			t.Errorf("%s records = %v, %v; want none", k, recs, err)
		}
	}
	if s := w.fake.Searches(); len(s) != 1 {
		t.Errorf("searches = %v", s)
	}
}

func TestReconcileApplyCancelsOrphans(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	w.initiative(t, "Init")
	w.fake.SetOpenCards([]taskmanager.CardCandidate{
		candidate("PROJ-1", "T-8: Orphan"),
		candidate("PROJ-2", "I-1: Exists"),
		candidate("PROJ-3", "M-9: Orphan"),
	})
	var seen []cards.ReconcileItem

	rep := w.reconcile(t, w.reconciler(t, "ab", canceledStatus), cards.ReconcileOptions{
		CreatedAfter: scope, Apply: true, OnItem: func(it cards.ReconcileItem) { seen = append(seen, it) },
	})

	wantReconcileCounts(t, rep, 0, 2, 1, 0)
	wantItem(t, rep.Items[0], cards.ReconcileCancelled, "PROJ-1", "T-8", "", "")
	wantItem(t, rep.Items[2], cards.ReconcileCancelled, "PROJ-3", "M-9", "", "")
	calls := w.fake.Calls()
	if len(calls) != 2 {
		t.Fatalf("calls = %v", ops(calls))
	}
	for n, key := range []string{"PROJ-1", "PROJ-3"} {
		if c := calls[n]; c.Op != fake.OpSetStatus || c.Key != key || c.Status != "CANCELLED" {
			t.Errorf("call %d = %+v", n, c)
		}
	}
	if len(seen) != 3 || !slices.EqualFunc(seen, rep.Items, func(a, b cards.ReconcileItem) bool { return a == b }) {
		t.Errorf("OnItem saw %+v, want %+v", seen, rep.Items)
	}
	if s := w.fake.Searches(); len(s) != 1 || !s[0].CreatedAfter.Equal(scope) {
		t.Errorf("searches = %+v", s)
	}
}

func TestReconcileApplyRequiresScopeAndCanceledStatus(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	w.fake.SetOpenCards([]taskmanager.CardCandidate{candidate("PROJ-1", "T-8: Orphan")})

	_, err := w.reconciler(t, "ab", canceledStatus).Reconcile(t.Context(), cards.ReconcileOptions{Apply: true})
	if !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("without created-after: err = %v, want ErrInvalid", err)
	}
	_, err = w.reconciler(t, "ab", "").Reconcile(t.Context(), cards.ReconcileOptions{Apply: true, CreatedAfter: scope})
	if !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("without canceled_status: err = %v, want ErrInvalid", err)
	}
	if calls := w.fake.Calls(); len(calls) != 0 {
		t.Errorf("provider calls = %v, want none", ops(calls))
	}
	if s := w.fake.Searches(); len(s) != 0 {
		t.Errorf("searches = %v, want none", s)
	}
}

func TestReconcileApplyFailureIsReportedAndContinues(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	w.fake.SetOpenCards([]taskmanager.CardCandidate{candidate("PROJ-1", "T-8: Orphan"), candidate("PROJ-2", "T-9: Orphan")})
	w.fake.FailNext(fake.OpSetStatus, errors.New("no transition"))

	rep := w.reconcile(t, w.reconciler(t, "ab", canceledStatus), cards.ReconcileOptions{CreatedAfter: scope, Apply: true})

	wantReconcileCounts(t, rep, 0, 1, 0, 1)
	wantItem(t, rep.Items[0], cards.ReconcileFailed, "PROJ-1", "T-8", "", "no transition")
	wantItem(t, rep.Items[1], cards.ReconcileCancelled, "PROJ-2", "T-9", "", "")
	if calls := w.fake.Calls(); len(calls) != 2 {
		t.Errorf("calls = %v, want both orphans tried", ops(calls))
	}
}

// noFinder is a provider that cannot search.
type noFinder struct{ taskmanager.Provider }

func TestReconcileProviderWithoutFinderIsInvalid(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	r := w.reconciler(t, "ab", canceledStatus)
	r.Engine.Provider = func() (taskmanager.Provider, error) { return noFinder{w.fake}, nil }
	e, err := cards.NewEngine(*r.Engine)
	if err != nil {
		t.Fatal(err)
	}
	r.Engine = e

	_, err = r.Reconcile(t.Context(), cards.ReconcileOptions{})

	if !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("err = %v, want ErrInvalid", err)
	}
	if calls := w.fake.Calls(); len(calls) != 0 {
		t.Errorf("provider calls = %v", ops(calls))
	}
}

func TestReconcileLeavesAnotherProjectsCardsAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	w.saveCard(t, domain.KindTask, w.task(t, m, "Recorded"), "PROJ-1")
	w.fake.SetOpenCards([]taskmanager.CardCandidate{
		candidate("PROJ-1", "T-1: Recorded"),
		candidate("PROJ-2", "M-7: Theirs, with no record"),
		candidate("PROJ-3", "T-8: Orphan"),
	})
	r := w.reconciler(t, "ab", canceledStatus)
	r.Elsewhere = func(_ context.Context, kind domain.Kind, id int64) (bool, error) {
		return kind == domain.KindTask && id == 1 || kind == domain.KindMilestone && id == 7, nil
	}

	rep := w.reconcile(t, r, cards.ReconcileOptions{CreatedAfter: scope, Apply: true})

	wantReconcileCounts(t, rep, 0, 1, 0, 0)
	if len(rep.Items) != 1 || rep.Items[0].Key != "PROJ-3" {
		t.Errorf("items = %+v, want only the orphan", rep.Items)
	}

	broken := errors.New("broken")
	r.Elsewhere = func(context.Context, domain.Kind, int64) (bool, error) { return false, broken }
	if _, err := r.Reconcile(t.Context(), cards.ReconcileOptions{}); !errors.Is(err, broken) {
		t.Errorf("err = %v, want the lookup's", err)
	}
}

func TestReconcileStopsBeforeTheNextCard(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	w.fake.SetOpenCards([]taskmanager.CardCandidate{candidate("PROJ-1", "T-8: Orphan"), candidate("PROJ-2", "T-9: Orphan")})
	stop := make(chan struct{})

	rep, err := w.reconciler(t, "ab", canceledStatus).Reconcile(t.Context(), cards.ReconcileOptions{
		CreatedAfter: scope, Apply: true, Stop: stop, OnItem: func(cards.ReconcileItem) { close(stop) },
	})

	if !errors.Is(err, cards.ErrStopped) || rep.Cancelled != 1 {
		t.Errorf("Reconcile = %+v, %v; want it stopped after one", rep, err)
	}
	if calls := w.fake.Calls(); len(calls) != 1 {
		t.Errorf("calls = %v, want one", ops(calls))
	}
}
