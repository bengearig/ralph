package service

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func TestImportTaskStatuses(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	_, ms := taskMilestone(t, svc)

	for _, st := range []domain.Status{domain.StatusProposed, domain.StatusTodo, domain.StatusBlocked, domain.StatusDone, domain.StatusCancelled} {
		in := ImportTaskInput{MilestoneID: ms, Title: "  Imported  ", Status: st, Reason: "  because  "}
		if st == domain.StatusTodo {
			in.Description, in.AcceptanceCriteria = " d ", " a "
		}
		v, err := svc.ImportTask(t.Context(), in)
		if err != nil {
			t.Fatalf("%s: %v", st, err)
		}
		want := ""
		if st == domain.StatusTodo {
			want = "d"
		}
		if v.Title != "Imported" || v.Description != want || v.Status != string(st) || v.FailureCount != 0 {
			t.Errorf("%s: view = %+v", st, v)
		}
		if st == domain.StatusTodo && v.AcceptanceCriteria != "a" {
			t.Errorf("criteria = %q", v.AcceptanceCriteria)
		}
		var next []string
		for _, n := range st.AllowedNext() {
			next = append(next, string(n))
		}
		if !slices.Equal(v.AllowedNext, next) {
			t.Errorf("%s: allowed_next = %v, want %v", st, v.AllowedNext, next)
		}
		wantReason := ""
		if st == domain.StatusBlocked {
			wantReason = "because"
		}
		if v.BlockedReason != wantReason {
			t.Errorf("%s: blocked reason = %q", st, v.BlockedReason)
		}
		if len(v.Notes) != 1 || v.Notes[0].Kind != string(domain.NoteGeneral) || v.Notes[0].Body != "Imported as "+string(st)+": because" {
			t.Errorf("%s: notes = %+v", st, v.Notes)
		}
		got, err := svc.GetTask(t.Context(), idOf(t, domain.KindTask, v.ID))
		if err != nil || len(got.Notes) != 1 || got.Status != string(st) {
			t.Errorf("%s: stored = %+v, %v", st, got, err)
		}
	}
}

func TestImportTaskSource(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	_, ms := taskMilestone(t, svc)

	with, err := svc.ImportTask(t.Context(), ImportTaskInput{MilestoneID: ms, Title: "A", Status: domain.StatusDone, Reason: "shipped", Source: " docs/tracker.md "})
	mustCreate(t, err)
	if got := with.Notes[0].Body; got != "Imported as DONE: shipped (source: docs/tracker.md)" {
		t.Errorf("body = %q", got)
	}
	without, err := svc.ImportTask(t.Context(), ImportTaskInput{MilestoneID: ms, Title: "B", Status: domain.StatusDone, Reason: "shipped"})
	mustCreate(t, err)
	if got := without.Notes[0].Body; got != "Imported as DONE: shipped" {
		t.Errorf("body = %q", got)
	}
}

func TestImportTaskRefusals(t *testing.T) {
	t.Parallel()
	svc, st, project := taskSvc(t, 0)
	ctx := t.Context()
	_, ms := taskMilestone(t, svc)
	archivedIn := newInitiative(t, svc, "Archived")
	archivedMs := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: archivedIn, Title: "AM"}))
	mustCreate(t, st.SetInitiativeArchived(ctx, archivedIn, time.Now()))
	foreign := domain.Project{Slug: "other", Name: "Project B"}
	mustCreate(t, st.CreateProject(ctx, &foreign))
	foreignWorld := seedWorld(t, st, foreign)

	foreignBefore, err := st.ListTasks(ctx, store.TaskFilter{ProjectID: foreign.ID, MilestoneID: foreignWorld.milestone.ID})
	mustCreate(t, err)

	ok := ImportTaskInput{MilestoneID: ms, Title: "T", Status: domain.StatusProposed, Reason: "r"}
	with := func(f func(*ImportTaskInput)) ImportTaskInput { in := ok; f(&in); return in }
	todo := func(d, a string) ImportTaskInput {
		return with(func(in *ImportTaskInput) { in.Status, in.Description, in.AcceptanceCriteria = domain.StatusTodo, d, a })
	}
	cases := []struct {
		name string
		in   ImportTaskInput
		is   error
		msg  []string
	}{
		{"in progress", with(func(in *ImportTaskInput) { in.Status = domain.StatusInProgress }), domain.ErrInvalid,
			[]string{"an imported task cannot be IN_PROGRESS because the loop resumes those first; import it as TODO or PROPOSED"}},
		{"unknown status", with(func(in *ImportTaskInput) { in.Status = "WIBBLE" }), domain.ErrInvalid, []string{"PROPOSED, TODO, BLOCKED, DONE or CANCELLED"}},
		{"empty status", with(func(in *ImportTaskInput) { in.Status = "" }), domain.ErrInvalid, nil},
		{"todo without description", todo("", "a"), domain.ErrInvalid, []string{"a description", "PROPOSED"}},
		{"todo without criteria", todo("d", ""), domain.ErrInvalid, []string{"acceptance criteria", "PROPOSED"}},
		{"todo without both", todo("", ""), domain.ErrInvalid, []string{"a description and acceptance criteria"}},
		{"blank title", with(func(in *ImportTaskInput) { in.Title = " " }), domain.ErrInvalid, nil},
		{"blank reason", with(func(in *ImportTaskInput) { in.Reason = " " }), domain.ErrInvalid, nil},
		{"negative position", with(func(in *ImportTaskInput) { in.Position = -1 }), domain.ErrInvalid, nil},
		{"other project", with(func(in *ImportTaskInput) { in.MilestoneID = foreignWorld.milestone.ID }), store.ErrNotFound, nil},
		{"missing milestone", with(func(in *ImportTaskInput) { in.MilestoneID = 9999 }), store.ErrNotFound, nil},
		{"archived", with(func(in *ImportTaskInput) { in.MilestoneID = archivedMs }), ErrArchived, nil},
	}
	for _, c := range cases {
		_, err := svc.ImportTask(ctx, c.in)
		if !errors.Is(err, c.is) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.is)
			continue
		}
		for _, m := range c.msg {
			if !strings.Contains(err.Error(), m) {
				t.Errorf("%s: err = %q, want it to contain %q", c.name, err, m)
			}
		}
	}
	for _, c := range []struct {
		project domain.Project
		ms      int64
	}{{project, ms}, {project, archivedMs}} {
		ts, err := st.ListTasks(ctx, store.TaskFilter{ProjectID: c.project.ID, MilestoneID: c.ms})
		mustCreate(t, err)
		for _, task := range ts {
			t.Errorf("milestone %d has task %+v", c.ms, task)
		}
	}
	if after, err := st.ListTasks(ctx, store.TaskFilter{ProjectID: foreign.ID, MilestoneID: foreignWorld.milestone.ID}); err != nil || len(after) != len(foreignBefore) {
		t.Errorf("other project's tasks = %d, %v; want %d", len(after), err, len(foreignBefore))
	}
}

func TestImportTaskPosition(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	_, ms := taskMilestone(t, svc)
	newTask(t, svc, TaskInput{MilestoneID: ms, Title: "Existing", Position: 4})

	last, err := svc.ImportTask(t.Context(), ImportTaskInput{MilestoneID: ms, Title: "Last", Status: domain.StatusDone, Reason: "r"})
	mustCreate(t, err)
	if last.Position != 5 {
		t.Errorf("appended position = %d, want 5", last.Position)
	}
	explicit, err := svc.ImportTask(t.Context(), ImportTaskInput{MilestoneID: ms, Title: "Explicit", Status: domain.StatusDone, Reason: "r", Position: 2})
	mustCreate(t, err)
	if explicit.Position != 2 {
		t.Errorf("explicit position = %d, want 2", explicit.Position)
	}
}

func TestImportTaskIndexes(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	iid := newInitiative(t, env.svc, "Init")
	ms := milestoneID(t, newMilestone(t, env.svc, MilestoneInput{InitiativeID: iid, Title: "M"}))
	in := ImportTaskInput{MilestoneID: ms, Title: "Indexed", Description: "Chunk me", AcceptanceCriteria: "Chunks exist", Status: domain.StatusTodo, Reason: "r"}

	v, err := env.svc.ImportTask(t.Context(), in)
	mustCreate(t, err)
	if v.IndexWarning != "" {
		t.Errorf("IndexWarning = %q", v.IndexWarning)
	}
	requireEmbedded(t, "task", chunksOf(t, env.st, domain.KindTask, idOf(t, domain.KindTask, v.ID)), iid)

	env.fake.FailWith(errEmbed)
	in.Title = "Unembedded"
	failed, err := env.svc.ImportTask(t.Context(), in)
	if err != nil {
		t.Fatalf("ImportTask with a failing embedder: %v", err)
	}
	if failed.IndexWarning == "" {
		t.Error("IndexWarning is empty after an embedding failure")
	}
	if _, err := env.svc.GetTask(t.Context(), idOf(t, domain.KindTask, failed.ID)); err != nil {
		t.Errorf("task not created: %v", err)
	}
}
