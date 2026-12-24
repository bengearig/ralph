package service

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func hashOf(c byte) string { return strings.Repeat(string(c), 40) }

type gitEnv struct {
	svc        *Service
	st         store.Store
	initiative int64
	milestone  int64
	task       int64
}

func newGitEnv(t *testing.T) gitEnv {
	t.Helper()
	svc, st, _ := taskSvc(t, 0)
	in, ms := taskMilestone(t, svc)
	return gitEnv{svc: svc, st: st, initiative: in, milestone: ms, task: readyTask(t, svc, ms, "Task")}
}

func (e gitEnv) archive(t *testing.T) {
	t.Helper()
	if _, err := e.svc.ArchiveInitiative(t.Context(), e.initiative, DocumentChoice{}); err != nil {
		t.Fatalf("ArchiveInitiative: %v", err)
	}
}

func (e gitEnv) finish(t *testing.T, id int64) {
	t.Helper()
	mustSet(t, e.svc, id, domain.StatusTodo, "")
	mustSet(t, e.svc, id, domain.StatusInProgress, "")
	mustSet(t, e.svc, id, domain.StatusDone, "")
}

func (e gitEnv) milestoneRecord(t *testing.T) domain.Milestone {
	t.Helper()
	m, err := e.st.GetMilestone(t.Context(), e.milestone)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (e gitEnv) taskRecord(t *testing.T, id int64) domain.Task {
	t.Helper()
	tk, err := e.st.GetTask(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestRecordMilestoneGit(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	before := e.milestoneRecord(t)

	g := domain.MilestoneGit{Branch: "ralph/M-1-m", BaseCommit: hashOf('a'), HeadCommit: hashOf('b')}
	if err := e.svc.RecordMilestoneGit(ctx, e.milestone, g); err != nil {
		t.Fatal(err)
	}
	v, err := e.svc.GetMilestone(ctx, e.milestone)
	if err != nil {
		t.Fatal(err)
	}
	if v.Branch != g.Branch || v.BaseCommit != g.BaseCommit || v.HeadCommit != g.HeadCommit {
		t.Errorf("view = %q %q %q", v.Branch, v.BaseCommit, v.HeadCommit)
	}
	if after := e.milestoneRecord(t); !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("updated_at changed from %v to %v", before.UpdatedAt, after.UpdatedAt)
	}

	for name, bad := range map[string]domain.MilestoneGit{
		"short base":      {Branch: "b", BaseCommit: "abc1234"},
		"upper-case base": {Branch: "b", BaseCommit: strings.Repeat("A", 40)},
		"39-char head":    {Branch: "b", HeadCommit: strings.Repeat("a", 39)},
		"blank branch":    {Branch: "  ", BaseCommit: hashOf('a')},
		"no branch head":  {HeadCommit: hashOf('a')},
	} {
		if err := e.svc.RecordMilestoneGit(ctx, e.milestone, bad); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	if got := e.milestoneRecord(t).Git; got != g {
		t.Errorf("refused records changed the state to %+v", got)
	}

	if err := e.svc.RecordMilestoneGit(ctx, e.milestone, domain.MilestoneGit{}); err != nil {
		t.Fatal(err)
	}
	if got := e.milestoneRecord(t).Git; got != (domain.MilestoneGit{}) {
		t.Errorf("empty record left %+v", got)
	}

	st, a, b := twoWorlds(t)
	svcA := newService(t, st, a.project.ID)
	if err := svcA.RecordMilestoneGit(ctx, b.milestone.ID, g); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project: err = %v, want ErrNotFound", err)
	}

	e.archive(t)
	if err := e.svc.RecordMilestoneGit(ctx, e.milestone, g); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: err = %v, want ErrArchived", err)
	}
}

func TestRecordInitiativeGit(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	record := func() domain.Initiative {
		t.Helper()
		i, err := e.st.GetInitiative(ctx, e.initiative)
		if err != nil {
			t.Fatal(err)
		}
		return i
	}
	before := record()

	g := domain.InitiativeGit{Branch: "ralph/initiative/i", BaseCommit: hashOf('a')}
	if err := e.svc.RecordInitiativeGit(ctx, e.initiative, g); err != nil {
		t.Fatal(err)
	}
	v, err := e.svc.GetInitiative(ctx, e.initiative)
	if err != nil {
		t.Fatal(err)
	}
	if v.Branch != g.Branch {
		t.Errorf("view branch = %q", v.Branch)
	}
	if after := record(); !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("updated_at changed from %v to %v", before.UpdatedAt, after.UpdatedAt)
	}

	for name, bad := range map[string]domain.InitiativeGit{
		"short base":      {Branch: "b", BaseCommit: "abc1234"},
		"upper-case base": {Branch: "b", BaseCommit: strings.Repeat("A", 40)},
		"branch alone":    {Branch: "b"},
		"base alone":      {BaseCommit: hashOf('a')},
		"blank branch":    {Branch: "  ", BaseCommit: hashOf('a')},
	} {
		if err := e.svc.RecordInitiativeGit(ctx, e.initiative, bad); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	if got := record().Git; got != g {
		t.Errorf("refused records changed the state to %+v", got)
	}

	long := domain.InitiativeGit{Branch: g.Branch, BaseCommit: strings.Repeat("b", 64)}
	if err := e.svc.RecordInitiativeGit(ctx, e.initiative, long); err != nil {
		t.Errorf("64-character base: %v", err)
	}
	if err := e.svc.ClearInitiativeGit(ctx, e.initiative); err != nil {
		t.Fatal(err)
	}
	if got := record().Git; got != (domain.InitiativeGit{}) {
		t.Errorf("clearing left %+v", got)
	}

	st, a, b := twoWorlds(t)
	svcA := newService(t, st, a.project.ID)
	if err := svcA.RecordInitiativeGit(ctx, b.milestone.InitiativeID, g); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project: err = %v, want ErrNotFound", err)
	}

	e.archive(t)
	if err := e.svc.RecordInitiativeGit(ctx, e.initiative, g); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: err = %v, want ErrArchived", err)
	}
	if err := e.svc.ClearInitiativeGit(ctx, e.initiative); !errors.Is(err, ErrArchived) {
		t.Errorf("clearing an archived one: err = %v, want ErrArchived", err)
	}
}

func TestRecordMilestoneHead(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()

	if err := e.svc.RecordMilestoneHead(ctx, e.milestone, hashOf('c')); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("no branch: err = %v, want ErrInvalid", err)
	}
	if err := e.svc.RecordMilestoneHead(ctx, e.milestone, ""); err != nil {
		t.Errorf("empty head without a branch: %v", err)
	}

	g := domain.MilestoneGit{Branch: "ralph/M-1-m", BaseCommit: hashOf('a'), HeadCommit: hashOf('b')}
	if err := e.svc.RecordMilestoneGit(ctx, e.milestone, g); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RecordMilestoneHead(ctx, e.milestone, hashOf('c')); err != nil {
		t.Fatal(err)
	}
	want := domain.MilestoneGit{Branch: g.Branch, BaseCommit: g.BaseCommit, HeadCommit: hashOf('c')}
	if got := e.milestoneRecord(t).Git; got != want {
		t.Errorf("after replacing head: %+v, want %+v", got, want)
	}
	if err := e.svc.RecordMilestoneHead(ctx, e.milestone, "abc"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("short head: err = %v, want ErrInvalid", err)
	}
	if err := e.svc.RecordMilestoneHead(ctx, e.milestone, ""); err != nil {
		t.Fatal(err)
	}
	want.HeadCommit = ""
	if got := e.milestoneRecord(t).Git; got != want {
		t.Errorf("after clearing head: %+v, want %+v", got, want)
	}

	e.archive(t)
	if err := e.svc.RecordMilestoneHead(ctx, e.milestone, hashOf('d')); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: err = %v, want ErrArchived", err)
	}
}

func TestRecordTaskCommit(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	before := e.taskRecord(t, e.task)

	if err := e.svc.RecordTaskCommit(ctx, e.task, hashOf('e')); err != nil {
		t.Fatal(err)
	}
	v, err := e.svc.GetTask(ctx, e.task)
	if err != nil {
		t.Fatal(err)
	}
	if v.Commit != hashOf('e') {
		t.Errorf("commit = %q", v.Commit)
	}
	if after := e.taskRecord(t, e.task); !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("updated_at changed from %v to %v", before.UpdatedAt, after.UpdatedAt)
	}

	for name, bad := range map[string]string{
		"short":      "abc1234",
		"upper-case": strings.Repeat("A", 40),
		"39 chars":   strings.Repeat("a", 39),
	} {
		if err := e.svc.RecordTaskCommit(ctx, e.task, bad); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	if got := e.taskRecord(t, e.task).Commit; got != hashOf('e') {
		t.Errorf("refused hashes changed the commit to %q", got)
	}

	if err := e.svc.RecordTaskCommit(ctx, e.task, ""); err != nil {
		t.Fatal(err)
	}
	if got := e.taskRecord(t, e.task).Commit; got != "" {
		t.Errorf("empty hash left %q", got)
	}

	st, a, b := twoWorlds(t)
	svcA := newService(t, st, a.project.ID)
	if err := svcA.RecordTaskCommit(ctx, b.task.ID, hashOf('e')); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project: err = %v, want ErrNotFound", err)
	}

	e.archive(t)
	if err := e.svc.RecordTaskCommit(ctx, e.task, hashOf('e')); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: err = %v, want ErrArchived", err)
	}
}

func TestUpdatesNeverWriteGitRecords(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	g := domain.MilestoneGit{Branch: "ralph/M-1-m", BaseCommit: hashOf('a'), HeadCommit: hashOf('b')}
	if err := e.svc.RecordMilestoneGit(ctx, e.milestone, g); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RecordTaskCommit(ctx, e.task, hashOf('c')); err != nil {
		t.Fatal(err)
	}

	title, pos := "Renamed", 3
	if _, err := e.svc.UpdateMilestone(ctx, e.milestone, MilestonePatch{Title: &title, Description: &title, Position: &pos}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateTask(ctx, e.task, TaskPatch{Title: &title, Description: &title, Position: &pos}); err != nil {
		t.Fatal(err)
	}
	if got := e.milestoneRecord(t).Git; got != g {
		t.Errorf("UpdateMilestone changed the git record to %+v", got)
	}
	if got := e.taskRecord(t, e.task).Commit; got != hashOf('c') {
		t.Errorf("UpdateTask changed the commit to %q", got)
	}
	mustSet(t, e.svc, e.task, domain.StatusTodo, "")
	if got := e.taskRecord(t, e.task).Commit; got != hashOf('c') {
		t.Errorf("SetTaskStatus changed the commit to %q", got)
	}
}

func TestReopenTask(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()

	e.finish(t, e.task)
	if err := e.svc.RecordTaskCommit(ctx, e.task, hashOf('c')); err != nil {
		t.Fatal(err)
	}
	tk := e.taskRecord(t, e.task)
	tk.FailureCount = 2
	tk.BlockedReason = "stale"
	if err := e.st.UpdateTask(ctx, &tk); err != nil {
		t.Fatal(err)
	}
	notesBefore := len(mustGetTask(t, e.svc, e.task).Notes)

	if _, err := e.svc.ReopenTask(ctx, e.task, "  "); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("blank reason: err = %v, want ErrInvalid", err)
	}
	if got := e.taskRecord(t, e.task); got.Status != domain.StatusDone || got.Commit != hashOf('c') {
		t.Errorf("blank reason changed the task: %+v", got)
	}

	v, err := e.svc.ReopenTask(ctx, e.task, " commit lost ")
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != "TODO" || v.FailureCount != 0 || v.Commit != "" || v.BlockedReason != "" {
		t.Errorf("view = %+v", v)
	}
	if len(v.Notes) != notesBefore+1 {
		t.Fatalf("notes = %d, want %d", len(v.Notes), notesBefore+1)
	}
	if n := v.Notes[len(v.Notes)-1]; n.Kind != string(domain.NoteGeneral) || n.Body != "Reopened by reconcile: commit lost" {
		t.Errorf("note = %+v", n)
	}
	got := e.taskRecord(t, e.task)
	if got.Status != domain.StatusTodo || got.FailureCount != 0 || got.Commit != "" || got.BlockedReason != "" {
		t.Errorf("stored task = %+v", got)
	}
}

func TestReopenTaskRepeated(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	e.finish(t, e.task)
	first, err := e.svc.ReopenTask(ctx, e.task, "lost")
	if err != nil {
		t.Fatal(err)
	}
	events := len(eventsOf(t, e.st, e.svc.projectID))
	again, err := e.svc.ReopenTask(ctx, e.task, " lost ")
	if err != nil || !reflect.DeepEqual(again, first) {
		t.Errorf("repeat = %+v, %v; want %+v", again, err, first)
	}
	if got := len(eventsOf(t, e.st, e.svc.projectID)); got != events {
		t.Errorf("repeat recorded %d events", got-events)
	}

	mustSet(t, e.svc, e.task, domain.StatusInProgress, "")
	mustSet(t, e.svc, e.task, domain.StatusTodo, "")
	if _, err := e.svc.ReopenTask(ctx, e.task, "lost"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("after a failed iteration: err = %v, want ErrInvalid", err)
	}
}

func mustGetTask(t *testing.T, svc *Service, id int64) TaskView {
	t.Helper()
	v, err := svc.GetTask(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestReopenTaskRefusals(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()

	statuses := map[domain.Status]int64{domain.StatusProposed: 0}
	_, statuses[domain.StatusProposed] = newTask(t, e.svc, TaskInput{MilestoneID: e.milestone, Title: "P"})
	statuses[domain.StatusTodo] = readyTask(t, e.svc, e.milestone, "T")
	mustSet(t, e.svc, statuses[domain.StatusTodo], domain.StatusTodo, "")
	statuses[domain.StatusInProgress] = readyTask(t, e.svc, e.milestone, "I")
	mustSet(t, e.svc, statuses[domain.StatusInProgress], domain.StatusTodo, "")
	mustSet(t, e.svc, statuses[domain.StatusInProgress], domain.StatusInProgress, "")
	statuses[domain.StatusBlocked] = readyTask(t, e.svc, e.milestone, "B")
	mustSet(t, e.svc, statuses[domain.StatusBlocked], domain.StatusTodo, "")
	mustSet(t, e.svc, statuses[domain.StatusBlocked], domain.StatusInProgress, "")
	mustSet(t, e.svc, statuses[domain.StatusBlocked], domain.StatusBlocked, "waiting")
	statuses[domain.StatusCancelled] = readyTask(t, e.svc, e.milestone, "C")
	mustSet(t, e.svc, statuses[domain.StatusCancelled], domain.StatusCancelled, "dropped")

	for status, id := range statuses {
		before := mustGetTask(t, e.svc, id)
		_, err := e.svc.ReopenTask(ctx, id, "why")
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), string(status)) {
			t.Errorf("%s: err = %v, want ErrInvalid naming the status", status, err)
		}
		if after := mustGetTask(t, e.svc, id); after.Status != before.Status || len(after.Notes) != len(before.Notes) {
			t.Errorf("%s: refusal changed the task: %+v", status, after)
		}
	}

	st, a, b := twoWorlds(t)
	svcA := newService(t, st, a.project.ID)
	if _, err := svcA.ReopenTask(ctx, b.task.ID, "why"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project: err = %v, want ErrNotFound", err)
	}

	done := readyTask(t, e.svc, e.milestone, "D")
	e.finish(t, done)
	e.archive(t)
	if _, err := e.svc.ReopenTask(ctx, done, "why"); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: err = %v, want ErrArchived", err)
	}
	if got := e.taskRecord(t, done).Status; got != domain.StatusDone {
		t.Errorf("archived refusal changed the status to %s", got)
	}
}

func TestDoneStaysTerminalForStatusChanges(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	e.finish(t, e.task)
	if _, err := e.svc.SetTaskStatus(t.Context(), e.task, domain.StatusTodo, "again"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("DONE to TODO: err = %v, want ErrInvalid", err)
	}
	if got := e.taskRecord(t, e.task).Status; got != domain.StatusDone {
		t.Errorf("status = %s", got)
	}
}

type resolutionEnv struct {
	gitEnv
	other    int64
	recorded domain.MilestoneGit
}

// newResolutionEnv records a milestone whose two tasks are DONE with commits.
func newResolutionEnv(t *testing.T) resolutionEnv {
	t.Helper()
	e := resolutionEnv{gitEnv: newGitEnv(t), recorded: domain.MilestoneGit{Branch: "ralph/m", BaseCommit: hashOf('a'), HeadCommit: hashOf('b')}}
	e.other = readyTask(t, e.svc, e.milestone, "Other")
	ctx := t.Context()
	for _, id := range []int64{e.task, e.other} {
		e.finish(t, id)
		mustCreate(t, e.svc.RecordTaskCommit(ctx, id, hashOf('c')))
	}
	mustCreate(t, e.svc.RecordMilestoneGit(ctx, e.milestone, e.recorded))
	return e
}

type resolutionState struct {
	git    domain.MilestoneGit
	tasks  []TaskView
	events int
}

func (e resolutionEnv) state(t *testing.T) resolutionState {
	t.Helper()
	s := resolutionState{git: e.milestoneRecord(t).Git, events: len(eventsOf(t, e.st, e.svc.projectID))}
	for _, id := range []int64{e.task, e.other} {
		v, err := e.svc.GetTask(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		s.tasks = append(s.tasks, v)
	}
	return s
}

func (e resolutionEnv) refused(t *testing.T, name string, milestone int64, r DriftResolution, want error, contains string) {
	t.Helper()
	before := e.state(t)
	err := e.svc.ApplyDriftResolution(t.Context(), milestone, r)
	if !errors.Is(err, want) || !strings.Contains(err.Error(), contains) {
		t.Errorf("%s: err = %v, want %v containing %q", name, err, want, contains)
	}
	if after := e.state(t); !reflect.DeepEqual(before, after) {
		t.Errorf("%s: changed records:\nbefore %+v\nafter  %+v", name, before, after)
	}
}

// full is a resolution that reopens one task and records the other's commit.
func (e resolutionEnv) full() DriftResolution {
	return DriftResolution{
		Expected: e.recorded,
		Record:   &domain.MilestoneGit{Branch: "other", BaseCommit: hashOf('d'), HeadCommit: hashOf('e')},
		Reopen:   []int64{e.task},
		Reason:   "lost",
		Commits:  []DriftCommit{{TaskID: e.other, Commit: hashOf('f'), Note: "moved"}},
	}
}

func TestApplyDriftResolution(t *testing.T) {
	t.Parallel()
	e := newResolutionEnv(t)
	r := e.full()
	before := e.state(t)
	if err := e.svc.ApplyDriftResolution(t.Context(), e.milestone, r); err != nil {
		t.Fatal(err)
	}
	got := e.state(t)
	if got.git != *r.Record {
		t.Errorf("record = %+v, want %+v", got.git, *r.Record)
	}
	reopened, kept := got.tasks[0], got.tasks[1]
	if reopened.Status != string(domain.StatusTodo) || reopened.Commit != "" ||
		reopened.Notes[len(reopened.Notes)-1].Body != "Reopened by reconcile: lost" {
		t.Errorf("reopened task = %+v", reopened)
	}
	if kept.Status != string(domain.StatusDone) || kept.Commit != hashOf('f') || kept.Notes[len(kept.Notes)-1].Body != "moved" {
		t.Errorf("kept task = %+v", kept)
	}
	if got.events <= before.events {
		t.Errorf("no event recorded for the reopen")
	}

	e.refused(t, "applied twice", e.milestone, r, store.ErrConflict, "changed since")

	clearing := DriftResolution{Expected: got.git, Commits: []DriftCommit{{TaskID: e.other}}}
	if err := e.svc.ApplyDriftResolution(t.Context(), e.milestone, clearing); err != nil {
		t.Fatal(err)
	}
	after := e.state(t)
	if after.git != got.git || after.tasks[1].Commit != "" || len(after.tasks[1].Notes) != len(kept.Notes) {
		t.Errorf("record = %+v, task = %+v; want the record kept and only the commit cleared", after.git, after.tasks[1])
	}
}

func TestApplyDriftResolutionIsAtomic(t *testing.T) {
	t.Parallel()
	e := newResolutionEnv(t)

	r := e.full()
	r.Commits = append(r.Commits, DriftCommit{TaskID: e.other, Commit: "short"})
	e.refused(t, "bad commit", e.milestone, r, domain.ErrInvalid, "recording T-")

	r = e.full()
	r.Record = &domain.MilestoneGit{HeadCommit: hashOf('e')}
	e.refused(t, "bad record", e.milestone, r, domain.ErrInvalid, "need a branch")

	r = e.full()
	r.Reopen = append(r.Reopen, readyTask(t, e.svc, e.milestone, "Unfinished"))
	e.refused(t, "unfinished reopened", e.milestone, r, domain.ErrInvalid, "only a DONE task")

	r = e.full()
	r.Reason = " "
	e.refused(t, "no reason", e.milestone, r, domain.ErrInvalid, "reason")
}

func TestApplyDriftResolutionStale(t *testing.T) {
	t.Parallel()
	e := newResolutionEnv(t)
	for name, change := range map[string]func(*domain.MilestoneGit){
		"branch": func(g *domain.MilestoneGit) { g.Branch = "elsewhere" },
		"base":   func(g *domain.MilestoneGit) { g.BaseCommit = hashOf('9') },
		"head":   func(g *domain.MilestoneGit) { g.HeadCommit = "" },
	} {
		r := e.full()
		change(&r.Expected)
		e.refused(t, name, e.milestone, r, store.ErrConflict, "M-")
	}
}

func TestApplyDriftResolutionForeign(t *testing.T) {
	t.Parallel()
	e := newResolutionEnv(t)
	ctx := t.Context()
	other, err := e.svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: e.initiative, Title: "Elsewhere"})
	if err != nil {
		t.Fatal(err)
	}
	foreign := readyTask(t, e.svc, idOf(t, domain.KindMilestone, other.ID), "Foreign")
	e.finish(t, foreign)
	belongs := domain.FormatID(domain.KindTask, foreign) + " belongs to " + other.ID

	for name, tc := range map[string]struct {
		id       int64
		want     error
		contains string
	}{
		"other milestone": {foreign, domain.ErrInvalid, belongs},
		"unknown":         {999, store.ErrNotFound, "999"},
	} {
		r := e.full()
		r.Reopen = append(r.Reopen, tc.id)
		e.refused(t, name+" reopened", e.milestone, r, tc.want, tc.contains)
		r = e.full()
		r.Commits = append(r.Commits, DriftCommit{TaskID: tc.id})
		e.refused(t, name+" committed", e.milestone, r, tc.want, tc.contains)
	}

	st, a, b := twoWorlds(t)
	svcA := newService(t, st, a.project.ID)
	err = svcA.ApplyDriftResolution(ctx, a.milestone.ID, DriftResolution{Commits: []DriftCommit{{TaskID: b.task.ID, Commit: hashOf('a')}}})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project's task: err = %v, want ErrNotFound", err)
	}
	if err := svcA.ApplyDriftResolution(ctx, b.milestone.ID, DriftResolution{}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project's milestone: err = %v, want ErrNotFound", err)
	}
}

func TestApplyDriftResolutionOneOff(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	v, err := e.svc.CreateOneOff(ctx, OneOffInput{Title: "Fix", Description: "d", AcceptanceCriteria: "c"})
	if err != nil {
		t.Fatal(err)
	}
	id := idOf(t, domain.KindTask, v.ID)
	hidden := e.taskRecord(t, id).MilestoneID
	g := domain.MilestoneGit{Branch: "ralph/fix", BaseCommit: hashOf('a'), HeadCommit: hashOf('b')}
	err = e.svc.ApplyDriftResolution(ctx, hidden, DriftResolution{Record: &g, Commits: []DriftCommit{{TaskID: id, Commit: hashOf('b')}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.taskRecord(t, id).Commit; got != hashOf('b') {
		t.Errorf("commit = %q", got)
	}
	err = e.svc.ApplyDriftResolution(ctx, hidden, DriftResolution{Expected: g, Commits: []DriftCommit{{TaskID: e.task}}})
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "not "+v.ID) {
		t.Errorf("foreign task: err = %v, want ErrInvalid naming %s", err, v.ID)
	}
}

func TestApplyDriftResolutionArchived(t *testing.T) {
	t.Parallel()
	e := newResolutionEnv(t)
	e.archive(t)
	e.refused(t, "archived", e.milestone, e.full(), ErrArchived, "archived")
}
