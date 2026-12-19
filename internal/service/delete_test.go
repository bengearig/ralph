package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// deleteTask creates a task in the milestone with the status and n notes.
func deleteTask(t *testing.T, svc *Service, st store.Store, ms int64, status domain.Status, notes int) int64 {
	t.Helper()
	_, id := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "T " + string(status)})
	row, err := st.GetTask(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	row.Status = status
	if status == domain.StatusBlocked {
		row.BlockedReason = "stuck"
	}
	mustCreate(t, st.UpdateTask(t.Context(), &row))
	for range notes {
		mustCreate(t, st.AddTaskNote(t.Context(), &domain.TaskNote{TaskID: id, Kind: domain.NoteGeneral, Body: "n"}))
	}
	return id
}

func deleteMilestone(t *testing.T, svc *Service, in int64, title string, dependsOn ...int64) int64 {
	t.Helper()
	return milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: title, DependsOn: dependsOn}))
}

type rowCounts struct{ initiatives, milestones, tasks, notes, documents int }

func countRows(t *testing.T, st store.Store, projectID int64) rowCounts {
	t.Helper()
	ctx := t.Context()
	var c rowCounts
	is, err := st.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: projectID})
	if err != nil {
		t.Fatal(err)
	}
	c.initiatives = len(is)
	ms, err := st.ListMilestones(ctx, store.MilestoneFilter{ProjectID: projectID})
	if err != nil {
		t.Fatal(err)
	}
	c.milestones = len(ms)
	ts, err := st.ListTasks(ctx, store.TaskFilter{ProjectID: projectID})
	if err != nil {
		t.Fatal(err)
	}
	c.tasks = len(ts)
	for _, task := range ts {
		ns, err := st.ListTaskNotes(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		c.notes += len(ns)
	}
	ds, err := st.ListDocuments(ctx, store.DocumentFilter{ProjectID: projectID})
	if err != nil {
		t.Fatal(err)
	}
	c.documents = len(ds)
	return c
}

func wantNeedsForce(t *testing.T, err error, msg string) {
	t.Helper()
	if !errors.Is(err, ErrNeedsForce) || !strings.Contains(err.Error(), msg) {
		t.Fatalf("err = %v, want ErrNeedsForce containing %q", err, msg)
	}
}

func TestDeleteTaskRules(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	_, ms := taskMilestone(t, svc)

	for _, status := range []domain.Status{domain.StatusProposed, domain.StatusTodo, domain.StatusBlocked, domain.StatusCancelled} {
		id := deleteTask(t, svc, st, ms, status, 0)
		v, err := svc.DeleteTask(ctx, id, false)
		if err != nil {
			t.Fatalf("%s: %v", status, err)
		}
		if want := map[string]int{"tasks": 1}; !reflect.DeepEqual(v.Deleted, want) || v.Kind != "task" || v.ID != domain.FormatID(domain.KindTask, id) {
			t.Errorf("%s: view = %+v", status, v)
		}
		if _, err := st.GetTask(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: task survived: %v", status, err)
		}
	}

	for _, status := range []domain.Status{domain.StatusInProgress, domain.StatusDone} {
		id := deleteTask(t, svc, st, ms, status, 2)
		what := domain.FormatID(domain.KindTask, id)
		_, err := svc.DeleteTask(ctx, id, false)
		wantNeedsForce(t, err, what+" is "+string(status)+"; pass force to delete it")
		if _, err := st.GetTask(ctx, id); err != nil {
			t.Errorf("%s: refused delete removed the task: %v", status, err)
		}
		v, err := svc.DeleteTask(ctx, id, true)
		if err != nil {
			t.Fatalf("%s force: %v", status, err)
		}
		if want := map[string]int{"tasks": 1, "notes": 2}; !reflect.DeepEqual(v.Deleted, want) {
			t.Errorf("%s: deleted = %v, want %v", status, v.Deleted, want)
		}
	}
}

func TestDeleteMilestoneRules(t *testing.T) {
	t.Parallel()
	svc, st, project := projectService(t)
	ctx := t.Context()
	in := newInitiative(t, svc, "Init")

	m := deleteMilestone(t, svc, in, "With tasks")
	deleteTask(t, svc, st, m, domain.StatusTodo, 2)
	deleteTask(t, svc, st, m, domain.StatusDone, 1)
	deleteTask(t, svc, st, m, domain.StatusProposed, 0)
	what := domain.FormatID(domain.KindMilestone, m)
	_, err := svc.DeleteMilestone(ctx, m, false)
	wantNeedsForce(t, err, what+" has 3 tasks; pass force to delete them too")
	if c := countRows(t, st, project.ID); c.milestones != 1 || c.tasks != 3 || c.notes != 3 {
		t.Fatalf("refused delete changed rows: %+v", c)
	}
	v, err := svc.DeleteMilestone(ctx, m, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"tasks": 3, "notes": 3}; !reflect.DeepEqual(v.Deleted, want) || v.Kind != "milestone" {
		t.Errorf("view = %+v", v)
	}
	if c := countRows(t, st, project.ID); c != (rowCounts{initiatives: 1}) {
		t.Errorf("rows = %+v", c)
	}

	one := deleteMilestone(t, svc, in, "One task")
	deleteTask(t, svc, st, one, domain.StatusTodo, 0)
	_, err = svc.DeleteMilestone(ctx, one, false)
	wantNeedsForce(t, err, domain.FormatID(domain.KindMilestone, one)+" has 1 task; pass force to delete them too")

	empty := deleteMilestone(t, svc, in, "Empty")
	v, err = svc.DeleteMilestone(ctx, empty, false)
	if err != nil || len(v.Deleted) != 0 || v.Deleted == nil {
		t.Errorf("empty milestone: %+v, %v", v, err)
	}
}

func TestDeleteInitiativeRules(t *testing.T) {
	t.Parallel()
	svc, st, project := projectService(t)
	ctx := t.Context()

	msOnly := newInitiative(t, svc, "Milestones only")
	deleteMilestone(t, svc, msOnly, "M")
	deleteMilestone(t, svc, msOnly, "M2")
	docsOnly := newInitiative(t, svc, "Documents only")
	newDocument(t, svc, DocumentInput{InitiativeID: docsOnly, Kind: domain.DocNote, Title: "A"})
	both := newInitiative(t, svc, "Both")
	deleteMilestone(t, svc, both, "M")
	newDocument(t, svc, DocumentInput{InitiativeID: both, Kind: domain.DocNote, Title: "A"})

	for _, c := range []struct {
		id  int64
		msg string
	}{
		{msOnly, "has 2 milestones; pass force to delete them too"},
		{docsOnly, "has 1 document; pass force to delete them too"},
		{both, "has 1 milestone and 1 document; pass force to delete them too"},
	} {
		_, err := svc.DeleteInitiative(ctx, c.id, false)
		wantNeedsForce(t, err, domain.FormatID(domain.KindInitiative, c.id)+" "+c.msg)
	}

	full := newInitiative(t, svc, "Full")
	m1 := deleteMilestone(t, svc, full, "M1")
	m2 := deleteMilestone(t, svc, full, "M2")
	deleteTask(t, svc, st, m1, domain.StatusDone, 2)
	deleteTask(t, svc, st, m2, domain.StatusTodo, 1)
	deleteTask(t, svc, st, m2, domain.StatusTodo, 0)
	kept := newDocument(t, svc, DocumentInput{InitiativeID: full, Kind: domain.DocDesign, Title: "Promoted"})
	newDocument(t, svc, DocumentInput{InitiativeID: full, Kind: domain.DocNote, Title: "Local"})
	keptID := docID(t, kept)
	if _, err := svc.PromoteDocument(ctx, keptID, ""); err != nil {
		t.Fatal(err)
	}
	before := countRows(t, st, project.ID)
	v, err := svc.DeleteInitiative(ctx, full, true)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"milestones": 2, "tasks": 3, "notes": 3, "documents": 1}
	if !reflect.DeepEqual(v.Deleted, want) || v.Kind != "initiative" {
		t.Errorf("view = %+v, want deleted %v", v, want)
	}
	after := countRows(t, st, project.ID)
	if before.milestones-after.milestones != 2 || before.tasks-after.tasks != 3 || before.notes-after.notes != 3 || before.documents-after.documents != 1 || before.initiatives-after.initiatives != 1 {
		t.Errorf("rows before %+v after %+v", before, after)
	}
	d, err := st.GetDocument(ctx, keptID)
	if err != nil {
		t.Fatalf("promoted document: %v", err)
	}
	if d.InitiativeID != nil {
		t.Errorf("promoted document = %+v", d)
	}

	bare := newInitiative(t, svc, "Bare")
	v, err = svc.DeleteInitiative(ctx, bare, false)
	if err != nil || len(v.Deleted) != 0 {
		t.Errorf("bare initiative: %+v, %v", v, err)
	}
}

func TestDeleteDependents(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	a := newInitiative(t, svc, "A")
	b := newInitiative(t, svc, "B")
	target := deleteMilestone(t, svc, a, "Target")
	dependent := deleteMilestone(t, svc, b, "Dependent", target)
	edge := domain.FormatID(domain.KindMilestone, dependent) + " depends on " + domain.FormatID(domain.KindMilestone, target)

	_, err := svc.DeleteMilestone(ctx, target, false)
	wantNeedsForce(t, err, edge+"; pass force to drop these dependencies")
	if _, err := svc.DeleteInitiative(ctx, a, true); err != nil {
		t.Fatalf("force initiative delete: %v", err)
	}
	// the delete above removed the target and its edge; build another
	target = deleteMilestone(t, svc, newInitiative(t, svc, "C"), "Target")
	mustCreate(t, st.SetMilestoneDependencies(ctx, dependent, []int64{target}))
	edge = domain.FormatID(domain.KindMilestone, dependent) + " depends on " + domain.FormatID(domain.KindMilestone, target)
	v, err := svc.DeleteMilestone(ctx, target, true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(v.Dependents, []string{edge}) {
		t.Errorf("dependents = %v, want %q", v.Dependents, edge)
	}
	got, err := svc.GetMilestone(ctx, dependent)
	if err != nil || len(got.DependsOn) != 0 {
		t.Errorf("dependent = %+v, %v", got, err)
	}

	in := newInitiative(t, svc, "Own")
	first := deleteMilestone(t, svc, in, "First")
	deleteMilestone(t, svc, in, "Second", first)
	v, err = svc.DeleteInitiative(ctx, in, true)
	if err != nil || len(v.Dependents) != 0 {
		t.Errorf("inner dependencies: %+v, %v", v, err)
	}
	in2 := newInitiative(t, svc, "Own2")
	f2 := deleteMilestone(t, svc, in2, "First")
	deleteMilestone(t, svc, in2, "Second", f2)
	// force is needed only for the milestones; the dependencies add no refusal
	_, err = svc.DeleteInitiative(ctx, in2, false)
	wantNeedsForce(t, err, "has 2 milestones")
	if strings.Contains(err.Error(), "depends on") {
		t.Errorf("err = %v lists inner dependencies", err)
	}
}

func TestPreviewDeleteChangesNothing(t *testing.T) {
	t.Parallel()
	svc, st, project := projectService(t)
	ctx := t.Context()
	in := newInitiative(t, svc, "Init")
	other := newInitiative(t, svc, "Other")
	m := deleteMilestone(t, svc, in, "M")
	deleteMilestone(t, svc, other, "Dep", m)
	task := deleteTask(t, svc, st, m, domain.StatusDone, 2)
	doc := docID(t, newDocument(t, svc, DocumentInput{InitiativeID: in, Kind: domain.DocNote, Title: "D"}))
	var note int64
	notes, err := st.ListTaskNotes(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	note = notes[0].ID

	cases := []struct {
		kind  domain.Kind
		id    int64
		force bool
		del   func(*Service) (DeleteView, error)
	}{
		{domain.KindDocument, doc, false, func(s *Service) (DeleteView, error) { return s.DeleteDocument(ctx, doc) }},
		{domain.KindNote, note, false, func(s *Service) (DeleteView, error) { return s.DeleteNote(ctx, note) }},
		{domain.KindTask, task, false, func(s *Service) (DeleteView, error) { return s.DeleteTask(ctx, task, false) }},
		{domain.KindMilestone, m, false, func(s *Service) (DeleteView, error) { return s.DeleteMilestone(ctx, m, false) }},
		{domain.KindInitiative, in, false, func(s *Service) (DeleteView, error) { return s.DeleteInitiative(ctx, in, false) }},
		{domain.KindTask, task, true, func(s *Service) (DeleteView, error) { return s.DeleteTask(ctx, task, true) }},
		{domain.KindMilestone, m, true, func(s *Service) (DeleteView, error) { return s.DeleteMilestone(ctx, m, true) }},
		{domain.KindInitiative, in, true, func(s *Service) (DeleteView, error) { return s.DeleteInitiative(ctx, in, true) }},
	}
	for _, c := range cases {
		before := countRows(t, st, project.ID)
		pv, perr := svc.PreviewDelete(ctx, c.kind, c.id, c.force)
		if after := countRows(t, st, project.ID); after != before {
			t.Fatalf("%s force=%v: preview changed rows %+v -> %+v", c.kind, c.force, before, after)
		}
		rv, rerr := c.del(svc)
		if (perr == nil) != (rerr == nil) || (perr != nil && perr.Error() != rerr.Error()) {
			t.Fatalf("%s force=%v: preview err %v, delete err %v", c.kind, c.force, perr, rerr)
		}
		if !reflect.DeepEqual(pv, rv) {
			t.Errorf("%s force=%v: preview %+v, delete %+v", c.kind, c.force, pv, rv)
		}
		if rerr != nil && !errors.Is(rerr, ErrNeedsForce) {
			t.Errorf("%s: unexpected error %v", c.kind, rerr)
		}
		if rerr != nil && countRows(t, st, project.ID) != before {
			t.Errorf("%s force=%v: refused delete changed rows", c.kind, c.force)
		}
	}
}

// failLastDelete performs each delete, then fails, so a missing rollback would
// leave the rows deleted.
type failLastDelete struct{ store.Store }

func (f failLastDelete) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(inner store.Store) error { return fn(failLastDelete{inner}) })
}

func (f failLastDelete) DeleteInitiative(ctx context.Context, id int64) error {
	return errors.Join(f.Store.DeleteInitiative(ctx, id), errInjected)
}

func (f failLastDelete) DeleteMilestone(ctx context.Context, id int64) error {
	return errors.Join(f.Store.DeleteMilestone(ctx, id), errInjected)
}

func (f failLastDelete) DeleteTask(ctx context.Context, id int64) error {
	return errors.Join(f.Store.DeleteTask(ctx, id), errInjected)
}

func (f failLastDelete) DeleteDocument(ctx context.Context, id int64) error {
	return errors.Join(f.Store.DeleteDocument(ctx, id), errInjected)
}

func (f failLastDelete) DeleteTaskNote(ctx context.Context, id int64) error {
	return errors.Join(f.Store.DeleteTaskNote(ctx, id), errInjected)
}

func TestDeleteGuardAndScope(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("guard", func(t *testing.T) {
		t.Parallel()
		refuse := errors.New("loop is running")
		svc, calls := guardedService(t, refuse)
		st := svc.Store()
		in := newInitiative(t, svc, "Init")
		m := deleteMilestone(t, svc, in, "M")
		task := deleteTask(t, svc, st, m, domain.StatusTodo, 1)
		doc := docID(t, newDocument(t, svc, DocumentInput{InitiativeID: in, Kind: domain.DocNote, Title: "D"}))
		notes, err := st.ListTaskNotes(ctx, task)
		if err != nil {
			t.Fatal(err)
		}
		before := countRows(t, st, svc.projectID)
		*calls = nil
		mid := []int64{m}
		for _, c := range []struct {
			name       string
			run        func() error
			target     string
			milestones []int64
		}{
			{"initiative", func() error { _, err := svc.DeleteInitiative(ctx, in, true); return err }, domain.FormatID(domain.KindInitiative, in), mid},
			{"milestone", func() error { _, err := svc.DeleteMilestone(ctx, m, true); return err }, domain.FormatID(domain.KindMilestone, m), mid},
			{"task", func() error { _, err := svc.DeleteTask(ctx, task, true); return err }, domain.FormatID(domain.KindTask, task), mid},
			{"note", func() error { _, err := svc.DeleteNote(ctx, notes[0].ID); return err }, domain.FormatID(domain.KindNote, notes[0].ID), mid},
			{"document", func() error { _, err := svc.DeleteDocument(ctx, doc); return err }, domain.FormatID(domain.KindDocument, doc), nil},
		} {
			*calls = nil
			if err := c.run(); !errors.Is(err, refuse) {
				t.Errorf("%s: err = %v, want the guard error", c.name, err)
			}
			want := []guardCall{{"delete", c.target, c.milestones}}
			if !reflect.DeepEqual(*calls, want) {
				t.Errorf("%s: guard calls = %+v, want %+v", c.name, *calls, want)
			}
			if after := countRows(t, st, svc.projectID); after != before {
				t.Errorf("%s: rows changed %+v -> %+v", c.name, before, after)
			}
		}
	})

	t.Run("scope", func(t *testing.T) {
		t.Parallel()
		st, a, b := twoWorlds(t)
		svc := newService(t, st, a.project.ID)
		before := countRows(t, st, b.project.ID)
		for name, err := range map[string]error{
			"initiative":  second(svc.DeleteInitiative(ctx, b.initiative.ID, true)),
			"milestone":   second(svc.DeleteMilestone(ctx, b.milestone.ID, true)),
			"task":        second(svc.DeleteTask(ctx, b.task.ID, true)),
			"note":        second(svc.DeleteNote(ctx, b.note.ID)),
			"document":    second(svc.DeleteDocument(ctx, b.initDoc.ID)),
			"project doc": second(svc.DeleteDocument(ctx, b.projectDoc.ID)),
			"preview":     second(svc.PreviewDelete(ctx, domain.KindTask, b.task.ID, true)),
		} {
			if !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s: err = %v, want ErrNotFound", name, err)
			}
		}
		if after := countRows(t, st, b.project.ID); after != before {
			t.Errorf("other project changed %+v -> %+v", before, after)
		}
	})

	t.Run("document and note need no force", func(t *testing.T) {
		t.Parallel()
		svc, st, project := projectService(t)
		in := newInitiative(t, svc, "Init")
		m := deleteMilestone(t, svc, in, "M")
		task := deleteTask(t, svc, st, m, domain.StatusDone, 1)
		doc := docID(t, newDocument(t, svc, DocumentInput{InitiativeID: in, Kind: domain.DocNote, Title: "D"}))
		notes, err := st.ListTaskNotes(ctx, task)
		if err != nil {
			t.Fatal(err)
		}
		v, err := svc.DeleteDocument(ctx, doc)
		if err != nil || !reflect.DeepEqual(v.Deleted, map[string]int{"documents": 1}) || v.Kind != "document" {
			t.Errorf("document: %+v, %v", v, err)
		}
		v, err = svc.DeleteNote(ctx, notes[0].ID)
		if err != nil || !reflect.DeepEqual(v.Deleted, map[string]int{"notes": 1}) || v.Kind != "note" {
			t.Errorf("note: %+v, %v", v, err)
		}
		if c := countRows(t, st, project.ID); c.tasks != 1 || c.notes != 0 || c.documents != 0 {
			t.Errorf("rows = %+v", c)
		}
	})

	t.Run("failed delete leaves rows", func(t *testing.T) {
		t.Parallel()
		svc, st, project := projectService(t)
		failing := newService(t, failLastDelete{st}, project.ID)
		in := newInitiative(t, svc, "Init")
		m := deleteMilestone(t, svc, in, "M")
		task := deleteTask(t, svc, st, m, domain.StatusDone, 1)
		doc := docID(t, newDocument(t, svc, DocumentInput{InitiativeID: in, Kind: domain.DocNote, Title: "D"}))
		notes, err := st.ListTaskNotes(ctx, task)
		if err != nil {
			t.Fatal(err)
		}
		before := countRows(t, st, project.ID)
		for name, err := range map[string]error{
			"initiative": second(failing.DeleteInitiative(ctx, in, true)),
			"milestone":  second(failing.DeleteMilestone(ctx, m, true)),
			"task":       second(failing.DeleteTask(ctx, task, true)),
			"note":       second(failing.DeleteNote(ctx, notes[0].ID)),
			"document":   second(failing.DeleteDocument(ctx, doc)),
		} {
			if !errors.Is(err, errInjected) {
				t.Errorf("%s: err = %v, want the injected failure", name, err)
			}
		}
		if after := countRows(t, st, project.ID); after != before {
			t.Errorf("rows changed %+v -> %+v", before, after)
		}
	})
}

func second(_ DeleteView, err error) error { return err }
