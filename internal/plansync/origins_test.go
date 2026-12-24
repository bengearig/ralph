package plansync

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

func originRows(t *testing.T, st store.Store, projectID int64) []store.OriginID {
	t.Helper()
	return must(st.ListOriginIDsByProject(t.Context(), projectID))
}

// originsOf returns the rows of one other clone as "kind id" to display number.
func originsOf(t *testing.T, st store.Store, projectID int64, storeID string) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	for _, o := range originRows(t, st, projectID) {
		if o.StoreID == storeID {
			out[ref(o.Kind, o.EntityID)] = o.Display
		}
	}
	return out
}

func TestOriginsFromIDFiles(t *testing.T) {
	t.Parallel()
	entry := func(kind planfile.Kind, display, stable string) planfile.IDEntry {
		return planfile.IDEntry{Kind: kind, Display: display, StableID: stable}
	}
	files := []planfile.IDFile{
		{Store: "own", Entries: []planfile.IDEntry{entry(planfile.KindTask, "T-1", "a")}},
		{Store: "one", Entries: []planfile.IDEntry{
			entry(planfile.KindTask, "T-7", "a"),
			entry(planfile.KindTask, "T-8", "gone"),
			entry(planfile.KindMilestone, "M-2", "m"),
			entry(planfile.KindNote, "M-3", "n"),
			entry(planfile.KindDocument, "D-0", "d"),
			entry(planfile.KindCard, "T-1", "a"),
		}},
		{Store: "two", Entries: []planfile.IDEntry{
			entry(planfile.KindTask, "T-4", "a"),
			entry(planfile.KindInitiative, "I-3", "i"),
			entry(planfile.KindNote, "N-9", "n"),
			entry(planfile.KindDocument, "D-5", "d"),
		}},
	}
	local := map[planfile.Kind]map[string]int64{
		planfile.KindInitiative: {"i": 3},
		planfile.KindMilestone:  {"m": 20},
		planfile.KindTask:       {"a": 4},
		planfile.KindNote:       {"n": 30},
		planfile.KindDocument:   {"d": 40},
	}
	got := OriginsFromIDFiles(files, "own", func(k planfile.Kind, stable string) (int64, bool) {
		id, ok := local[k][stable]
		return id, ok
	})
	row := func(kind domain.Kind, id int64, storeID string, display int64) store.OriginID {
		return store.OriginID{Kind: kind, EntityID: id, StoreID: storeID, Display: display}
	}
	want := []store.OriginID{
		row(domain.KindTask, 4, "one", 7),
		row(domain.KindMilestone, 20, "one", 2),
		row(domain.KindTask, 4, "two", 4),
		row(domain.KindInitiative, 3, "two", 3),
		row(domain.KindNote, 30, "two", 9),
		row(domain.KindDocument, 40, "two", 5),
	}
	if !slices.Equal(got, want) {
		t.Errorf("rows = %+v, want %+v", got, want)
	}
}

// diverged is a pair in which each clone has created a task under the same
// display number, so that theirs gets the next one here after an import.
type diverged struct {
	*pair
	theirs, ours int64
}

func newDiverged(t *testing.T) diverged {
	t.Helper()
	p := newPair(t)
	create := func(svc *service.Service, title string) int64 {
		milestone := p.task(t, p.there.taskC).MilestoneID
		v := must(svc.CreateTask(t.Context(), service.TaskInput{MilestoneID: milestone, Title: title}))
		return idOf(domain.KindTask, v.ID)
	}
	d := diverged{pair: p}
	d.ours = create(p.svc, "Ours")
	d.theirs = create(p.there.svc, "Theirs")
	if d.ours != d.theirs {
		t.Fatalf("tasks are T-%d and T-%d, want one number", d.ours, d.theirs)
	}
	p.publish(t)
	return d
}

// imported returns the task here that was created there.
func (d diverged) imported(t *testing.T) int64 {
	t.Helper()
	want := d.there.stable(t, domain.KindTask, d.theirs)
	tasks := must(d.here.st.ListTasks(t.Context(), store.TaskFilter{ProjectID: d.here.projectID}))
	i := slices.IndexFunc(tasks, func(v domain.Task) bool { return v.StableID == want })
	if i < 0 {
		t.Fatal("their task was not imported")
	}
	return tasks[i].ID
}

func TestImportRecordsOriginIDs(t *testing.T) {
	t.Parallel()
	d := newDiverged(t)
	d.pull(t, ImportOptions{})

	here := d.imported(t)
	if here == d.theirs {
		t.Fatalf("the imported task kept T-%d", here)
	}
	got := originsOf(t, d.here.st, d.here.projectID, d.there.storeID)
	if got[ref(domain.KindTask, here)] != d.theirs {
		t.Errorf("origin of T-%d = %d, want %d", here, got[ref(domain.KindTask, here)], d.theirs)
	}
	if a := ref(domain.KindTask, d.there.taskA); got[a] != d.there.taskA {
		t.Errorf("origin of %s, which has the same number there, = %d", a, got[a])
	}
	if _, has := got[ref(domain.KindTask, d.ours)]; has {
		t.Error("the task only here has an origin ID")
	}
	own := must(store.StoreID(t.Context(), d.here.st))
	if rows := originsOf(t, d.here.st, d.here.projectID, own); len(rows) != 0 {
		t.Errorf("rows of this store = %v", rows)
	}
}

func TestImportRefreshesOriginIDs(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	a := p.there.stable(t, domain.KindTask, p.there.taskA)
	key := ref(domain.KindTask, p.there.taskA)
	third := planfile.IDFile{Store: "third", Entries: []planfile.IDEntry{{Kind: planfile.KindTask, Display: "T-50", StableID: a}}}
	writeRecord(t, p.dir, third)
	p.pull(t, ImportOptions{})
	if got := originsOf(t, p.here.st, p.here.projectID, "third"); len(got) != 1 || got[key] != 50 {
		t.Fatalf("rows = %v", got)
	}

	third.Entries[0].Display = "T-51"
	writeRecord(t, p.dir, third)
	p.pull(t, ImportOptions{DryRun: true})
	if got := originsOf(t, p.here.st, p.here.projectID, "third"); got[key] != 50 {
		t.Errorf("a dry run changed the rows to %v", got)
	}
	p.pull(t, ImportOptions{})
	if got := originsOf(t, p.here.st, p.here.projectID, "third"); len(got) != 1 || got[key] != 51 {
		t.Errorf("rows after the change = %v", got)
	}

	ok(t, os.Remove(third.Path(p.dir)))
	p.pull(t, ImportOptions{})
	if got := originsOf(t, p.here.st, p.here.projectID, "third"); len(got) != 0 {
		t.Errorf("rows after the file went = %v", got)
	}
	if got := originsOf(t, p.here.st, p.here.projectID, p.there.storeID); got[key] != p.there.taskA {
		t.Errorf("the other clone's rows = %v", got)
	}
}

func TestRebuildRecordsOriginIDs(t *testing.T) {
	t.Parallel()
	f, dir := exported(t)
	entries := idEntriesOf(t, f.collect(t))
	writeRecord(t, dir, idFile(t, "zzz", entries, 100))
	g := newTarget(t)
	g.mustRebuild(t, dir)

	want := []store.OriginID{}
	for _, e := range entries {
		kind, num, parsed := parseEntry(e)
		if !parsed {
			t.Fatalf("entry %+v", e)
		}
		for _, o := range []struct {
			storeID string
			add     int64
		}{{f.storeID, 0}, {"zzz", 100}} {
			want = append(want, store.OriginID{Kind: kind, EntityID: num, StoreID: o.storeID, Display: num + o.add})
		}
	}
	slices.SortFunc(want, func(a, b store.OriginID) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.EntityID, b.EntityID), cmp.Compare(a.StoreID, b.StoreID))
	})
	if got := originRows(t, g.st, g.projectID); !slices.Equal(got, want) {
		t.Errorf("rows = %+v\nwant %+v", got, want)
	}
}

var errOrigins = errors.New("origin IDs are not saved")

// failingOrigins fails to save origin IDs, after the sync base of the same
// transaction is written.
type failingOrigins struct{ store.Store }

func (s failingOrigins) InTx(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.InTx(ctx, func(tx store.Store) error { return fn(failingOrigins{tx}) })
}

func (s failingOrigins) SaveOriginIDs(context.Context, []store.OriginID) error { return errOrigins }

func (s failingOrigins) ListOrphanCards(ctx context.Context, projectID int64) ([]taskmanager.Record, error) {
	return s.Store.(store.Restorer).ListOrphanCards(ctx, projectID)
}

func (s failingOrigins) RestoreDatabase(ctx context.Context, d store.DatabaseSnapshot) error {
	return s.Store.(store.Restorer).RestoreDatabase(ctx, d)
}

func (s failingOrigins) CheckDatabaseRestore(ctx context.Context, d store.DatabaseSnapshot) error {
	return s.Store.(store.Restorer).CheckDatabaseRestore(ctx, d)
}

func (s failingOrigins) RestorePlan(ctx context.Context, p store.PlanSnapshot) error {
	return s.Store.(store.Restorer).RestorePlan(ctx, p)
}

func TestOriginIDsSavedWithBase(t *testing.T) {
	t.Parallel()

	t.Run("import", func(t *testing.T) {
		t.Parallel()
		d := newDiverged(t)
		base, rows := d.base(t), originRows(t, d.here.st, d.here.projectID)

		_, err := Import(t.Context(), failingOrigins{d.here.st}, d.svc, d.here.projectID, d.dir, ImportOptions{})
		if !errors.Is(err, errOrigins) {
			t.Fatalf("err = %v", err)
		}
		if !mapsEqual(base, d.base(t)) {
			t.Error("the sync base was saved without the origin IDs")
		}
		if got := originRows(t, d.here.st, d.here.projectID); !slices.Equal(got, rows) {
			t.Errorf("rows = %+v, want %+v", got, rows)
		}
	})

	t.Run("rebuild", func(t *testing.T) {
		t.Parallel()
		_, dir := exported(t)
		g := newTarget(t)
		_, err := Rebuild(t.Context(), failingOrigins{g.st}, g.projectID, g.primaryID, dir, RebuildOptions{})
		if !errors.Is(err, errOrigins) {
			t.Fatalf("err = %v", err)
		}
		g.wantEmpty(t)
	})
}
