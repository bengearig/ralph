package plansync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// pair is two stores sharing a plan directory: the fixture that writes it and a
// clone rebuilt from it, whose display IDs are the same.
type pair struct {
	there *fixture
	here  *target
	svc   *service.Service
	dir   string
}

func newPair(t *testing.T) *pair {
	t.Helper()
	f, dir := exported(t)
	g := newTarget(t)
	g.mustRebuild(t, dir)
	return &pair{there: f, here: g, dir: dir, svc: must(service.New(g.st, service.Options{ProjectID: g.projectID}))}
}

// publish exports what was changed there.
func (p *pair) publish(t *testing.T) {
	t.Helper()
	if r := p.there.export(t, p.dir, ExportOptions{}); r.Refused {
		t.Fatalf("export refused: %v", r.Unimported)
	}
}

func (p *pair) run(t *testing.T, opts ImportOptions) (ImportReport, error) {
	t.Helper()
	return Import(t.Context(), p.here.st, p.svc, p.here.projectID, p.dir, opts)
}

func (p *pair) pull(t *testing.T, opts ImportOptions) ImportReport {
	t.Helper()
	r, err := p.run(t, opts)
	ok(t, err)
	return r
}

func (p *pair) task(t *testing.T, id int64) domain.Task {
	t.Helper()
	return must(p.here.st.GetTask(t.Context(), id))
}

func (p *pair) base(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, r := range must(p.here.st.ListSyncBase(t.Context(), p.here.projectID)) {
		out[r.Kind+"/"+r.Key] = r.Content
	}
	return out
}

func (p *pair) status(t *testing.T) StatusReport {
	t.Helper()
	return must(Status(t.Context(), p.here.st, p.here.projectID, p.dir))
}

// publishHere exports the clone without force.
func (p *pair) publishHere(t *testing.T) {
	t.Helper()
	r := must(Export(t.Context(), p.here.st, p.here.projectID, p.dir, ExportOptions{}))
	if r.Refused {
		t.Fatalf("export refused: %v", r.Unimported)
	}
}

func (p *pair) events(t *testing.T) []string {
	t.Helper()
	return eventsAt(t, p.here.path)
}

func eventsAt(t *testing.T, path string) []string {
	t.Helper()
	db := must(sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)"))
	defer func() { _ = db.Close() }()
	rows := must(db.QueryContext(t.Context(), "SELECT type FROM events ORDER BY id"))
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var typ string
		ok(t, rows.Scan(&typ))
		out = append(out, typ)
	}
	ok(t, rows.Err())
	return out
}

func rename(t *testing.T, svc *service.Service, id int64, title string) {
	t.Helper()
	must(svc.UpdateTask(t.Context(), id, service.TaskPatch{Title: &title}))
}

func describe(t *testing.T, svc *service.Service, id int64, text string) {
	t.Helper()
	must(svc.UpdateTask(t.Context(), id, service.TaskPatch{Description: &text}))
}

func conflictsOf(r ImportReport) []string {
	var out []string
	for _, c := range r.normalized().Conflicts {
		out = append(out, string(c.Kind)+" "+c.Ref+" "+string(c.Reason))
	}
	return out
}

func wantConflicts(t *testing.T, r ImportReport, want ...string) {
	t.Helper()
	if got := conflictsOf(r); !slices.Equal(got, want) {
		t.Errorf("conflicts = %q, want %q", got, want)
	}
}

func wantClean(t *testing.T, r ImportReport) {
	t.Helper()
	if len(r.Changes) != 0 || len(r.Conflicts) != 0 || len(r.Notes) != 0 {
		t.Errorf("report = %+v", r)
	}
}

func ref(kind domain.Kind, id int64) string { return domain.FormatID(kind, id) }

func TestImportAddsUpdatesDeletes(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	ctx := t.Context()
	f := p.there
	rename(t, f.svc, f.taskB, "Task B renamed")
	added := must(f.svc.CreateTask(ctx, service.TaskInput{MilestoneID: f.second, Title: "Task D"}))
	must(f.svc.DeleteTask(ctx, f.taskC, true))
	p.publish(t)

	r := p.pull(t, ImportOptions{})
	if a, u, d, c := r.Counts(); a != 1 || u != 1 || d != 1 || c != 0 {
		t.Fatalf("counts = %d %d %d %d: %+v", a, u, d, c, r)
	}
	if r.Unchanged == 0 {
		t.Error("nothing unchanged")
	}
	for _, c := range r.Changes {
		if c.Ref == "" || c.Title == "" {
			t.Errorf("change = %+v", c)
		}
	}
	if got := p.task(t, f.taskB).Title; got != "Task B renamed" {
		t.Errorf("title = %q", got)
	}
	if got := p.task(t, idOf(domain.KindTask, added.ID)).Title; got != "Task D" {
		t.Errorf("added title = %q", got)
	}
	if _, err := p.here.st.GetTask(ctx, f.taskC); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleted task err = %v", err)
	}
	events := p.events(t)
	for _, want := range []string{"task.created", "task.updated", "task.deleted"} {
		if !slices.Contains(events, want) {
			t.Errorf("events lack %s: %v", want, events)
		}
	}
	if s := p.status(t); s.ToImport != 0 || s.Diverged != 0 || s.ToExport != 0 {
		t.Errorf("status = %+v", s)
	}
}

func TestImportNoChangeIsIdempotent(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	r := p.pull(t, ImportOptions{})
	wantClean(t, r)
	if len(p.events(t)) != 0 || r.Unchanged == 0 {
		t.Errorf("events = %v, unchanged = %d", p.events(t), r.Unchanged)
	}

	rename(t, p.there.svc, p.there.taskB, "Theirs")
	p.publish(t)
	p.pull(t, ImportOptions{})
	events, base := p.events(t), p.base(t)
	wantClean(t, p.pull(t, ImportOptions{}))
	if !slices.Equal(events, p.events(t)) || !mapsEqual(base, p.base(t)) {
		t.Error("the second import wrote")
	}
}

func TestImportLocalOnlyChangeKept(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	rename(t, p.svc, p.there.taskB, "Ours")
	added := must(p.svc.CreateTask(t.Context(), service.TaskInput{MilestoneID: p.there.second, Title: "Only here"}))
	base := p.base(t)

	wantClean(t, p.pull(t, ImportOptions{}))
	if p.task(t, p.there.taskB).Title != "Ours" || p.task(t, idOf(domain.KindTask, added.ID)).Title != "Only here" {
		t.Error("the local changes were not kept")
	}
	if !mapsEqual(base, p.base(t)) {
		t.Error("the base changed")
	}
	if s := p.status(t); s.ToExport != 2 || s.ToImport != 0 || s.Diverged != 0 {
		t.Errorf("status = %+v", s)
	}
}

// conflicted returns a pair where both sides renamed task B, and the other
// changed its description too.
func conflicted(t *testing.T) (*pair, string) {
	t.Helper()
	p := newPair(t)
	rename(t, p.there.svc, p.there.taskB, "Theirs")
	describe(t, p.there.svc, p.there.taskB, "Their description")
	rename(t, p.svc, p.there.taskB, "Ours")
	p.publish(t)
	return p, "task/" + p.there.stable(t, domain.KindTask, p.there.taskB)
}

func TestImportBothChangedConflict(t *testing.T) {
	t.Parallel()
	p, key := conflicted(t)
	base := p.base(t)[key]

	r := p.pull(t, ImportOptions{})
	wantConflicts(t, r, "task "+ref(domain.KindTask, p.there.taskB)+" both_changed")
	want := []FieldConflict{{Field: "title", Local: "Ours", Incoming: "Theirs"}}
	if len(r.Conflicts) != 1 || !slices.Equal(r.Conflicts[0].Fields, want) {
		t.Errorf("conflicts = %+v", r.Conflicts)
	}
	if task := p.task(t, p.there.taskB); task.Title != "Ours" || task.Description != "Their description" {
		t.Errorf("task = %+v", task)
	}
	if p.base(t)[key] != base {
		t.Error("the base of the conflicted task advanced")
	}
	wantConflicts(t, p.pull(t, ImportOptions{}), conflictsOf(r)...)
}

func TestImportTakeTheirs(t *testing.T) {
	t.Parallel()
	p, key := conflicted(t)
	id := ref(domain.KindTask, p.there.taskB)

	r := p.pull(t, ImportOptions{TakeTheirs: []string{strings.ToLower(id)}})
	wantConflicts(t, r)
	if task := p.task(t, p.there.taskB); task.Title != "Theirs" || task.Description != "Their description" {
		t.Errorf("task = %+v", task)
	}
	if p.base(t)[key] != readFile(t, p.dir, taskPath(p.there, t, p.there.taskB)) {
		t.Error("the base is not the incoming text")
	}
	wantClean(t, p.pull(t, ImportOptions{}))
	if !p.status(t).InSync {
		t.Errorf("status = %+v", p.status(t))
	}
}

func TestImportTakeOurs(t *testing.T) {
	t.Parallel()
	p, key := conflicted(t)
	path := taskPath(p.there, t, p.there.taskB)
	incoming := readFile(t, p.dir, path)

	r := p.pull(t, ImportOptions{TakeOurs: []string{ref(domain.KindTask, p.there.taskB)}})
	wantConflicts(t, r)
	if task := p.task(t, p.there.taskB); task.Title != "Ours" || task.Description != "Their description" {
		t.Errorf("task = %+v", task)
	}
	if p.base(t)[key] != incoming || readFile(t, p.dir, path) != incoming {
		t.Error("the base or the file is not the incoming text")
	}
	if s := p.status(t); s.ToExport != 1 || s.ToImport != 0 || s.Diverged != 0 {
		t.Errorf("status = %+v", s)
	}
	p.publishHere(t)
	if got := readFile(t, p.dir, path); !strings.Contains(got, "title: Ours") {
		t.Errorf("exported file = %s", got)
	}
	wantClean(t, p.pull(t, ImportOptions{}))
}

func TestImportTakeOursOfDelete(t *testing.T) {
	t.Parallel()
	t.Run("removed there, edited here", func(t *testing.T) {
		t.Parallel()
		p := newPair(t)
		id := p.there.taskA
		path := taskPath(p.there, t, id)
		must(p.there.svc.DeleteTask(t.Context(), id, true))
		rename(t, p.svc, id, "Ours")
		p.publish(t)

		r := p.pull(t, ImportOptions{})
		wantConflicts(t, r, "task "+ref(domain.KindTask, id)+" deleted_there_changed_here")
		if notes := must(p.here.st.ListTaskNotes(t.Context(), id)); len(notes) != 2 {
			t.Errorf("%d notes while the delete is in conflict", len(notes))
		}

		wantConflicts(t, p.pull(t, ImportOptions{TakeOurs: []string{ref(domain.KindTask, id)}}))
		if notes := must(p.here.st.ListTaskNotes(t.Context(), id)); len(notes) != 2 {
			t.Errorf("%d notes after taking ours", len(notes))
		}
		p.publishHere(t)
		if !strings.Contains(readFile(t, p.dir, path), "title: Ours") {
			t.Error("the task was not exported again")
		}
		if got := len(must(planfile.ReadDir(p.dir))); got == 0 || !p.status(t).InSync {
			t.Errorf("status = %+v", p.status(t))
		}
		wantClean(t, p.pull(t, ImportOptions{}))
	})
	t.Run("deleted here, edited there", func(t *testing.T) {
		t.Parallel()
		p := newPair(t)
		id := p.there.taskC
		path := taskPath(p.there, t, id)
		must(p.svc.DeleteTask(t.Context(), id, true))
		rename(t, p.there.svc, id, "Theirs")
		p.publish(t)

		wantConflicts(t, p.pull(t, ImportOptions{}), "task  deleted_here_changed_there")
		wantConflicts(t, p.pull(t, ImportOptions{All: TakeOurs}))
		p.publishHere(t)
		if _, err := os.Stat(filepath.Join(p.dir, path)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the file was not removed: %v", err)
		}
		wantClean(t, p.pull(t, ImportOptions{}))
	})
}

func TestImportBaseIsIncomingText(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	id := p.there.taskB
	describe(t, p.there.svc, id, "Theirs")
	rename(t, p.svc, id, "Ours")
	p.publish(t)

	wantConflicts(t, p.pull(t, ImportOptions{}))
	if task := p.task(t, id); task.Title != "Ours" || task.Description != "Theirs" {
		t.Errorf("task = %+v", task)
	}
	if s := p.status(t); s.ToExport != 1 || s.ToImport != 0 || s.Diverged != 0 {
		t.Errorf("status = %+v", s)
	}
	p.publishHere(t)
}

func TestImportTakeNotInConflictIsAnError(t *testing.T) {
	t.Parallel()
	p, _ := conflicted(t)
	rename(t, p.there.svc, p.there.taskC, "Incoming only")
	p.publish(t)
	hidden := must(p.here.st.GetMilestone(t.Context(), p.task(t, p.there.oneOff).MilestoneID))
	base := p.base(t)

	conflict := ref(domain.KindTask, p.there.taskB)
	for name, tc := range map[string]struct {
		opts ImportOptions
		want error
	}{
		"not in conflict": {ImportOptions{TakeTheirs: []string{conflict, ref(domain.KindTask, p.there.taskC)}}, domain.ErrInvalid},
		"unknown":         {ImportOptions{TakeOurs: []string{"T-999"}}, store.ErrNotFound},
		"hidden":          {ImportOptions{TakeOurs: []string{ref(domain.KindMilestone, hidden.ID)}}, store.ErrNotFound},
		"empty":           {ImportOptions{TakeOurs: []string{""}}, store.ErrNotFound},
		"both sides":      {ImportOptions{TakeOurs: []string{conflict}, TakeTheirs: []string{conflict}}, domain.ErrInvalid},
		"unknown side":    {ImportOptions{All: "mine"}, domain.ErrInvalid},
	} {
		if _, err := p.run(t, tc.opts); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
	if len(p.events(t)) != 1 || !mapsEqual(base, p.base(t)) || p.task(t, p.there.taskC).Title != "Task C" {
		t.Errorf("something was written: events = %v", p.events(t))
	}
}

func TestImportAllTheirs(t *testing.T) {
	t.Parallel()
	p, _ := conflicted(t)
	rename(t, p.there.svc, p.there.taskC, "Theirs C")
	rename(t, p.svc, p.there.taskC, "Ours C")
	p.publish(t)

	wantConflicts(t, p.pull(t, ImportOptions{All: TakeTheirs}))
	if p.task(t, p.there.taskB).Title != "Theirs" || p.task(t, p.there.taskC).Title != "Theirs C" {
		t.Error("theirs was not taken")
	}
	if !p.status(t).InSync {
		t.Errorf("status = %+v", p.status(t))
	}
}

func TestImportDeleteRefusedByGuard(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	must(f.svc.SetTaskStatus(ctx, f.taskA, domain.StatusInProgress, ""))
	dir := filepath.Join(t.TempDir(), "plan")
	f.export(t, dir, ExportOptions{})
	g := newTarget(t)
	g.mustRebuild(t, dir)
	p := &pair{there: f, here: g, dir: dir, svc: must(service.New(g.st, service.Options{ProjectID: g.projectID}))}
	key := "task/" + f.stable(t, domain.KindTask, f.taskA)
	must(f.svc.DeleteTask(ctx, f.taskA, true))
	p.publish(t)
	base := p.base(t)[key]
	id := ref(domain.KindTask, f.taskA)

	for _, opts := range []ImportOptions{{}, {TakeTheirs: []string{id}}} {
		r := p.pull(t, opts)
		if !slices.Contains(conflictsOf(r), "task "+id+" delete_refused") {
			t.Fatalf("conflicts = %q", conflictsOf(r))
		}
		if p.task(t, f.taskA).Status != domain.StatusInProgress || p.base(t)[key] != base {
			t.Error("the refused task or its base changed")
		}
	}

	wantConflicts(t, p.pull(t, ImportOptions{TakeOurs: []string{id}}))
	if len(must(p.here.st.ListTaskNotes(ctx, f.taskA))) != 2 {
		t.Error("the notes of the kept task were deleted")
	}
	p.publishHere(t)
	wantClean(t, p.pull(t, ImportOptions{}))
}

func TestImportUnboundRepository(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	ctx := t.Context()
	f := p.there
	repo := must(f.svc.AddRepository(ctx, service.RepositoryInput{Name: "tools", RemoteURL: "https://example.com/tools.git"}))
	repoID := idOf(domain.KindRepository, repo.ID)
	tools := must(f.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: f.initiative, Title: "Tools"}))
	m := must(f.st.GetMilestone(ctx, idOf(domain.KindMilestone, tools.ID)))
	m.RepositoryID = &repoID
	ok(t, f.st.UpdateMilestone(ctx, &m))
	added := must(f.svc.CreateTask(ctx, service.TaskInput{MilestoneID: m.ID, Title: "In tools"}))
	must(f.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: f.initiative, Title: "After tools", DependsOn: []int64{m.ID}}))
	rename(t, f.svc, f.taskB, "Renamed")
	p.publish(t)

	r := p.pull(t, ImportOptions{})
	wantConflicts(t, r, "milestone  unbound_repository")
	if a, u, _, _ := r.Counts(); a != 0 || u != 1 {
		t.Errorf("report = %+v", r)
	}
	if d := r.Conflicts[0].Detail; !strings.Contains(d, `"tools"`) || !strings.Contains(d, "wait for it (2)") {
		t.Errorf("detail = %q", d)
	}
	if _, found := p.base(t)["milestone/"+m.StableID]; found {
		t.Error("the base holds the unbound milestone")
	}
	wantConflicts(t, p.pull(t, ImportOptions{All: TakeTheirs}), "milestone  unbound_repository")

	must(p.svc.AddRepository(ctx, service.RepositoryInput{Name: "tools", RemoteURL: "https://example.com/tools.git"}))
	r = p.pull(t, ImportOptions{})
	wantConflicts(t, r)
	if a, _, _, _ := r.Counts(); a != 3 {
		t.Errorf("report = %+v", r)
	}
	if p.task(t, idOf(domain.KindTask, added.ID)).Title != "In tools" || !p.status(t).InSync {
		t.Errorf("status = %+v", p.status(t))
	}
}

func TestImportDeletedParentGainsChild(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*pair, int64) {
		t.Helper()
		p := newPair(t)
		must(p.svc.DeleteTask(t.Context(), p.there.taskB, true))
		must(p.there.svc.AddTaskNote(t.Context(), p.there.taskB, domain.NoteGeneral, "Added there"))
		p.publish(t)
		return p, p.there.taskB
	}
	notes := func(t *testing.T, p *pair) int {
		t.Helper()
		n := 0
		for _, f := range must(Collect(t.Context(), p.here.st, p.here.projectID)).Files {
			if f.Kind == planfile.KindNote {
				n++
			}
		}
		return n
	}
	t.Run("conflict", func(t *testing.T) {
		t.Parallel()
		p, _ := setup(t)
		r := p.pull(t, ImportOptions{})
		wantConflicts(t, r, "task  deleted_here_changed_there")
		if !strings.Contains(r.Conflicts[0].Detail, "wait for it (1)") || len(r.Changes) != 0 {
			t.Errorf("report = %+v", r)
		}
		if s := p.status(t); s.ToImport != 1 {
			t.Errorf("status = %+v", s)
		}
	})
	t.Run("theirs restores it with its notes", func(t *testing.T) {
		t.Parallel()
		p, _ := setup(t)
		before := notes(t, p)
		r := p.pull(t, ImportOptions{All: TakeTheirs})
		wantConflicts(t, r)
		if a, _, _, _ := r.Counts(); a != 3 || notes(t, p) != before+2 {
			t.Errorf("notes = %d, report = %+v", notes(t, p), r)
		}
		if !p.status(t).InSync {
			t.Errorf("status = %+v", p.status(t))
		}
	})
	t.Run("ours leaves the note out", func(t *testing.T) {
		t.Parallel()
		p, _ := setup(t)
		before := notes(t, p)
		r := p.pull(t, ImportOptions{All: TakeOurs})
		wantConflicts(t, r)
		if len(r.Changes) != 0 || len(r.Notes) != 1 || notes(t, p) != before {
			t.Errorf("report = %+v", r)
		}
		p.publishHere(t)
		wantClean(t, p.pull(t, ImportOptions{}))
	})
}

func TestImportDependencyOnDeletedMilestone(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	ctx := t.Context()
	f := p.there
	must(p.svc.DeleteMilestone(ctx, f.docsMilestone, true))
	title := "Second renamed"
	deps := []int64{f.first, f.docsMilestone}
	must(f.svc.UpdateMilestone(ctx, f.second, service.MilestonePatch{Title: &title, DependsOn: &deps}))
	p.publish(t)

	wantConflicts(t, p.pull(t, ImportOptions{}), "milestone  deleted_here_changed_there")
	wantConflicts(t, p.pull(t, ImportOptions{All: TakeOurs}))
	m := must(p.here.st.GetMilestone(ctx, f.second))
	got := must(p.here.st.ListMilestoneDependencies(ctx, p.here.projectID, 0))[f.second]
	if m.Title != title || !slices.Equal(got, []int64{f.first}) {
		t.Errorf("milestone = %+v, depends on %v", m, got)
	}
	p.publishHere(t)
	wantClean(t, p.pull(t, ImportOptions{}))
}

func TestImportReportsRenamedSlugs(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	must(p.there.svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Same"}))
	must(p.svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Same"}))
	p.publish(t)

	r := p.pull(t, ImportOptions{})
	if len(r.Notes) != 1 || !regexp.MustCompile(`^the slug "same" of initiative I-\d+ was taken, so it is now "same-2"$`).MatchString(r.Notes[0]) {
		t.Errorf("notes = %q", r.Notes)
	}
}

func TestImportDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	p, _ := conflicted(t)
	must(p.there.svc.CreateTask(t.Context(), service.TaskInput{MilestoneID: p.there.second, Title: "Task D"}))
	p.publish(t)
	counts, base := p.here.counts(t), p.base(t)
	collected := must(Collect(t.Context(), p.here.st, p.here.projectID))

	for _, opts := range []ImportOptions{{DryRun: true}, {DryRun: true, All: TakeTheirs}} {
		r := p.pull(t, opts)
		if a, u, _, _ := r.Counts(); !r.DryRun || a != 1 || u != 1 {
			t.Errorf("report = %+v", r)
		}
		for _, c := range r.Changes {
			if c.Action == ActionAdd && c.Ref != "" {
				t.Errorf("a dry run gave an add the ID %s", c.Ref)
			}
		}
	}
	after := must(Collect(t.Context(), p.here.st, p.here.projectID))
	if !mapsEqual(resources(collected), resources(after)) || !mapsEqual(base, p.base(t)) {
		t.Error("the database or the base changed")
	}
	for table, n := range p.here.counts(t) {
		if n != counts[table] {
			t.Errorf("%s holds %d rows, had %d", table, n, counts[table])
		}
	}
}

func TestImportMissingDirectory(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.dir = filepath.Join(t.TempDir(), "none")
	_, err := p.run(t, ImportOptions{})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"ralph plan export", "ralph plan rebuild", "database is empty"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
}

func TestImportMalformedFileNamesPath(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	path := taskPath(p.there, t, p.there.taskB)
	ok(t, os.WriteFile(filepath.Join(p.dir, path), []byte("nonsense\n"), 0o644))
	if _, err := p.run(t, ImportOptions{}); !errors.Is(err, planfile.ErrInvalid) || !strings.Contains(err.Error(), path) {
		t.Errorf("err = %v", err)
	}

	p = newPair(t)
	path = taskPath(p.there, t, p.there.taskB)
	editRecord(t, p.dir, path, planfile.KindTask, func(v *planfile.Task) { v.Milestone = extraKey })
	if _, err := p.run(t, ImportOptions{}); !errors.Is(err, ErrUnresolved) || !strings.Contains(err.Error(), path) {
		t.Errorf("err = %v", err)
	}
}

func TestImportApplyFailureLeavesBase(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	rename(t, p.there.svc, p.there.taskC, "Theirs")
	p.publish(t)
	path := taskPath(p.there, t, p.there.taskB)
	editRecord(t, p.dir, path, planfile.KindTask, func(v *planfile.Task) { v.Title = "" })
	base := p.base(t)

	if _, err := p.run(t, ImportOptions{}); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), path) {
		t.Fatalf("err = %v", err)
	}
	if !mapsEqual(base, p.base(t)) || len(p.events(t)) != 0 || p.task(t, p.there.taskC).Title != "Task C" {
		t.Error("something was written")
	}
}

func TestImportNeverNamesHiddenParents(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	ctx := t.Context()
	f := p.there
	milestone := must(p.here.st.GetMilestone(ctx, p.task(t, f.oneOff).MilestoneID))
	initiative := must(p.here.st.GetInitiative(ctx, milestone.InitiativeID))
	hidden := regexp.MustCompile(`\b(` + ref(domain.KindMilestone, milestone.ID) + `|` + ref(domain.KindInitiative, initiative.ID) + `)\b`)
	mPath := "milestones/" + milestone.StableID + ".md"
	iPath := "initiatives/" + initiative.StableID + ".md"

	editRecord(t, p.dir, mPath, planfile.KindMilestone, func(v *planfile.Milestone) { v.Title = "Their parent"; v.Slug = "their-parent" })
	editRecord(t, p.dir, iPath, planfile.KindInitiative, func(v *planfile.Initiative) { v.Title = "Their parent" })
	milestone.Title = "Our parent"
	ok(t, p.here.st.UpdateMilestone(ctx, &milestone))
	initiative.Title = "Our parent"
	ok(t, p.here.st.UpdateInitiative(ctx, &initiative))

	check := func(r ImportReport) {
		t.Helper()
		out := render(t, r) + NextSteps(r) + string(must(json.Marshal(r)))
		if hidden.MatchString(out) {
			t.Errorf("a hidden parent is named:\n%s", out)
		}
	}
	task := ref(domain.KindTask, f.oneOff)
	r := p.pull(t, ImportOptions{})
	wantConflicts(t, r, "task "+task+" both_changed")
	check(r)

	r = p.pull(t, ImportOptions{TakeTheirs: []string{task}})
	wantConflicts(t, r)
	check(r)
	if got := must(p.here.st.GetMilestone(ctx, milestone.ID)).Title; got != "Their parent" {
		t.Errorf("hidden title = %q", got)
	}
}

func dependOn(t *testing.T, svc *service.Service, id int64, on ...int64) {
	t.Helper()
	must(svc.UpdateMilestone(t.Context(), id, service.MilestonePatch{DependsOn: &on}))
}

func (p *pair) dependencies(t *testing.T, id int64) []int64 {
	t.Helper()
	return must(p.here.st.ListMilestoneDependencies(t.Context(), p.here.projectID, 0))[id]
}

func milestonePath(f *fixture, t *testing.T, id int64) string {
	t.Helper()
	return f.filePath(t, domain.KindMilestone, planfile.KindMilestone, id)
}

func cycleOf(ids ...int64) string {
	var out []string
	for _, id := range append(ids, ids[0]) {
		out = append(out, ref(domain.KindMilestone, id))
	}
	return "cycle " + strings.Join(out, " -> ")
}

// cycled returns a pair where the other side made First depend on Docs and
// renamed it, and this one made Docs depend on First.
func cycled(t *testing.T) (*pair, string) {
	t.Helper()
	p := newPair(t)
	f := p.there
	dependOn(t, p.svc, f.docsMilestone, f.first)
	title := "First renamed"
	must(f.svc.UpdateMilestone(t.Context(), f.first, service.MilestonePatch{Title: &title}))
	dependOn(t, f.svc, f.first, f.docsMilestone)
	p.publish(t)
	return p, "milestone/" + f.stable(t, domain.KindMilestone, f.first)
}

func TestImportHoldsBackDependencyCycle(t *testing.T) {
	t.Parallel()
	p, key := cycled(t)
	f := p.there
	base := p.base(t)[key]
	want := "milestone " + ref(domain.KindMilestone, f.first) + " dependency_cycle"
	fields := []FieldConflict{{Field: "depends_on", Incoming: f.stable(t, domain.KindMilestone, f.docsMilestone)}}

	for _, opts := range []ImportOptions{{DryRun: true}, {}, {}} {
		r := p.pull(t, opts)
		wantConflicts(t, r, want)
		if len(r.Conflicts) != 1 {
			t.FailNow()
		}
		c := r.Conflicts[0]
		if !slices.Equal(c.Fields, fields) || c.Detail != cycleOf(f.first, f.docsMilestone) {
			t.Errorf("conflict = %+v", c)
		}
	}
	if got := must(p.here.st.GetMilestone(t.Context(), f.first)).Title; got != "First renamed" {
		t.Errorf("title = %q", got)
	}
	if got := p.dependencies(t, f.first); len(got) != 0 {
		t.Errorf("first depends on %v", got)
	}
	if got := p.dependencies(t, f.docsMilestone); !slices.Equal(got, []int64{f.first}) {
		t.Errorf("docs depends on %v", got)
	}
	if p.base(t)[key] != base {
		t.Error("the base of the held back milestone advanced")
	}
}

func TestImportCycleTakeOurs(t *testing.T) {
	t.Parallel()

	t.Run("publishes the local set", func(t *testing.T) {
		t.Parallel()
		p, key := cycled(t)
		f := p.there
		path := milestonePath(f, t, f.first)
		incoming := readFile(t, p.dir, path)

		r := p.pull(t, ImportOptions{TakeOurs: []string{ref(domain.KindMilestone, f.first)}})
		wantConflicts(t, r)
		if p.base(t)[key] != incoming {
			t.Error("the base is not the incoming text")
		}
		p.publishHere(t)
		got := must(planfile.Decode(planfile.KindMilestone, []byte(readFile(t, p.dir, path)))).(planfile.Milestone)
		if len(got.DependsOn) != 0 || got.Title != "First renamed" {
			t.Errorf("exported = %+v", got)
		}
		if !p.status(t).InSync {
			t.Errorf("status = %+v", p.status(t))
		}
		wantClean(t, p.pull(t, ImportOptions{}))
	})

	// Both changes are incoming, so keeping one local set lets the other in.
	for name, theirs := range map[string]bool{"one of two": false, "one of two, theirs for the other": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPair(t)
			f := p.there
			editRecord(t, p.dir, milestonePath(f, t, f.first), planfile.KindMilestone, func(m *planfile.Milestone) {
				m.DependsOn = []string{f.stable(t, domain.KindMilestone, f.docsMilestone)}
			})
			editRecord(t, p.dir, milestonePath(f, t, f.docsMilestone), planfile.KindMilestone, func(m *planfile.Milestone) {
				m.DependsOn = []string{f.stable(t, domain.KindMilestone, f.first)}
			})
			opts := ImportOptions{TakeOurs: []string{ref(domain.KindMilestone, f.first)}}
			if theirs {
				opts.TakeTheirs = []string{ref(domain.KindMilestone, f.docsMilestone)}
			}

			wantConflicts(t, p.pull(t, opts))
			if first, docs := p.dependencies(t, f.first), p.dependencies(t, f.docsMilestone); len(first) != 0 || !slices.Equal(docs, []int64{f.first}) {
				t.Errorf("first depends on %v, docs on %v", first, docs)
			}
		})
	}
}

func TestImportCycleTakeTheirsStaysConflict(t *testing.T) {
	t.Parallel()
	p, key := cycled(t)
	f := p.there
	base := p.base(t)[key]
	id := ref(domain.KindMilestone, f.first)

	for _, opts := range []ImportOptions{{TakeTheirs: []string{id}}, {All: TakeTheirs}} {
		r := p.pull(t, opts)
		wantConflicts(t, r, "milestone "+id+" dependency_cycle")
		if len(r.Conflicts) == 1 && r.Conflicts[0].Detail != cycleOf(f.first, f.docsMilestone)+"; remove the other dependency first, then import again" {
			t.Errorf("detail = %q", r.Conflicts[0].Detail)
		}
		if len(p.dependencies(t, f.first)) != 0 || p.base(t)[key] != base {
			t.Error("the dependency or the base changed")
		}
	}

	dependOn(t, p.svc, f.docsMilestone)
	wantConflicts(t, p.pull(t, ImportOptions{}))
	if got := p.dependencies(t, f.first); !slices.Equal(got, []int64{f.docsMilestone}) {
		t.Errorf("first depends on %v", got)
	}
}

func TestImportCycleBesideFieldConflict(t *testing.T) {
	t.Parallel()
	p, key := cycled(t)
	f := p.there
	base := p.base(t)[key]
	title := "Ours"
	must(p.svc.UpdateMilestone(t.Context(), f.first, service.MilestonePatch{Title: &title}))
	id := ref(domain.KindMilestone, f.first)

	wantConflicts(t, p.pull(t, ImportOptions{}), "milestone "+id+" both_changed", "milestone "+id+" dependency_cycle")
	wantConflicts(t, p.pull(t, ImportOptions{TakeTheirs: []string{id}}), "milestone "+id+" dependency_cycle")
	if got := must(p.here.st.GetMilestone(t.Context(), f.first)).Title; got != "First renamed" {
		t.Errorf("title = %q", got)
	}
	if p.base(t)[key] != base {
		t.Error("the base advanced")
	}
}

func TestImportCycleAmongNewMilestones(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	f := p.there
	add := func(title string) int64 {
		v := must(f.svc.CreateMilestone(t.Context(), service.MilestoneInput{InitiativeID: f.initiative, Title: title}))
		return idOf(domain.KindMilestone, v.ID)
	}
	x, y := add("New X"), add("New Y")
	dependOn(t, f.svc, x, y)
	p.publish(t)
	editRecord(t, p.dir, milestonePath(f, t, y), planfile.KindMilestone, func(m *planfile.Milestone) {
		m.DependsOn = []string{f.stable(t, domain.KindMilestone, x)}
	})

	dry := p.pull(t, ImportOptions{DryRun: true})
	wantConflicts(t, dry, "milestone  dependency_cycle", "milestone  dependency_cycle")
	for _, c := range dry.Conflicts {
		if m := displayID.FindString(c.Detail); m != "" || !strings.Contains(c.Detail, `"New X"`) || !strings.Contains(c.Detail, `"New Y"`) {
			t.Errorf("dry run detail = %q", c.Detail)
		}
	}

	r := p.pull(t, ImportOptions{})
	if a, _, _, c := r.Counts(); a != 2 || c != 2 {
		t.Fatalf("report = %+v", r)
	}
	var ids []int64
	for _, c := range r.normalized().Conflicts {
		if c.Reason != ConflictDependencyCycle || c.Ref == "" {
			t.Fatalf("conflict = %+v", c)
		}
		ids = append(ids, idOf(domain.KindMilestone, c.Ref))
	}
	for i, c := range r.normalized().Conflicts {
		if len(p.dependencies(t, ids[i])) != 0 || c.Detail != cycleOf(ids[i], ids[1-i]) {
			t.Errorf("conflict = %+v", c)
		}
		if _, found := p.base(t)["milestone/"+c.Key]; found {
			t.Error("the base holds a held back milestone")
		}
	}
	// Without a base, the dependencies left out are now an ordinary difference.
	again := p.pull(t, ImportOptions{})
	wantConflicts(t, again, "milestone "+ref(domain.KindMilestone, ids[0])+" both_changed",
		"milestone "+ref(domain.KindMilestone, ids[1])+" both_changed")
}

func TestImportReversedDependencyIsNotACycle(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	f := p.there
	dependOn(t, f.svc, f.second)
	dependOn(t, f.svc, f.first, f.second)
	p.publish(t)

	wantConflicts(t, p.pull(t, ImportOptions{}))
	if first, second := p.dependencies(t, f.first), p.dependencies(t, f.second); !slices.Equal(first, []int64{f.second}) || len(second) != 0 {
		t.Errorf("first depends on %v, second on %v", first, second)
	}
	if !p.status(t).InSync {
		t.Errorf("status = %+v", p.status(t))
	}
}

// The delete of a milestone that is still depended on here is refused, so its
// own dependencies still count.
func TestImportCycleThroughKeptMilestone(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	f := p.there
	dependOn(t, p.svc, f.docsMilestone, f.second)
	must(f.svc.DeleteMilestone(t.Context(), f.second, true))
	dependOn(t, f.svc, f.first, f.docsMilestone)
	p.publish(t)

	r := p.pull(t, ImportOptions{})
	wantConflicts(t, r,
		"milestone "+ref(domain.KindMilestone, f.first)+" dependency_cycle",
		"milestone "+ref(domain.KindMilestone, f.second)+" delete_refused")
	if len(p.dependencies(t, f.first)) != 0 || !slices.Equal(p.dependencies(t, f.second), []int64{f.first}) {
		t.Errorf("first depends on %v, second on %v", p.dependencies(t, f.first), p.dependencies(t, f.second))
	}
}

// emptied returns a pair where this side moved task B to TODO, and the other
// emptied its description and renamed it.
func emptied(t *testing.T) (*pair, string) {
	t.Helper()
	p := newPair(t)
	id := p.there.taskB
	must(p.svc.SetTaskStatus(t.Context(), id, domain.StatusTodo, ""))
	describe(t, p.there.svc, id, "")
	rename(t, p.there.svc, id, "Theirs")
	p.publish(t)
	return p, "task/" + p.there.stable(t, domain.KindTask, id)
}

func incompleteTask(id int64) string {
	return "task " + ref(domain.KindTask, id) + " incomplete_task"
}

const theirsIncomplete = "the incoming task has no description or acceptance criteria, so fix the plan file or take ours"

func (p *pair) wantTask(t *testing.T, id int64, title string, status domain.Status, description, criteria string) {
	t.Helper()
	got := p.task(t, id)
	if got.Title != title || got.Status != status || got.Description != description || got.AcceptanceCriteria != criteria {
		t.Errorf("task = %+v, want %q %s %q %q", got, title, status, description, criteria)
	}
}

func wantFields(t *testing.T, r ImportReport, want ...FieldConflict) {
	t.Helper()
	if len(r.Conflicts) != 1 || !slices.Equal(r.Conflicts[0].Fields, want) {
		t.Errorf("conflicts = %+v, want the fields %+v", r.Conflicts, want)
	}
}

func TestImportIncompleteTaskEmptiedThere(t *testing.T) {
	t.Parallel()
	p, key := emptied(t)
	id := p.there.taskB
	base := p.base(t)[key]

	for range 2 {
		r := p.pull(t, ImportOptions{})
		wantConflicts(t, r, incompleteTask(id))
		wantFields(t, r,
			FieldConflict{Field: "status", Local: "TODO", Incoming: "PROPOSED"},
			FieldConflict{Field: "description", Local: "Do Task B"})
		p.wantTask(t, id, "Theirs", domain.StatusTodo, "Do Task B", "Done Task B")
		if p.base(t)[key] != base {
			t.Error("the base of the held back task advanced")
		}
	}
}

func TestImportIncompleteTaskStatusThere(t *testing.T) {
	t.Parallel()

	t.Run("todo", func(t *testing.T) {
		t.Parallel()
		p := newPair(t)
		id := p.there.taskB
		describe(t, p.svc, id, "")
		must(p.there.svc.SetTaskStatus(t.Context(), id, domain.StatusTodo, ""))
		p.publish(t)
		events := p.events(t)

		r := p.pull(t, ImportOptions{})
		wantConflicts(t, r, incompleteTask(id))
		wantFields(t, r,
			FieldConflict{Field: "status", Local: "PROPOSED", Incoming: "TODO"},
			FieldConflict{Field: "description", Incoming: "Do Task B"})
		p.wantTask(t, id, "Task B", domain.StatusProposed, "", "Done Task B")
		if len(r.Changes) != 0 || !slices.Equal(events, p.events(t)) {
			t.Errorf("something was written: %+v", r.Changes)
		}
	})

	t.Run("blocked", func(t *testing.T) {
		t.Parallel()
		p := newPair(t)
		id := p.there.taskB
		editRecord(t, p.dir, taskPath(p.there, t, id), planfile.KindTask, func(v *planfile.Task) {
			v.Status, v.BlockedReason, v.FailureCount, v.AcceptanceCriteria = domain.StatusBlocked, "stuck", 2, ""
			v.Position = 7
		})

		r := p.pull(t, ImportOptions{})
		wantConflicts(t, r, incompleteTask(id))
		wantFields(t, r,
			FieldConflict{Field: "status", Local: "PROPOSED", Incoming: "BLOCKED"},
			FieldConflict{Field: "failure_count", Local: "0", Incoming: "2"},
			FieldConflict{Field: "blocked_reason", Incoming: "stuck"},
			FieldConflict{Field: "acceptance_criteria", Local: "Done Task B"})
		p.wantTask(t, id, "Task B", domain.StatusProposed, "Do Task B", "Done Task B")
		if got := p.task(t, id); got.BlockedReason != "" || got.FailureCount != 0 || got.Position != 7 {
			t.Errorf("task = %+v", got)
		}
		if len(r.Changes) != 1 || !slices.Equal(r.Changes[0].Fields, []string{"position"}) {
			t.Errorf("changes = %+v", r.Changes)
		}
	})
}

func TestImportIncompleteTaskTakeOurs(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string]func(string) ImportOptions{
		"by ID": func(id string) ImportOptions { return ImportOptions{TakeOurs: []string{id}} },
		"all":   func(string) ImportOptions { return ImportOptions{All: TakeOurs} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, key := emptied(t)
			id := p.there.taskB
			path := taskPath(p.there, t, id)
			incoming := readFile(t, p.dir, path)

			wantConflicts(t, p.pull(t, opts(ref(domain.KindTask, id))))
			p.wantTask(t, id, "Theirs", domain.StatusTodo, "Do Task B", "Done Task B")
			if p.base(t)[key] != incoming {
				t.Error("the base is not the incoming text")
			}
			if s := p.status(t); s.ToExport != 1 || s.ToImport != 0 || s.Diverged != 0 {
				t.Errorf("status = %+v", s)
			}
			p.publishHere(t)
			got := must(planfile.Decode(planfile.KindTask, []byte(readFile(t, p.dir, path)))).(planfile.Task)
			if got.Status != domain.StatusTodo || got.Description != "Do Task B" || got.Title != "Theirs" {
				t.Errorf("exported = %+v", got)
			}
			wantClean(t, p.pull(t, ImportOptions{}))
		})
	}
}

func TestImportIncompleteTaskTakeTheirs(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	ctx := t.Context()
	id := p.there.taskB
	describe(t, p.svc, id, "")
	description, criteria := "Theirs", "Their criteria"
	must(p.there.svc.UpdateTask(ctx, id, service.TaskPatch{Description: &description, AcceptanceCriteria: &criteria}))
	must(p.there.svc.SetTaskStatus(ctx, id, domain.StatusTodo, ""))
	p.publish(t)

	wantConflicts(t, p.pull(t, ImportOptions{}), incompleteTask(id))
	p.wantTask(t, id, "Task B", domain.StatusProposed, "", "Done Task B")

	wantConflicts(t, p.pull(t, ImportOptions{TakeTheirs: []string{ref(domain.KindTask, id)}}))
	p.wantTask(t, id, "Task B", domain.StatusTodo, description, criteria)
	if !p.status(t).InSync {
		t.Errorf("status = %+v", p.status(t))
	}
	wantClean(t, p.pull(t, ImportOptions{}))
}

func TestImportIncompleteTaskTakeTheirsIncomingIncomplete(t *testing.T) {
	t.Parallel()

	t.Run("held back", func(t *testing.T) {
		t.Parallel()
		p := newPair(t)
		id := p.there.taskB
		key := "task/" + p.there.stable(t, domain.KindTask, id)
		editRecord(t, p.dir, taskPath(p.there, t, id), planfile.KindTask, func(v *planfile.Task) {
			v.Status, v.Description = domain.StatusTodo, ""
		})
		base := p.base(t)[key]

		for _, opts := range []ImportOptions{{TakeTheirs: []string{ref(domain.KindTask, id)}}, {All: TakeTheirs}} {
			r := p.pull(t, opts)
			wantConflicts(t, r, incompleteTask(id))
			if len(r.Conflicts) == 1 && r.Conflicts[0].Detail != theirsIncomplete {
				t.Errorf("detail = %q", r.Conflicts[0].Detail)
			}
			p.wantTask(t, id, "Task B", domain.StatusProposed, "Do Task B", "Done Task B")
			if p.base(t)[key] != base {
				t.Error("the base advanced")
			}
		}
	})

	// The merge keeps the local description, so only theirs would lose it.
	t.Run("field conflict", func(t *testing.T) {
		t.Parallel()
		p := newPair(t)
		id := p.there.taskB
		must(p.svc.SetTaskStatus(t.Context(), id, domain.StatusTodo, ""))
		describe(t, p.svc, id, "Ours")
		editRecord(t, p.dir, taskPath(p.there, t, id), planfile.KindTask, func(v *planfile.Task) {
			v.Status, v.Description = domain.StatusTodo, ""
		})

		r := p.pull(t, ImportOptions{All: TakeTheirs})
		wantConflicts(t, r, "task "+ref(domain.KindTask, id)+" both_changed")
		if len(r.Conflicts) == 1 && r.Conflicts[0].Detail != theirsIncomplete {
			t.Errorf("detail = %q", r.Conflicts[0].Detail)
		}
		p.wantTask(t, id, "Task B", domain.StatusTodo, "Ours", "Done Task B")
	})
}

func TestImportIncompleteTaskWithClash(t *testing.T) {
	t.Parallel()
	p, _ := emptied(t)
	id := p.there.taskB
	rename(t, p.svc, id, "Ours")

	r := p.pull(t, ImportOptions{})
	wantConflicts(t, r, incompleteTask(id))
	wantFields(t, r,
		FieldConflict{Field: "title", Local: "Ours", Incoming: "Theirs"},
		FieldConflict{Field: "status", Local: "TODO", Incoming: "PROPOSED"},
		FieldConflict{Field: "description", Local: "Do Task B"})
	p.wantTask(t, id, "Ours", domain.StatusTodo, "Do Task B", "Done Task B")
}

func TestImportAlreadyIncompleteTaskStillUpdates(t *testing.T) {
	t.Parallel()
	// The service refuses to make such a task, so both stores are written directly.
	setup := func(t *testing.T) (*pair, int64) {
		t.Helper()
		p := newPair(t)
		id := p.there.taskB
		for _, st := range []store.Store{p.here.st, p.there.st} {
			task := must(st.GetTask(t.Context(), id))
			task.Status, task.Description = domain.StatusTodo, ""
			ok(t, st.UpdateTask(t.Context(), &task))
		}
		p.publish(t)
		wantClean(t, p.pull(t, ImportOptions{}))
		return p, id
	}

	t.Run("applied", func(t *testing.T) {
		t.Parallel()
		p, id := setup(t)
		editRecord(t, p.dir, taskPath(p.there, t, id), planfile.KindTask, func(v *planfile.Task) {
			v.Title, v.Status = "Theirs", domain.StatusInProgress
		})

		wantConflicts(t, p.pull(t, ImportOptions{}))
		p.wantTask(t, id, "Theirs", domain.StatusInProgress, "", "Done Task B")
	})

	t.Run("losing more text is held back", func(t *testing.T) {
		t.Parallel()
		p, id := setup(t)
		editRecord(t, p.dir, taskPath(p.there, t, id), planfile.KindTask, func(v *planfile.Task) { v.AcceptanceCriteria = "" })

		wantConflicts(t, p.pull(t, ImportOptions{}), incompleteTask(id))
		p.wantTask(t, id, "Task B", domain.StatusTodo, "", "Done Task B")
	})
}

func TestImportIncompleteOneOffTask(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	id := p.there.oneOff
	milestone := must(p.here.st.GetMilestone(t.Context(), p.task(t, id).MilestoneID))
	hidden := regexp.MustCompile(`\b(` + ref(domain.KindMilestone, milestone.ID) + `|` + ref(domain.KindInitiative, milestone.InitiativeID) + `)\b`)
	editRecord(t, p.dir, taskPath(p.there, t, id), planfile.KindTask, func(v *planfile.Task) {
		v.Status, v.Description = domain.StatusInProgress, ""
	})

	r := p.pull(t, ImportOptions{})
	wantConflicts(t, r, incompleteTask(id))
	out := render(t, r) + NextSteps(r) + string(must(json.Marshal(r)))
	if hidden.MatchString(out) || !strings.Contains(out, "--take theirs|ours "+ref(domain.KindTask, id)) {
		t.Errorf("output:\n%s", out)
	}
	wantConflicts(t, p.pull(t, ImportOptions{TakeOurs: []string{ref(domain.KindTask, id)}}))
	if got := p.task(t, id).Description; got != "Quick" {
		t.Errorf("description = %q", got)
	}
}

func TestImportIncompleteTaskDryRun(t *testing.T) {
	t.Parallel()
	p, _ := emptied(t)
	id := p.there.taskB
	base, events := p.base(t), p.events(t)

	for _, opts := range []ImportOptions{{DryRun: true}, {DryRun: true, All: TakeOurs}} {
		r := p.pull(t, opts)
		if opts.All == "" {
			wantConflicts(t, r, incompleteTask(id))
		} else {
			wantConflicts(t, r)
		}
		if _, u, _, _ := r.Counts(); u != 1 {
			t.Errorf("report = %+v", r)
		}
	}
	p.wantTask(t, id, "Task B", domain.StatusTodo, "Do Task B", "Done Task B")
	if !mapsEqual(base, p.base(t)) || !slices.Equal(events, p.events(t)) {
		t.Error("the dry run wrote")
	}
}

// pullThere imports into the store that wrote the plan first.
func (p *pair) pullThere(t *testing.T) ImportReport {
	t.Helper()
	return must(Import(t.Context(), p.there.st, p.there.svc, p.there.projectID, p.dir, ImportOptions{}))
}

func (p *pair) wantBothInSync(t *testing.T) {
	t.Helper()
	there := must(Status(t.Context(), p.there.st, p.there.projectID, p.dir))
	if here := p.status(t); !here.InSync || !there.InSync {
		t.Errorf("status here = %+v\nthere = %+v", here, there)
	}
}

func countOf(all []string, want string) int {
	n := 0
	for _, v := range all {
		if v == want {
			n++
		}
	}
	return n
}

var (
	earlierClock = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	// Sorts before earlierClock as text.
	laterClock = earlierClock.Add(500 * time.Millisecond)
)

func TestImportMergedTwice(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		there, here time.Time
	}{
		{"merged there first", earlierClock, laterClock},
		{"merged here first", laterClock, earlierClock},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newPair(t)
			ctx := t.Context()
			id := p.there.second
			before := countOf(eventsAt(t, p.there.path), "milestone.merged")
			must(p.there.svc.RecordMilestoneMerged(ctx, id, tc.there))
			p.publish(t)
			must(p.svc.RecordMilestoneMerged(ctx, id, tc.here))

			wantConflicts(t, p.pull(t, ImportOptions{}))
			p.publishHere(t)
			wantConflicts(t, p.pullThere(t))
			p.publish(t)

			for side, st := range map[string]store.Store{"here": p.here.st, "there": p.there.st} {
				if got := must(st.GetMilestone(ctx, id)).MergedAt; !got.Equal(earlierClock) {
					t.Errorf("merged_at %s = %v, want %v", side, got, earlierClock)
				}
			}
			p.wantBothInSync(t)
			if n := countOf(p.events(t), "milestone.merged"); n != 1 {
				t.Errorf("milestone.merged events here = %d", n)
			}
			if n := countOf(eventsAt(t, p.there.path), "milestone.merged") - before; n != 1 {
				t.Errorf("milestone.merged events there = %d", n)
			}
		})
	}
}

// issueStub reads one issue.
type issueStub struct {
	issuetracker.Tracker
	issue issuetracker.Issue
}

func (s issueStub) Read(context.Context, issuetracker.Ref) (issuetracker.Issue, error) {
	return s.issue, nil
}

func TestImportSourceCheckedTwice(t *testing.T) {
	t.Parallel()
	unchanged := issuetracker.Issue{Title: "Share plans", Body: "Between clones."}
	edited := issuetracker.Issue{Title: "Share plans", Body: "Between machines."}
	for _, tc := range []struct {
		name        string
		issue       issuetracker.Issue
		there, here time.Time
		flagged     time.Time
	}{
		{"checked there later", unchanged, laterClock, earlierClock, time.Time{}},
		{"checked here later", unchanged, earlierClock, laterClock, time.Time{}},
		{"drift flagged in both", edited, earlierClock, laterClock, earlierClock},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newPair(t)
			ctx := t.Context()
			id := p.there.initiative
			tracker := issueStub{issue: tc.issue}
			must(p.there.svc.CheckSource(ctx, id, tracker, tc.there))
			p.publish(t)
			must(p.svc.CheckSource(ctx, id, tracker, tc.here))

			wantConflicts(t, p.pull(t, ImportOptions{}))
			p.publishHere(t)
			wantConflicts(t, p.pullThere(t))
			p.publish(t)

			for side, st := range map[string]store.Store{"here": p.here.st, "there": p.there.st} {
				src := must(st.GetInitiativeSource(ctx, id))
				if !src.CheckedAt.Equal(laterClock) || !src.DriftFlaggedAt.Equal(tc.flagged) {
					t.Errorf("source %s: checked_at = %v, drift_flagged_at = %v", side, src.CheckedAt, src.DriftFlaggedAt)
				}
			}
			p.wantBothInSync(t)
		})
	}
}

func TestImportLocalClockValueKeptAdvancesBase(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	ctx := t.Context()
	id := p.there.second
	stable := p.there.stable(t, domain.KindMilestone, id)
	path := milestonePath(p.there, t, id)
	must(p.there.svc.RecordMilestoneMerged(ctx, id, laterClock))
	p.publish(t)
	must(p.svc.RecordMilestoneMerged(ctx, id, earlierClock))
	incoming := readFile(t, p.dir, path)

	wantClean(t, p.pull(t, ImportOptions{}))
	if p.base(t)["milestone/"+stable] != incoming {
		t.Error("the base is not the incoming text")
	}
	if s := p.status(t); s.ToExport != 1 || s.ToImport != 0 || s.Diverged != 0 {
		t.Errorf("status = %+v", s)
	}
	p.publishHere(t)
	if got, want := readFile(t, p.dir, path), earlierClock.Format(time.RFC3339Nano); !strings.Contains(got, want) {
		t.Errorf("exported file lacks %s:\n%s", want, got)
	}
}
