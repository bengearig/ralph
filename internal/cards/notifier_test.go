package cards_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/taskmanager/fake"
)

const providerName = "jira"

var t0 = time.Date(2031, 1, 2, 3, 4, 5, 0, time.UTC)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

var allKinds = []string{"initiative", "milestone", "task"}

type world struct {
	st      *sqlite.Store
	svc     *service.Service
	project int64
	clock   *clock
	fake    *fake.Provider
	n       *cards.Notifier
	builds  int
}

func newWorld(t *testing.T, kinds ...string) *world {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := service.New(st, service.Options{ProjectID: p.Project.ID})
	if err != nil {
		t.Fatal(err)
	}
	w := &world{st: st, svc: svc, project: p.Project.ID, clock: &clock{t: t0}, fake: fake.New()}
	w.n, err = cards.New(cards.Notifier{
		Store:        st,
		Source:       svc,
		ProviderName: providerName,
		Provider:     func() (taskmanager.Provider, error) { w.builds++; return w.fake, nil },
		Config:       config.TaskManagerConfig{Provider: providerName, CardKinds: kinds},
		Now:          w.clock.Now,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return w
}

func (w *world) initiative(t *testing.T, title string) int64 {
	t.Helper()
	v, err := w.svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: title, Brief: "Brief of " + title})
	if err != nil {
		t.Fatal(err)
	}
	return parse(t, domain.KindInitiative, v.ID)
}

func (w *world) milestone(t *testing.T, initiative int64, title string) int64 {
	t.Helper()
	v, err := w.svc.CreateMilestone(t.Context(), service.MilestoneInput{InitiativeID: initiative, Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return parse(t, domain.KindMilestone, v.ID)
}

func (w *world) task(t *testing.T, milestone int64, title string) int64 {
	t.Helper()
	v, err := w.svc.CreateTask(t.Context(), service.TaskInput{
		MilestoneID: milestone, Title: title, Description: "Do " + title, AcceptanceCriteria: "Done " + title,
	})
	if err != nil {
		t.Fatal(err)
	}
	return parse(t, domain.KindTask, v.ID)
}

func parse(t *testing.T, kind domain.Kind, id string) int64 {
	t.Helper()
	n, err := domain.ParseID(kind, id)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func ev(typ event.Type, id int64) event.Event {
	return event.Event{ID: id, Type: typ, Kind: typ.Kind(), Version: 1, ResourceID: id}
}

func (w *world) notify(t *testing.T, typ event.Type, id int64) error {
	t.Helper()
	return w.n.Notify(t.Context(), ev(typ, id))
}

func (w *world) mustNotify(t *testing.T, typ event.Type, id int64) {
	t.Helper()
	if err := w.notify(t, typ, id); err != nil {
		t.Fatalf("Notify %s %d: %v", typ, id, err)
	}
}

func (w *world) record(t *testing.T, kind domain.Kind, id int64) taskmanager.Record {
	t.Helper()
	r, err := w.st.GetCard(t.Context(), kind, id, providerName)
	if err != nil {
		t.Fatalf("GetCard %s %d: %v", kind, id, err)
	}
	return r
}

func ops(calls []fake.Call) []string {
	out := make([]string, len(calls))
	for i, c := range calls {
		out[i] = c.Op
		if c.Request.ID != "" {
			out[i] += " " + c.Request.ID
		}
	}
	return out
}

func wantOps(t *testing.T, calls []fake.Call, want ...string) {
	t.Helper()
	got := ops(calls)
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Errorf("calls = %v, want %v", got, want)
	}
}

func TestNewRefusesMissingParts(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	full := cards.Notifier{
		Store: w.st, Source: w.svc, ProviderName: providerName,
		Provider: func() (taskmanager.Provider, error) { return w.fake, nil },
	}
	for name, mutate := range map[string]func(*cards.Notifier){
		"store":    func(n *cards.Notifier) { n.Store = nil },
		"source":   func(n *cards.Notifier) { n.Source = nil },
		"name":     func(n *cards.Notifier) { n.ProviderName = "" },
		"provider": func(n *cards.Notifier) { n.Provider = nil },
	} {
		n := full
		mutate(&n)
		if _, err := cards.New(n); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("without %s: err = %v, want ErrInvalid", name, err)
		}
	}
	if _, err := cards.New(full); err != nil {
		t.Errorf("complete options: %v", err)
	}
}

func TestNameAndTypes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	if w.n.Name() != "cards" {
		t.Errorf("Name = %q", w.n.Name())
	}
	want := []event.Type{
		event.InitiativeCreated, event.InitiativeUpdated, event.InitiativeDeleted,
		event.MilestoneCreated, event.MilestoneUpdated, event.MilestoneStatusChanged, event.MilestoneDeleted,
		event.TaskCreated, event.TaskUpdated, event.TaskStatusChanged, event.TaskDeleted,
		event.PullRequestRecorded,
	}
	got := w.n.Types()
	if len(got) != len(want) {
		t.Fatalf("Types = %v, want %v", got, want)
	}
	for _, typ := range want {
		if !event.Matches(got, typ) {
			t.Errorf("Types lacks %s", typ)
		}
	}
}

func TestCreatedEventCreatesCardsParentsFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "Work")

	w.mustNotify(t, event.TaskCreated, task)

	calls := w.fake.Calls()
	wantOps(t, calls, "create I-1", "create M-1", "set_status", "create T-1", "set_status")
	creates := []fake.Call{calls[0], calls[1], calls[3]}
	if creates[0].Request.ParentKey != "" {
		t.Errorf("initiative parent key = %q", creates[0].Request.ParentKey)
	}
	initKey := w.record(t, domain.KindInitiative, i).Key
	mileKey := w.record(t, domain.KindMilestone, m).Key
	if creates[1].Request.ParentKey != initKey || creates[2].Request.ParentKey != mileKey {
		t.Errorf("parent keys = %q, %q; want %q, %q", creates[1].Request.ParentKey, creates[2].Request.ParentKey, initKey, mileKey)
	}
	for kind, id := range map[domain.Kind]int64{domain.KindInitiative: i, domain.KindMilestone: m, domain.KindTask: task} {
		r := w.record(t, kind, id)
		if r.Key == "" || r.URL == "" || r.ContentHash == "" || r.LastError != "" || r.SyncedAt.IsZero() {
			t.Errorf("%s record = %+v", kind, r)
		}
	}
}

func TestUnlistedKindGetsNoCard(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative", "milestone")
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "Work")

	w.mustNotify(t, event.TaskCreated, task)

	wantOps(t, w.fake.Calls())
	if w.builds != 0 {
		t.Errorf("provider built %d times for an event that needs none", w.builds)
	}
}

func TestUpdateWithoutRecordIsSkipped(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")

	w.mustNotify(t, event.InitiativeUpdated, i)

	wantOps(t, w.fake.Calls())
}

func TestUpdateOfUnlistedKeylessRecordIsSkipped(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	if err := w.st.SaveCard(t.Context(), taskmanager.Record{Kind: domain.KindMilestone, EntityID: m, Provider: providerName, LastError: "boom"}); err != nil {
		t.Fatal(err)
	}

	w.mustNotify(t, event.MilestoneUpdated, m)

	wantOps(t, w.fake.Calls())
}

func TestUpdatedEventUpdatesChangedContent(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiative(t, "Init")
	w.mustNotify(t, event.InitiativeCreated, i)
	before := w.record(t, domain.KindInitiative, i)

	title := "Renamed"
	if _, err := w.svc.UpdateInitiative(t.Context(), i, service.InitiativePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	w.mustNotify(t, event.InitiativeUpdated, i)
	w.mustNotify(t, event.InitiativeUpdated, i)

	calls := w.fake.Calls()
	wantOps(t, calls, "create I-1", "update I-1")
	if calls[1].Key != before.Key || calls[1].Request.Title != title {
		t.Errorf("update = %+v", calls[1])
	}
	after := w.record(t, domain.KindInitiative, i)
	if after.ContentHash == before.ContentHash || after.ContentHash == "" {
		t.Errorf("hash %q after, %q before; want a change", after.ContentHash, before.ContentHash)
	}
}

func TestStatusChangeMovesCard(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "Work")
	w.mustNotify(t, event.TaskCreated, task)
	seen := len(w.fake.Calls())

	if _, err := w.svc.SetTaskStatus(t.Context(), task, domain.StatusTodo, ""); err != nil {
		t.Fatal(err)
	}
	w.mustNotify(t, event.TaskStatusChanged, task)

	calls := w.fake.Calls()[seen:]
	wantOps(t, calls, "update T-1", "set_status")
	if calls[1].Status != string(domain.StatusTodo) || calls[1].Key != w.record(t, domain.KindTask, task).Key {
		t.Errorf("set_status = %+v", calls[1])
	}

	title := "Renamed"
	if _, err := w.svc.UpdateInitiative(t.Context(), i, service.InitiativePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	w.mustNotify(t, event.InitiativeUpdated, i)
	initKey := w.record(t, domain.KindInitiative, i).Key
	for _, c := range w.fake.Calls() {
		if c.Op == fake.OpSetStatus && c.Key == initKey {
			t.Errorf("the initiative received %+v", c)
		}
	}
}

func TestDuplicateAndStaleEventsAreHarmless(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiative(t, "Init")

	w.mustNotify(t, event.InitiativeCreated, i)
	w.mustNotify(t, event.InitiativeCreated, i)
	title := "Renamed"
	if _, err := w.svc.UpdateInitiative(t.Context(), i, service.InitiativePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	w.mustNotify(t, event.InitiativeUpdated, i)
	w.mustNotify(t, event.InitiativeUpdated, i)
	w.mustNotify(t, event.InitiativeCreated, i)

	wantOps(t, w.fake.Calls(), "create I-1", "update I-1")
}

func TestCreateFailureIsRecordedAndRetried(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiative(t, "Init")
	w.fake.FailNext(fake.OpCreate, errors.New("tracker down"))

	err := w.notify(t, event.InitiativeCreated, i)

	if err == nil || !strings.Contains(err.Error(), "tracker down") {
		t.Fatalf("err = %v, want the cause", err)
	}
	r := w.record(t, domain.KindInitiative, i)
	if r.Key != "" || !strings.Contains(r.LastError, "tracker down") || !r.AttemptedAt.Equal(t0) {
		t.Errorf("record = %+v", r)
	}

	w.clock.Advance(30 * time.Second)
	w.mustNotify(t, event.InitiativeCreated, i)
	wantOps(t, w.fake.Calls(), "create I-1", "create I-1")
	r = w.record(t, domain.KindInitiative, i)
	if r.Key == "" || r.LastError != "" || r.ContentHash == "" {
		t.Errorf("record after retry = %+v", r)
	}
}

func TestStatusFailureAfterCreateKeepsKeyAndRetriesUpdate(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative", "milestone")
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	w.fake.FailNext(fake.OpSetStatus, errors.New("no transition"))

	err := w.notify(t, event.MilestoneCreated, m)

	if err == nil || !strings.Contains(err.Error(), "no transition") {
		t.Fatalf("err = %v, want the cause", err)
	}
	r := w.record(t, domain.KindMilestone, m)
	if r.Key == "" || r.ContentHash != "" || !strings.Contains(r.LastError, "no transition") {
		t.Errorf("record = %+v", r)
	}

	w.mustNotify(t, event.MilestoneUpdated, m)
	calls := w.fake.Calls()
	wantOps(t, calls, "create I-1", "create M-1", "set_status", "update M-1", "set_status")
	r = w.record(t, domain.KindMilestone, m)
	if r.ContentHash == "" || r.LastError != "" || r.SyncedAt.IsZero() {
		t.Errorf("record after retry = %+v", r)
	}
}

func TestUpdateFailureIsRecordedAndRetried(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiative(t, "Init")
	w.mustNotify(t, event.InitiativeCreated, i)
	title := "Renamed"
	if _, err := w.svc.UpdateInitiative(t.Context(), i, service.InitiativePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	w.fake.FailNext(fake.OpUpdate, errors.New("rejected"))
	w.clock.Advance(time.Minute)

	if err := w.notify(t, event.InitiativeUpdated, i); err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("err = %v, want the cause", err)
	}
	r := w.record(t, domain.KindInitiative, i)
	if !strings.Contains(r.LastError, "rejected") || !r.AttemptedAt.Equal(t0.Add(time.Minute)) {
		t.Errorf("record = %+v", r)
	}

	w.mustNotify(t, event.InitiativeUpdated, i)
	wantOps(t, w.fake.Calls(), "create I-1", "update I-1", "update I-1")
	if r := w.record(t, domain.KindInitiative, i); r.LastError != "" {
		t.Errorf("LastError = %q after the retry", r.LastError)
	}
}

func TestParentFailureStopsChild(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative", "milestone")
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	w.fake.FailNext(fake.OpCreate, errors.New("tracker down"))

	err := w.notify(t, event.MilestoneCreated, m)

	if err == nil || !strings.HasPrefix(err.Error(), "parent card I-1: ") || !strings.Contains(err.Error(), "tracker down") {
		t.Fatalf("err = %v", err)
	}
	wantOps(t, w.fake.Calls(), "create I-1")
	if _, err := w.st.GetCard(t.Context(), domain.KindMilestone, m, providerName); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("milestone record: err = %v, want none", err)
	}
}

func TestUnlistedParentIsAnError(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "milestone")
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")

	err := w.notify(t, event.MilestoneCreated, m)

	if err == nil || !strings.Contains(err.Error(), "task_manager.card_kinds") || !strings.Contains(err.Error(), "I-1") {
		t.Fatalf("err = %v", err)
	}
	wantOps(t, w.fake.Calls())
}

func TestClaimLostIsAnError(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		age  time.Duration
		lost bool
	}{{"a minute ago", time.Minute, true}, {"ten minutes ago", 10 * time.Minute, false}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "initiative")
			i := w.initiative(t, "Init")
			ok, err := w.st.ClaimCard(t.Context(), domain.KindInitiative, i, providerName, t0.Add(-tt.age), 5*time.Minute)
			if err != nil || !ok {
				t.Fatalf("seed claim = %v, %v", ok, err)
			}

			err = w.notify(t, event.InitiativeUpdated, i)

			if tt.lost {
				if err == nil || !strings.Contains(err.Error(), "card for I-1 is being created by another process") {
					t.Fatalf("err = %v", err)
				}
				wantOps(t, w.fake.Calls())
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want the stale claim taken over", err)
			}
			wantOps(t, w.fake.Calls(), "create I-1")
		})
	}
}

func TestResourceGoneIsSkipped(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "Work")
	w.mustNotify(t, event.TaskCreated, task)
	seen := len(w.fake.Calls())
	if _, err := w.svc.DeleteTask(t.Context(), task, true); err != nil {
		t.Fatal(err)
	}

	for _, typ := range []event.Type{event.TaskCreated, event.TaskUpdated, event.TaskStatusChanged} {
		if err := w.notify(t, typ, task); err != nil {
			t.Errorf("%s: %v", typ, err)
		}
	}
	if got := len(w.fake.Calls()); got != seen {
		t.Errorf("%d calls after the deletion, want none", got-seen)
	}
}

func TestProviderBuildFailureIsAnError(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiative(t, "Init")
	cause := errors.New("environment variable JIRA_TOKEN is not set")
	var calls int
	n, err := cards.New(cards.Notifier{
		Store: w.st, Source: w.svc, ProviderName: providerName, Now: w.clock.Now,
		Config: config.TaskManagerConfig{CardKinds: []string{"initiative"}},
		Provider: func() (taskmanager.Provider, error) {
			calls++
			if calls == 1 {
				return nil, cause
			}
			return w.fake, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := n.Notify(t.Context(), ev(event.InitiativeCreated, i)); !errors.Is(err, cause) {
		t.Fatalf("err = %v, want %v", err, cause)
	}
	wantOps(t, w.fake.Calls())
	if _, err := w.st.GetCard(t.Context(), domain.KindInitiative, i, providerName); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a record was left behind: %v", err)
	}
	for range 2 {
		if err := n.Notify(t.Context(), ev(event.InitiativeCreated, i)); err != nil {
			t.Fatalf("Notify with a working provider: %v", err)
		}
	}
	wantOps(t, w.fake.Calls(), "create I-1")
	if calls != 2 {
		t.Errorf("provider built %d times, want 2 (a failure, then once and kept)", calls)
	}
}

func TestEndToEndThroughProcessor(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	hs, err := notifier.Handlers([]notifier.Notifier{w.n})
	if err != nil {
		t.Fatal(err)
	}
	p, err := processor.New(processor.Options{Store: w.st, ProjectID: w.project, Handlers: hs, Clock: w.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	pass := func() processor.Result {
		t.Helper()
		res, err := p.Once(context.Background(), processor.PassOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	pass()
	w.initiative(t, "Init")
	w.fake.FailNext(fake.OpCreate, errors.New("tracker down"))

	if res := pass(); res.Failed != 1 || res.Delivered != 0 {
		t.Fatalf("first pass = %v, want one failure", res)
	}
	w.clock.Advance(29 * time.Second)
	if res := pass(); res.Delivered != 0 || res.Failed != 0 {
		t.Fatalf("pass before the backoff = %v, want nothing", res)
	}
	w.clock.Advance(time.Second)
	if res := pass(); res.Delivered != 1 || res.Failed != 0 {
		t.Fatalf("pass after the backoff = %v, want one delivery", res)
	}

	wantOps(t, w.fake.Calls(), "create I-1", "create I-1")
	if r := w.record(t, domain.KindInitiative, 1); r.Key == "" || r.LastError != "" {
		t.Errorf("record = %+v", r)
	}
}

func cancels(calls []fake.Call) []string {
	var keys []string
	for _, c := range calls {
		if c.Op == fake.OpSetStatus && c.Status == string(domain.StatusCancelled) {
			keys = append(keys, c.Key)
		}
	}
	return keys
}

func (w *world) wantNoRecord(t *testing.T, kind domain.Kind, id int64) {
	t.Helper()
	if _, err := w.st.GetCard(t.Context(), kind, id, providerName); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetCard %s %d: %v, want ErrNotFound", kind, id, err)
	}
}

func TestDeletedResourceCancelsCard(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "Work")
	w.mustNotify(t, event.TaskCreated, task)
	key := w.record(t, domain.KindTask, task).Key
	seen := len(w.fake.Calls())
	if _, err := w.svc.DeleteTask(t.Context(), task, true); err != nil {
		t.Fatal(err)
	}

	w.mustNotify(t, event.TaskDeleted, task)

	calls := w.fake.Calls()[seen:]
	wantOps(t, calls, "set_status")
	if calls[0].Key != key || calls[0].Status != "CANCELLED" {
		t.Errorf("set_status = %+v, want CANCELLED for %s", calls[0], key)
	}
	w.wantNoRecord(t, domain.KindTask, task)
}

func TestDeletedWithoutRecordIsNil(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	for _, typ := range []event.Type{event.InitiativeDeleted, event.MilestoneDeleted, event.TaskDeleted} {
		if err := w.notify(t, typ, 99); err != nil {
			t.Errorf("%s: %v", typ, err)
		}
	}
	if got := w.fake.Calls(); len(got) != 0 {
		t.Errorf("calls = %v, want none", ops(got))
	}
	if w.builds != 0 {
		t.Errorf("provider built %d times, want none", w.builds)
	}
}

func TestDeletedKeylessRecordIsRemovedWithoutCall(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	rec := taskmanager.Record{Kind: domain.KindTask, EntityID: 7, Provider: providerName, AttemptedAt: t0}
	if err := w.st.SaveCard(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	w.mustNotify(t, event.TaskDeleted, 7)
	w.wantNoRecord(t, domain.KindTask, 7)
	if got := w.fake.Calls(); len(got) != 0 {
		t.Errorf("calls = %v, want none", ops(got))
	}
}

func TestDeletedFailureKeepsRecordAndRetries(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "Work")
	w.mustNotify(t, event.TaskCreated, task)
	key := w.record(t, domain.KindTask, task).Key
	if _, err := w.svc.DeleteTask(t.Context(), task, true); err != nil {
		t.Fatal(err)
	}

	w.fake.FailNext(fake.OpSetStatus, errors.New("tracker down"))
	w.clock.Advance(time.Minute)
	if err := w.notify(t, event.TaskDeleted, task); err == nil {
		t.Fatal("Notify succeeded, want the provider's error")
	}
	rec := w.record(t, domain.KindTask, task)
	if rec.Key != key || !strings.Contains(rec.LastError, "tracker down") || !rec.AttemptedAt.Equal(t0.Add(time.Minute)) {
		t.Errorf("record = %+v", rec)
	}

	w.mustNotify(t, event.TaskDeleted, task)
	w.wantNoRecord(t, domain.KindTask, task)
	if got := cancels(w.fake.Calls()); len(got) != 2 || got[0] != key || got[1] != key {
		t.Errorf("cancels = %v, want two for %s", got, key)
	}
}

func TestDeletedChildrenAndParentInAnyOrder(t *testing.T) {
	t.Parallel()
	orders := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, order := range orders {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, allKinds...)
			i := w.initiative(t, "Init")
			m := w.milestone(t, i, "Mile")
			task := w.task(t, m, "Work")
			w.mustNotify(t, event.InitiativeCreated, i)
			w.mustNotify(t, event.MilestoneCreated, m)
			w.mustNotify(t, event.TaskCreated, task)
			seen := len(w.fake.Calls())
			if _, err := w.svc.DeleteInitiative(t.Context(), i, true); err != nil {
				t.Fatal(err)
			}
			events := []event.Event{ev(event.InitiativeDeleted, i), ev(event.MilestoneDeleted, m), ev(event.TaskDeleted, task)}
			for _, idx := range order {
				if err := w.n.Notify(t.Context(), events[idx]); err != nil {
					t.Fatalf("Notify %s: %v", events[idx].Type, err)
				}
			}
			if got := cancels(w.fake.Calls()[seen:]); len(got) != 3 {
				t.Errorf("cancels = %v, want three", got)
			}
			w.wantNoRecord(t, domain.KindInitiative, i)
			w.wantNoRecord(t, domain.KindMilestone, m)
			w.wantNoRecord(t, domain.KindTask, task)
		})
	}
}

func TestCancelledTaskStatusMovesCard(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "Work")
	w.mustNotify(t, event.TaskCreated, task)
	seen := len(w.fake.Calls())
	if _, err := w.svc.SetTaskStatus(t.Context(), task, domain.StatusCancelled, "dropped"); err != nil {
		t.Fatal(err)
	}

	w.mustNotify(t, event.TaskStatusChanged, task)

	calls := w.fake.Calls()[seen:]
	wantOps(t, calls, "update T-1", "set_status")
	rec := w.record(t, domain.KindTask, task)
	if calls[1].Status != "CANCELLED" || calls[1].Key != rec.Key {
		t.Errorf("set_status = %+v", calls[1])
	}
}

func TestDeletedNeverCallsCreateOrUpdate(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "Work")
	w.mustNotify(t, event.TaskCreated, task)
	seen := len(w.fake.Calls())
	if _, err := w.svc.DeleteInitiative(t.Context(), i, true); err != nil {
		t.Fatal(err)
	}
	w.mustNotify(t, event.TaskDeleted, task)
	w.mustNotify(t, event.MilestoneDeleted, m)
	w.mustNotify(t, event.InitiativeDeleted, i)
	for _, c := range w.fake.Calls()[seen:] {
		if c.Op == fake.OpCreate || c.Op == fake.OpUpdate {
			t.Errorf("unexpected %s call", c.Op)
		}
	}
}

func (w *world) setParent(t *testing.T, id int64, parent string) {
	t.Helper()
	if _, err := w.svc.UpdateInitiative(t.Context(), id, service.InitiativePatch{ParentCard: &parent}); err != nil {
		t.Fatal(err)
	}
	w.mustNotify(t, event.InitiativeUpdated, id)
}

func (w *world) initiativeWithParent(t *testing.T, parent string) int64 {
	t.Helper()
	v, err := w.svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Init", Brief: "Brief", ParentCard: parent})
	if err != nil {
		t.Fatal(err)
	}
	id := parse(t, domain.KindInitiative, v.ID)
	w.mustNotify(t, event.InitiativeCreated, id)
	return id
}

func TestInitiativeCardCreatedUnderParent(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiativeWithParent(t, "PROJ-7")
	calls := w.fake.Calls()
	wantOps(t, calls, "create I-1")
	if got := calls[0].Request.ParentKey; got != "PROJ-7" {
		t.Errorf("create ParentKey = %q, want PROJ-7", got)
	}
	if got := w.record(t, domain.KindInitiative, i).ParentKey; got != "PROJ-7" {
		t.Errorf("record ParentKey = %q, want PROJ-7", got)
	}
}

func TestParentChangeSendsPreviousAndNew(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiativeWithParent(t, "PROJ-7")
	w.setParent(t, i, "PROJ-8")
	calls := w.fake.Calls()
	wantOps(t, calls, "create I-1", "update I-1")
	if r := calls[1].Request; r.PreviousParentKey != "PROJ-7" || r.ParentKey != "PROJ-8" {
		t.Errorf("update request parents = %q -> %q, want PROJ-7 -> PROJ-8", r.PreviousParentKey, r.ParentKey)
	}
	if got := w.record(t, domain.KindInitiative, i).ParentKey; got != "PROJ-8" {
		t.Errorf("record ParentKey = %q, want PROJ-8", got)
	}
}

func TestParentClearedSendsEmpty(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiativeWithParent(t, "PROJ-7")
	w.setParent(t, i, "")
	calls := w.fake.Calls()
	wantOps(t, calls, "create I-1", "update I-1")
	if r := calls[1].Request; r.PreviousParentKey != "PROJ-7" || r.ParentKey != "" {
		t.Errorf("update request parents = %q -> %q, want PROJ-7 -> empty", r.PreviousParentKey, r.ParentKey)
	}
	if got := w.record(t, domain.KindInitiative, i).ParentKey; got != "" {
		t.Errorf("record ParentKey = %q, want empty", got)
	}
}

func TestUnchangedParentSendsNothingAboutParent(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiativeWithParent(t, "PROJ-7")
	title := "Renamed"
	if _, err := w.svc.UpdateInitiative(t.Context(), i, service.InitiativePatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	w.mustNotify(t, event.InitiativeUpdated, i)
	calls := w.fake.Calls()
	wantOps(t, calls, "create I-1", "update I-1")
	if r := calls[1].Request; r.PreviousParentKey != "PROJ-7" || r.ParentKey != r.PreviousParentKey {
		t.Errorf("update request parents = %q -> %q, want both PROJ-7", r.PreviousParentKey, r.ParentKey)
	}
}

type sprintWorld struct {
	*world
	logs *lockedBuffer
	in   int64
	ms   int64
	task int64
}

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func newSprintWorld(t *testing.T, when string) *sprintWorld {
	t.Helper()
	w := newWorld(t, allKinds...)
	logs := &lockedBuffer{}
	w.n.Log = slog.New(slog.NewTextHandler(logs, nil))
	w.n.Config.Jira.Sprint = config.JiraSprint{Board: 3, When: when}
	v, err := w.svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Init", Sprint: "Sprint 42"})
	if err != nil {
		t.Fatal(err)
	}
	sw := &sprintWorld{world: w, logs: logs, in: parse(t, domain.KindInitiative, v.ID)}
	sw.ms = w.milestone(t, sw.in, "Mile")
	sw.task = w.task(t, sw.ms, "Work")
	if _, err := w.svc.SetTaskStatus(t.Context(), sw.task, domain.StatusTodo, ""); err != nil {
		t.Fatal(err)
	}
	return sw
}

func (w *sprintWorld) start(t *testing.T) {
	t.Helper()
	if _, err := w.svc.SetTaskStatus(t.Context(), w.task, domain.StatusInProgress, ""); err != nil {
		t.Fatal(err)
	}
}

func TestMilestoneCreatedAddsToSprint(t *testing.T) {
	t.Parallel()
	w := newSprintWorld(t, "created")
	w.mustNotify(t, event.MilestoneCreated, w.ms)

	got := w.fake.SprintCalls()
	key := w.record(t, domain.KindMilestone, w.ms).Key
	want := taskmanager.SprintRequest{Kind: domain.KindMilestone, Moment: taskmanager.SprintMomentCreated, Sprint: "Sprint 42"}
	if len(got) != 1 || got[0].Key != key || got[0].Request != want {
		t.Fatalf("sprint calls = %+v, want one for %s with %+v", got, key, want)
	}
	if r := w.record(t, domain.KindMilestone, w.ms); r.LastError != "" || r.ContentHash == "" {
		t.Errorf("record = %+v", r)
	}

	w.mustNotify(t, event.MilestoneUpdated, w.ms)
	if n := len(w.fake.SprintCalls()); n != 1 {
		t.Errorf("sprint calls after an unchanged event = %d, want 1", n)
	}
}

func TestStartedMomentAddsOnInProgress(t *testing.T) {
	t.Parallel()
	w := newSprintWorld(t, "started")
	w.mustNotify(t, event.MilestoneCreated, w.ms)
	if n := len(w.fake.SprintCalls()); n != 0 {
		t.Fatalf("sprint calls after creation = %d, want 0", n)
	}

	w.start(t)
	w.mustNotify(t, event.MilestoneStatusChanged, w.ms)

	got := w.fake.SprintCalls()
	want := taskmanager.SprintRequest{Kind: domain.KindMilestone, Moment: taskmanager.SprintMomentStarted, Sprint: "Sprint 42"}
	if len(got) != 1 || got[0].Request != want {
		t.Fatalf("sprint calls = %+v, want one with %+v", got, want)
	}
}

func TestSprintFailureDoesNotFailDelivery(t *testing.T) {
	t.Parallel()
	w := newSprintWorld(t, "created")
	w.fake.SetSprintResult("", errors.New("board 3 has no active sprint"))

	if err := w.notify(t, event.MilestoneCreated, w.ms); err != nil {
		t.Fatalf("Notify = %v, want nil", err)
	}
	r := w.record(t, domain.KindMilestone, w.ms)
	if !strings.HasPrefix(r.LastError, "not added to a sprint: ") || !strings.Contains(r.LastError, "no active sprint") {
		t.Errorf("LastError = %q", r.LastError)
	}
	if r.Key == "" || r.ContentHash == "" {
		t.Errorf("record = %+v, want key and hash kept", r)
	}
	logs := w.logs.String()
	if n := strings.Count(logs, "level=WARN"); n != 1 || !strings.Contains(logs, "no active sprint") {
		t.Errorf("logs = %q, want one warning", logs)
	}

	w.mustNotify(t, event.MilestoneCreated, w.ms)
	if n := len(w.fake.SprintCalls()); n != 1 {
		t.Errorf("sprint calls = %d, want 1: the add is not retried", n)
	}
}

func TestSprintNoteIsRecorded(t *testing.T) {
	t.Parallel()
	w := newSprintWorld(t, "created")
	const note = `sprint "Sprint 42" is not an open sprint on board 3; the card was added to the active sprint instead`
	w.fake.SetSprintResult(note, nil)

	w.mustNotify(t, event.MilestoneCreated, w.ms)

	if r := w.record(t, domain.KindMilestone, w.ms); r.LastError != "sprint: "+note {
		t.Errorf("LastError = %q", r.LastError)
	}
	if n := strings.Count(w.logs.String(), "level=WARN"); n != 1 {
		t.Errorf("warnings = %d, want 1", n)
	}
}

type plainProvider struct{ taskmanager.Provider }

func TestProviderWithoutSprintAdderIsSkipped(t *testing.T) {
	t.Parallel()
	w := newSprintWorld(t, "created")
	w.n.Provider = func() (taskmanager.Provider, error) { return plainProvider{w.fake}, nil }
	// Rebuild so the plain provider is the one used.
	n, err := cards.New(*w.n)
	if err != nil {
		t.Fatal(err)
	}
	w.n = n

	w.mustNotify(t, event.MilestoneCreated, w.ms)

	if n := len(w.fake.SprintCalls()); n != 0 {
		t.Errorf("sprint calls = %d, want 0", n)
	}
	if r := w.record(t, domain.KindMilestone, w.ms); r.Key == "" || r.LastError != "" {
		t.Errorf("record = %+v", r)
	}
}

func TestAssignmentConflictFailsAndRetries(t *testing.T) {
	t.Parallel()
	w := newWorld(t, allKinds...)
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	task := w.task(t, m, "Work")
	w.mustNotify(t, event.TaskCreated, task)
	key := w.record(t, domain.KindTask, task).Key
	if _, err := w.svc.SetTaskStatus(t.Context(), task, domain.StatusTodo, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.SetTaskStatus(t.Context(), task, domain.StatusInProgress, ""); err != nil {
		t.Fatal(err)
	}
	conflict := &taskmanager.AssigneeConflictError{Key: key, Assignee: "Dana Smith"}
	w.fake.FailNext(fake.OpSetStatus, conflict)

	err := w.notify(t, event.TaskStatusChanged, task)

	var got *taskmanager.AssigneeConflictError
	if !errors.As(err, &got) || got.Key != key {
		t.Fatalf("err = %v, want the assignee conflict", err)
	}
	r := w.record(t, domain.KindTask, task)
	if !strings.Contains(r.LastError, key) || !strings.Contains(r.LastError, "Dana Smith") {
		t.Errorf("LastError = %q, want the card and the holder", r.LastError)
	}

	w.mustNotify(t, event.TaskStatusChanged, task)
	calls := w.fake.Calls()
	last := calls[len(calls)-1]
	if last.Op != fake.OpSetStatus || last.Key != key || last.Status != string(domain.StatusInProgress) {
		t.Errorf("last call = %+v, want a move to in progress", last)
	}
	if r := w.record(t, domain.KindTask, task); r.LastError != "" {
		t.Errorf("LastError = %q after the retry, want it cleared", r.LastError)
	}
}
