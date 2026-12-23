package cards_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/taskmanager/fake"
)

// syncer returns a syncer over the world's store, service, fake provider and
// the notifier's current configuration.
func (w *world) syncer(t *testing.T) *cards.Syncer {
	t.Helper()
	e, err := cards.NewEngine(cards.Engine{
		Store:        w.st,
		Source:       w.svc,
		ProviderName: providerName,
		Provider:     func() (taskmanager.Provider, error) { return w.fake, nil },
		Config:       w.n.Config,
		Now:          w.clock.Now,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	return &cards.Syncer{Engine: e, Lister: w.svc}
}

func (w *world) sync(t *testing.T, o cards.SyncOptions) cards.SyncReport {
	t.Helper()
	r, err := w.syncer(t).Sync(t.Context(), o)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	return r
}

// wantCardOps compares the calls that create or update cards, leaving out the
// status moves that follow them.
func wantCardOps(t *testing.T, calls []fake.Call, want ...string) {
	t.Helper()
	var kept []fake.Call
	for _, c := range calls {
		if c.Op != fake.OpSetStatus {
			kept = append(kept, c)
		}
	}
	wantOps(t, kept, want...)
}

func wantCounts(t *testing.T, r cards.SyncReport, created, updated, inSync, skipped, failed int) {
	t.Helper()
	got := []int{r.Created, r.Updated, r.InSync, r.Skipped, r.Failed}
	want := []int{created, updated, inSync, skipped, failed}
	if !slices.Equal(got, want) {
		t.Errorf("created/updated/in_sync/skipped/failed = %v, want %v", got, want)
	}
}

func findItem(t *testing.T, r cards.SyncReport, id string) cards.SyncItem {
	t.Helper()
	for _, it := range r.Items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("no item %s in %+v", id, r.Items)
	return cards.SyncItem{}
}

func cancelTask(t *testing.T, w *world, id int64) {
	t.Helper()
	if _, err := w.svc.SetTaskStatus(t.Context(), id, domain.StatusCancelled, "dropped"); err != nil {
		t.Fatal(err)
	}
}

func TestSyncCreatesMissingCardsParentsFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	w.task(t, m, "One")
	w.task(t, m, "Two")

	r := w.sync(t, cards.SyncOptions{})

	wantCardOps(t, w.fake.Calls(), "create I-1", "create M-1", "create T-1", "create T-2")
	wantCounts(t, r, 4, 0, 0, 0, 0)
	if len(r.Items) != 4 {
		t.Fatalf("items = %+v", r.Items)
	}
	it := findItem(t, r, "T-2")
	rec := w.record(t, domain.KindTask, parse(t, domain.KindTask, "T-2"))
	if it.Kind != "task" || it.Outcome != cards.ResultCreated || it.Key != rec.Key || it.URL != rec.URL || it.Key == "" {
		t.Errorf("item = %+v, record = %+v", it, rec)
	}
}

func TestSyncSecondRunChangesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	w.task(t, m, "One")
	w.sync(t, cards.SyncOptions{})
	seen := len(w.fake.Calls())

	r := w.sync(t, cards.SyncOptions{})

	wantCounts(t, r, 0, 0, 3, 0, 0)
	if n := len(w.fake.Calls()); n != seen {
		t.Errorf("%d provider calls on the second run, want none", n-seen)
	}
}

func TestSyncUpdatesStaleCards(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "One")
	w.sync(t, cards.SyncOptions{})
	title := "Renamed"
	if _, err := w.svc.UpdateTask(t.Context(), task, service.TaskPatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	seen := len(w.fake.Calls())

	r := w.sync(t, cards.SyncOptions{})

	wantCounts(t, r, 0, 1, 2, 0, 0)
	wantCardOps(t, w.fake.Calls()[seen:], "update T-1")
	if it := findItem(t, r, "T-1"); it.Outcome != cards.ResultUpdated || it.Key == "" {
		t.Errorf("item = %+v", it)
	}
}

func TestSyncRetriesKeylessRecords(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	w.milestone(t, i, "Mile")
	w.fake.FailNext(fake.OpCreate, errors.New("tracker down"))
	if err := w.notify(t, event.InitiativeCreated, i); err == nil {
		t.Fatal("notify succeeded, want the armed failure")
	}
	if rec := w.record(t, domain.KindInitiative, i); rec.Key != "" || rec.LastError == "" {
		t.Fatalf("record = %+v, want keyless with an error", rec)
	}

	r := w.sync(t, cards.SyncOptions{})

	wantCounts(t, r, 2, 0, 0, 0, 0)
	if rec := w.record(t, domain.KindInitiative, i); rec.Key == "" || rec.LastError != "" {
		t.Errorf("record = %+v, want a key and no error", rec)
	}
}

func TestSyncSkipsUnlistedKindsWithoutCard(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative", "milestone")
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	w.task(t, m, "One")

	r := w.sync(t, cards.SyncOptions{})

	wantCounts(t, r, 2, 0, 0, 1, 0)
	it := findItem(t, r, "T-1")
	if it.Outcome != cards.ResultSkipped || it.Reason != "kind not in task_manager.card_kinds" {
		t.Errorf("item = %+v", it)
	}
	wantCardOps(t, w.fake.Calls(), "create I-1", "create M-1")
}

func TestSyncStillUpdatesUnlistedKindWithCard(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "One")
	w.sync(t, cards.SyncOptions{})
	w.n.Config.CardKinds = []string{"initiative", "milestone"}
	title := "Renamed"
	if _, err := w.svc.UpdateTask(t.Context(), task, service.TaskPatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	seen := len(w.fake.Calls())

	r := w.sync(t, cards.SyncOptions{})

	wantCounts(t, r, 0, 1, 2, 0, 0)
	wantCardOps(t, w.fake.Calls()[seen:], "update T-1")
}

func TestSyncSkipsCancelledTaskWithoutCardButUpdatesOneWithCard(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	kept := w.task(t, m, "Kept")
	dropped := w.task(t, m, "Dropped")
	w.mustNotify(t, event.TaskCreated, kept)
	cancelTask(t, w, kept)
	cancelTask(t, w, dropped)

	r := w.sync(t, cards.SyncOptions{})

	if it := findItem(t, r, "T-2"); it.Outcome != cards.ResultSkipped || it.Reason != "cancelled work has no card" {
		t.Errorf("T-2 = %+v", it)
	}
	if it := findItem(t, r, "T-1"); it.Outcome != cards.ResultUpdated {
		t.Errorf("T-1 = %+v", it)
	}
	var statuses []string
	for _, c := range w.fake.Calls() {
		if c.Op == fake.OpSetStatus && c.Key == w.record(t, domain.KindTask, kept).Key {
			statuses = append(statuses, c.Status)
		}
	}
	if len(statuses) == 0 || statuses[len(statuses)-1] != string(domain.StatusCancelled) {
		t.Errorf("status moves of the kept card = %v, want the last to be cancelled", statuses)
	}
}

func TestSyncSkipsArchivedUnlessIncluded(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	live := w.initiative(t, "Live")
	w.milestone(t, live, "Mile")
	old := w.initiative(t, "Old")
	w.milestone(t, old, "Gone")
	if _, err := w.svc.ArchiveInitiative(t.Context(), old, service.DocumentChoice{None: true}); err != nil {
		t.Fatal(err)
	}

	r := w.sync(t, cards.SyncOptions{})

	wantCounts(t, r, 2, 0, 0, 0, 0)
	wantCardOps(t, w.fake.Calls(), "create I-1", "create M-1")

	r = w.sync(t, cards.SyncOptions{IncludeArchived: true})

	wantCounts(t, r, 2, 0, 2, 0, 0)
	wantCardOps(t, w.fake.Calls(), "create I-1", "create M-1", "create I-2", "create M-2")
}

func TestSyncNamedArchivedInitiativeIsAnError(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Old")
	w.milestone(t, i, "Mile")
	if _, err := w.svc.ArchiveInitiative(t.Context(), i, service.DocumentChoice{None: true}); err != nil {
		t.Fatal(err)
	}

	_, err := w.syncer(t).Sync(t.Context(), cards.SyncOptions{InitiativeID: i})

	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "include archived") {
		t.Fatalf("err = %v", err)
	}
	wantOps(t, w.fake.Calls())

	r := w.sync(t, cards.SyncOptions{InitiativeID: i, IncludeArchived: true})

	wantCounts(t, r, 2, 0, 0, 0, 0)
}

func TestSyncOneInitiativeOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	a := w.initiative(t, "A")
	w.milestone(t, a, "MA")
	b := w.initiative(t, "B")
	w.milestone(t, b, "MB")

	r := w.sync(t, cards.SyncOptions{InitiativeID: b})

	wantCounts(t, r, 2, 0, 0, 0, 0)
	wantCardOps(t, w.fake.Calls(), "create I-2", "create M-2")
}

func TestSyncBackfillDoesNotAddToSprintButRetryDoes(t *testing.T) {
	t.Parallel()
	w := newSprintWorld(t, "created")
	retried := w.milestone(t, w.in, "Retried")
	rec := taskmanager.Record{Kind: domain.KindMilestone, EntityID: retried, Provider: providerName, LastError: "tracker down"}
	if err := w.st.SaveCard(t.Context(), rec); err != nil {
		t.Fatal(err)
	}

	r := w.sync(t, cards.SyncOptions{})

	if r.Failed != 0 {
		t.Fatalf("report = %+v", r)
	}
	got := w.fake.SprintCalls()
	key := w.record(t, domain.KindMilestone, retried).Key
	if len(got) != 1 || got[0].Key != key {
		t.Fatalf("sprint calls = %+v, want one for the retried milestone %s", got, key)
	}
	if w.record(t, domain.KindMilestone, w.ms).Key == "" {
		t.Error("the backfilled milestone has no card")
	}
}

func TestSyncFailureDoesNotStopTheRun(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	w.task(t, m, "One")
	w.task(t, m, "Two")
	w.task(t, m, "Three")
	w.mustNotify(t, event.MilestoneCreated, m)

	w.fake.FailNext(fake.OpCreate, errors.New("tracker down"))
	r := w.sync(t, cards.SyncOptions{})

	wantCounts(t, r, 2, 0, 2, 0, 1)
	it := findItem(t, r, "T-1")
	if it.Outcome != "failed" || !strings.Contains(it.Reason, "tracker down") {
		t.Errorf("T-1 = %+v", it)
	}
	if rec := w.record(t, domain.KindTask, parse(t, domain.KindTask, "T-1")); rec.Key != "" || rec.LastError == "" {
		t.Errorf("record = %+v", rec)
	}
}

func TestSyncFailedParentFailsItsChildren(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	w.task(t, m, "One")
	w.fake.FailNext(fake.OpCreate, errors.New("tracker down"))

	r := w.sync(t, cards.SyncOptions{})

	wantCounts(t, r, 0, 0, 0, 0, 3)
	wantCardOps(t, w.fake.Calls(), "create I-1")
	for _, id := range []string{"M-1", "T-1"} {
		if it := findItem(t, r, id); !strings.Contains(it.Reason, "parent card") || !strings.Contains(it.Reason, "tracker down") {
			t.Errorf("%s = %+v", id, it)
		}
	}
}

func TestSyncPreflightFailureStopsBeforeAnyChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	w.milestone(t, i, "Mile")
	w.fake.FailNext(fake.OpPreflight, errors.New("no such issue type"))

	_, err := w.syncer(t).Sync(t.Context(), cards.SyncOptions{})

	if err == nil || !strings.Contains(err.Error(), "no such issue type") {
		t.Fatalf("err = %v", err)
	}
	wantOps(t, w.fake.Calls())
	if _, err := w.st.GetCard(t.Context(), domain.KindInitiative, i, providerName); err == nil {
		t.Error("a card record exists")
	}
}

func TestSyncWithoutProviderIsInvalid(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	w.initiative(t, "Init")
	w.n.Config = config.TaskManagerConfig{Provider: config.TaskManagerNone, CardKinds: allKinds}

	_, err := w.syncer(t).Sync(t.Context(), cards.SyncOptions{})

	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "task_manager.provider is none") {
		t.Fatalf("err = %v", err)
	}
	wantOps(t, w.fake.Calls())
}

func TestSyncItemsOmitInSyncUnlessAsked(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	w.task(t, m, "One")
	w.sync(t, cards.SyncOptions{})

	r := w.sync(t, cards.SyncOptions{})
	if r.InSync != 3 || len(r.Items) != 0 {
		t.Errorf("report = %+v, want 3 in sync and no items", r)
	}

	r = w.sync(t, cards.SyncOptions{IncludeInSync: true})
	if len(r.Items) != 3 || r.Items[0].Outcome != cards.ResultInSync || r.Items[0].Key == "" {
		t.Errorf("report = %+v, want 3 in-sync items", r)
	}
}

func TestSyncStopsBeforeTheNextItem(t *testing.T) {
	t.Parallel()
	for _, after := range []string{"I-1", "M-1", "T-1"} {
		t.Run(after, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, allKinds...)
			m := w.milestone(t, w.initiative(t, "Init"), "Mile")
			w.task(t, m, "One")
			w.task(t, m, "Two")
			stop := make(chan struct{})

			r, err := w.syncer(t).Sync(t.Context(), cards.SyncOptions{Stop: stop, Progress: func(it cards.SyncItem) {
				if it.ID == after {
					close(stop)
				}
			}})

			if !errors.Is(err, cards.ErrStopped) {
				t.Fatalf("err = %v, want ErrStopped", err)
			}
			if last := r.Items[len(r.Items)-1]; last.ID != after || r.Created != len(r.Items) {
				t.Errorf("report = %+v, want it to end at %s", r, after)
			}
		})
	}
}
