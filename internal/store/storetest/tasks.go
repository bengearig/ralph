package storetest

import (
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func listTasks(t *testing.T, st store.Store, f store.TaskFilter) []domain.Task {
	t.Helper()
	list, err := st.ListTasks(t.Context(), f)
	noErr(t, "ListTasks", err)
	return list
}

// firstMilestone returns a new project, initiative and milestone.
func firstMilestone(t *testing.T, st store.Store) (domain.Project, domain.Initiative, domain.Milestone) {
	t.Helper()
	p := newProject(t, st)
	i := newInitiative(t, st, p.ID)
	return p, i, newMilestone(t, st, i.ID, 1)
}

var taskCases = []Case{
	{
		Name:   "create-assigns-identity",
		Covers: []string{"CreateTask", "GetTask"},
		Run: func(t *testing.T, st store.Store) {
			_, _, m := firstMilestone(t, st)
			task := taskValue(m.ID, 1)
			noErr(t, "CreateTask", st.CreateTask(t.Context(), &task))
			checkStamped(t, "task", task.ID, task.StableID, task.CreatedAt, task.UpdatedAt)

			got, err := st.GetTask(t.Context(), task.ID)
			noErr(t, "GetTask", err)
			sameValue(t, "task", got, task)
		},
	},
	{
		Name:   "create-keeps-given-stable-id-and-refuses-a-duplicate",
		Covers: []string{"CreateTask", "GetTask", "ListTasks"},
		Run: func(t *testing.T, st store.Store) {
			p, _, m := firstMilestone(t, st)
			task := taskValue(m.ID, 1)
			task.StableID = newStableID(t)
			noErr(t, "CreateTask", st.CreateTask(t.Context(), &task))
			got, err := st.GetTask(t.Context(), task.ID)
			noErr(t, "GetTask", err)
			if got.StableID != task.StableID {
				t.Fatalf("StableID = %q, want %q", got.StableID, task.StableID)
			}

			dup := taskValue(m.ID, 2)
			dup.StableID = task.StableID
			wantErr(t, "CreateTask duplicate", st.CreateTask(t.Context(), &dup), store.ErrConflict)
			wantIDs(t, "tasks", taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID})), []int64{task.ID})
		},
	},
	{
		Name:   "create-validation-failure-writes-nothing",
		Covers: []string{"CreateTask", "ListTasks"},
		Run: func(t *testing.T, st store.Store) {
			p, _, m := firstMilestone(t, st)
			invalid := map[string]func(*domain.Task){
				"blank title":              func(task *domain.Task) { task.Title = "" },
				"unknown status":           func(task *domain.Task) { task.Status = "WAITING" },
				"zero position":            func(task *domain.Task) { task.Position = 0 },
				"negative failure count":   func(task *domain.Task) { task.FailureCount = -1 },
				"blocked without a reason": func(task *domain.Task) { task.Status = domain.StatusBlocked },
				"malformed commit":         func(task *domain.Task) { task.Commit = "xyz" },
				"malformed stable ID":      func(task *domain.Task) { task.StableID = "nope" },
			}
			for name, mutate := range invalid {
				task := taskValue(m.ID, 1)
				mutate(&task)
				wantErr(t, name, st.CreateTask(t.Context(), &task), domain.ErrInvalid)
			}
			wantIDs(t, "tasks", taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID})), nil)
		},
	},
	{
		Name:   "create-under-a-missing-milestone-gives-not-found",
		Covers: []string{"CreateTask"},
		Run: func(t *testing.T, st store.Store) {
			task := taskValue(987654, 1)
			wantErr(t, "CreateTask", st.CreateTask(t.Context(), &task), store.ErrNotFound)
		},
	},
	{
		Name:   "get-a-missing-task-gives-not-found",
		Covers: []string{"GetTask"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.GetTask(t.Context(), 987654)
			wantErr(t, "GetTask", err, store.ErrNotFound)
		},
	},
	{
		Name:   "update-writes-the-editable-fields-only",
		Covers: []string{"UpdateTask", "GetTask", "SetTaskCommit"},
		Run: func(t *testing.T, st store.Store) {
			_, i, m := firstMilestone(t, st)
			otherMilestone := newMilestone(t, st, i.ID, 2)
			task := newTask(t, st, m.ID, 1)
			noErr(t, "SetTaskCommit", st.SetTaskCommit(t.Context(), task.ID, commitHash('c')))
			before, err := st.GetTask(t.Context(), task.ID)
			noErr(t, "GetTask before", err)

			edit := before
			edit.Title = "Retitled"
			edit.Description = "Redescribed"
			edit.AcceptanceCriteria = "Recriteria"
			edit.Status = domain.StatusBlocked
			edit.BlockedReason = "waiting for a human"
			edit.Position = 5
			edit.FailureCount = 2
			edit.Commit = commitHash('d')
			edit.StableID = newStableID(t)
			edit.MilestoneID = otherMilestone.ID
			edit.CreatedAt = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
			noErr(t, "UpdateTask", st.UpdateTask(t.Context(), &edit))

			got, err := st.GetTask(t.Context(), task.ID)
			noErr(t, "GetTask", err)
			notBefore(t, "UpdatedAt", got.UpdatedAt, before.UpdatedAt)
			want := before
			want.Title, want.Description, want.AcceptanceCriteria = edit.Title, edit.Description, edit.AcceptanceCriteria
			want.Status, want.BlockedReason = edit.Status, edit.BlockedReason
			want.Position, want.FailureCount = edit.Position, edit.FailureCount
			want.UpdatedAt = got.UpdatedAt
			sameValue(t, "task", got, want)
		},
	},
	{
		Name:   "update-validation-failure-writes-nothing",
		Covers: []string{"UpdateTask", "GetTask"},
		Run: func(t *testing.T, st store.Store) {
			_, _, m := firstMilestone(t, st)
			before := newTask(t, st, m.ID, 1)
			edit := before
			edit.Status = domain.StatusBlocked
			wantErr(t, "UpdateTask", st.UpdateTask(t.Context(), &edit), domain.ErrInvalid)
			got, err := st.GetTask(t.Context(), before.ID)
			noErr(t, "GetTask", err)
			sameValue(t, "task", got, before)
		},
	},
	{
		Name:   "update-a-missing-task-gives-not-found",
		Covers: []string{"UpdateTask"},
		Run: func(t *testing.T, st store.Store) {
			_, _, m := firstMilestone(t, st)
			task := taskValue(m.ID, 1)
			task.ID = 987654
			wantErr(t, "UpdateTask", st.UpdateTask(t.Context(), &task), store.ErrNotFound)
		},
	},
	{
		Name:   "commit-is-recorded-without-touching-updated-at",
		Covers: []string{"SetTaskCommit", "GetTask", "UpdateTask"},
		Run: func(t *testing.T, st store.Store) {
			_, _, m := firstMilestone(t, st)
			before := newTask(t, st, m.ID, 1)

			noErr(t, "SetTaskCommit", st.SetTaskCommit(t.Context(), before.ID, commitHash('e')))
			got, err := st.GetTask(t.Context(), before.ID)
			noErr(t, "GetTask", err)
			want := before
			want.Commit = commitHash('e')
			sameValue(t, "task", got, want)

			edit := got
			edit.Commit = ""
			edit.Title = "Retitled"
			noErr(t, "UpdateTask", st.UpdateTask(t.Context(), &edit))
			got, err = st.GetTask(t.Context(), before.ID)
			noErr(t, "GetTask after update", err)
			if got.Commit != commitHash('e') {
				t.Fatalf("Commit = %q after an update, want it kept", got.Commit)
			}

			noErr(t, "SetTaskCommit clearing", st.SetTaskCommit(t.Context(), before.ID, ""))
			got, err = st.GetTask(t.Context(), before.ID)
			noErr(t, "GetTask cleared", err)
			if got.Commit != "" {
				t.Fatalf("Commit = %q after clearing, want empty", got.Commit)
			}
		},
	},
	{
		Name:   "commit-on-a-missing-task-gives-not-found",
		Covers: []string{"SetTaskCommit"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "SetTaskCommit", st.SetTaskCommit(t.Context(), 987654, commitHash('a')), store.ErrNotFound)
		},
	},
	{
		Name:   "list-orders-by-initiative-milestone-position-task-position-then-id",
		Covers: []string{"ListTasks"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			a := newInitiative(t, st, p.ID)
			b := newInitiative(t, st, p.ID)
			mB := newMilestone(t, st, b.ID, 1)
			mALate := newMilestone(t, st, a.ID, 2)
			mAEarly := newMilestone(t, st, a.ID, 1)

			inB := newTask(t, st, mB.ID, 1)
			inLate := newTask(t, st, mALate.ID, 1)
			second := newTask(t, st, mAEarly.ID, 2)
			first := newTask(t, st, mAEarly.ID, 1)
			tied := newTask(t, st, mAEarly.ID, 1)

			got := listTasks(t, st, store.TaskFilter{ProjectID: p.ID})
			wantIDs(t, "tasks", taskIDs(got), []int64{first.ID, tied.ID, second.ID, inLate.ID, inB.ID})
		},
	},
	{
		Name:   "list-filters-by-initiative-milestone-and-status",
		Covers: []string{"ListTasks"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			a := newInitiative(t, st, p.ID)
			b := newInitiative(t, st, p.ID)
			mA1 := newMilestone(t, st, a.ID, 1)
			mA2 := newMilestone(t, st, a.ID, 2)
			mB := newMilestone(t, st, b.ID, 1)

			todo := newTask(t, st, mA1.ID, 1)
			done := taskValue(mA1.ID, 2)
			done.Status = domain.StatusDone
			noErr(t, "CreateTask done", st.CreateTask(t.Context(), &done))
			cancelled := taskValue(mA2.ID, 1)
			cancelled.Status = domain.StatusCancelled
			noErr(t, "CreateTask cancelled", st.CreateTask(t.Context(), &cancelled))
			inB := newTask(t, st, mB.ID, 1)

			newTask(t, st, newMilestone(t, st, newInitiative(t, st, newProject(t, st).ID).ID, 1).ID, 1)

			wantIDs(t, "project", taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID})),
				[]int64{todo.ID, done.ID, cancelled.ID, inB.ID})
			wantIDs(t, "initiative", taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID, InitiativeID: a.ID})),
				[]int64{todo.ID, done.ID, cancelled.ID})
			wantIDs(t, "milestone", taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID, MilestoneID: mA1.ID})),
				[]int64{todo.ID, done.ID})
			wantIDs(t, "one status", taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID, Statuses: []domain.Status{domain.StatusDone}})),
				[]int64{done.ID})
			wantIDs(t, "two statuses", taskIDs(listTasks(t, st, store.TaskFilter{
				ProjectID: p.ID, InitiativeID: a.ID, Statuses: []domain.Status{domain.StatusTodo, domain.StatusCancelled},
			})), []int64{todo.ID, cancelled.ID})
		},
	},
	{
		Name:   "list-can-exclude-tasks-of-archived-initiatives",
		Covers: []string{"ListTasks", "SetInitiativeArchived"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			live := newInitiative(t, st, p.ID)
			archived := newInitiative(t, st, p.ID)
			tl := newTask(t, st, newMilestone(t, st, live.ID, 1).ID, 1)
			ta := newTask(t, st, newMilestone(t, st, archived.ID, 1).ID, 1)
			noErr(t, "SetInitiativeArchived", st.SetInitiativeArchived(t.Context(), archived.ID, archivedAt))

			wantIDs(t, "all", taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID})), []int64{tl.ID, ta.ID})
			wantIDs(t, "live", taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID, ExcludeArchived: true})), []int64{tl.ID})
		},
	},
	{
		Name:   "list-selects-by-the-implicit-flag-of-the-initiative",
		Covers: []string{"ListTasks"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			hidden := initiativeValue(p.ID)
			hidden.Implicit = true
			noErr(t, "CreateInitiative", st.CreateInitiative(t.Context(), &hidden))
			normal := newInitiative(t, st, p.ID)
			th := newTask(t, st, newMilestone(t, st, hidden.ID, 1).ID, 1)
			tn := newTask(t, st, newMilestone(t, st, normal.ID, 1).ID, 1)

			list := func(mode store.ImplicitMode) []int64 {
				return taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID, Implicit: mode}))
			}
			wantIDs(t, "any", list(store.ImplicitAny), []int64{th.ID, tn.ID})
			wantIDs(t, "exclude", list(store.ImplicitExclude), []int64{tn.ID})
			wantIDs(t, "only", list(store.ImplicitOnly), []int64{th.ID})
		},
	},
	{
		Name:   "list-needs-a-project-id",
		Covers: []string{"ListTasks"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.ListTasks(t.Context(), store.TaskFilter{})
			wantErr(t, "ListTasks", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "delete-removes-the-task",
		Covers: []string{"DeleteTask", "GetTask", "ListTasks"},
		Run: func(t *testing.T, st store.Store) {
			p, _, m := firstMilestone(t, st)
			keep := newTask(t, st, m.ID, 1)
			gone := newTask(t, st, m.ID, 2)
			noErr(t, "DeleteTask", st.DeleteTask(t.Context(), gone.ID))
			_, err := st.GetTask(t.Context(), gone.ID)
			wantErr(t, "GetTask", err, store.ErrNotFound)
			wantIDs(t, "tasks", taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID})), []int64{keep.ID})
		},
	},
	{
		Name:   "delete-a-missing-task-gives-not-found",
		Covers: []string{"DeleteTask"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "DeleteTask", st.DeleteTask(t.Context(), 987654), store.ErrNotFound)
		},
	},
	{
		Name:   "deleting-a-milestone-deletes-its-tasks",
		Covers: []string{"DeleteMilestone", "GetTask", "ListTasks"},
		Run: func(t *testing.T, st store.Store) {
			p, i, gone := firstMilestone(t, st)
			keep := newMilestone(t, st, i.ID, 2)
			t1 := newTask(t, st, gone.ID, 1)
			t2 := newTask(t, st, gone.ID, 2)
			survivor := newTask(t, st, keep.ID, 1)
			noErr(t, "DeleteMilestone", st.DeleteMilestone(t.Context(), gone.ID))

			for _, id := range []int64{t1.ID, t2.ID} {
				_, err := st.GetTask(t.Context(), id)
				wantErr(t, "GetTask", err, store.ErrNotFound)
			}
			wantIDs(t, "tasks", taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID})), []int64{survivor.ID})
		},
	},
	{
		Name:   "deleting-an-initiative-deletes-its-tasks",
		Covers: []string{"DeleteInitiative", "GetTask", "ListTasks"},
		Run: func(t *testing.T, st store.Store) {
			p, i, m := firstMilestone(t, st)
			other := newInitiative(t, st, p.ID)
			gone := newTask(t, st, m.ID, 1)
			survivor := newTask(t, st, newMilestone(t, st, other.ID, 1).ID, 1)
			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), i.ID))

			_, err := st.GetTask(t.Context(), gone.ID)
			wantErr(t, "GetTask", err, store.ErrNotFound)
			wantIDs(t, "tasks", taskIDs(listTasks(t, st, store.TaskFilter{ProjectID: p.ID})), []int64{survivor.ID})
		},
	},
	{
		Name:   "create-keeps-a-given-creation-time-and-stable-id",
		Covers: []string{"CreateTask", "GetTask"},
		Run: func(t *testing.T, st store.Store) {
			m := newMilestone(t, st, newInitiative(t, st, newProject(t, st).ID).ID, 1)
			task := taskValue(m.ID, 1)
			task.StableID, task.CreatedAt = newStableID(t), givenTime
			sid := task.StableID
			noErr(t, "CreateTask", st.CreateTask(t.Context(), &task))
			got, err := st.GetTask(t.Context(), task.ID)
			noErr(t, "GetTask", err)
			sameValue(t, "task", got, task)
			checkGiven(t, got.StableID, sid, got.CreatedAt, got.UpdatedAt)
		},
	},
	{
		Name:   "set-created-at-changes-only-the-creation-time",
		Covers: []string{"SetCreatedAt", "GetTask"},
		Run: func(t *testing.T, st store.Store) {
			m := newMilestone(t, st, newInitiative(t, st, newProject(t, st).ID).ID, 1)
			before := newTask(t, st, m.ID, 1)
			noErr(t, "SetCreatedAt", st.SetCreatedAt(t.Context(), domain.KindTask, before.ID, givenTime))
			got, err := st.GetTask(t.Context(), before.ID)
			noErr(t, "GetTask", err)
			want := before
			want.CreatedAt = givenTime
			sameValue(t, "task", got, want)
		},
	},
	{
		Name:   "set-milestone-moves-within-a-project",
		Covers: []string{"SetTaskMilestone", "GetTask"},
		Run: func(t *testing.T, st store.Store) {
			i := newInitiative(t, st, newProject(t, st).ID)
			from, to := newMilestone(t, st, i.ID, 1), newMilestone(t, st, i.ID, 2)
			before := newTask(t, st, from.ID, 1)
			noErr(t, "SetTaskMilestone", st.SetTaskMilestone(t.Context(), before.ID, to.ID))
			got, err := st.GetTask(t.Context(), before.ID)
			noErr(t, "GetTask", err)
			want := before
			want.MilestoneID = to.ID
			sameValue(t, "task", got, want)

			elsewhere := newMilestone(t, st, newInitiative(t, st, newProject(t, st).ID).ID, 1)
			wantErr(t, "another project", st.SetTaskMilestone(t.Context(), before.ID, elsewhere.ID), domain.ErrInvalid)
			wantErr(t, "missing milestone", st.SetTaskMilestone(t.Context(), before.ID, 987654), store.ErrNotFound)
			wantErr(t, "missing task", st.SetTaskMilestone(t.Context(), 987654, to.ID), store.ErrNotFound)
		},
	},
}
