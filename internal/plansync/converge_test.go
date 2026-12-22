package plansync

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// editor makes random edits to one store. It picks what to edit by its text,
// which unlike a local ID is the same in every run.
type editor struct {
	t         *testing.T
	rng       *rand.Rand
	st        store.Store
	svc       *service.Service
	projectID int64
	// serial keeps new texts, and so slugs, apart across both stores.
	serial *int
}

func (e *editor) text() string {
	*e.serial++
	return fmt.Sprintf("edit %04d", *e.serial)
}

func pick[T any](e *editor, list []T, key func(T) string) (T, bool) {
	var none T
	if len(list) == 0 {
		return none, false
	}
	slices.SortFunc(list, func(a, b T) int { return cmp.Compare(key(a), key(b)) })
	return list[e.rng.IntN(len(list))], true
}

func (e *editor) initiative() (domain.Initiative, bool) {
	list := must(e.st.ListInitiatives(e.t.Context(), store.InitiativeFilter{ProjectID: e.projectID, Implicit: store.ImplicitExclude}))
	return pick(e, list, func(i domain.Initiative) string { return i.Title })
}

func (e *editor) milestones() []domain.Milestone {
	return must(e.st.ListMilestones(e.t.Context(), store.MilestoneFilter{ProjectID: e.projectID, Implicit: store.ImplicitExclude}))
}

func (e *editor) milestone() (domain.Milestone, bool) {
	return pick(e, e.milestones(), func(m domain.Milestone) string { return m.Title })
}

func (e *editor) task() (domain.Task, bool) {
	list := must(e.st.ListTasks(e.t.Context(), store.TaskFilter{ProjectID: e.projectID, Implicit: store.ImplicitAny}))
	return pick(e, list, func(t domain.Task) string { return t.Title })
}

func (e *editor) document() (domain.Document, bool) {
	list := must(e.st.ListDocuments(e.t.Context(), store.DocumentFilter{ProjectID: e.projectID}))
	return pick(e, list, func(d domain.Document) string { return d.Title })
}

// edit makes one random change, and returns the refusal of the service or nil.
// found is false when there was nothing to change.
func (e *editor) edit(ctx context.Context) (found bool, err error) {
	patch := func(p service.TaskPatch) (bool, error) {
		v, ok := e.task()
		if !ok {
			return false, nil
		}
		_, err := e.svc.UpdateTask(ctx, v.ID, p)
		return true, err
	}
	switch e.rng.IntN(18) {
	case 0:
		s := e.text()
		return patch(service.TaskPatch{Title: &s})
	case 1:
		s := e.text()
		return patch(service.TaskPatch{Description: &s})
	case 2:
		s := e.text()
		return patch(service.TaskPatch{AcceptanceCriteria: &s})
	case 3:
		n := 1 + e.rng.IntN(5)
		return patch(service.TaskPatch{Position: &n})
	case 4:
		v, ok := e.task()
		if !ok || len(v.Status.AllowedNext()) == 0 {
			return false, nil
		}
		next := v.Status.AllowedNext()
		_, err = e.svc.SetTaskStatus(ctx, v.ID, next[e.rng.IntN(len(next))], e.text())
	case 5:
		m, ok := e.milestone()
		if !ok {
			return false, nil
		}
		_, err = e.svc.CreateTask(ctx, service.TaskInput{
			MilestoneID: m.ID, Title: e.text(), Description: e.text(), AcceptanceCriteria: e.text(),
		})
	case 6:
		v, ok := e.task()
		if !ok {
			return false, nil
		}
		_, err = e.svc.DeleteTask(ctx, v.ID, true)
	case 7:
		v, ok := e.task()
		if !ok {
			return false, nil
		}
		_, err = e.svc.AddTaskNote(ctx, v.ID, domain.NoteGeneral, e.text())
	case 8:
		v, ok := e.task()
		if !ok {
			return false, nil
		}
		n, ok := pick(e, must(e.st.ListTaskNotes(ctx, v.ID)), func(n domain.TaskNote) string { return n.Body })
		if !ok {
			return false, nil
		}
		_, err = e.svc.DeleteNote(ctx, n.ID)
	case 9:
		i, ok := e.initiative()
		if !ok {
			return false, nil
		}
		_, err = e.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: i.ID, Title: e.text()})
	case 10:
		m, ok := e.milestone()
		if !ok {
			return false, nil
		}
		s := e.text()
		_, err = e.svc.UpdateMilestone(ctx, m.ID, service.MilestonePatch{Description: &s})
	case 11:
		m, ok := e.milestone()
		if !ok {
			return false, nil
		}
		on := []int64{}
		if other, ok := e.milestone(); ok && other.ID != m.ID && e.rng.IntN(3) > 0 {
			on = append(on, other.ID)
		}
		_, err = e.svc.UpdateMilestone(ctx, m.ID, service.MilestonePatch{DependsOn: &on})
	case 12:
		m, ok := e.milestone()
		if !ok {
			return false, nil
		}
		_, err = e.svc.DeleteMilestone(ctx, m.ID, false)
	case 13:
		var in int64
		if i, ok := e.initiative(); ok && e.rng.IntN(2) == 0 {
			in = i.ID
		}
		_, err = e.svc.CreateDocument(ctx, service.DocumentInput{
			InitiativeID: in, Kind: domain.DocReference, Title: e.text(), Body: e.text(),
		})
	case 14:
		d, ok := e.document()
		if !ok {
			return false, nil
		}
		s := e.text()
		_, err = e.svc.UpdateDocument(ctx, d.ID, service.DocumentPatch{Body: &s})
	case 15:
		d, ok := e.document()
		if !ok {
			return false, nil
		}
		if d.ArchivedAt.IsZero() {
			_, err = e.svc.ArchiveDocument(ctx, d.ID)
		} else {
			_, err = e.svc.UnarchiveDocument(ctx, d.ID)
		}
	case 16:
		i, ok := e.initiative()
		if !ok {
			return false, nil
		}
		s := e.text()
		_, err = e.svc.UpdateInitiative(ctx, i.ID, service.InitiativePatch{Brief: &s})
	default:
		_, err = e.svc.CreateInitiative(ctx, service.InitiativeInput{Title: e.text(), Brief: e.text()})
	}
	return true, err
}

func (e *editor) editSome() {
	e.t.Helper()
	for range e.rng.IntN(11) {
		found, err := e.edit(e.t.Context())
		if found && err != nil && !errors.Is(err, domain.ErrInvalid) && !errors.Is(err, service.ErrArchived) &&
			!errors.Is(err, store.ErrConflict) && !errors.Is(err, service.ErrNeedsForce) {
			e.t.Fatalf("edit %d: %v", *e.serial, err)
		}
	}
}

// clash gives one task a different description in each store. Random picks
// rarely meet once the plan has grown.
func clash(there, here *editor) {
	t := there.t
	t.Helper()
	task, ok := there.task()
	if !ok || task.Status.Terminal() {
		return
	}
	for _, e := range []*editor{there, here} {
		list := must(e.st.ListTasks(t.Context(), store.TaskFilter{ProjectID: e.projectID}))
		i := slices.IndexFunc(list, func(v domain.Task) bool { return v.Title == task.Title })
		text := e.text()
		_, err := e.svc.UpdateTask(t.Context(), list[i].ID, service.TaskPatch{Description: &text})
		if err != nil && !errors.Is(err, service.ErrArchived) {
			t.Fatalf("clash: %v", err)
		}
	}
}

func TestImportConverges(t *testing.T) { // allow-serial: CPU-bound; among parallel tests under -race it exceeds the CI time limit
	const seed, rounds = 1, 7
	p := newPair(t)
	rng := rand.New(rand.NewPCG(seed, seed))
	serial := 0
	there := &editor{t: t, rng: rng, st: p.there.st, svc: p.there.svc, projectID: p.there.projectID, serial: &serial}
	here := &editor{t: t, rng: rng, st: p.here.st, svc: p.svc, projectID: p.here.projectID, serial: &serial}

	clean, conflicted := 0, 0
	for round := range rounds {
		// Before the edits, while both stores hold the same tasks.
		if rng.IntN(3) == 0 {
			clash(there, here)
		}
		there.editSome()
		here.editSome()

		p.publish(t)
		conflict := false
		if r := p.pull(t, ImportOptions{}); len(r.Conflicts) > 0 {
			conflict = true
			side := []string{TakeTheirs, TakeOurs}[rng.IntN(2)]
			// Theirs can leave a conflict that it cannot force.
			if left := p.pull(t, ImportOptions{All: side}); len(left.Conflicts) > 0 {
				if left = p.pull(t, ImportOptions{All: TakeOurs}); len(left.Conflicts) > 0 {
					t.Fatalf("round %d: not settled: %+v", round, left.Conflicts)
				}
			}
		}
		p.publishHere(t)
		// A forced delete made here is refused there, which keeps the resource.
		if back := p.pullThere(t); len(back.Conflicts) > 0 {
			conflict = true
			if slices.ContainsFunc(back.Conflicts, func(c Conflict) bool { return c.Reason != ConflictDeleteRefused }) {
				t.Fatalf("round %d: conflicts back there: %+v", round, back.Conflicts)
			}
			must(Import(t.Context(), p.there.st, p.there.svc, p.there.projectID, p.dir, ImportOptions{All: TakeOurs}))
			p.publish(t)
			if again := p.pull(t, ImportOptions{}); len(again.Conflicts) > 0 {
				t.Fatalf("round %d: conflicts after keeping it there: %+v", round, again.Conflicts)
			}
			p.publishHere(t)
		}
		p.publish(t)
		if conflict {
			conflicted++
		} else {
			clean++
		}

		want := resources(p.there.collect(t))
		got := resources(must(Collect(t.Context(), p.here.st, p.here.projectID)))
		if !maps.Equal(want, got) {
			for _, path := range slices.Sorted(maps.Keys(want)) {
				if want[path] != got[path] {
					t.Errorf("%s there:\n%s\nhere:\n%s", path, want[path], got[path])
				}
			}
			for _, path := range slices.Sorted(maps.Keys(got)) {
				if _, ok := want[path]; !ok {
					t.Errorf("%s only here:\n%s", path, got[path])
				}
			}
			t.Fatalf("round %d: the plans differ (%d edits)", round, serial)
		}
	}
	if clean == 0 || conflicted == 0 {
		t.Errorf("%d clean and %d conflicted rounds: the edits no longer exercise both", clean, conflicted)
	}
	t.Logf("%d clean and %d conflicted rounds", clean, conflicted)
}
