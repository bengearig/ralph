package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

func requireEvent(t *testing.T, e event.Event, kind domain.Kind, id int64) event.Payload {
	t.Helper()
	if e.Kind != kind || e.ResourceID != id || e.Version != 1 {
		t.Errorf("event %s = kind %s id %d version %d, want %s %d version 1", e.Type, e.Kind, e.ResourceID, e.Version, kind, id)
	}
	return decodeEvent(t, e)
}

func TestDocumentEvents(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	init := newInitiative(t, svc, "Init")
	base := len(eventsOf(t, st, p.ID))

	v := newDocument(t, svc, DocumentInput{InitiativeID: init, Kind: domain.DocDesign, Title: "Design", Body: "first body"})
	id := docID(t, v)
	if _, err := svc.UpdateDocument(ctx, id, DocumentPatch{Title: strPtr("Renamed"), Body: strPtr("second body")}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateDocument(ctx, id, DocumentPatch{Body: strPtr("third body")}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ArchiveDocument(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ArchiveDocument(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UnarchiveDocument(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PromoteDocument(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReturnDocument(ctx, id, ""); err != nil {
		t.Fatal(err)
	}

	es := eventsAfter(t, st, p.ID, base)
	requireTypes(t, es,
		event.DocumentCreated, event.DocumentUpdated, event.DocumentUpdated,
		event.DocumentArchived, event.DocumentUnarchived, event.DocumentUpdated, event.DocumentUpdated)
	bodies := []string{"first body", "second body", "third body", "third body", "third body", "third body", "third body"}
	for i, e := range es {
		pl := requireEvent(t, e, domain.KindDocument, id)
		if got := resourceField(t, pl, "body"); got != bodies[i] {
			t.Errorf("event %d (%s) body = %v, want %q", i, e.Type, got, bodies[i])
		}
		want := ""
		if i == 1 {
			want = "Design"
		}
		if pl.PreviousTitle != want {
			t.Errorf("event %d previous_title = %q, want %q", i, pl.PreviousTitle, want)
		}
	}
}

func TestInitiativeArchiveEvents(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	init := newInitiative(t, svc, "Init")
	d := docID(t, newDocument(t, svc, DocumentInput{InitiativeID: init, Kind: domain.DocDesign, Title: "Design", Body: "b"}))
	base := len(eventsOf(t, st, p.ID))

	if _, err := svc.ArchiveInitiative(ctx, init, DocumentChoice{IDs: []int64{d}}); err != nil {
		t.Fatal(err)
	}
	es := eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.DocumentUpdated, event.InitiativeArchived)
	requireEvent(t, es[0], domain.KindDocument, d)
	requireEvent(t, es[1], domain.KindInitiative, init)

	base = len(eventsOf(t, st, p.ID))
	if _, err := svc.ArchiveInitiative(ctx, init, DocumentChoice{None: true}); err != nil {
		t.Fatal(err)
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base))

	if _, err := svc.UnarchiveInitiative(ctx, init); err != nil {
		t.Fatal(err)
	}
	es = eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.InitiativeUnarchived)
	requireEvent(t, es[0], domain.KindInitiative, init)
}

func TestDeleteEventsCascade(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()

	init, ms := taskMilestone(t, svc)
	task := readyTask(t, svc, ms, "Task")
	doc := docID(t, newDocument(t, svc, DocumentInput{InitiativeID: init, Kind: domain.DocDesign, Title: "Design", Body: "body"}))
	base := len(eventsOf(t, st, p.ID))

	if _, err := svc.DeleteInitiative(ctx, init, false); !errors.Is(err, ErrNeedsForce) {
		t.Fatalf("DeleteInitiative without force = %v, want ErrNeedsForce", err)
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base))

	if _, err := svc.DeleteInitiative(ctx, init, true); err != nil {
		t.Fatal(err)
	}
	es := eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.TaskDeleted, event.MilestoneDeleted, event.DocumentDeleted, event.InitiativeDeleted)
	requireEvent(t, es[0], domain.KindTask, task)
	if got := resourceField(t, decodeEvent(t, es[0]), "title"); got != "Task" {
		t.Errorf("task snapshot title = %v, want Task", got)
	}
	requireEvent(t, es[1], domain.KindMilestone, ms)
	pl := requireEvent(t, es[2], domain.KindDocument, doc)
	if got := resourceField(t, pl, "body"); got != "body" {
		t.Errorf("document snapshot body = %v, want body", got)
	}
	pl = requireEvent(t, es[3], domain.KindInitiative, init)
	if got := resourceField(t, pl, "title"); got != "Init" {
		t.Errorf("initiative snapshot title = %v, want Init", got)
	}
}

func TestDeleteTaskMilestoneDocumentEvents(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	init, ms := taskMilestone(t, svc)
	a := readyTask(t, svc, ms, "A")
	b := readyTask(t, svc, ms, "B")
	base := len(eventsOf(t, st, p.ID))

	// One task of two: the milestone stays ready.
	if _, err := svc.DeleteTask(ctx, a, false); err != nil {
		t.Fatal(err)
	}
	es := eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.TaskDeleted)
	requireEvent(t, es[0], domain.KindTask, a)

	// The last task: the derived status changes.
	base = len(eventsOf(t, st, p.ID))
	if _, err := svc.DeleteTask(ctx, b, false); err != nil {
		t.Fatal(err)
	}
	es = eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.TaskDeleted, event.MilestoneStatusChanged)
	requireEvent(t, es[1], domain.KindMilestone, ms)

	// A refused delete records nothing.
	c := readyTask(t, svc, ms, "C")
	mustSet(t, svc, c, domain.StatusTodo, "")
	mustSet(t, svc, c, domain.StatusInProgress, "")
	base = len(eventsOf(t, st, p.ID))
	if _, err := svc.DeleteTask(ctx, c, false); !errors.Is(err, ErrNeedsForce) {
		t.Fatalf("DeleteTask in progress = %v, want ErrNeedsForce", err)
	}
	if _, err := svc.DeleteMilestone(ctx, ms, false); !errors.Is(err, ErrNeedsForce) {
		t.Fatalf("DeleteMilestone with tasks = %v, want ErrNeedsForce", err)
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base))

	// A milestone delete records its tasks first.
	if _, err := svc.DeleteMilestone(ctx, ms, true); err != nil {
		t.Fatal(err)
	}
	es = eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.TaskDeleted, event.MilestoneDeleted)
	requireEvent(t, es[0], domain.KindTask, c)
	requireEvent(t, es[1], domain.KindMilestone, ms)

	// A document delete, and a refusal for an archived initiative.
	doc := docID(t, newDocument(t, svc, DocumentInput{InitiativeID: init, Kind: domain.DocDesign, Title: "D", Body: "x"}))
	base = len(eventsOf(t, st, p.ID))
	if _, err := svc.DeleteDocument(ctx, doc); err != nil {
		t.Fatal(err)
	}
	es = eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.DocumentDeleted)
	requireEvent(t, es[0], domain.KindDocument, doc)
}

func TestDeleteRefusedByLoopGuardRecordsNothing(t *testing.T) {
	t.Parallel()
	st := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	refuse := errors.New("loop running")
	svc, err := New(st, Options{
		ProjectID: implicit.Project.ID,
		LoopGuard: func(_ context.Context, _ store.Store, _, _ string, _ []int64) error { return refuse },
	})
	if err != nil {
		t.Fatal(err)
	}
	_, ms := taskMilestone(t, svc)
	task := readyTask(t, svc, ms, "T")
	base := len(eventsOf(t, st, implicit.Project.ID))
	if _, err := svc.DeleteTask(t.Context(), task, true); !errors.Is(err, refuse) {
		t.Fatalf("DeleteTask = %v, want the guard's error", err)
	}
	requireTypes(t, eventsAfter(t, st, implicit.Project.ID, base))
}

func TestPullRequestEvents(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	pid := projectOf(t, e)
	base := len(eventsOf(t, e.st, pid))

	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, prRecord(4)); err != nil {
		t.Fatal(err)
	}
	es := eventsAfter(t, e.st, pid, base)
	requireTypes(t, es, event.PullRequestRecorded)
	pl := requireEvent(t, es[0], domain.KindMilestone, e.milestone)
	if pr, _ := resourceField(t, pl, "pull_request").(map[string]any); pr == nil || pr["number"] != float64(4) {
		t.Errorf("recorded resource pull_request = %v, want number 4", resourceField(t, pl, "pull_request"))
	}

	base = len(eventsOf(t, e.st, pid))
	if _, err := e.svc.ClearMilestonePullRequest(ctx, e.milestone); err != nil {
		t.Fatal(err)
	}
	es = eventsAfter(t, e.st, pid, base)
	requireTypes(t, es, event.PullRequestCleared)
	pl = requireEvent(t, es[0], domain.KindMilestone, e.milestone)
	if got := resourceField(t, pl, "pull_request"); got != nil {
		t.Errorf("cleared resource pull_request = %v, want none", got)
	}

	base = len(eventsOf(t, e.st, pid))
	if _, err := e.svc.ClearMilestonePullRequest(ctx, e.milestone); err != nil {
		t.Fatal(err)
	}
	requireTypes(t, eventsAfter(t, e.st, pid, base))
}

func TestImportEventsRecordCreatedResources(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	_, ms := taskMilestone(t, svc)
	base := len(eventsOf(t, st, p.ID))

	if _, err := svc.QueueImports(ctx, []ImportFile{{Path: "docs/q.md", Content: "# Q"}}, nil); err != nil {
		t.Fatal(err)
	}
	out, err := svc.ImportAsNew(ctx, []ImportFile{{Path: "docs/a.md", Content: "# Title\n\nbody"}}, AsNewOptions{Kind: domain.DocDesign})
	if err != nil || out[0].Outcome != AsNewCreated {
		t.Fatalf("ImportAsNew = %+v, %v", out, err)
	}
	docID, err := domain.ParseID(domain.KindDocument, out[0].Document)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ResolveImport(ctx, "docs/q.md", domain.ImportSkipped, "not needed", nil); err != nil {
		t.Fatal(err)
	}
	es := eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.DocumentCreated)
	pl := requireEvent(t, es[0], domain.KindDocument, docID)
	if got := resourceField(t, pl, "body"); got != "# Title\n\nbody" {
		t.Errorf("document body = %v", got)
	}

	base = len(eventsOf(t, st, p.ID))
	v, err := svc.ImportTask(ctx, ImportTaskInput{MilestoneID: ms, Title: "Old", Status: domain.StatusDone, Reason: "shipped"})
	if err != nil {
		t.Fatal(err)
	}
	es = eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.TaskCreated, event.MilestoneStatusChanged)
	tid, err := domain.ParseID(domain.KindTask, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	requireEvent(t, es[0], domain.KindTask, tid)
	requireEvent(t, es[1], domain.KindMilestone, ms)
}

func TestRestoreRecordsNoEvents(t *testing.T) {
	t.Parallel()
	_, st, p := taskSvc(t, 0)
	r, ok := st.(store.Restorer)
	if !ok {
		t.Fatal("the test store does not implement Restorer")
	}
	at := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	snap := store.PlanSnapshot{
		ProjectID: p.ID,
		Initiatives: []domain.Initiative{
			{ID: 1, StableID: "i1", ProjectID: p.ID, Slug: "one", Title: "One", CreatedAt: at, UpdatedAt: at},
		},
		Milestones: []domain.Milestone{
			{ID: 1, StableID: "m1", InitiativeID: 1, Slug: "m", Title: "M", Position: 1, CreatedAt: at, UpdatedAt: at},
		},
		Tasks: []domain.Task{
			{ID: 1, StableID: "t1", MilestoneID: 1, Title: "T", Status: domain.StatusProposed, Position: 1, CreatedAt: at, UpdatedAt: at},
		},
		Documents: []domain.Document{
			{ID: 1, StableID: "d1", ProjectID: p.ID, Kind: domain.DocDesign, Slug: "d", Title: "D", CreatedAt: at, UpdatedAt: at},
		},
		Sequences: map[string]int64{"initiatives": 1, "milestones": 1, "tasks": 1, "documents": 1},
	}
	if err := r.RestorePlan(t.Context(), snap); err != nil {
		t.Fatal(err)
	}
	if es := eventsOf(t, st, p.ID); len(es) != 0 {
		t.Errorf("restore recorded %d events: %v", len(es), typesOf(es))
	}
	is, err := st.ListInitiatives(t.Context(), store.InitiativeFilter{ProjectID: p.ID})
	if err != nil || len(is) != 1 {
		t.Errorf("restored initiatives = %d, %v; want 1", len(is), err)
	}
}

func projectOf(t *testing.T, e gitEnv) int64 {
	t.Helper()
	return e.svc.projectID
}
