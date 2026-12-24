package service

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

func newOneOff(t *testing.T, svc *Service, title string) (TaskView, int64) {
	t.Helper()
	v, err := svc.CreateOneOff(t.Context(), OneOffInput{Title: title, Description: "Do " + title, AcceptanceCriteria: "Done " + title})
	if err != nil {
		t.Fatalf("CreateOneOff: %v", err)
	}
	return v, taskIDOf(t, v)
}

func TestConvertOneOff(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	ctx := t.Context()
	_, id := newOneOff(t, svc, "Fix typo")
	is, ms := implicitRows(t, st, p.ID)
	before, bm := is[0], ms[0]

	got, err := svc.ConvertOneOff(ctx, id, ConvertInput{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Initiative.Title != before.Title || got.Initiative.Slug != before.Slug || got.Initiative.Brief != before.Brief {
		t.Errorf("initiative = %+v, want title, slug and brief of %+v", got.Initiative, before)
	}
	if got.Milestone.Title != bm.Title || got.Milestone.Slug != bm.Slug || got.Milestone.Position != bm.Position {
		t.Errorf("milestone = %+v, want title, slug and position of %+v", got.Milestone, bm)
	}
	gi, err := svc.GetInitiative(ctx, before.ID)
	if err != nil {
		t.Fatalf("GetInitiative: %v", err)
	}
	gm, err := svc.GetMilestone(ctx, bm.ID)
	if err != nil {
		t.Fatalf("GetMilestone: %v", err)
	}
	gt, err := svc.GetTask(ctx, id)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	for name, pair := range map[string][2]any{
		"initiative": {got.Initiative, gi},
		"milestone":  {got.Milestone, gm},
		"task":       {got.Task, gt},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Errorf("returned %s = %+v, Get returns %+v", name, pair[0], pair[1])
		}
	}
	raw, err := json.Marshal(gt)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["milestone_id"]; !ok {
		t.Errorf("task JSON lacks milestone_id: %s", raw)
	}
	if _, ok := m["one_off"]; ok {
		t.Errorf("task JSON has one_off: %s", raw)
	}
	if is, ms := implicitRows(t, st, p.ID); len(is) != 0 || len(ms) != 0 {
		t.Errorf("left %d implicit initiatives, %d milestones", len(is), len(ms))
	}
}

func TestConvertOneOffRecordsEvents(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	_, id := newOneOff(t, svc, "Events")
	base := len(eventsOf(t, st, p.ID))

	if _, err := svc.ConvertOneOff(t.Context(), id, ConvertInput{}); err != nil {
		t.Fatal(err)
	}
	es := eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.InitiativeCreated, event.MilestoneCreated, event.TaskUpdated)
	pl := requireEvent(t, es[2], domain.KindTask, id)
	if resourceField(t, pl, "milestone_id") == nil {
		t.Error("task event resource lacks milestone_id")
	}
	if v := resourceField(t, pl, "one_off"); v != nil {
		t.Errorf("task event resource one_off = %v, want absent", v)
	}
}

func TestConvertOneOffIndexesParents(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	ctx := t.Context()
	v, err := env.svc.CreateOneOff(ctx, OneOffInput{Title: "Zebra crossing repaint"})
	if err != nil {
		t.Fatal(err)
	}
	env.drain(t)
	if _, err := env.svc.ConvertOneOff(ctx, taskIDOf(t, v), ConvertInput{}); err != nil {
		t.Fatal(err)
	}
	env.drain(t)

	view, err := env.svc.Search(ctx, SearchInput{Query: "Zebra crossing repaint", Kinds: []domain.Kind{domain.KindInitiative}})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Hits) == 0 || view.Hits[0].Title != "Zebra crossing repaint" || view.Hits[0].Kind != "initiative" {
		t.Fatalf("hits = %+v, want the converted initiative", view.Hits)
	}
}

func TestConvertOneOffAddsNote(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	_, id := newOneOff(t, svc, "Noted")
	is, ms := implicitRows(t, st, p.ID)

	got, err := svc.ConvertOneOff(t.Context(), id, ConvertInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Task.Notes) == 0 {
		t.Fatal("task has no notes")
	}
	n := got.Task.Notes[len(got.Task.Notes)-1]
	want := "Converted from a one-off task to initiative " + domain.FormatID(domain.KindInitiative, is[0].ID) +
		", milestone " + domain.FormatID(domain.KindMilestone, ms[0].ID) + "."
	if n.Kind != string(domain.NoteGeneral) || n.Body != want {
		t.Errorf("note = %s %q, want NOTE %q", n.Kind, n.Body, want)
	}
}

func TestConvertOneOffKeepsStateAndGit(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	ctx := t.Context()
	_, id := newOneOff(t, svc, "Shipped")
	wide := svc.WithImplicit()
	for _, to := range []domain.Status{domain.StatusInProgress, domain.StatusDone} {
		if _, err := wide.SetTaskStatus(ctx, id, to, ""); err != nil {
			t.Fatal(err)
		}
	}
	commit := strings.Repeat("a", 40)
	if err := st.SetTaskCommit(ctx, id, commit); err != nil {
		t.Fatal(err)
	}
	_, ms := implicitRows(t, st, p.ID)
	git := domain.MilestoneGit{Branch: "ralph/one-off", BaseCommit: "base1", HeadCommit: "head1"}
	pr := domain.PullRequestRecord{Provider: "github", Namespace: "o", Repository: "r", Number: 7}
	if err := st.SetMilestoneGit(ctx, ms[0].ID, git); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMilestonePullRequest(ctx, ms[0].ID, pr); err != nil {
		t.Fatal(err)
	}
	beforeM, err := st.GetMilestone(ctx, ms[0].ID)
	if err != nil {
		t.Fatal(err)
	}

	got, err := svc.ConvertOneOff(ctx, id, ConvertInput{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Task.Status != string(domain.StatusDone) || got.Task.Commit != commit {
		t.Errorf("task status %s commit %q, want DONE %s", got.Task.Status, got.Task.Commit, commit)
	}
	afterM, err := st.GetMilestone(ctx, ms[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(beforeM, afterM) {
		t.Errorf("milestone row changed:\nbefore %+v\nafter  %+v", beforeM, afterM)
	}
	if afterM.Git != git || afterM.PullRequest != pr {
		t.Errorf("git state = %+v", afterM)
	}
}

func TestConvertOneOffNotAOneOff(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	ctx := t.Context()
	_, ms := taskMilestone(t, svc)
	normal := readyTask(t, svc, ms, "Normal")
	_, once := newOneOff(t, svc, "Twice")
	if _, err := svc.ConvertOneOff(ctx, once, ConvertInput{}); err != nil {
		t.Fatal(err)
	}
	base := len(eventsOf(t, st, p.ID))

	for name, id := range map[string]int64{"normal": normal, "converted": once} {
		if _, err := svc.ConvertOneOff(ctx, id, ConvertInput{}); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: error = %v, want ErrInvalid", name, err)
		}
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base))
}

func TestConvertOneOffUnknownTask(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	if _, err := svc.ConvertOneOff(t.Context(), 987654, ConvertInput{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestConvertOneOffArchivedRefused(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	ctx := t.Context()
	_, id := newOneOff(t, svc, "Archived")
	is, _ := implicitRows(t, st, p.ID)
	if err := st.SetInitiativeArchived(ctx, is[0].ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	base := len(eventsOf(t, st, p.ID))

	if _, err := svc.ConvertOneOff(ctx, id, ConvertInput{}); !errors.Is(err, ErrArchived) {
		t.Fatalf("error = %v, want ErrArchived", err)
	}
	if is, _ := implicitRows(t, st, p.ID); len(is) != 1 {
		t.Errorf("implicit initiatives = %d, want the marker kept", len(is))
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base))
}

func TestConvertOneOffRefusedWhileLoopRunning(t *testing.T) {
	t.Parallel()
	st := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	refuse := errors.New("loop running")
	var action string
	svc, err := New(st, Options{
		ProjectID: implicit.Project.ID,
		LoopGuard: func(_ context.Context, _ store.Store, a, _ string, _ []int64) error { action = a; return refuse },
	})
	if err != nil {
		t.Fatal(err)
	}
	_, id := newOneOff(t, svc, "Busy")
	base := len(eventsOf(t, st, implicit.Project.ID))

	if _, err := svc.ConvertOneOff(t.Context(), id, ConvertInput{}); !errors.Is(err, refuse) {
		t.Fatalf("error = %v, want the guard's error", err)
	}
	if action != "convert" {
		t.Errorf("guard action = %q, want convert", action)
	}
	if is, _ := implicitRows(t, st, implicit.Project.ID); len(is) != 1 {
		t.Errorf("implicit initiatives = %d, want the marker kept", len(is))
	}
	requireTypes(t, eventsAfter(t, st, implicit.Project.ID, base))
}

type failLastEventStore struct{ store.Store }

func (f failLastEventStore) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(inner store.Store) error {
		return fn(failLastEventStore{Store: inner})
	})
}

func (f failLastEventStore) AppendEvent(ctx context.Context, e *event.Event) error {
	if e.Type == event.TaskUpdated {
		return errInjected
	}
	return f.Store.AppendEvent(ctx, e)
}

func TestConvertOneOffIsAtomic(t *testing.T) {
	t.Parallel()
	base := openTestStore(t)
	env := newIndexedServiceOver(t, failLastEventStore{Store: base})
	ctx := t.Context()
	pid := env.svc.projectID
	v, err := env.svc.CreateOneOff(ctx, OneOffInput{Title: "Atomic"})
	if err != nil {
		t.Fatal(err)
	}
	id := taskIDOf(t, v)
	is, ms := implicitRows(t, base, pid)
	events := len(eventsOf(t, base, pid))
	notes := len(env.mustTask(t, id).Notes)

	if _, err := env.svc.ConvertOneOff(ctx, id, ConvertInput{}); !errors.Is(err, errInjected) {
		t.Fatalf("error = %v, want the injected failure", err)
	}
	if is, _ := implicitRows(t, base, pid); len(is) != 1 {
		t.Errorf("implicit initiatives = %d, want the marker kept", len(is))
	}
	if got := len(eventsOf(t, base, pid)); got != events {
		t.Errorf("events = %d, want %d", got, events)
	}
	if got := len(env.mustTask(t, id).Notes); got != notes {
		t.Errorf("notes = %d, want %d", got, notes)
	}
	for _, o := range []store.Owner{{Kind: domain.KindInitiative, ID: is[0].ID}, {Kind: domain.KindMilestone, ID: ms[0].ID}} {
		cs, err := base.OwnerChunks(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		if len(cs) != 0 {
			t.Errorf("%s %d has %d chunks, want none", o.Kind, o.ID, len(cs))
		}
	}
}

func (e indexedEnv) mustTask(t *testing.T, id int64) TaskView {
	t.Helper()
	v, err := e.svc.WithImplicit().GetTask(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
