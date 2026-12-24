package storetest

import (
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func listDependencies(t *testing.T, st store.Store, projectID, initiativeID int64) map[int64][]int64 {
	t.Helper()
	deps, err := st.ListMilestoneDependencies(t.Context(), projectID, initiativeID)
	noErr(t, "ListMilestoneDependencies", err)
	return deps
}

func listDependents(t *testing.T, st store.Store, id int64) []int64 {
	t.Helper()
	got, err := st.ListDependents(t.Context(), id)
	noErr(t, "ListDependents", err)
	return got
}

func setDependencies(t *testing.T, st store.Store, id int64, dependsOn ...int64) {
	t.Helper()
	noErr(t, "SetMilestoneDependencies", st.SetMilestoneDependencies(t.Context(), id, dependsOn))
}

// threeMilestones returns three milestones of one new initiative.
func threeMilestones(t *testing.T, st store.Store) (project domain.Project, ms [3]domain.Milestone) {
	t.Helper()
	project = newProject(t, st)
	i := newInitiative(t, st, project.ID)
	for n := range ms {
		ms[n] = newMilestone(t, st, i.ID, n+1)
	}
	return project, ms
}

var dependencyCases = []Case{
	{
		Name:   "rows-carry-every-projects-edges-with-their-times",
		Covers: []string{"ListDependencyRows", "SetMilestoneDependencies"},
		Run: func(t *testing.T, st store.Store) {
			rows, err := st.ListDependencyRows(t.Context())
			noErr(t, "ListDependencyRows", err)
			if rows == nil || len(rows) != 0 {
				t.Fatalf("rows of a new store = %#v, want an empty slice", rows)
			}
			_, first := threeMilestones(t, st)
			_, second := threeMilestones(t, st)
			start := time.Now()
			setDependencies(t, st, second[1].ID, second[0].ID)
			setDependencies(t, st, first[2].ID, first[1].ID, first[0].ID)

			rows, err = st.ListDependencyRows(t.Context())
			noErr(t, "ListDependencyRows", err)
			var got [][2]int64
			for _, r := range rows {
				got = append(got, [2]int64{r.MilestoneID, r.DependsOnID})
				notBefore(t, "CreatedAt", r.CreatedAt, start)
			}
			want := [][2]int64{{first[2].ID, first[0].ID}, {first[2].ID, first[1].ID}, {second[1].ID, second[0].ID}}
			if !slices.Equal(got, want) {
				t.Fatalf("rows = %v, want %v", got, want)
			}
		},
	},
	{
		Name:   "set-lists-dependencies-ascending",
		Covers: []string{"SetMilestoneDependencies", "ListMilestoneDependencies"},
		Run: func(t *testing.T, st store.Store) {
			p, ms := threeMilestones(t, st)
			setDependencies(t, st, ms[2].ID, ms[1].ID, ms[0].ID)
			deps := listDependencies(t, st, p.ID, 0)
			wantIDs(t, "dependencies", deps[ms[2].ID], []int64{ms[0].ID, ms[1].ID})
			wantIDs(t, "dependencies of a milestone without any", deps[ms[0].ID], nil)
		},
	},
	{
		Name:   "set-replaces-the-whole-set",
		Covers: []string{"SetMilestoneDependencies", "ListMilestoneDependencies"},
		Run: func(t *testing.T, st store.Store) {
			p, ms := threeMilestones(t, st)
			setDependencies(t, st, ms[2].ID, ms[0].ID)
			setDependencies(t, st, ms[2].ID, ms[1].ID)
			wantIDs(t, "dependencies", listDependencies(t, st, p.ID, 0)[ms[2].ID], []int64{ms[1].ID})
		},
	},
	{
		Name:   "set-with-an-empty-slice-clears",
		Covers: []string{"SetMilestoneDependencies", "ListMilestoneDependencies", "ListDependents"},
		Run: func(t *testing.T, st store.Store) {
			p, ms := threeMilestones(t, st)
			setDependencies(t, st, ms[2].ID, ms[0].ID, ms[1].ID)
			setDependencies(t, st, ms[2].ID)
			wantIDs(t, "dependencies", listDependencies(t, st, p.ID, 0)[ms[2].ID], nil)
			wantIDs(t, "dependents", listDependents(t, st, ms[0].ID), nil)

			setDependencies(t, st, ms[2].ID, ms[0].ID)
			noErr(t, "SetMilestoneDependencies nil", st.SetMilestoneDependencies(t.Context(), ms[2].ID, nil))
			wantIDs(t, "dependencies after nil", listDependencies(t, st, p.ID, 0)[ms[2].ID], nil)
		},
	},
	{
		Name:   "set-stores-duplicates-once",
		Covers: []string{"SetMilestoneDependencies", "ListMilestoneDependencies", "ListDependents"},
		Run: func(t *testing.T, st store.Store) {
			p, ms := threeMilestones(t, st)
			setDependencies(t, st, ms[2].ID, ms[1].ID, ms[0].ID, ms[1].ID, ms[0].ID)
			wantIDs(t, "dependencies", listDependencies(t, st, p.ID, 0)[ms[2].ID], []int64{ms[0].ID, ms[1].ID})
			wantIDs(t, "dependents", listDependents(t, st, ms[1].ID), []int64{ms[2].ID})
		},
	},
	{
		Name:   "set-refuses-a-self-dependency",
		Covers: []string{"SetMilestoneDependencies", "ListMilestoneDependencies"},
		Run: func(t *testing.T, st store.Store) {
			p, ms := threeMilestones(t, st)
			setDependencies(t, st, ms[2].ID, ms[0].ID)
			err := st.SetMilestoneDependencies(t.Context(), ms[2].ID, []int64{ms[1].ID, ms[2].ID})
			wantErr(t, "SetMilestoneDependencies", err, domain.ErrInvalid)
			wantIDs(t, "dependencies", listDependencies(t, st, p.ID, 0)[ms[2].ID], []int64{ms[0].ID})
		},
	},
	{
		Name:   "set-with-a-missing-milestone-gives-not-found",
		Covers: []string{"SetMilestoneDependencies", "ListMilestoneDependencies"},
		Run: func(t *testing.T, st store.Store) {
			p, ms := threeMilestones(t, st)
			setDependencies(t, st, ms[2].ID, ms[0].ID)

			err := st.SetMilestoneDependencies(t.Context(), 987654, []int64{ms[0].ID})
			wantErr(t, "missing dependent", err, store.ErrNotFound)
			err = st.SetMilestoneDependencies(t.Context(), ms[2].ID, []int64{ms[1].ID, 987654})
			wantErr(t, "missing dependency", err, store.ErrNotFound)
			wantIDs(t, "dependencies", listDependencies(t, st, p.ID, 0)[ms[2].ID], []int64{ms[0].ID})
		},
	},
	{
		Name:   "list-is-scoped-to-the-project-and-the-initiative",
		Covers: []string{"ListMilestoneDependencies", "SetMilestoneDependencies"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			a := newInitiative(t, st, p.ID)
			b := newInitiative(t, st, p.ID)
			a1 := newMilestone(t, st, a.ID, 1)
			a2 := newMilestone(t, st, a.ID, 2)
			b1 := newMilestone(t, st, b.ID, 1)
			setDependencies(t, st, a2.ID, a1.ID)
			setDependencies(t, st, b1.ID, a2.ID)

			otherProject, others := threeMilestones(t, st)
			setDependencies(t, st, others[1].ID, others[0].ID)

			whole := listDependencies(t, st, p.ID, 0)
			if len(whole) != 2 {
				t.Fatalf("project dependencies = %v, want entries for two milestones", whole)
			}
			wantIDs(t, "a2 in project", whole[a2.ID], []int64{a1.ID})
			wantIDs(t, "b1 in project", whole[b1.ID], []int64{a2.ID})

			inA := listDependencies(t, st, p.ID, a.ID)
			if len(inA) != 1 {
				t.Fatalf("dependencies of initiative a = %v, want one entry", inA)
			}
			wantIDs(t, "a2 in initiative a", inA[a2.ID], []int64{a1.ID})

			inB := listDependencies(t, st, p.ID, b.ID)
			if len(inB) != 1 {
				t.Fatalf("dependencies of initiative b = %v, want one entry", inB)
			}
			wantIDs(t, "b1 in initiative b", inB[b1.ID], []int64{a2.ID})

			wantIDs(t, "other project", listDependencies(t, st, otherProject.ID, 0)[others[1].ID], []int64{others[0].ID})
		},
	},
	{
		Name:   "list-dependents-ascending",
		Covers: []string{"ListDependents", "SetMilestoneDependencies"},
		Run: func(t *testing.T, st store.Store) {
			_, ms := threeMilestones(t, st)
			setDependencies(t, st, ms[2].ID, ms[0].ID)
			setDependencies(t, st, ms[1].ID, ms[0].ID)
			wantIDs(t, "dependents", listDependents(t, st, ms[0].ID), []int64{ms[1].ID, ms[2].ID})
			wantIDs(t, "dependents of a leaf", listDependents(t, st, ms[2].ID), nil)
		},
	},
	{
		Name:   "deleting-a-milestone-removes-its-edges-in-both-directions",
		Covers: []string{"DeleteMilestone", "SetMilestoneDependencies", "ListMilestoneDependencies", "ListDependents"},
		Run: func(t *testing.T, st store.Store) {
			p, ms := threeMilestones(t, st)
			setDependencies(t, st, ms[0].ID, ms[1].ID)
			setDependencies(t, st, ms[1].ID, ms[2].ID)
			noErr(t, "DeleteMilestone", st.DeleteMilestone(t.Context(), ms[1].ID))

			deps := listDependencies(t, st, p.ID, 0)
			if len(deps[ms[0].ID]) != 0 || len(deps[ms[1].ID]) != 0 {
				t.Fatalf("dependencies = %v, want no edge touching the deleted milestone", deps)
			}
			wantIDs(t, "dependents of the dependency", listDependents(t, st, ms[2].ID), nil)
		},
	},
	{
		Name:   "deleting-a-dependent-milestone-removes-it-from-the-dependents",
		Covers: []string{"DeleteMilestone", "SetMilestoneDependencies", "ListDependents"},
		Run: func(t *testing.T, st store.Store) {
			_, ms := threeMilestones(t, st)
			setDependencies(t, st, ms[1].ID, ms[0].ID)
			setDependencies(t, st, ms[2].ID, ms[0].ID)
			noErr(t, "DeleteMilestone", st.DeleteMilestone(t.Context(), ms[1].ID))
			wantIDs(t, "dependents", listDependents(t, st, ms[0].ID), []int64{ms[2].ID})
		},
	},
	{
		Name:   "deleting-an-initiative-removes-edges-in-both-directions",
		Covers: []string{"DeleteInitiative", "SetMilestoneDependencies", "ListMilestoneDependencies", "ListDependents"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			a := newInitiative(t, st, p.ID)
			b := newInitiative(t, st, p.ID)
			c := newInitiative(t, st, p.ID)
			ma := newMilestone(t, st, a.ID, 1)
			mb := newMilestone(t, st, b.ID, 1)
			mc := newMilestone(t, st, c.ID, 1)
			setDependencies(t, st, ma.ID, mb.ID)
			setDependencies(t, st, mb.ID, mc.ID)
			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), b.ID))

			deps := listDependencies(t, st, p.ID, 0)
			if len(deps[ma.ID]) != 0 || len(deps[mb.ID]) != 0 {
				t.Fatalf("dependencies = %v, want no edge touching the deleted initiative", deps)
			}
			wantIDs(t, "dependents of mc", listDependents(t, st, mc.ID), nil)
		},
	},
}
