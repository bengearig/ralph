package plansync

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// target is a fresh database to rebuild into.
type target struct {
	st                   *sqlite.Store
	path                 string
	projectID, primaryID int64
}

func newTarget(t *testing.T, repos ...string) *target {
	t.Helper()
	ctx := t.Context()
	g := &target{path: filepath.Join(t.TempDir(), "ralph.db")}
	g.st = must(sqlite.Open(ctx, g.path, sqlite.WithoutSync()))
	t.Cleanup(func() { _ = g.st.Close() })
	p := domain.Project{Slug: "clone", Name: "Clone"}
	ok(t, g.st.CreateProject(ctx, &p))
	g.projectID = p.ID
	if len(repos) == 0 {
		repos = []string{"main-repo", "docs-repo"}
	}
	for i, name := range repos {
		r := domain.Repository{ProjectID: p.ID, Name: name, BaseBranch: "main", Primary: i == 0}
		ok(t, g.st.CreateRepository(ctx, &r))
		if r.Primary {
			g.primaryID = r.ID
		}
	}
	return g
}

func (g *target) rebuild(ctx context.Context, dir string, opts RebuildOptions) (RebuildReport, error) {
	return Rebuild(ctx, g.st, g.projectID, g.primaryID, dir, opts)
}

func (g *target) mustRebuild(t *testing.T, dir string) RebuildReport {
	t.Helper()
	r, err := g.rebuild(t.Context(), dir, RebuildOptions{})
	ok(t, err)
	if !r.OK {
		t.Fatalf("differences = %v", r.Differences)
	}
	return r
}

func (g *target) counts(t *testing.T) map[string]int {
	t.Helper()
	db := must(sql.Open("sqlite", "file:"+g.path+"?_pragma=busy_timeout(5000)"))
	defer func() { _ = db.Close() }()
	out := map[string]int{}
	for _, table := range []string{
		"initiatives", "milestones", "tasks", "task_notes", "documents", "initiative_sources", "cards",
		"plan_sync_base", "events", "event_deliveries", "chunks", "index_inbox", "store_meta",
	} {
		var n int
		ok(t, db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&n))
		out[table] = n
	}
	return out
}

func (g *target) wantEmpty(t *testing.T) {
	t.Helper()
	for table, n := range g.counts(t) {
		if n != 0 {
			t.Errorf("table %s holds %d rows", table, n)
		}
	}
}

func exported(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "plan")
	f.export(t, dir, ExportOptions{})
	return f, dir
}

func resources(p planfile.Plan) map[string]string {
	out := map[string]string{}
	for _, f := range p.Files {
		if f.Kind != planfile.KindIDs {
			out[f.Path] = string(f.Data)
		}
	}
	return out
}

func idEntriesOf(t *testing.T, p planfile.Plan) []planfile.IDEntry {
	t.Helper()
	for _, f := range p.Files {
		if f.Kind == planfile.KindIDs {
			return must(planfile.DecodeFile(f)).(planfile.IDFile).Entries
		}
	}
	t.Fatal("no ID file")
	return nil
}

// numbersOf maps the stable ID of every entry to its display ID.
func numbersOf(entries []planfile.IDEntry) map[string]string {
	out := map[string]string{}
	for _, e := range entries {
		out[e.StableID] = e.Display
	}
	return out
}

func writeRecord(t *testing.T, dir string, r planfile.Record) {
	t.Helper()
	path := r.Path(dir)
	ok(t, os.MkdirAll(filepath.Dir(path), 0o755))
	ok(t, os.WriteFile(path, must(planfile.Encode(r)), 0o644))
}

func editRecord[T planfile.Record](t *testing.T, dir, rel string, kind planfile.Kind, edit func(*T)) {
	t.Helper()
	r := must(planfile.Decode(kind, []byte(readFile(t, dir, rel)))).(T)
	edit(&r)
	writeRecord(t, dir, r)
}

func (f *fixture) filePath(t *testing.T, kind domain.Kind, fileKind planfile.Kind, id int64) string {
	t.Helper()
	return fileKind.Dir() + "/" + f.stable(t, kind, id) + ".md"
}

func TestRebuildEqualsSource(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	must(f.svc.SetTaskStatus(ctx, f.taskA, domain.StatusInProgress, ""))
	// A gap, so that numbering by creation time alone would differ.
	ok(t, f.st.DeleteTask(ctx, f.taskB))
	dir := filepath.Join(t.TempDir(), "plan")
	f.export(t, dir, ExportOptions{})

	g := newTarget(t)
	r := g.mustRebuild(t, dir)
	want := f.collect(t)
	wantCounts := map[planfile.Kind]int{}
	for _, file := range want.Files {
		if file.Kind != planfile.KindIDs {
			wantCounts[file.Kind]++
		}
	}
	for _, k := range planfile.Kinds() {
		if k == planfile.KindIDs {
			continue
		}
		if wantCounts[k] == 0 || r.Counts[k] != wantCounts[k] {
			t.Errorf("%s count = %d, want %d and not 0", k, r.Counts[k], wantCounts[k])
		}
	}
	warnings := strings.Join(r.Warnings, "\n")
	for _, w := range []string{
		"ids/" + f.storeID + ".md is the ID file of another clone",
		domain.FormatID(domain.KindTask, f.taskA) + " is IN_PROGRESS",
	} {
		if !strings.Contains(warnings, w) {
			t.Errorf("warnings lack %q: %v", w, r.Warnings)
		}
	}

	got := must(Collect(ctx, g.st, g.projectID))
	if !mapsEqual(resources(want), resources(got)) {
		t.Error("the resource files differ")
	}
	if !slices.Equal(idEntriesOf(t, want), idEntriesOf(t, got)) {
		t.Errorf("display IDs = %v, want %v", idEntriesOf(t, got), idEntriesOf(t, want))
	}

	task := must(g.st.GetTask(ctx, f.taskA))
	if task.Commit != "" || !task.UpdatedAt.Equal(task.CreatedAt) {
		t.Errorf("task = %+v", task)
	}
	m := must(g.st.GetMilestone(ctx, f.docsMilestone))
	if m.RepositoryID == nil || must(g.st.GetRepository(ctx, *m.RepositoryID)).Name != "docs-repo" {
		t.Errorf("repository = %v", m.RepositoryID)
	}
}

// idFile builds another clone's ID file from the entries of source, offset by
// add, leaving out the stable IDs in without.
func idFile(t *testing.T, storeID string, source []planfile.IDEntry, add int, without ...string) planfile.IDFile {
	t.Helper()
	out := planfile.IDFile{Store: storeID}
	for _, e := range source {
		if slices.Contains(without, e.StableID) {
			continue
		}
		prefix, num, _ := strings.Cut(e.Display, "-")
		e.Display = prefix + "-" + strconv.Itoa(must(strconv.Atoi(num))+add)
		out.Entries = append(out.Entries, e)
	}
	return out
}

func TestRebuildMixedIDFiles(t *testing.T) {
	t.Parallel()

	t.Run("better cover wins", func(t *testing.T) {
		t.Parallel()
		f, dir := exported(t)
		entries := idEntriesOf(t, f.collect(t))
		a, c := f.stable(t, domain.KindTask, f.taskA), f.stable(t, domain.KindTask, f.taskC)
		ok(t, os.Remove(filepath.Join(dir, "ids", f.storeID+".md")))

		winner := idFile(t, "zzz", entries, 100, a, c)
		winner.Entries = append(winner.Entries, planfile.IDEntry{Kind: planfile.KindTask, Display: "T-200", StableID: extraKey})
		writeRecord(t, dir, winner)
		writeRecord(t, dir, idFile(t, "aaa", entries[:2], 500))

		g := newTarget(t)
		r := g.mustRebuild(t, dir)
		got := numbersOf(idEntriesOf(t, must(Collect(t.Context(), g.st, g.projectID))))
		want := numbersOf(winner.Entries)
		delete(want, extraKey)
		want[a], want[c] = "T-201", "T-202"
		for stable, display := range want {
			if got[stable] != display {
				t.Errorf("%s = %s, want %s", stable, got[stable], display)
			}
		}
		if len(got) != len(want) {
			t.Errorf("%d numbered resources, want %d", len(got), len(want))
		}
		warnings := strings.Join(r.Warnings, "\n")
		if !strings.Contains(warnings, "ids/zzz.md is the ID file of another clone; the display IDs are taken from it") ||
			!strings.Contains(warnings, "ids/aaa.md is the ID file of another clone") {
			t.Errorf("warnings = %v", r.Warnings)
		}

		svc := must(service.New(g.st, service.Options{ProjectID: g.projectID}))
		m := must(g.st.ListMilestones(t.Context(), store.MilestoneFilter{ProjectID: g.projectID, Implicit: store.ImplicitExclude}))
		next := must(svc.CreateTask(t.Context(), service.TaskInput{MilestoneID: m[0].ID, Title: "Next"}))
		if next.ID != "T-203" {
			t.Errorf("next task = %s, want T-203", next.ID)
		}
	})

	t.Run("tie picks the smallest store", func(t *testing.T) {
		t.Parallel()
		f, dir := exported(t)
		entries := idEntriesOf(t, f.collect(t))
		ok(t, os.Remove(filepath.Join(dir, "ids", f.storeID+".md")))
		low := idFile(t, "bbb", entries, 100)
		writeRecord(t, dir, idFile(t, "ccc", entries, 200))
		writeRecord(t, dir, low)

		g := newTarget(t)
		g.mustRebuild(t, dir)
		got := numbersOf(idEntriesOf(t, must(Collect(t.Context(), g.st, g.projectID))))
		for stable, display := range numbersOf(low.Entries) {
			if got[stable] != display {
				t.Errorf("%s = %s, want %s", stable, got[stable], display)
			}
		}
	})
}

func TestRebuildWithoutIDFiles(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ok(t, f.st.DeleteTask(t.Context(), f.taskB))
	dir := filepath.Join(t.TempDir(), "plan")
	f.export(t, dir, ExportOptions{})
	ok(t, os.RemoveAll(filepath.Join(dir, "ids")))

	g := newTarget(t)
	g.mustRebuild(t, dir)
	got := numbersOf(idEntriesOf(t, must(Collect(t.Context(), g.st, g.projectID))))
	for id, want := range map[int64]string{f.taskA: "T-1", f.taskC: "T-2", f.oneOff: "T-3"} {
		if stable := f.stable(t, domain.KindTask, id); got[stable] != want {
			t.Errorf("task %d = %s, want %s", id, got[stable], want)
		}
	}
	for id, want := range map[int64]string{f.initDoc: "D-1", f.projectDoc: "D-2"} {
		if stable := f.stable(t, domain.KindDocument, id); got[stable] != want {
			t.Errorf("document %d = %s, want %s", id, got[stable], want)
		}
	}
}

func TestRebuildDuplicateNumberIsAnError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind    planfile.Kind
		display string
		shown   bool
	}{
		{planfile.KindTask, "T-1", true},
		{planfile.KindInitiative, "I-1", false},
		{planfile.KindMilestone, "M-1", false},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			t.Parallel()
			f, dir := exported(t)
			rel := "ids/" + f.storeID + ".md"
			var clashing []string
			editRecord(t, dir, rel, planfile.KindIDs, func(r *planfile.IDFile) {
				for i, e := range r.Entries {
					if e.Kind == tc.kind && len(clashing) < 2 {
						r.Entries[i].Display = tc.display
						clashing = append(clashing, e.StableID)
					}
				}
			})
			g := newTarget(t)
			_, err := g.rebuild(t.Context(), dir, RebuildOptions{})
			if !errors.Is(err, planfile.ErrInvalid) {
				t.Fatalf("err = %v", err)
			}
			for _, want := range append([]string{rel, "same number"}, clashing...) {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error lacks %q: %v", want, err)
				}
			}
			if strings.Contains(err.Error(), tc.display) != tc.shown {
				t.Errorf("error shows %s = %v, want %v: %v", tc.display, !tc.shown, tc.shown, err)
			}
			g.wantEmpty(t)
		})
	}
}

func TestRebuildRefusesNonEmptyProject(t *testing.T) {
	t.Parallel()
	_, dir := exported(t)
	g := newTarget(t)
	svc := must(service.New(g.st, service.Options{ProjectID: g.projectID}))
	must(svc.CreateOneOff(t.Context(), service.OneOffInput{Title: "Already here", Description: "d", AcceptanceCriteria: "c"}))
	before := g.counts(t)

	for _, dry := range []bool{false, true} {
		_, err := g.rebuild(t.Context(), dir, RebuildOptions{DryRun: dry})
		if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "already holds 1 initiative") {
			t.Fatalf("dry run %v: err = %v", dry, err)
		}
	}
	after := g.counts(t)
	for table, n := range before {
		if after[table] != n {
			t.Errorf("table %s went from %d to %d rows", table, n, after[table])
		}
	}
}

func TestRebuildDanglingReference(t *testing.T) {
	t.Parallel()
	remove := func(kind domain.Kind, fileKind planfile.Kind, id func(*fixture) int64) func(*testing.T, *fixture, string) string {
		return func(t *testing.T, f *fixture, dir string) string {
			stable := f.stable(t, kind, id(f))
			ok(t, os.Remove(filepath.Join(dir, fileKind.Dir(), stable+".md")))
			return stable
		}
	}
	add := func(r planfile.Record) func(*testing.T, *fixture, string) string {
		return func(t *testing.T, _ *fixture, dir string) string {
			writeRecord(t, dir, r)
			return extraKey
		}
	}
	const otherKey = "00000000-0000-7000-8000-000000000002"
	for _, tc := range []struct {
		name, from string
		damage     func(t *testing.T, f *fixture, dir string) string
	}{
		{"milestone initiative", "milestones/", remove(domain.KindInitiative, planfile.KindInitiative, func(f *fixture) int64 { return f.initiative })},
		{"milestone dependency", "milestones/", remove(domain.KindMilestone, planfile.KindMilestone, func(f *fixture) int64 { return f.first })},
		{"task milestone", "tasks/", remove(domain.KindMilestone, planfile.KindMilestone, func(f *fixture) int64 { return f.second })},
		{"note task", "notes/", remove(domain.KindTask, planfile.KindTask, func(f *fixture) int64 { return f.taskB })},
		{"document initiative", "documents/" + otherKey, add(planfile.Document{StableID: otherKey, Initiative: extraKey, DocKind: domain.DocNote, Slug: "x", Title: "X"})},
		{"document origin", "documents/" + otherKey, add(planfile.Document{StableID: otherKey, OriginInitiative: extraKey, DocKind: domain.DocNote, Slug: "x", Title: "X"})},
		{"card owner", "cards/task-" + extraKey, add(planfile.Card{CardKind: "task", Owner: extraKey, Provider: "jira", CardKey: "K-1"})},
		{"source initiative", "sources/" + extraKey, add(planfile.Source{Initiative: extraKey, Provider: "github"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, dir := exported(t)
			missing := tc.damage(t, f, dir)
			g := newTarget(t)
			_, err := g.rebuild(t.Context(), dir, RebuildOptions{})
			if !errors.Is(err, ErrUnresolved) || !strings.HasPrefix(err.Error(), tc.from) || !strings.Contains(err.Error(), missing) {
				t.Fatalf("err = %v, want one from %s naming %s", err, tc.from, missing)
			}
			g.wantEmpty(t)
		})
	}
}

func TestRebuildUnknownRepository(t *testing.T) {
	t.Parallel()
	f, dir := exported(t)
	g := newTarget(t, "main-repo", "other-repo")
	_, err := g.rebuild(t.Context(), dir, RebuildOptions{})
	if !errors.Is(err, ErrUnresolved) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{
		f.filePath(t, domain.KindMilestone, planfile.KindMilestone, f.docsMilestone),
		`"docs-repo"`, "main-repo (primary)", "other-repo",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	g.wantEmpty(t)
}

func TestRebuildMalformedFileNamesPath(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// damage returns the paths the error must name.
		damage func(t *testing.T, f *fixture, dir string) []string
	}{
		{"not a plan file", func(t *testing.T, f *fixture, dir string) []string {
			p := taskPath(f, t, f.taskA)
			ok(t, os.WriteFile(filepath.Join(dir, filepath.FromSlash(p)), []byte("edited\n"), 0o644))
			return []string{p}
		}},
		{"bad file name", func(t *testing.T, _ *fixture, dir string) []string {
			ok(t, os.WriteFile(filepath.Join(dir, "tasks", "notes.md"), []byte("x"), 0o644))
			return []string{"tasks/notes.md"}
		}},
		{"invalid value", func(t *testing.T, f *fixture, dir string) []string {
			p := taskPath(f, t, f.taskA)
			editRecord(t, dir, p, planfile.KindTask, func(r *planfile.Task) { r.Position = 0 })
			return []string{p, "Position"}
		}},
		{"empty card key", func(t *testing.T, f *fixture, dir string) []string {
			p := "cards/task-" + f.stable(t, domain.KindTask, f.taskA) + "-jira.md"
			editRecord(t, dir, p, planfile.KindCard, func(r *planfile.Card) { r.CardKey = "" })
			return []string{p, "card_key"}
		}},
		{"self dependency", func(t *testing.T, f *fixture, dir string) []string {
			p := f.filePath(t, domain.KindMilestone, planfile.KindMilestone, f.first)
			self := f.stable(t, domain.KindMilestone, f.first)
			editRecord(t, dir, p, planfile.KindMilestone, func(r *planfile.Milestone) { r.DependsOn = []string{self} })
			return []string{p, "depends_on"}
		}},
		{"shared slug", func(t *testing.T, f *fixture, dir string) []string {
			a := f.filePath(t, domain.KindMilestone, planfile.KindMilestone, f.first)
			b := f.filePath(t, domain.KindMilestone, planfile.KindMilestone, f.second)
			editRecord(t, dir, b, planfile.KindMilestone, func(r *planfile.Milestone) { r.Slug = "first" })
			return []string{a, b, `"first"`}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, dir := exported(t)
			wants := tc.damage(t, f, dir)
			g := newTarget(t)
			_, err := g.rebuild(t.Context(), dir, RebuildOptions{DryRun: true})
			if err == nil {
				t.Fatal("no error")
			}
			for _, want := range wants {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error lacks %q: %v", want, err)
				}
			}
			g.wantEmpty(t)
		})
	}

	t.Run("no plan files", func(t *testing.T) {
		t.Parallel()
		g := newTarget(t)
		_, err := g.rebuild(t.Context(), t.TempDir(), RebuildOptions{})
		if !errors.Is(err, store.ErrNotFound) || !strings.Contains(err.Error(), "no plan files") {
			t.Fatalf("err = %v", err)
		}
	})
}

// retitlingStore changes a title right after a plan is restored.
type retitlingStore struct{ store.Store }

func (s retitlingStore) InTx(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.InTx(ctx, func(tx store.Store) error { return fn(retitlingStore{tx}) })
}

func (s retitlingStore) ListOrphanCards(ctx context.Context) ([]taskmanager.Record, error) {
	return s.Store.(store.Restorer).ListOrphanCards(ctx)
}

func (s retitlingStore) RestorePlan(ctx context.Context, p store.PlanSnapshot) error {
	if err := s.Store.(store.Restorer).RestorePlan(ctx, p); err != nil {
		return err
	}
	task, err := s.GetTask(ctx, p.Tasks[0].ID)
	if err != nil {
		return err
	}
	task.Title = "tampered"
	return s.UpdateTask(ctx, &task)
}

func TestRebuildVerificationFailureRollsBack(t *testing.T) {
	t.Parallel()
	_, dir := exported(t)
	g := newTarget(t)
	r, err := Rebuild(t.Context(), retitlingStore{g.st}, g.projectID, g.primaryID, dir, RebuildOptions{})
	ok(t, err)
	if r.OK || len(r.Differences) != 1 || r.Differences[0].Reason != ReasonDiffers ||
		!strings.HasPrefix(r.Differences[0].Path, "tasks/") {
		t.Fatalf("report = %+v", r)
	}
	g.wantEmpty(t)
}

// leftovers saves card records of resources that do not exist and returns them
// as the store lists them.
func (g *target) leftovers(t *testing.T) []taskmanager.Record {
	t.Helper()
	for _, c := range []taskmanager.Record{
		{Kind: domain.KindInitiative, EntityID: 801, Provider: "jira", Key: "OLD-1"},
		{Kind: domain.KindMilestone, EntityID: 802, Provider: "linear", Key: "OLD-2"},
		{Kind: domain.KindTask, EntityID: 803, Provider: "jira", Key: "OLD-3"},
		{Kind: domain.KindTask, EntityID: 804, Provider: "jira"},
	} {
		ok(t, g.st.SaveCard(t.Context(), c))
	}
	return must(g.st.ListOrphanCards(t.Context()))
}

func leftoverWarnings(r RebuildReport) []string {
	var out []string
	for _, w := range r.Warnings {
		if strings.Contains(w, "leftover") {
			out = append(out, w)
		}
	}
	return out
}

func TestRebuildReportsLeftoverCards(t *testing.T) {
	t.Parallel()
	_, dir := exported(t)
	g := newTarget(t)
	before := g.leftovers(t)
	want := func(verb string) []string {
		const close = "; close it in the tracker if it is still open"
		return []string{
			verb + " the leftover jira card OLD-1 of a deleted initiative" + close,
			verb + " the leftover linear card OLD-2 of a deleted milestone" + close,
			verb + " the leftover jira card OLD-3 of T-803" + close,
		}
	}

	dry, err := g.rebuild(t.Context(), dir, RebuildOptions{DryRun: true})
	ok(t, err)
	if got := leftoverWarnings(dry); !dry.OK || !slices.Equal(got, want("would remove")) {
		t.Errorf("dry run: ok = %v, warnings = %q", dry.OK, got)
	}
	if got := must(g.st.ListOrphanCards(t.Context())); !slices.Equal(got, before) {
		t.Errorf("dry run left %+v, want %+v", got, before)
	}

	r := g.mustRebuild(t, dir)
	if got := leftoverWarnings(r); !slices.Equal(got, want("removed")) {
		t.Errorf("warnings = %q", got)
	}
	if got := must(g.st.ListOrphanCards(t.Context())); len(got) != 0 {
		t.Errorf("leftovers = %+v", got)
	}
}

func TestRebuildVerificationFailureKeepsLeftoverCards(t *testing.T) {
	t.Parallel()
	_, dir := exported(t)
	g := newTarget(t)
	before := g.leftovers(t)

	r, err := Rebuild(t.Context(), retitlingStore{g.st}, g.projectID, g.primaryID, dir, RebuildOptions{})
	ok(t, err)
	if r.OK || len(leftoverWarnings(r)) != 0 {
		t.Errorf("report = %+v", r)
	}
	if got := must(g.st.ListOrphanCards(t.Context())); !slices.Equal(got, before) {
		t.Errorf("leftovers = %+v, want %+v", got, before)
	}
}

// plainStore hides that its store is a Restorer.
type plainStore struct{ store.Store }

func (s plainStore) InTx(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.InTx(ctx, func(tx store.Store) error { return fn(plainStore{tx}) })
}

func TestRebuildNeedsARestorer(t *testing.T) {
	t.Parallel()
	_, dir := exported(t)
	g := newTarget(t)
	for _, dry := range []bool{false, true} {
		r, err := Rebuild(t.Context(), plainStore{g.st}, g.projectID, g.primaryID, dir, RebuildOptions{DryRun: dry})
		if r.OK || err == nil || !strings.Contains(err.Error(), "cannot restore a plan") {
			t.Errorf("dry run %v: ok = %v, err = %v", dry, r.OK, err)
		}
	}
}

func TestRebuildWritesNoEventsOrChunks(t *testing.T) {
	t.Parallel()
	_, dir := exported(t)
	g := newTarget(t)
	g.mustRebuild(t, dir)
	counts := g.counts(t)
	if counts["tasks"] == 0 || counts["cards"] == 0 || counts["initiative_sources"] == 0 {
		t.Fatalf("counts = %v", counts)
	}
	for _, table := range []string{"events", "event_deliveries", "chunks", "index_inbox"} {
		if counts[table] != 0 {
			t.Errorf("table %s holds %d rows", table, counts[table])
		}
	}
}

func TestRebuildSavesSyncBase(t *testing.T) {
	t.Parallel()
	f, dir := exported(t)
	g := newTarget(t)
	ok(t, g.st.SaveSyncBase(t.Context(), g.projectID, []store.SyncBaseRow{{Kind: "task", Key: extraKey, Content: "stale"}}))
	g.mustRebuild(t, dir)

	want := map[string]string{}
	for _, file := range must(planfile.ReadDir(dir)) {
		if file.Kind != planfile.KindIDs {
			want[baseKind(file.Kind)+"/"+file.Key] = string(file.Data)
		}
	}
	got := map[string]string{}
	for _, r := range must(g.st.ListSyncBase(t.Context(), g.projectID)) {
		got[r.Kind+"/"+r.Key] = r.Content
	}
	if len(want) != resourceFiles || !mapsEqual(want, got) {
		t.Errorf("base = %d rows, want the %d files read", len(got), len(want))
	}

	r := must(Export(t.Context(), g.st, g.projectID, dir, ExportOptions{}))
	own := must(store.StoreID(t.Context(), g.st))
	if r.Refused || r.Changed.Count != 0 || r.Removed.Count != 0 || r.Added.Count != 1 ||
		!slices.Equal(r.Added.Keys[planfile.KindIDs], []string{own}) || own == f.storeID {
		t.Errorf("export after rebuild = %+v", r)
	}
}

func TestRebuildAvoidsTheSourcesStoreID(t *testing.T) {
	t.Parallel()
	f, dir := exported(t)
	sourceIDs := "ids/" + f.storeID + ".md"
	before := readFile(t, dir, sourceIDs)
	g := newTarget(t)
	// No generated identifier can equal it.
	const free = "100"
	calls := 0
	generate := generator(&calls, f.storeID, free)

	r, err := g.rebuild(t.Context(), dir, RebuildOptions{DryRun: true, GenerateStoreID: generate})
	ok(t, err)
	if !r.OK || calls != 0 {
		t.Fatalf("dry run: report = %+v, generator calls = %d", r, calls)
	}
	r, err = g.rebuild(t.Context(), dir, RebuildOptions{GenerateStoreID: generate})
	ok(t, err)
	if !r.OK {
		t.Fatalf("differences = %v", r.Differences)
	}
	if own := must(store.StoreID(t.Context(), g.st)); own != free || calls != 2 {
		t.Errorf("store identifier = %q after %d calls, want %q after 2", own, calls, free)
	}

	e := must(Export(t.Context(), g.st, g.projectID, dir, ExportOptions{}))
	if e.Refused || !slices.Equal(e.Added.Keys[planfile.KindIDs], []string{free}) {
		t.Errorf("export after rebuild = %+v", e)
	}
	readFile(t, dir, "ids/"+free+".md")
	if readFile(t, dir, sourceIDs) != before {
		t.Error("the source's ID file changed")
	}
}

func TestRebuildDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	_, dir := exported(t)
	before := snapshot(t, dir)
	g := newTarget(t)
	r, err := g.rebuild(t.Context(), dir, RebuildOptions{DryRun: true})
	ok(t, err)
	if !r.OK || !r.DryRun || r.Counts[planfile.KindTask] != 4 || len(r.Warnings) == 0 {
		t.Errorf("report = %+v", r)
	}
	g.wantEmpty(t)
	if !mapsEqual(before, snapshot(t, dir)) {
		t.Error("files changed")
	}
}
