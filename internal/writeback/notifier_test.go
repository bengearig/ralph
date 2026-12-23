package writeback_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/writeback"
)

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

type world struct {
	st      *sqlite.Store
	svc     *service.Service
	project int64
	clock   *clock
	fake    *fake.Tracker
	n       *writeback.Notifier
}

func newWorld(t *testing.T) *world {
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
	w.n, err = writeback.New(writeback.Notifier{
		Store:   st,
		Source:  svc.WithImplicit(),
		Tracker: func() (issuetracker.Tracker, error) { return w.fake, nil },
		Now:     w.clock.Now,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return w
}

func issueRef(number int) issuetracker.Ref {
	return issuetracker.Ref{Provider: "fake", Namespace: "acme", Repository: "widgets", Number: number}
}

func parse(t *testing.T, kind domain.Kind, id string) int64 {
	t.Helper()
	n, err := domain.ParseID(kind, id)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// sourced creates an initiative linked to issue number.
func (w *world) sourced(t *testing.T, title string, number int) int64 {
	t.Helper()
	issue := issuetracker.Issue{Ref: issueRef(number), Title: title, Body: "Body of " + title}
	w.fake.Set(issue.Ref, issue)
	v, err := w.svc.CreateInitiativeFromIssue(t.Context(), issue)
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

func (w *world) setStatus(t *testing.T, task int64, to domain.Status) {
	t.Helper()
	if _, err := w.svc.SetTaskStatus(t.Context(), task, to, ""); err != nil {
		t.Fatal(err)
	}
}

func (w *world) events(t *testing.T) []event.Event {
	t.Helper()
	es, err := w.st.ListEvents(t.Context(), w.project, event.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	return es
}

// last returns the latest event of typ.
func (w *world) last(t *testing.T, typ event.Type) event.Event {
	t.Helper()
	es := w.events(t)
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Type == typ {
			return es[i]
		}
	}
	t.Fatalf("no %s event", typ)
	return event.Event{}
}

func (w *world) notify(t *testing.T, e event.Event) {
	t.Helper()
	if err := w.n.Notify(t.Context(), e); err != nil {
		t.Fatalf("Notify(%s): %v", e.Type, err)
	}
}

func (w *world) comment(t *testing.T, initiative int64) service.StatusComment {
	t.Helper()
	c, err := w.svc.StatusComment(t.Context(), initiative)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (w *world) upserts() int {
	n := 0
	for _, c := range w.fake.Calls() {
		if c.Op == fake.OpUpsert {
			n++
		}
	}
	return n
}

func requireComment(t *testing.T, w *world, ref issuetracker.Ref, want service.StatusComment) {
	t.Helper()
	got, ok := w.fake.Comment(ref, want.Marker)
	if !ok || got != want.Body {
		t.Errorf("comment %s on %s = %q, %t; want %q", want.Marker, ref, got, ok, want.Body)
	}
}

func TestNewRefusesNilParts(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tracker := func() (issuetracker.Tracker, error) { return w.fake, nil }
	for name, n := range map[string]writeback.Notifier{
		"store":   {Source: w.svc, Tracker: tracker},
		"source":  {Store: w.st, Tracker: tracker},
		"tracker": {Store: w.st, Source: w.svc},
	} {
		if _, err := writeback.New(n); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("New without %s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestNameAndTypes(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if w.n.Name() != "issues" {
		t.Errorf("Name = %q", w.n.Name())
	}
	want := []event.Type{
		event.InitiativeSourceLinked, event.InitiativeUpdated,
		event.MilestoneCreated, event.MilestoneUpdated, event.MilestoneDeleted,
		event.MilestoneStatusChanged, event.MilestoneMerged,
		event.PullRequestRecorded, event.PullRequestCleared,
		event.TaskCreated, event.TaskStatusChanged, event.TaskDeleted,
		event.TaskUpdated, event.TaskMerged,
	}
	got := map[event.Type]bool{}
	for _, ty := range w.n.Types() {
		got[ty] = true
	}
	for _, ty := range want {
		if !got[ty] {
			t.Errorf("Types lacks %s", ty)
		}
	}
	if got[event.InitiativeSourceUpdated] {
		t.Errorf("Types includes %s", event.InitiativeSourceUpdated)
	}
	if len(got) != len(want) {
		t.Errorf("Types = %v, want %v", w.n.Types(), want)
	}
	var _ notifier.Notifier = w.n
}

func TestNotifyUpsertsComment(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	task := w.task(t, w.milestone(t, in, "One"), "a")
	w.setStatus(t, task, domain.StatusTodo)

	w.notify(t, w.last(t, event.TaskStatusChanged))

	want := w.comment(t, in)
	if !strings.Contains(want.Body, "M-1: One") || !strings.Contains(want.Body, "0 of 1 tasks done") {
		t.Fatalf("rendered body = %q", want.Body)
	}
	requireComment(t, w, issueRef(7), want)
	if n := w.upserts(); n != 1 {
		t.Errorf("upserts = %d, want 1", n)
	}
}

func TestNotifyTwiceKeepsOneComment(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	task := w.task(t, w.milestone(t, in, "One"), "a")
	w.setStatus(t, task, domain.StatusTodo)

	e := w.last(t, event.TaskStatusChanged)
	w.notify(t, e)
	w.notify(t, e)

	requireComment(t, w, issueRef(7), w.comment(t, in))
	for _, c := range w.fake.Calls() {
		if c.Op == fake.OpUpsert && (c.Marker != "I-1" || c.Body != w.comment(t, in).Body) {
			t.Errorf("upsert = %+v", c)
		}
	}
}

func TestEachInitiativeOfOneIssueHasItsOwnComment(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.sourced(t, "Alpha", 7)
	b := w.sourced(t, "Beta", 7)
	w.milestone(t, a, "One")
	w.notify(t, w.last(t, event.MilestoneCreated))
	w.milestone(t, b, "Two")
	w.notify(t, w.last(t, event.MilestoneCreated))

	ca, cb := w.comment(t, a), w.comment(t, b)
	if ca.Marker == cb.Marker {
		t.Fatalf("both initiatives use marker %q", ca.Marker)
	}
	requireComment(t, w, issueRef(7), ca)
	requireComment(t, w, issueRef(7), cb)
	if ca.Body == cb.Body {
		t.Errorf("bodies are equal: %q", ca.Body)
	}
}

func TestNoSourceIsSkipped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	v, err := w.svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Plain"})
	if err != nil {
		t.Fatal(err)
	}
	in := parse(t, domain.KindInitiative, v.ID)
	w.milestone(t, in, "One")
	builds := 0
	w.n.Tracker = func() (issuetracker.Tracker, error) { builds++; return w.fake, nil }

	w.notify(t, w.last(t, event.MilestoneCreated))

	if len(w.fake.Calls()) != 0 || builds != 0 {
		t.Errorf("calls = %v, builds = %d; want none", w.fake.Calls(), builds)
	}
}

func TestArchivedInitiativeIsSkipped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.milestone(t, in, "One")
	e := w.last(t, event.MilestoneCreated)
	if _, err := w.svc.ArchiveInitiative(t.Context(), in, service.DocumentChoice{None: true}); err != nil {
		t.Fatal(err)
	}

	w.notify(t, e)

	if len(w.fake.Calls()) != 0 {
		t.Errorf("calls = %v, want none", w.fake.Calls())
	}
}

func TestProviderMismatchIsAnError(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.milestone(t, in, "One")
	w.n.Tracker = func() (issuetracker.Tracker, error) { return w.fake, nil }
	// The source says github while the tracker is the fake.
	src, err := w.st.GetInitiativeSource(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	src.Provider = "github"
	if err := w.st.UpdateInitiativeSource(t.Context(), &src); err != nil {
		t.Fatal(err)
	}

	err = w.n.Notify(t.Context(), w.last(t, event.MilestoneCreated))

	want := "I-1 is linked to a github issue but issue_tracker.provider is fake"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
	if w.upserts() != 0 {
		t.Errorf("upserts = %d, want 0", w.upserts())
	}
}

func TestTrackerBuildFailureIsAnError(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.milestone(t, in, "One")
	e := w.last(t, event.MilestoneCreated)
	working := w.n.Tracker
	w.n.Tracker = func() (issuetracker.Tracker, error) { return nil, errors.New("GITHUB_TOKEN is not set") }

	if err := w.n.Notify(t.Context(), e); err == nil || !strings.Contains(err.Error(), "GITHUB_TOKEN is not set") {
		t.Fatalf("err = %v, want the cause", err)
	}
	if w.upserts() != 0 {
		t.Errorf("upserts = %d, want 0", w.upserts())
	}

	w.n.Tracker = working
	w.notify(t, e)
	requireComment(t, w, issueRef(7), w.comment(t, in))
}

func TestUpsertFailureIsReturnedAndRetried(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.milestone(t, in, "One")
	e := w.last(t, event.MilestoneCreated)
	w.fake.FailNext(fake.OpUpsert, errors.New("tracker down"))

	if err := w.n.Notify(t.Context(), e); err == nil || !strings.Contains(err.Error(), "tracker down") {
		t.Fatalf("err = %v, want tracker down", err)
	}
	if _, ok := w.fake.Comment(issueRef(7), "I-1"); ok {
		t.Fatal("a failed upsert left a comment")
	}
	w.notify(t, e)
	requireComment(t, w, issueRef(7), w.comment(t, in))
}

func TestEventsForDeletedResourcesStillUpdate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	ms := w.milestone(t, in, "One")
	w.task(t, ms, "keep")
	gone := w.task(t, ms, "gone")
	w.notify(t, w.last(t, event.TaskCreated))
	if !strings.Contains(w.comment(t, in).Body, "0 of 2 tasks done") {
		t.Fatalf("body = %q", w.comment(t, in).Body)
	}

	if _, err := w.svc.DeleteTask(t.Context(), gone, true); err != nil {
		t.Fatal(err)
	}
	w.notify(t, w.last(t, event.TaskDeleted))

	got, _ := w.fake.Comment(issueRef(7), "I-1")
	if !strings.Contains(got, "0 of 1 tasks done") {
		t.Errorf("comment = %q, want one task counted", got)
	}
	requireComment(t, w, issueRef(7), w.comment(t, in))
}

func TestEndToEndThroughProcessor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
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
	in := w.sourced(t, "Alpha", 7)
	w.fake.FailNext(fake.OpUpsert, errors.New("tracker down"))

	if res := pass(); res.Failed != 1 {
		t.Fatalf("first pass = %+v, want one failed delivery", res)
	}
	if _, ok := w.fake.Comment(issueRef(7), "I-1"); ok {
		t.Fatal("comment written despite the failure")
	}
	w.clock.Advance(29 * time.Second)
	if res := pass(); res.Delivered != 0 {
		t.Fatalf("pass before the backoff = %+v, want nothing delivered", res)
	}
	w.clock.Advance(time.Second)
	if res := pass(); res.Failed != 0 || res.Delivered == 0 {
		t.Fatalf("pass after the backoff = %+v, want deliveries", res)
	}
	requireComment(t, w, issueRef(7), w.comment(t, in))
}

func (w *world) source(t *testing.T, initiative int64) service.SourceView {
	t.Helper()
	v, ok, err := w.svc.GetSource(t.Context(), initiative)
	if err != nil || !ok {
		t.Fatalf("GetSource = %t, %v", ok, err)
	}
	return v
}

func (w *world) driftEvents(t *testing.T) int {
	t.Helper()
	n := 0
	for _, e := range w.events(t) {
		if e.Type == event.InitiativeSourceUpdated {
			n++
		}
	}
	return n
}

func (w *world) changeIssue(number int, body string) {
	issue, err := w.fake.Read(context.Background(), issueRef(number))
	if err != nil {
		panic(err)
	}
	issue.Body = body
	w.fake.Set(issue.Ref, issue)
}

func (w *world) brief(t *testing.T, initiative int64) string {
	t.Helper()
	in, err := w.st.GetInitiative(t.Context(), initiative)
	if err != nil {
		t.Fatal(err)
	}
	return in.Brief
}

func TestPassChecksDrift(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.milestone(t, in, "One")
	w.clock.Advance(time.Hour)
	w.notify(t, w.last(t, event.MilestoneCreated))

	src := w.source(t, in)
	if !src.CheckedAt.Equal(w.clock.Now()) {
		t.Errorf("CheckedAt = %v, want %v", src.CheckedAt, w.clock.Now())
	}
	if src.Drift {
		t.Error("drift flagged for unchanged text")
	}
	if n := w.driftEvents(t); n != 0 {
		t.Errorf("%d source_updated events, want none", n)
	}
}

func TestArchivedProjectSkipsTheDriftCheck(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.milestone(t, in, "One")
	before := w.source(t, in).CheckedAt
	if err := w.st.SetProjectArchived(t.Context(), w.project, t0); err != nil {
		t.Fatal(err)
	}
	w.clock.Advance(time.Hour)
	w.notify(t, w.last(t, event.MilestoneCreated))
	requireComment(t, w, issueRef(7), w.comment(t, in))
	if got := w.source(t, in).CheckedAt; !got.Equal(before) {
		t.Errorf("CheckedAt = %v, want the check skipped and %v kept", got, before)
	}
}

func TestPassFlagsDriftWhenIssueChanged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.milestone(t, in, "One")
	brief := w.brief(t, in)
	w.changeIssue(7, "A different body")
	w.clock.Advance(time.Hour)
	w.notify(t, w.last(t, event.MilestoneCreated))

	src := w.source(t, in)
	if !src.Drift || !src.DriftFlaggedAt.Equal(w.clock.Now()) {
		t.Errorf("source = %+v, want drift flagged at %v", src, w.clock.Now())
	}
	if got := w.brief(t, in); got != brief {
		t.Errorf("brief = %q, want %q", got, brief)
	}
	if n := w.driftEvents(t); n != 1 {
		t.Errorf("%d source_updated events, want one", n)
	}
}

func TestPassKeepsFlagAndFirstTime(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.milestone(t, in, "One")
	e := w.last(t, event.MilestoneCreated)
	w.changeIssue(7, "A different body")
	w.clock.Advance(time.Hour)
	w.notify(t, e)
	first := w.clock.Now()
	w.clock.Advance(time.Hour)
	w.notify(t, e)

	src := w.source(t, in)
	if !src.Drift || !src.DriftFlaggedAt.Equal(first) {
		t.Errorf("DriftFlaggedAt = %v, want %v", src.DriftFlaggedAt, first)
	}
	if !src.CheckedAt.Equal(w.clock.Now()) {
		t.Errorf("CheckedAt = %v, want %v", src.CheckedAt, w.clock.Now())
	}
	if n := w.driftEvents(t); n != 1 {
		t.Errorf("%d source_updated events, want one", n)
	}
}

func TestPassClearsFlagWhenTextMatchesAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.milestone(t, in, "One")
	e := w.last(t, event.MilestoneCreated)
	w.changeIssue(7, "A different body")
	w.notify(t, e)
	w.changeIssue(7, "Body of Alpha")
	w.clock.Advance(time.Hour)
	w.notify(t, e)

	src := w.source(t, in)
	if src.Drift {
		t.Errorf("source = %+v, want the flag cleared", src)
	}
	if !src.CheckedAt.Equal(w.clock.Now()) {
		t.Errorf("CheckedAt = %v, want %v", src.CheckedAt, w.clock.Now())
	}
	if n := w.driftEvents(t); n != 2 {
		t.Errorf("%d source_updated events, want two (set and clear)", n)
	}
}

func TestDriftEventDoesNotTriggerAPass(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if slices.Contains(w.n.Types(), event.InitiativeSourceUpdated) {
		t.Errorf("Types includes %s", event.InitiativeSourceUpdated)
	}
}

func TestCheckFailureFailsDeliveryAndRetrySucceeds(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.milestone(t, in, "One")
	e := w.last(t, event.MilestoneCreated)
	w.fake.FailNext(fake.OpRead, errors.New("tracker down"))

	if err := w.n.Notify(t.Context(), e); err == nil || !strings.Contains(err.Error(), "tracker down") {
		t.Fatalf("err = %v, want tracker down", err)
	}
	want := w.comment(t, in)
	requireComment(t, w, issueRef(7), want)
	w.notify(t, e)
	requireComment(t, w, issueRef(7), want)
}

func TestUpsertFailureSkipsCheck(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	w.milestone(t, in, "One")
	w.fake.FailNext(fake.OpUpsert, errors.New("tracker down"))
	if err := w.n.Notify(t.Context(), w.last(t, event.MilestoneCreated)); err == nil {
		t.Fatal("Notify succeeded despite the failed upsert")
	}
	for _, c := range w.fake.Calls() {
		if c.Op == fake.OpRead {
			t.Fatalf("calls = %+v, want no read", w.fake.Calls())
		}
	}
}

// mergeOf records the milestone as merged and returns its event.
func (w *world) mergeOf(t *testing.T, m int64) event.Event {
	t.Helper()
	ok, err := w.svc.RecordMilestoneMerged(t.Context(), m, w.clock.Now())
	if err != nil || !ok {
		t.Fatalf("RecordMilestoneMerged = %v, %v", ok, err)
	}
	return w.last(t, event.MilestoneMerged)
}

func (w *world) closes() int {
	n := 0
	for _, c := range w.fake.Calls() {
		if c.Op == fake.OpClose {
			n++
		}
	}
	return n
}

func (w *world) state(t *testing.T, number int) string {
	t.Helper()
	issue, err := w.fake.Read(t.Context(), issueRef(number))
	if err != nil {
		t.Fatal(err)
	}
	return issue.State
}

func TestLastMergeClosesIssue(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	m := w.milestone(t, in, "One")
	w.notify(t, w.mergeOf(t, m))

	if got := w.state(t, 7); got != issuetracker.StateClosed {
		t.Fatalf("state = %q, want closed", got)
	}
	requireComment(t, w, issueRef(7), w.comment(t, in))
	var ops []string
	for _, c := range w.fake.Calls() {
		if c.Op == fake.OpUpsert || c.Op == fake.OpClose {
			ops = append(ops, c.Op)
		}
	}
	if want := []string{fake.OpUpsert, fake.OpClose}; !slices.Equal(ops, want) {
		t.Errorf("ops = %v, want %v", ops, want)
	}
}

func TestNotLastMergeDoesNotClose(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	m1 := w.milestone(t, in, "One")
	w.milestone(t, in, "Two")
	w.notify(t, w.mergeOf(t, m1))

	if w.closes() != 0 || w.state(t, 7) == issuetracker.StateClosed {
		t.Fatalf("closes = %d, state = %q; want the issue open", w.closes(), w.state(t, 7))
	}
}

func TestSecondInitiativeKeepsIssueOpen(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.sourced(t, "Alpha", 7)
	b := w.sourced(t, "Beta", 7)
	ma := w.milestone(t, a, "One")
	w.milestone(t, b, "Two")
	w.notify(t, w.mergeOf(t, ma))
	if w.closes() != 0 {
		t.Fatalf("closes = %d, want 0", w.closes())
	}
}

func TestSecondInitiativeMergeCloses(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.sourced(t, "Alpha", 7)
	b := w.sourced(t, "Beta", 7)
	ma := w.milestone(t, a, "One")
	mb := w.milestone(t, b, "Two")
	w.notify(t, w.mergeOf(t, ma))
	if w.closes() != 0 {
		t.Fatalf("closes after first = %d, want 0", w.closes())
	}
	w.notify(t, w.mergeOf(t, mb))
	if w.state(t, 7) != issuetracker.StateClosed {
		t.Fatalf("state = %q, want closed", w.state(t, 7))
	}
}

func TestCloseIsIdempotentOnRetry(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	e := w.mergeOf(t, w.milestone(t, in, "One"))
	w.notify(t, e)
	w.notify(t, e)
	if w.state(t, 7) != issuetracker.StateClosed {
		t.Fatalf("state = %q, want closed", w.state(t, 7))
	}
}

func TestCloseFailureIsReturnedAndRetried(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	e := w.mergeOf(t, w.milestone(t, in, "One"))
	w.fake.FailNext(fake.OpClose, errors.New("tracker down"))

	if err := w.n.Notify(t.Context(), e); err == nil || !strings.Contains(err.Error(), "tracker down") {
		t.Fatalf("err = %v, want tracker down", err)
	}
	if w.state(t, 7) == issuetracker.StateClosed {
		t.Fatal("a failed close closed the issue")
	}
	w.notify(t, e)
	if w.state(t, 7) != issuetracker.StateClosed {
		t.Fatalf("state = %q after retry, want closed", w.state(t, 7))
	}
}

func TestOtherEventsNeverClose(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	in := w.sourced(t, "Alpha", 7)
	m := w.milestone(t, in, "One")
	w.mergeOf(t, m)
	for _, typ := range []event.Type{event.MilestoneCreated, event.InitiativeSourceLinked} {
		w.notify(t, w.last(t, typ))
	}
	if w.closes() != 0 {
		t.Fatalf("closes = %d, want 0", w.closes())
	}
}
