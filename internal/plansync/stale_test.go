package plansync

import (
	"errors"
	"maps"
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
)

// counterRowsIn returns the counter rows of the project by kind and store.
func counterRowsIn(t *testing.T, st store.Store, projectID int64) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, r := range must(st.ListSyncBase(t.Context(), projectID)) {
		if isCounterKind(r.Kind) {
			out[r.Kind+"/"+r.Key] = r.Content
		}
	}
	return out
}

func wantCounterRows(t *testing.T, st store.Store, projectID int64, want map[string]string) {
	t.Helper()
	if got := counterRowsIn(t, st, projectID); !maps.Equal(got, want) {
		t.Errorf("counter rows = %v, want %v", got, want)
	}
}

func own(seen, issued int, storeID string) map[string]string {
	return map[string]string{
		"counter_seen/" + storeID:   strconv.Itoa(seen),
		"counter_issued/" + storeID: strconv.Itoa(issued),
	}
}

func wantCounterFiles(t *testing.T, dir string, want map[string]int64) {
	t.Helper()
	if got := must(planfile.ReadCounters(dir)); !maps.Equal(got, want) {
		t.Errorf("counter files = %v, want %v", got, want)
	}
}

func copyDir(t *testing.T, from string) string {
	t.Helper()
	to := filepath.Join(t.TempDir(), "plan")
	ok(t, os.CopyFS(to, os.DirFS(from)))
	return to
}

func restoreDir(t *testing.T, from, to string) {
	t.Helper()
	ok(t, os.RemoveAll(to))
	ok(t, os.CopyFS(to, os.DirFS(from)))
}

func (f *fixture) importFrom(t *testing.T, dir string, opts ImportOptions) ImportReport {
	t.Helper()
	return must(Import(t.Context(), f.st, f.svc, f.projectID, dir, opts))
}

func (f *fixture) everyRow(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, r := range must(f.st.ListSyncBase(t.Context(), f.projectID)) {
		out[r.Kind+"/"+r.Key] = r.Content + r.SyncedAt.String()
	}
	return out
}

// outdated returns a fixture whose plan directory was put back to export 1 after
// export 2 added a task and renamed another.
func outdated(t *testing.T) (f *fixture, dir string, added int64) {
	t.Helper()
	f, dir = exported(t)
	old := copyDir(t, dir)
	added = idOf(domain.KindTask, must(f.svc.CreateTask(t.Context(), service.TaskInput{MilestoneID: f.second, Title: "Newer"})).ID)
	rename(t, f.svc, f.taskA, "Newer title")
	f.export(t, dir, ExportOptions{})
	wantCounterFiles(t, dir, map[string]int64{f.storeID: 2})
	restoreDir(t, old, dir)
	return f, dir, added
}

func TestImportStaleRefused(t *testing.T) {
	t.Parallel()
	f, dir, _ := outdated(t)
	files, rows, plan := snapshot(t, dir), f.everyRow(t), resources(f.collect(t))
	want := []StaleStore{{Store: f.storeID, Files: 1, Database: 2}}

	for _, opts := range []ImportOptions{{}, {DryRun: true}, {All: TakeTheirs}} {
		r := f.importFrom(t, dir, opts)
		if !r.Refused || !slices.Equal(r.Stale, want) {
			t.Errorf("%+v: report = %+v", opts, r)
		}
		_, updated, deleted, _ := r.Counts()
		if opts.DryRun && (updated != 1 || deleted != 1) {
			t.Errorf("the dry run lists %d updates and %d deletes", updated, deleted)
		}
		if !opts.DryRun && len(r.Changes) != 0 {
			t.Errorf("the refusal lists changes: %+v", r.Changes)
		}
	}
	if !maps.Equal(rows, f.everyRow(t)) || !maps.Equal(plan, resources(f.collect(t))) || !maps.Equal(files, snapshot(t, dir)) {
		t.Error("a refused import changed something")
	}
}

func TestImportStaleAllowed(t *testing.T) {
	t.Parallel()
	for _, edit := range []bool{false, true} {
		t.Run("edit="+strconv.FormatBool(edit), func(t *testing.T) {
			t.Parallel()
			f, dir, added := outdated(t)
			dry := f.importFrom(t, dir, ImportOptions{DryRun: true, AllowStale: true})
			if dry.Refused || len(dry.Stale) != 1 {
				t.Errorf("dry run = %+v", dry)
			}
			wantCounterRows(t, f.st, f.projectID, own(2, 2, f.storeID))

			r := f.importFrom(t, dir, ImportOptions{AllowStale: true})
			if _, updated, deleted, conflicts := r.Counts(); r.Refused || updated != 1 || deleted != 1 || conflicts != 0 {
				t.Fatalf("report = %+v", r)
			}
			if _, err := f.st.GetTask(t.Context(), added); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("the newer task is still there: %v", err)
			}
			wantCounterRows(t, f.st, f.projectID, own(1, 2, f.storeID))
			if s := f.status(t, dir); len(s.Stale) != 0 {
				t.Errorf("status = %+v", s)
			}

			if edit {
				rename(t, f.svc, f.taskB, "After")
			}
			if x := f.export(t, dir, ExportOptions{}); x.Refused || !x.CounterWritten || len(x.Stale) != 0 {
				t.Fatalf("export = %+v", x)
			}
			wantCounterFiles(t, dir, map[string]int64{f.storeID: 3})
			wantCounterRows(t, f.st, f.projectID, own(3, 3, f.storeID))
			if s := f.status(t, dir); len(s.Stale) != 0 || !s.InSync {
				t.Errorf("status = %+v", s)
			}
		})
	}
}

func TestExportStaleRefusedAndForced(t *testing.T) {
	t.Parallel()
	f, dir, _ := outdated(t)
	files, rows := snapshot(t, dir), f.everyRow(t)
	want := []StaleStore{{Store: f.storeID, Files: 1, Database: 2}}

	for _, opts := range []ExportOptions{{}, {DryRun: true}} {
		r := f.export(t, dir, opts)
		if !r.Refused || !slices.Equal(r.Stale, want) || len(r.Unimported) != 0 || r.Added.Count+r.Changed.Count+r.Removed.Count != 0 {
			t.Errorf("%+v: report = %+v", opts, r)
		}
	}
	if !maps.Equal(files, snapshot(t, dir)) || !maps.Equal(rows, f.everyRow(t)) {
		t.Error("a refused export changed something")
	}

	if r := f.export(t, dir, ExportOptions{DryRun: true, Force: true}); r.Refused {
		t.Errorf("forced dry run = %+v", r)
	}
	if !maps.Equal(files, snapshot(t, dir)) || !maps.Equal(rows, f.everyRow(t)) {
		t.Error("a dry run changed something")
	}

	if r := f.export(t, dir, ExportOptions{Force: true}); r.Refused {
		t.Fatalf("report = %+v", r)
	}
	wantCounterFiles(t, dir, map[string]int64{f.storeID: 3})
	wantCounterRows(t, f.st, f.projectID, own(3, 3, f.storeID))
	s := f.status(t, dir)
	if !s.InSync || len(s.Stale) != 0 {
		t.Errorf("status = %+v", s)
	}
}

// sharedCounters returns a pair whose second database has imported, so that the
// first has seen the second's export 2, and the second's store identifier.
func sharedCounters(t *testing.T) (p *pair, other string) {
	t.Helper()
	p = newPair(t)
	other = must(store.EnsureStoreID(t.Context(), p.here.st))
	rename(t, p.svc, p.there.taskA, "One")
	p.publishHere(t)
	p.there.importFrom(t, p.dir, ImportOptions{})
	rename(t, p.svc, p.there.taskA, "Two")
	p.publishHere(t)
	p.there.importFrom(t, p.dir, ImportOptions{})
	wantCounterFiles(t, p.dir, map[string]int64{p.there.storeID: 1, other: 2})
	return p, other
}

func TestStaleCounterOfAnotherStore(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		files int64
	}{{"lowered", 1}, {"deleted", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, other := sharedCounters(t)
			path := filepath.Join(p.dir, "counters", other)
			if tc.files == 0 {
				ok(t, os.Remove(path))
			} else {
				ok(t, planfile.WriteCounter(p.dir, other, tc.files))
			}
			rename(t, p.there.svc, p.there.taskB, "Differs")
			want := []StaleStore{{Store: other, Files: tc.files, Database: 2}}
			files := snapshot(t, p.dir)

			if r := p.there.importFrom(t, p.dir, ImportOptions{}); !r.Refused || !slices.Equal(r.Stale, want) {
				t.Errorf("import = %+v", r)
			}
			if r := p.there.export(t, p.dir, ExportOptions{}); !r.Refused || !slices.Equal(r.Stale, want) {
				t.Errorf("export = %+v", r)
			}
			if s := p.there.status(t, p.dir); !slices.Equal(s.Stale, want) || s.InSync {
				t.Errorf("status = %+v", s)
			}
			if !maps.Equal(files, snapshot(t, p.dir)) {
				t.Error("files changed")
			}

			if r := p.there.export(t, p.dir, ExportOptions{Force: true}); r.Refused {
				t.Fatalf("forced export = %+v", r)
			}
			rows := own(2, 2, p.there.storeID)
			if tc.files > 0 {
				rows["counter_seen/"+other] = "1"
			}
			wantCounterRows(t, p.there.st, p.there.projectID, rows)
			if s := p.there.status(t, p.dir); !s.InSync || len(s.Stale) != 0 {
				t.Errorf("status after --force = %+v", s)
			}
		})
	}
}

func TestStaleCounterAllowedOnImport(t *testing.T) {
	t.Parallel()
	p, other := sharedCounters(t)
	ok(t, os.Remove(filepath.Join(p.dir, "counters", other)))
	rename(t, p.there.svc, p.there.taskB, "Differs")
	if r := p.there.importFrom(t, p.dir, ImportOptions{AllowStale: true}); r.Refused || len(r.Stale) != 1 {
		t.Fatalf("report = %+v", r)
	}
	wantCounterRows(t, p.there.st, p.there.projectID, own(1, 1, p.there.storeID))
}

func TestStaleCountersWithIdenticalFilesAreAccepted(t *testing.T) {
	t.Parallel()
	// Lowers the other store's counter and removes this one's, leaving the
	// resource files as the database has them.
	lower := func(t *testing.T) (*pair, string) {
		t.Helper()
		p, other := sharedCounters(t)
		ok(t, planfile.WriteCounter(p.dir, other, 1))
		ok(t, os.Remove(filepath.Join(p.dir, "counters", p.there.storeID)))
		if s := p.there.status(t, p.dir); len(s.Stale) != 0 || !s.InSync {
			t.Fatalf("status = %+v", s)
		}
		return p, other
	}
	t.Run("import", func(t *testing.T) {
		t.Parallel()
		p, other := lower(t)
		if r := p.there.importFrom(t, p.dir, ImportOptions{DryRun: true}); r.Refused || len(r.Stale) != 0 {
			t.Errorf("dry run = %+v", r)
		}
		wantCounterRows(t, p.there.st, p.there.projectID, map[string]string{
			"counter_seen/" + p.there.storeID: "1", "counter_issued/" + p.there.storeID: "1", "counter_seen/" + other: "2",
		})
		if r := p.there.importFrom(t, p.dir, ImportOptions{}); r.Refused || len(r.Stale) != 0 {
			t.Fatalf("import = %+v", r)
		}
		wantCounterRows(t, p.there.st, p.there.projectID, map[string]string{
			"counter_issued/" + p.there.storeID: "1", "counter_seen/" + other: "1",
		})
	})
	t.Run("export", func(t *testing.T) {
		t.Parallel()
		p, other := lower(t)
		r := p.there.export(t, p.dir, ExportOptions{})
		if r.Refused || len(r.Stale) != 0 || !r.CounterWritten {
			t.Fatalf("export = %+v", r)
		}
		wantCounterFiles(t, p.dir, map[string]int64{p.there.storeID: 1, other: 1})
		rows := own(1, 1, p.there.storeID)
		rows["counter_seen/"+other] = "1"
		wantCounterRows(t, p.there.st, p.there.projectID, rows)
	})
}

func TestCounterTeammateFlow(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	a, b := p.there.storeID, must(store.EnsureStoreID(t.Context(), p.here.st))
	wantCounterFiles(t, p.dir, map[string]int64{a: 1})

	imports := func(r ImportReport) {
		t.Helper()
		if r.Refused || len(r.Stale) != 0 || r.NeedsPerson() {
			t.Fatalf("import = %+v", r)
		}
	}
	for round := range 3 {
		rename(t, p.there.svc, p.there.taskA, "A "+strconv.Itoa(round))
		p.publish(t)
		imports(p.pull(t, ImportOptions{}))
		rename(t, p.svc, p.there.taskB, "B "+strconv.Itoa(round))
		p.publishHere(t)
		imports(p.there.importFrom(t, p.dir, ImportOptions{}))
	}
	wantCounterFiles(t, p.dir, map[string]int64{a: 4, b: 3})

	for _, r := range []ExportReport{
		p.there.export(t, p.dir, ExportOptions{}),
		must(Export(t.Context(), p.here.st, p.here.projectID, p.dir, ExportOptions{})),
	} {
		if r.Refused || r.CounterWritten {
			t.Errorf("export with no changes = %+v", r)
		}
	}
	wantCounterFiles(t, p.dir, map[string]int64{a: 4, b: 3})
}

func TestCounterFirstExport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "plan")
	f.export(t, dir, ExportOptions{DryRun: true})
	wantCounterFiles(t, dir, map[string]int64{})
	wantCounterRows(t, f.st, f.projectID, map[string]string{})

	if r := f.export(t, dir, ExportOptions{}); !r.CounterWritten {
		t.Errorf("report = %+v", r)
	}
	wantCounterFiles(t, dir, map[string]int64{f.storeID: 1})
	wantCounterRows(t, f.st, f.projectID, own(1, 1, f.storeID))

	// A plan exported before there were counters gets one with no other change.
	ok(t, os.RemoveAll(filepath.Join(dir, "counters")))
	ok(t, f.st.DeleteSyncBase(t.Context(), f.projectID, []store.SyncBaseKey{
		{Kind: kindCounterSeen, Key: f.storeID}, {Kind: kindCounterIssued, Key: f.storeID},
	}))
	r := f.export(t, dir, ExportOptions{})
	if !r.CounterWritten || r.Added.Count+r.Changed.Count+r.Removed.Count != 0 {
		t.Errorf("report = %+v", r)
	}
	wantCounterFiles(t, dir, map[string]int64{f.storeID: 1})
}

func TestCounterRisesWithEveryKindOfChange(t *testing.T) {
	t.Parallel()
	f, dir := exported(t)
	must(f.svc.CreateTask(t.Context(), service.TaskInput{MilestoneID: f.second, Title: "Added"}))
	f.export(t, dir, ExportOptions{})
	wantCounterFiles(t, dir, map[string]int64{f.storeID: 2})
	rename(t, f.svc, f.taskA, "Changed")
	f.export(t, dir, ExportOptions{})
	wantCounterFiles(t, dir, map[string]int64{f.storeID: 3})
	ok(t, f.st.DeleteTask(t.Context(), f.taskC))
	f.export(t, dir, ExportOptions{})
	wantCounterFiles(t, dir, map[string]int64{f.storeID: 4})
	wantCounterRows(t, f.st, f.projectID, own(4, 4, f.storeID))
}

func TestCounterSurvivesAFailedBaseSave(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "plan")
	if _, err := Export(t.Context(), failingStore{f.st}, f.projectID, dir, ExportOptions{}); err == nil {
		t.Fatal("no error")
	}
	wantCounterFiles(t, dir, map[string]int64{f.storeID: 1})
	f.export(t, dir, ExportOptions{})
	wantCounterFiles(t, dir, map[string]int64{f.storeID: 1})
	wantCounterRows(t, f.st, f.projectID, own(1, 1, f.storeID))
}

func TestCounterRowsAfterRebuild(t *testing.T) {
	t.Parallel()
	f, dir := exported(t)
	ok(t, planfile.WriteCounter(dir, "abc", 5))

	other := newTarget(t)
	other.mustRebuild(t, dir)
	wantCounterRows(t, other.st, other.projectID, map[string]string{"counter_seen/" + f.storeID: "1", "counter_seen/abc": "5"})

	// The same clone again: what it issued before stays.
	g := newTarget(t)
	must(g.st.SetMetaIfAbsent(t.Context(), store.StoreIDMetaKey, f.storeID))
	ok(t, g.st.SaveSyncBase(t.Context(), g.projectID, []store.SyncBaseRow{
		{Kind: kindCounterIssued, Key: f.storeID, Content: "9"},
		{Kind: kindCounterSeen, Key: "gone", Content: "3"},
	}))
	g.mustRebuild(t, dir)
	wantCounterRows(t, g.st, g.projectID, map[string]string{
		"counter_issued/" + f.storeID: "9", "counter_seen/" + f.storeID: "1", "counter_seen/abc": "5",
	})
	must(Export(t.Context(), g.st, g.projectID, dir, ExportOptions{}))
	wantCounterFiles(t, dir, map[string]int64{f.storeID: 10, "abc": 5})

	fresh := newTarget(t)
	must(fresh.st.SetMetaIfAbsent(t.Context(), store.StoreIDMetaKey, f.storeID))
	fresh.mustRebuild(t, dir)
	wantCounterRows(t, fresh.st, fresh.projectID, map[string]string{
		"counter_issued/" + f.storeID: "10", "counter_seen/" + f.storeID: "10", "counter_seen/abc": "5",
	})
}

func TestCounterConflictMarkersAreRefused(t *testing.T) {
	t.Parallel()
	f, dir := exported(t)
	path := filepath.Join(dir, "counters", f.storeID)
	ok(t, os.WriteFile(path, []byte("<<<<<<< HEAD\n2\n=======\n3\n>>>>>>> other\n"), 0o644))
	g := newTarget(t)
	files, rows := snapshot(t, dir), f.everyRow(t)

	for name, run := range map[string]func() error{
		"import": func() error {
			_, err := Import(t.Context(), f.st, f.svc, f.projectID, dir, ImportOptions{AllowStale: true})
			return err
		},
		"export": func() error {
			_, err := Export(t.Context(), f.st, f.projectID, dir, ExportOptions{Force: true})
			return err
		},
		"status": func() error {
			_, err := Status(t.Context(), f.st, f.projectID, dir)
			return err
		},
		"rebuild": func() error {
			_, err := g.rebuild(t.Context(), dir, RebuildOptions{})
			return err
		},
	} {
		err := run()
		if !errors.Is(err, planfile.ErrInvalid) || !strings.Contains(err.Error(), "counters/"+f.storeID) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if !maps.Equal(files, snapshot(t, dir)) || !maps.Equal(rows, f.everyRow(t)) {
		t.Error("something changed")
	}
	g.wantEmpty(t)
}

func TestStaleNoticeNamesStoresAndOverride(t *testing.T) {
	t.Parallel()
	got := StaleNotice([]StaleStore{{Store: "abc", Files: 0, Database: 2}, {Store: "xyz", Files: 3, Database: 4}}, "override")
	want := "the plan files are older than the last sync:\n" +
		"  store abc: the files are at export 0, the database has seen 2\n" +
		"  store xyz: the files are at export 3, the database has seen 4\n" +
		"update the checkout (pull, or merge the branch with the newer plan), or override"
	if got != want {
		t.Errorf("notice = %q, want %q", got, want)
	}
}
