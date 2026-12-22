package storetest

import (
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func listNotes(t *testing.T, st store.Store, taskID int64) []domain.TaskNote {
	t.Helper()
	list, err := st.ListTaskNotes(t.Context(), taskID)
	noErr(t, "ListTaskNotes", err)
	return list
}

func noteGone(t *testing.T, st store.Store, id int64) {
	t.Helper()
	_, err := st.GetTaskNote(t.Context(), id)
	wantErr(t, "GetTaskNote", err, store.ErrNotFound)
}

var noteCases = []Case{
	{
		Name:   "add-assigns-identity",
		Covers: []string{"AddTaskNote", "GetTaskNote"},
		Run: func(t *testing.T, st store.Store) {
			_, _, m := firstMilestone(t, st)
			task := newTask(t, st, m.ID, 1)
			for _, kind := range []domain.NoteKind{domain.NoteGeneral, domain.NoteKickback, domain.NoteIteration} {
				n := noteValue(task.ID)
				n.Kind = kind
				noErr(t, "AddTaskNote", st.AddTaskNote(t.Context(), &n))
				checkStamped(t, "note", n.ID, n.StableID, n.CreatedAt)

				got, err := st.GetTaskNote(t.Context(), n.ID)
				noErr(t, "GetTaskNote", err)
				sameValue(t, "note", got, n)
			}
		},
	},
	{
		Name:   "add-keeps-given-stable-id-and-refuses-a-duplicate",
		Covers: []string{"AddTaskNote", "GetTaskNote", "ListTaskNotes"},
		Run: func(t *testing.T, st store.Store) {
			_, _, m := firstMilestone(t, st)
			task := newTask(t, st, m.ID, 1)
			n := noteValue(task.ID)
			n.StableID = newStableID(t)
			noErr(t, "AddTaskNote", st.AddTaskNote(t.Context(), &n))
			got, err := st.GetTaskNote(t.Context(), n.ID)
			noErr(t, "GetTaskNote", err)
			if got.StableID != n.StableID {
				t.Fatalf("StableID = %q, want %q", got.StableID, n.StableID)
			}

			dup := noteValue(task.ID)
			dup.StableID = n.StableID
			wantErr(t, "AddTaskNote duplicate", st.AddTaskNote(t.Context(), &dup), store.ErrConflict)
			wantIDs(t, "notes", noteIDs(listNotes(t, st, task.ID)), []int64{n.ID})
		},
	},
	{
		Name:   "add-validation-failure-writes-nothing",
		Covers: []string{"AddTaskNote", "ListTaskNotes"},
		Run: func(t *testing.T, st store.Store) {
			_, _, m := firstMilestone(t, st)
			task := newTask(t, st, m.ID, 1)
			invalid := map[string]func(*domain.TaskNote){
				"unknown kind":        func(n *domain.TaskNote) { n.Kind = "SHOUT" },
				"blank body":          func(n *domain.TaskNote) { n.Body = "  " },
				"malformed stable ID": func(n *domain.TaskNote) { n.StableID = "nope" },
			}
			for name, mutate := range invalid {
				n := noteValue(task.ID)
				mutate(&n)
				wantErr(t, name, st.AddTaskNote(t.Context(), &n), domain.ErrInvalid)
			}
			wantIDs(t, "notes", noteIDs(listNotes(t, st, task.ID)), nil)
		},
	},
	{
		Name:   "add-under-a-missing-task-gives-not-found",
		Covers: []string{"AddTaskNote"},
		Run: func(t *testing.T, st store.Store) {
			n := noteValue(987654)
			wantErr(t, "AddTaskNote", st.AddTaskNote(t.Context(), &n), store.ErrNotFound)
		},
	},
	{
		Name:   "get-a-missing-note-gives-not-found",
		Covers: []string{"GetTaskNote"},
		Run: func(t *testing.T, st store.Store) {
			noteGone(t, st, 987654)
		},
	},
	{
		Name:   "list-orders-by-ascending-id-within-a-task",
		Covers: []string{"ListTaskNotes"},
		Run: func(t *testing.T, st store.Store) {
			_, _, m := firstMilestone(t, st)
			a := newTask(t, st, m.ID, 1)
			b := newTask(t, st, m.ID, 2)
			var want []int64
			for range 3 {
				want = append(want, newNote(t, st, a.ID).ID)
				newNote(t, st, b.ID)
			}
			wantIDs(t, "notes", noteIDs(listNotes(t, st, a.ID)), want)

			c := newTask(t, st, m.ID, 3)
			wantIDs(t, "notes of a task without any", noteIDs(listNotes(t, st, c.ID)), nil)
		},
	},
	{
		Name:   "delete-removes-the-note",
		Covers: []string{"DeleteTaskNote", "GetTaskNote", "ListTaskNotes"},
		Run: func(t *testing.T, st store.Store) {
			_, _, m := firstMilestone(t, st)
			task := newTask(t, st, m.ID, 1)
			keep := newNote(t, st, task.ID)
			gone := newNote(t, st, task.ID)
			noErr(t, "DeleteTaskNote", st.DeleteTaskNote(t.Context(), gone.ID))
			noteGone(t, st, gone.ID)
			wantIDs(t, "notes", noteIDs(listNotes(t, st, task.ID)), []int64{keep.ID})
		},
	},
	{
		Name:   "delete-a-missing-note-gives-not-found",
		Covers: []string{"DeleteTaskNote"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "DeleteTaskNote", st.DeleteTaskNote(t.Context(), 987654), store.ErrNotFound)
		},
	},
	{
		Name:   "deleting-a-task-deletes-its-notes",
		Covers: []string{"DeleteTask", "GetTaskNote", "ListTaskNotes"},
		Run: func(t *testing.T, st store.Store) {
			_, _, m := firstMilestone(t, st)
			gone := newTask(t, st, m.ID, 1)
			keep := newTask(t, st, m.ID, 2)
			n1 := newNote(t, st, gone.ID)
			n2 := newNote(t, st, gone.ID)
			survivor := newNote(t, st, keep.ID)
			noErr(t, "DeleteTask", st.DeleteTask(t.Context(), gone.ID))

			noteGone(t, st, n1.ID)
			noteGone(t, st, n2.ID)
			wantIDs(t, "notes of the deleted task", noteIDs(listNotes(t, st, gone.ID)), nil)
			wantIDs(t, "notes of the other task", noteIDs(listNotes(t, st, keep.ID)), []int64{survivor.ID})
		},
	},
	{
		Name:   "deleting-a-milestone-deletes-the-notes-of-its-tasks",
		Covers: []string{"DeleteMilestone", "GetTaskNote"},
		Run: func(t *testing.T, st store.Store) {
			_, i, m := firstMilestone(t, st)
			other := newMilestone(t, st, i.ID, 2)
			gone := newNote(t, st, newTask(t, st, m.ID, 1).ID)
			survivor := newNote(t, st, newTask(t, st, other.ID, 1).ID)
			noErr(t, "DeleteMilestone", st.DeleteMilestone(t.Context(), m.ID))

			noteGone(t, st, gone.ID)
			_, err := st.GetTaskNote(t.Context(), survivor.ID)
			noErr(t, "GetTaskNote of the surviving milestone", err)
		},
	},
	{
		Name:   "deleting-an-initiative-deletes-the-notes-of-its-tasks",
		Covers: []string{"DeleteInitiative", "GetTaskNote"},
		Run: func(t *testing.T, st store.Store) {
			p, i, m := firstMilestone(t, st)
			other := newInitiative(t, st, p.ID)
			gone := newNote(t, st, newTask(t, st, m.ID, 1).ID)
			survivor := newNote(t, st, newTask(t, st, newMilestone(t, st, other.ID, 1).ID, 1).ID)
			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), i.ID))

			noteGone(t, st, gone.ID)
			_, err := st.GetTaskNote(t.Context(), survivor.ID)
			noErr(t, "GetTaskNote of the surviving initiative", err)
		},
	},
	{
		Name:   "create-keeps-a-given-creation-time-and-stable-id",
		Covers: []string{"AddTaskNote", "GetTaskNote"},
		Run: func(t *testing.T, st store.Store) {
			m := newMilestone(t, st, newInitiative(t, st, newProject(t, st).ID).ID, 1)
			n := noteValue(newTask(t, st, m.ID, 1).ID)
			n.StableID, n.CreatedAt = newStableID(t), givenTime
			sid := n.StableID
			noErr(t, "AddTaskNote", st.AddTaskNote(t.Context(), &n))
			got, err := st.GetTaskNote(t.Context(), n.ID)
			noErr(t, "GetTaskNote", err)
			sameValue(t, "note", got, n)
			checkGiven(t, got.StableID, sid, got.CreatedAt, givenTime.Add(time.Hour))
		},
	},
	{
		Name:   "update-writes-the-task-kind-and-body",
		Covers: []string{"UpdateTaskNote", "GetTaskNote"},
		Run: func(t *testing.T, st store.Store) {
			m := newMilestone(t, st, newInitiative(t, st, newProject(t, st).ID).ID, 1)
			before := newNote(t, st, newTask(t, st, m.ID, 1).ID)
			edit := before
			edit.TaskID, edit.Kind, edit.Body = newTask(t, st, m.ID, 2).ID, domain.NoteKickback, "rewritten"
			edit.StableID, edit.CreatedAt = newStableID(t), givenTime
			noErr(t, "UpdateTaskNote", st.UpdateTaskNote(t.Context(), &edit))
			got, err := st.GetTaskNote(t.Context(), before.ID)
			noErr(t, "GetTaskNote", err)
			want := before
			want.TaskID, want.Kind, want.Body = edit.TaskID, edit.Kind, edit.Body
			sameValue(t, "note", got, want)

			blank, orphan, missing := want, want, want
			blank.Body, orphan.TaskID, missing.ID = " ", 987654, 987654
			wantErr(t, "blank body", st.UpdateTaskNote(t.Context(), &blank), domain.ErrInvalid)
			wantErr(t, "missing task", st.UpdateTaskNote(t.Context(), &orphan), store.ErrNotFound)
			wantErr(t, "missing note", st.UpdateTaskNote(t.Context(), &missing), store.ErrNotFound)
		},
	},
	{
		Name:   "set-created-at-changes-only-the-creation-time",
		Covers: []string{"SetCreatedAt", "GetTaskNote"},
		Run: func(t *testing.T, st store.Store) {
			m := newMilestone(t, st, newInitiative(t, st, newProject(t, st).ID).ID, 1)
			before := newNote(t, st, newTask(t, st, m.ID, 1).ID)
			noErr(t, "SetCreatedAt", st.SetCreatedAt(t.Context(), domain.KindNote, before.ID, givenTime))
			got, err := st.GetTaskNote(t.Context(), before.ID)
			noErr(t, "GetTaskNote", err)
			want := before
			want.CreatedAt = givenTime
			sameValue(t, "note", got, want)
		},
	},
}
