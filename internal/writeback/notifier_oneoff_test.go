package writeback_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

type oneOff struct {
	task, hidden int64
	ref          issuetracker.Ref
}

// oneOffFromIssue makes a one-off linked to issue number.
func (w *world) oneOffFromIssue(t *testing.T, title string, number int) oneOff {
	t.Helper()
	issue := issuetracker.Issue{Ref: issueRef(number), Title: title, Body: "Body of " + title}
	w.fake.Set(issue.Ref, issue)
	v, err := w.svc.CreateOneOffFromIssue(t.Context(), issue)
	if err != nil {
		t.Fatal(err)
	}
	return oneOff{task: parse(t, domain.KindTask, v.ID), hidden: w.hiddenInitiative(t), ref: issue.Ref}
}

func (w *world) hiddenInitiative(t *testing.T) int64 {
	t.Helper()
	is, err := w.st.ListInitiatives(t.Context(), store.InitiativeFilter{ProjectID: w.project, Implicit: store.ImplicitOnly})
	if err != nil || len(is) != 1 {
		t.Fatalf("hidden initiatives = %d, %v; want 1", len(is), err)
	}
	return is[0].ID
}

func (w *world) oneOffComment(t *testing.T, o oneOff) service.StatusComment {
	t.Helper()
	c, err := w.svc.WithImplicit().StatusComment(t.Context(), o.hidden)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNotifyOneOffUpsertsComment(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	o := w.oneOffFromIssue(t, "Fix it", 7)

	created := w.last(t, event.TaskCreated)
	w.notify(t, created)
	want := w.oneOffComment(t, o)
	if !strings.HasPrefix(want.Body, "**ralph progress for T-1: Fix it**") {
		t.Fatalf("body = %q", want.Body)
	}
	requireComment(t, w, o.ref, want)

	w.notify(t, created)
	requireComment(t, w, o.ref, want)
	w.statusTodo(t, o)
	e := w.last(t, event.TaskStatusChanged)
	w.notify(t, e)
	want = w.oneOffComment(t, o)
	if !strings.Contains(want.Body, "| T-1: Fix it | TODO | - |") {
		t.Fatalf("body = %q", want.Body)
	}
	requireComment(t, w, o.ref, want)
	before := w.fake.Calls()
	w.notify(t, e)
	requireComment(t, w, o.ref, want)
	for _, c := range w.fake.Calls()[len(before):] {
		if c.Op == fake.OpUpsert && (c.Body != want.Body || c.Marker != want.Marker) {
			t.Errorf("second delivery wrote %+v", c)
		}
	}
}

func (w *world) statusTodo(t *testing.T, o oneOff) {
	t.Helper()
	tk, err := w.st.GetTask(t.Context(), o.task)
	if err != nil {
		t.Fatal(err)
	}
	tk.Description, tk.AcceptanceCriteria = "Do it", "Done"
	if err := w.st.UpdateTask(t.Context(), &tk); err != nil {
		t.Fatal(err)
	}
	w.setStatus(t, o.task, domain.StatusTodo)
}

func TestNotifyIgnoresTaskUpdatedOfOrdinaryTask(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.task(t, w.milestone(t, in, "One"), "a")
	e := w.last(t, event.TaskCreated)
	e.Type = event.TaskUpdated

	w.notify(t, e)

	if n := len(w.fake.Calls()); n != 0 {
		t.Errorf("tracker calls = %d, want 0", n)
	}
}

func TestNotifyOneOffUpdatedOnPullRequest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	o := w.oneOffFromIssue(t, "Fix it", 7)
	w.notify(t, w.last(t, event.TaskCreated))
	ms, err := w.st.ListMilestones(t.Context(), store.MilestoneFilter{ProjectID: w.project, Implicit: store.ImplicitOnly})
	if err != nil || len(ms) != 1 {
		t.Fatalf("milestones = %d, %v", len(ms), err)
	}

	rec := domain.PullRequestRecord{Provider: "fake", Namespace: "acme", Repository: "widgets", Number: 12}
	if err := w.svc.WithImplicit().RecordMilestonePullRequest(t.Context(), ms[0].ID, rec); err != nil {
		t.Fatal(err)
	}
	w.notify(t, w.last(t, event.TaskUpdated))

	want := w.oneOffComment(t, o)
	if !strings.Contains(want.Body, "fake acme/widgets#12 |") {
		t.Fatalf("body = %q", want.Body)
	}
	requireComment(t, w, o.ref, want)
}

func TestNotifyOneOffWithoutSourceDoesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if _, err := w.svc.CreateOneOff(t.Context(), service.OneOffInput{Title: "Plain"}); err != nil {
		t.Fatal(err)
	}

	w.notify(t, w.last(t, event.TaskCreated))

	if n := len(w.fake.Calls()); n != 0 {
		t.Errorf("tracker calls = %d, want 0", n)
	}
}

func TestNotifyOneOffProviderMismatchNamesTask(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	o := w.oneOffFromIssue(t, "Fix it", 7)
	src, err := w.st.GetInitiativeSource(t.Context(), o.hidden)
	if err != nil {
		t.Fatal(err)
	}
	src.Provider = "github"
	if err := w.st.UpdateInitiativeSource(t.Context(), &src); err != nil {
		t.Fatal(err)
	}

	err = w.n.Notify(t.Context(), w.last(t, event.TaskCreated))

	want := "T-1 is linked to a github issue but issue_tracker.provider is fake"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
	if n := len(w.fake.Calls()); n != 0 {
		t.Errorf("tracker calls = %d, want 0", n)
	}
}

func TestNotifyDeletedOneOffDoesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	o := w.oneOffFromIssue(t, "Fix it", 7)
	w.notify(t, w.last(t, event.TaskCreated))
	want := w.oneOffComment(t, o)
	updated := w.last(t, event.TaskCreated)
	updated.Type = event.TaskUpdated
	if _, err := w.svc.DeleteTask(t.Context(), o.task, true); err != nil {
		t.Fatal(err)
	}
	before := len(w.fake.Calls())

	for _, e := range []event.Event{updated, w.last(t, event.TaskDeleted)} {
		if err := w.n.Notify(t.Context(), e); err != nil {
			t.Errorf("Notify(%s) = %v, want nil", e.Type, err)
		}
	}

	if n := len(w.fake.Calls()); n != before {
		t.Errorf("tracker calls = %d, want %d", n, before)
	}
	requireComment(t, w, o.ref, want)
	if _, err := w.svc.WithImplicit().StatusComment(t.Context(), o.hidden); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("StatusComment after delete = %v, want ErrNotFound", err)
	}
}

func TestTypesIncludeTaskUpdatedAndMerged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	got := map[event.Type]bool{}
	for _, ty := range w.n.Types() {
		got[ty] = true
	}
	for _, ty := range []event.Type{event.TaskUpdated, event.TaskMerged} {
		if !got[ty] {
			t.Errorf("Types lacks %s", ty)
		}
	}
}

func (w *world) hiddenMilestone(t *testing.T) int64 {
	t.Helper()
	ms, err := w.st.ListMilestones(t.Context(), store.MilestoneFilter{ProjectID: w.project, Implicit: store.ImplicitOnly})
	if err != nil || len(ms) != 1 {
		t.Fatalf("hidden milestones = %d, %v; want 1", len(ms), err)
	}
	return ms[0].ID
}

// mergeOneOff records the one-off's merge and returns its task.merged event.
func (w *world) mergeOneOff(t *testing.T) event.Event {
	t.Helper()
	ok, err := w.svc.WithImplicit().RecordMilestoneMerged(t.Context(), w.hiddenMilestone(t), w.clock.Now())
	if err != nil || !ok {
		t.Fatalf("RecordMilestoneMerged = %v, %v", ok, err)
	}
	return w.last(t, event.TaskMerged)
}

func TestNotifyTaskMergedClosesIssue(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	o := w.oneOffFromIssue(t, "Fix it", 7)
	e := w.mergeOneOff(t)

	w.notify(t, e)

	if got := w.state(t, 7); got != issuetracker.StateClosed {
		t.Fatalf("state = %q, want closed", got)
	}
	requireComment(t, w, o.ref, w.oneOffComment(t, o))
	var ops []string
	for _, c := range w.fake.Calls() {
		if c.Op == fake.OpUpsert || c.Op == fake.OpClose {
			ops = append(ops, c.Op)
		}
	}
	if want := []string{fake.OpUpsert, fake.OpClose}; !slices.Equal(ops, want) {
		t.Errorf("ops = %v, want %v", ops, want)
	}
	w.notify(t, e)
	if got := w.state(t, 7); got != issuetracker.StateClosed {
		t.Fatalf("state after redelivery = %q, want closed", got)
	}
}

func TestNotifyTaskMergedKeepsIssueOpenWhileOthersUnmerged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.oneOffFromIssue(t, "Fix it", 7)
	other := w.sourced(t, "Alpha", 7)
	w.milestone(t, other, "One")

	w.notify(t, w.mergeOneOff(t))

	if w.closes() != 0 || w.state(t, 7) == issuetracker.StateClosed {
		t.Fatalf("closes = %d, state = %q; want the issue open", w.closes(), w.state(t, 7))
	}
}

func TestNotifyOneOffDriftCheckOnPass(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	o := w.oneOffFromIssue(t, "Fix it", 7)
	created := w.last(t, event.TaskCreated)
	w.changeIssue(7, "A different body")
	w.clock.Advance(time.Hour)

	w.notify(t, created)

	src, ok, err := w.svc.WithImplicit().GetSource(t.Context(), o.hidden)
	if err != nil || !ok || !src.Drift || !src.CheckedAt.Equal(w.clock.Now()) {
		t.Fatalf("source = %+v, %t, %v; want drift flagged at %v", src, ok, err, w.clock.Now())
	}
	flagged := w.last(t, event.TaskUpdated)
	before := len(w.events(t))
	reads := 0
	for _, c := range w.fake.Calls() {
		if c.Op == fake.OpRead {
			reads++
		}
	}

	w.notify(t, flagged)

	if n := len(w.events(t)); n != before {
		t.Errorf("events = %d after the second delivery, want %d", n, before)
	}
	again, _, err := w.svc.WithImplicit().GetSource(t.Context(), o.hidden)
	if err != nil || !again.Drift {
		t.Errorf("source after settling = %+v, %v; want drift still flagged", again, err)
	}
	after := 0
	for _, c := range w.fake.Calls() {
		if c.Op == fake.OpRead {
			after++
		}
	}
	if after != reads+1 {
		t.Errorf("reads = %d, want one more than %d", after, reads)
	}
}

func TestNotifyOneOffAfterConversionRewritesComment(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	o := w.oneOffFromIssue(t, "Fix it", 7)
	w.notify(t, w.last(t, event.TaskCreated))
	before := w.oneOffComment(t, o)

	if _, err := w.svc.ConvertOneOff(t.Context(), o.task, service.ConvertInput{}); err != nil {
		t.Fatal(err)
	}
	w.notify(t, w.last(t, event.InitiativeCreated))

	want := w.comment(t, o.hidden)
	if want.Marker != before.Marker {
		t.Errorf("marker after = %q, want %q", want.Marker, before.Marker)
	}
	if !strings.HasPrefix(want.Body, "**ralph progress for I-") || want.Body == before.Body {
		t.Errorf("body = %q, want the initiative's table", want.Body)
	}
	requireComment(t, w, o.ref, want)
	if n := w.upserts(); n != 2 {
		t.Errorf("upserts = %d, want 2", n)
	}
}
