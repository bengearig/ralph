package plansync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/store"
)

const (
	resourceFiles = 21
	extraKey      = "00000000-0000-7000-8000-000000000001"
)

func (f *fixture) export(t *testing.T, dir string, opts ExportOptions) ExportReport {
	t.Helper()
	return must(Export(t.Context(), f.st, f.projectID, dir, opts))
}

func (f *fixture) base(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, r := range must(f.st.ListSyncBase(t.Context(), f.projectID)) {
		if !isCounterKind(r.Kind) {
			out[r.Kind+"/"+r.Key] = r.Content
		}
	}
	return out
}

func readFile(t *testing.T, dir, rel string) string {
	t.Helper()
	return string(must(os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))))
}

// snapshot returns the content of every file under dir, by relative path.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	ok(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := must(filepath.Rel(dir, p))
		out[filepath.ToSlash(rel)] = string(must(os.ReadFile(p)))
		return nil
	}))
	return out
}

func taskPath(f *fixture, t *testing.T, id int64) string {
	t.Helper()
	return "tasks/" + f.stable(t, domain.KindTask, id) + ".md"
}

func TestExportFirstTime(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "plan")
	r := f.export(t, dir, ExportOptions{})
	if r.Refused || r.Added.Count != resourceFiles+1 || r.Changed.Count != 0 || r.Removed.Count != 0 || r.Unchanged.Count != 0 {
		t.Fatalf("report = %+v", r)
	}
	if len(r.Added.Keys[planfile.KindTask]) != 4 || len(r.Added.Keys[planfile.KindIDs]) != 1 {
		t.Errorf("added keys = %v", r.Added.Keys)
	}
	got, err := planfile.ReadDir(dir)
	ok(t, err)
	want := f.collect(t)
	if len(got) != len(want.Files) {
		t.Fatalf("%d files written, want %d", len(got), len(want.Files))
	}
	for i := range got {
		if got[i].Path != want.Files[i].Path || string(got[i].Data) != string(want.Files[i].Data) {
			t.Errorf("file %s differs from the collected plan", got[i].Path)
		}
	}
	base := f.base(t)
	if len(base) != resourceFiles {
		t.Errorf("%d base rows, want %d", len(base), resourceFiles)
	}
	for _, file := range want.Files {
		if file.Kind == planfile.KindIDs {
			continue
		}
		if base[baseKind(file.Kind)+"/"+file.Key] != string(file.Data) {
			t.Errorf("base row of %s does not hold the file text", file.Path)
		}
	}
}

func TestExportIsIdempotent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "plan")
	f.export(t, dir, ExportOptions{})
	before, baseBefore := snapshot(t, dir), f.base(t)
	r := f.export(t, dir, ExportOptions{})
	if r.Refused || r.Added.Count != 0 || r.Changed.Count != 0 || r.Removed.Count != 0 || r.Unchanged.Count != resourceFiles+1 {
		t.Fatalf("report = %+v", r)
	}
	if after := snapshot(t, dir); !mapsEqual(before, after) {
		t.Error("files changed")
	}
	if !mapsEqual(baseBefore, f.base(t)) {
		t.Error("base changed")
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, found := b[k]; !found || w != v {
			return false
		}
	}
	return true
}

func TestExportUpdatesChangedResource(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "plan")
	f.export(t, dir, ExportOptions{})
	before, baseBefore := snapshot(t, dir), f.base(t)

	tk := must(f.st.GetTask(t.Context(), f.taskB))
	tk.Title = "Task B renamed"
	ok(t, f.st.UpdateTask(t.Context(), &tk))

	r := f.export(t, dir, ExportOptions{})
	path := taskPath(f, t, f.taskB)
	if r.Refused || r.Changed.Count != 1 || r.Added.Count != 0 || r.Removed.Count != 0 || !slices.Equal(r.Changed.Paths(), []string{path}) {
		t.Fatalf("report = %+v", r)
	}
	after := snapshot(t, dir)
	before["counters/"+f.storeID] = "2\n"
	for p, v := range before {
		if p == path {
			if after[p] == v || !strings.Contains(after[p], "Task B renamed") {
				t.Errorf("%s was not rewritten", p)
			}
		} else if after[p] != v {
			t.Errorf("%s changed", p)
		}
	}
	baseAfter := f.base(t)
	for k, v := range baseBefore {
		if k == "task/"+f.stable(t, domain.KindTask, f.taskB) {
			if baseAfter[k] == v || baseAfter[k] != after[path] {
				t.Errorf("base row %s not updated", k)
			}
		} else if baseAfter[k] != v {
			t.Errorf("base row %s changed", k)
		}
	}
}

func TestExportRemovesDeletedResource(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "plan")
	f.export(t, dir, ExportOptions{})
	path := taskPath(f, t, f.taskC)
	key := f.stable(t, domain.KindTask, f.taskC)
	ok(t, f.st.DeleteTask(t.Context(), f.taskC))

	r := f.export(t, dir, ExportOptions{})
	if r.Refused || r.Removed.Count != 1 || !slices.Equal(r.Removed.Paths(), []string{path}) {
		t.Fatalf("report = %+v", r)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(path))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("file still there: %v", err)
	}
	if _, found := f.base(t)["task/"+key]; found {
		t.Error("base row still there")
	}
}

func TestExportRefusesUnimportedChange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reason string
		mutate       func(t *testing.T, f *fixture, dir string) string
	}{
		{"edited", ReasonChanged, func(t *testing.T, f *fixture, dir string) string {
			p := taskPath(f, t, f.taskA)
			ok(t, os.WriteFile(filepath.Join(dir, filepath.FromSlash(p)), []byte(readFile(t, dir, p)+"\nedited\n"), 0o644))
			return p
		}},
		{"added", ReasonNew, func(t *testing.T, f *fixture, dir string) string {
			p := "tasks/" + extraKey + ".md"
			src := taskPath(f, t, f.taskA)
			ok(t, os.WriteFile(filepath.Join(dir, filepath.FromSlash(p)), []byte(readFile(t, dir, src)), 0o644))
			return p
		}},
		{"deleted", ReasonRemoved, func(t *testing.T, f *fixture, dir string) string {
			p := taskPath(f, t, f.taskA)
			ok(t, os.Remove(filepath.Join(dir, filepath.FromSlash(p))))
			return p
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			dir := filepath.Join(t.TempDir(), "plan")
			f.export(t, dir, ExportOptions{})
			p := tc.mutate(t, f, dir)
			tk := must(f.st.GetTask(t.Context(), f.taskB))
			tk.Title = "Local edit"
			ok(t, f.st.UpdateTask(t.Context(), &tk))
			files, baseBefore := snapshot(t, dir), f.base(t)

			r := f.export(t, dir, ExportOptions{})
			if !r.Refused || len(r.Unimported) != 1 || r.Unimported[0].Path != p || r.Unimported[0].Reason != tc.reason {
				t.Fatalf("report = %+v, want %s %q", r, p, tc.reason)
			}
			if !mapsEqual(files, snapshot(t, dir)) || !mapsEqual(baseBefore, f.base(t)) {
				t.Error("a refused export wrote something")
			}
		})
	}
}

func TestExportForceOverwrites(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "plan")
	f.export(t, dir, ExportOptions{})
	want := snapshot(t, dir)
	edited := taskPath(f, t, f.taskA)
	extra := "tasks/" + extraKey + ".md"
	ok(t, os.WriteFile(filepath.Join(dir, filepath.FromSlash(edited)), []byte("junk\n"), 0o644))
	ok(t, os.WriteFile(filepath.Join(dir, filepath.FromSlash(extra)), []byte("junk\n"), 0o644))
	gone := taskPath(f, t, f.taskB)
	ok(t, os.Remove(filepath.Join(dir, filepath.FromSlash(gone))))

	r := f.export(t, dir, ExportOptions{Force: true})
	if r.Refused || len(r.Unimported) != 3 || r.Changed.Count != 1 || r.Added.Count != 1 || r.Removed.Count != 1 {
		t.Fatalf("report = %+v", r)
	}
	want["counters/"+f.storeID] = "2\n"
	if !mapsEqual(want, snapshot(t, dir)) {
		t.Error("files do not match the database")
	}
	if len(f.base(t)) != resourceFiles {
		t.Errorf("%d base rows, want %d", len(f.base(t)), resourceFiles)
	}
}

func TestExportDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "plan")
	r := f.export(t, dir, ExportOptions{DryRun: true})
	if !r.DryRun || r.Added.Count != resourceFiles+1 {
		t.Fatalf("report = %+v", r)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("plan directory exists: %v", err)
	}
	if len(f.base(t)) != 0 {
		t.Error("base rows saved")
	}

	f.export(t, dir, ExportOptions{})
	tk := must(f.st.GetTask(t.Context(), f.taskB))
	tk.Title = "Local edit"
	ok(t, f.st.UpdateTask(t.Context(), &tk))
	files, base := snapshot(t, dir), f.base(t)
	r = f.export(t, dir, ExportOptions{DryRun: true})
	if r.Changed.Count != 1 {
		t.Errorf("report = %+v", r)
	}
	if !mapsEqual(files, snapshot(t, dir)) || !mapsEqual(base, f.base(t)) {
		t.Error("a dry run wrote something")
	}
}

type failingStore struct{ store.Store }

func (s failingStore) SaveSyncBase(context_ context.Context, _ int64, _ []store.SyncBaseRow) error {
	return errors.New("disk full")
}

func (s failingStore) InTx(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.InTx(ctx, func(tx store.Store) error { return fn(failingStore{tx}) })
}

func TestExportBaseSaveFailureMessage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "plan")
	_, err := Export(t.Context(), failingStore{f.st}, f.projectID, dir, ExportOptions{})
	if err == nil || !strings.Contains(err.Error(), "files were written") || !strings.Contains(err.Error(), "run export again") || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	if got := snapshot(t, dir); len(got) < resourceFiles {
		t.Errorf("%d files written", len(got))
	}
}

// generator returns each identifier in turn and counts the calls.
func generator(calls *int, ids ...string) func() (string, error) {
	return func() (string, error) {
		if *calls >= len(ids) {
			return "", errors.New("generator exhausted")
		}
		*calls++
		return ids[*calls-1], nil
	}
}

func TestExportAvoidsAnotherClonesStoreID(t *testing.T) {
	t.Parallel()
	const other, free = "abc", "xyz"
	for _, tc := range []struct {
		name   string
		dryRun bool
	}{{"export", false}, {"dry run", true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newTarget(t)
			dir := filepath.Join(t.TempDir(), "plan")
			must(planfile.WriteDir(dir, []planfile.File{must(planfile.NewFile(planfile.IDFile{Store: other}))}))
			before := snapshot(t, dir)

			calls := 0
			r, err := Export(t.Context(), g.st, g.projectID, dir,
				ExportOptions{DryRun: tc.dryRun, GenerateStoreID: generator(&calls, other, free)})
			ok(t, err)

			if own := must(store.StoreID(t.Context(), g.st)); own != free || calls != 2 {
				t.Errorf("store identifier = %q after %d calls, want %q after 2", own, calls, free)
			}
			if r.Refused || !slices.Equal(r.Added.Keys[planfile.KindIDs], []string{free}) || r.Changed.Count != 0 {
				t.Errorf("report = %+v", r)
			}
			after := snapshot(t, dir)
			if after["ids/"+other+".md"] != before["ids/"+other+".md"] {
				t.Error("the other clone's ID file changed")
			}
			if _, written := after["ids/"+free+".md"]; written == tc.dryRun {
				t.Errorf("own ID file written = %v", written)
			}
		})
	}
}
