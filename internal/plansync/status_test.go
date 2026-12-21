package plansync

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

func (f *fixture) status(t *testing.T, dir string) StatusReport {
	t.Helper()
	return must(Status(t.Context(), f.st, f.projectID, dir))
}

func wantStatus(t *testing.T, r StatusReport, want ...StatusItem) {
	t.Helper()
	if !slices.Equal(r.Items, want) {
		t.Errorf("items = %+v, want %+v", r.Items, want)
	}
	totals := map[Direction]int{}
	counted := 0
	for _, i := range want {
		totals[i.Direction]++
		if r.Counts[i.State][i.Kind] == 0 {
			t.Errorf("counts lack %s %s: %v", i.State, i.Kind, r.Counts)
		}
	}
	for _, kinds := range r.Counts {
		for _, n := range kinds {
			counted += n
		}
	}
	if counted != len(want) || r.ToExport != totals[DirectionExport] || r.ToImport != totals[DirectionImport] ||
		r.Diverged != totals[DirectionDiverged] || r.InSync != (len(want) == 0) {
		t.Errorf("report = %+v", r)
	}
}

func item(kind planfile.Kind, path, title string, state State, dir Direction) StatusItem {
	return StatusItem{Kind: kind, Path: path, Title: title, State: state, Direction: dir}
}

func (f *fixture) retitle(t *testing.T, id int64, title string) {
	t.Helper()
	tk := must(f.st.GetTask(t.Context(), id))
	tk.Title = title
	ok(t, f.st.UpdateTask(t.Context(), &tk))
}

func replaceInFile(t *testing.T, dir, rel, old, new string) {
	t.Helper()
	data := readFile(t, dir, rel)
	if !strings.Contains(data, old) {
		t.Fatalf("%s lacks %q:\n%s", rel, old, data)
	}
	ok(t, os.WriteFile(filepath.Join(dir, filepath.FromSlash(rel)), []byte(strings.Replace(data, old, new, 1)), 0o644))
}

func removeFile(t *testing.T, dir, rel string) {
	t.Helper()
	ok(t, os.Remove(filepath.Join(dir, filepath.FromSlash(rel))))
}

func TestStatusInSyncAfterExport(t *testing.T) {
	t.Parallel()
	f, dir := exported(t)
	files, base := snapshot(t, dir), f.base(t)
	r := f.status(t, dir)
	wantStatus(t, r)
	if !r.Exists || r.Dir != dir {
		t.Errorf("report = %+v", r)
	}
	if !mapsEqual(files, snapshot(t, dir)) || !mapsEqual(base, f.base(t)) {
		t.Error("status wrote something")
	}
}

func TestStatusLocalChangeIsToExport(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, f *fixture) StatusItem
	}{
		{"edit", func(t *testing.T, f *fixture) StatusItem {
			f.retitle(t, f.taskB, "Renamed\n here")
			return item(planfile.KindTask, taskPath(f, t, f.taskB), "Renamed here", StateChanged, DirectionExport)
		}},
		{"add", func(t *testing.T, f *fixture) StatusItem {
			v := must(f.svc.CreateTask(t.Context(), service.TaskInput{MilestoneID: f.second, Title: "Task D"}))
			return item(planfile.KindTask, taskPath(f, t, idOf(domain.KindTask, v.ID)), "Task D", StateAdded, DirectionExport)
		}},
		{"delete", func(t *testing.T, f *fixture) StatusItem {
			path := taskPath(f, t, f.taskC)
			ok(t, f.st.DeleteTask(t.Context(), f.taskC))
			return item(planfile.KindTask, path, "Task C", StateDeleted, DirectionExport)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, dir := exported(t)
			want := tc.mutate(t, f)
			wantStatus(t, f.status(t, dir), want)
		})
	}
}

func TestStatusFileChangeIsToImport(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, f *fixture, dir string) StatusItem
	}{
		{"edit", func(t *testing.T, f *fixture, dir string) StatusItem {
			p := taskPath(f, t, f.taskB)
			replaceInFile(t, dir, p, "title: Task B", "title: Their title")
			return item(planfile.KindTask, p, "Their title", StateChanged, DirectionImport)
		}},
		{"add", func(t *testing.T, f *fixture, dir string) StatusItem {
			m := f.stable(t, domain.KindMilestone, f.first)
			writeRecord(t, dir, planfile.Task{StableID: extraKey, Milestone: m, Title: "Their task", Status: domain.StatusProposed})
			return item(planfile.KindTask, "tasks/"+extraKey+".md", "Their task", StateAdded, DirectionImport)
		}},
		{"delete", func(t *testing.T, f *fixture, dir string) StatusItem {
			p := taskPath(f, t, f.taskC)
			removeFile(t, dir, p)
			return item(planfile.KindTask, p, "Task C", StateDeleted, DirectionImport)
		}},
		{"unreadable", func(t *testing.T, f *fixture, dir string) StatusItem {
			p := taskPath(f, t, f.taskB)
			ok(t, os.WriteFile(filepath.Join(dir, filepath.FromSlash(p)), []byte("<<<<<<< ours\n"), 0o644))
			return item(planfile.KindTask, p, "Task B", StateChanged, DirectionImport)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, dir := exported(t)
			want := tc.mutate(t, f, dir)
			wantStatus(t, f.status(t, dir), want)
		})
	}
}

func TestStatusBothChangedIsDiverged(t *testing.T) {
	t.Parallel()
	f, dir := exported(t)
	a, b, c := taskPath(f, t, f.taskA), taskPath(f, t, f.taskB), taskPath(f, t, f.taskC)
	replaceInFile(t, dir, a, "title: Task A", "title: Theirs")
	f.retitle(t, f.taskA, "Ours")
	removeFile(t, dir, b)
	f.retitle(t, f.taskB, "Kept")
	// The same change on both sides is in sync, though the base differs.
	replaceInFile(t, dir, c, "title: Task C", "title: Agreed")
	f.retitle(t, f.taskC, "Agreed")

	want := []StatusItem{
		item(planfile.KindTask, a, "Ours", StateDiverged, DirectionDiverged),
		item(planfile.KindTask, b, "Kept", StateDiverged, DirectionDiverged),
	}
	slices.SortFunc(want, func(x, y StatusItem) int { return strings.Compare(x.Path, y.Path) })
	wantStatus(t, f.status(t, dir), want...)
}

func TestStatusMissingDirectory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "plan")
	r := f.status(t, dir)
	if r.Exists || r.InSync || r.ToExport == 0 || r.ToImport != 0 || r.Diverged != 0 {
		t.Errorf("report = %+v", r)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("plan directory exists: %v", err)
	}

	g := newTarget(t)
	empty := must(Status(t.Context(), g.st, g.projectID, dir))
	if empty.Exists || !empty.InSync || empty.Items == nil {
		t.Errorf("empty report = %+v", empty)
	}
	if _, err := store.StoreID(t.Context(), g.st); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("status gave the store an identifier: %v", err)
	}
}

func TestStatusAfterRebuildIsInSync(t *testing.T) {
	t.Parallel()
	_, dir := exported(t)
	g := newTarget(t)
	g.mustRebuild(t, dir)
	r := must(Status(t.Context(), g.st, g.projectID, dir))
	wantStatus(t, r)
	if !r.Exists {
		t.Errorf("report = %+v", r)
	}
}

func TestStatusOneOffReportedAsTaskOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	task := must(f.st.GetTask(ctx, f.oneOff))
	milestone := must(f.st.GetMilestone(ctx, task.MilestoneID))
	initiative := must(f.st.GetInitiative(ctx, f.hidden))
	path := taskPath(f, t, f.oneOff)
	dir := filepath.Join(t.TempDir(), "plan")

	noParent := func(r StatusReport) {
		t.Helper()
		for _, i := range r.Items {
			for _, hidden := range []string{milestone.StableID, initiative.StableID} {
				if strings.Contains(i.Path, hidden) {
					t.Errorf("item names a hidden parent: %+v", i)
				}
			}
		}
	}
	ofTask := func(r StatusReport) []StatusItem {
		var out []StatusItem
		for _, i := range r.Items {
			if i.Title == "One off" {
				out = append(out, i)
			}
		}
		return out
	}

	r := f.status(t, dir)
	noParent(r)
	added := item(planfile.KindTask, path, "One off", StateAdded, DirectionExport)
	if got := ofTask(r); !slices.Equal(got, []StatusItem{added}) {
		t.Errorf("new one-off = %+v", got)
	}

	f.export(t, dir, ExportOptions{})
	milestone.Title = "Hidden rename"
	ok(t, f.st.UpdateMilestone(ctx, &milestone))
	ok(t, f.st.SaveCard(ctx, taskmanager.Record{Kind: domain.KindMilestone, EntityID: milestone.ID, Provider: "jira", Key: "RAL-9"}))
	r = f.status(t, dir)
	noParent(r)
	wantStatus(t, r, item(planfile.KindTask, path, "One off", StateChanged, DirectionExport))

	replaceInFile(t, dir, "initiatives/"+initiative.StableID+".md", "title: One off", "title: Theirs")
	r = f.status(t, dir)
	noParent(r)
	wantStatus(t, r, item(planfile.KindTask, path, "One off", StateDiverged, DirectionDiverged))

	f.export(t, dir, ExportOptions{Force: true})
	must(f.svc.DeleteTask(ctx, f.oneOff, true))
	r = f.status(t, dir)
	noParent(r)
	wantStatus(t, r, item(planfile.KindTask, path, "One off", StateDeleted, DirectionExport))
}

func TestStatusTitlesOfAttachedResources(t *testing.T) {
	t.Parallel()
	f, dir := exported(t)
	ctx := t.Context()
	note := "notes/" + f.stable(t, domain.KindNote, f.note) + ".md"
	source := "sources/" + f.stable(t, domain.KindInitiative, f.initiative) + ".md"
	card := "cards/task-" + f.stable(t, domain.KindTask, f.taskA) + "-jira.md"
	removeFile(t, dir, note)
	replaceInFile(t, dir, source, "revision: r1", "revision: r2")
	ok(t, f.st.SaveCard(ctx, taskmanager.Record{Kind: domain.KindTask, EntityID: f.taskA, Provider: "jira", Key: "RAL-5"}))
	wantStatus(t, f.status(t, dir),
		item(planfile.KindNote, note, "note on Task A", StateDeleted, DirectionImport),
		item(planfile.KindCard, card, "jira card RAL-5", StateChanged, DirectionExport),
		item(planfile.KindSource, source, "github issue acme/widgets#12", StateChanged, DirectionImport),
	)
}
