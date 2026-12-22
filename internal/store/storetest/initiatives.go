package storetest

import (
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func listInitiatives(t *testing.T, st store.Store, f store.InitiativeFilter) []domain.Initiative {
	t.Helper()
	list, err := st.ListInitiatives(t.Context(), f)
	noErr(t, "ListInitiatives", err)
	return list
}

var initiativeCases = []Case{
	{
		Name:   "create-assigns-identity",
		Covers: []string{"CreateInitiative", "GetInitiative"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := initiativeValue(p.ID)
			noErr(t, "CreateInitiative", st.CreateInitiative(t.Context(), &i))
			checkStamped(t, "initiative", i.ID, i.StableID, i.CreatedAt, i.UpdatedAt)
			if !i.ArchivedAt.IsZero() {
				t.Fatalf("ArchivedAt = %v, want zero", i.ArchivedAt)
			}

			got, err := st.GetInitiative(t.Context(), i.ID)
			noErr(t, "GetInitiative", err)
			sameValue(t, "initiative", got, i)
		},
	},
	{
		Name:   "create-keeps-given-stable-id-and-refuses-a-duplicate",
		Covers: []string{"CreateInitiative", "GetInitiative", "ListInitiatives"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := initiativeValue(p.ID)
			i.StableID = newStableID(t)
			noErr(t, "CreateInitiative", st.CreateInitiative(t.Context(), &i))
			got, err := st.GetInitiative(t.Context(), i.ID)
			noErr(t, "GetInitiative", err)
			if got.StableID != i.StableID {
				t.Fatalf("StableID = %q, want %q", got.StableID, i.StableID)
			}

			dup := initiativeValue(p.ID)
			dup.StableID = i.StableID
			wantErr(t, "CreateInitiative duplicate", st.CreateInitiative(t.Context(), &dup), store.ErrConflict)
			wantIDs(t, "initiatives", initiativeIDs(listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID})), []int64{i.ID})
		},
	},
	{
		Name:   "create-validation-failure-writes-nothing",
		Covers: []string{"CreateInitiative", "ListInitiatives"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			invalid := map[string]func(*domain.Initiative){
				"empty slug":       func(i *domain.Initiative) { i.Slug = "" },
				"slug not slug":    func(i *domain.Initiative) { i.Slug = "Not A Slug" },
				"blank title":      func(i *domain.Initiative) { i.Title = " " },
				"malformed stable": func(i *domain.Initiative) { i.StableID = "nope" },
				"bad base commit":  func(i *domain.Initiative) { i.Git.BaseCommit = "abc" },
			}
			for name, mutate := range invalid {
				i := initiativeValue(p.ID)
				mutate(&i)
				wantErr(t, name, st.CreateInitiative(t.Context(), &i), domain.ErrInvalid)
			}
			wantIDs(t, "initiatives", initiativeIDs(listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID})), nil)
		},
	},
	{
		Name:   "create-in-a-missing-project-gives-not-found",
		Covers: []string{"CreateInitiative"},
		Run: func(t *testing.T, st store.Store) {
			i := initiativeValue(987654)
			wantErr(t, "CreateInitiative", st.CreateInitiative(t.Context(), &i), store.ErrNotFound)
		},
	},
	{
		Name:   "slug-is-unique-within-a-project-only",
		Covers: []string{"CreateInitiative", "ListInitiatives"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := newProject(t, st)
			first := newInitiative(t, st, p.ID)

			dup := initiativeValue(p.ID)
			dup.Slug = first.Slug
			wantErr(t, "same project", st.CreateInitiative(t.Context(), &dup), store.ErrConflict)
			wantIDs(t, "initiatives", initiativeIDs(listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID})), []int64{first.ID})

			elsewhere := initiativeValue(other.ID)
			elsewhere.Slug = first.Slug
			noErr(t, "other project", st.CreateInitiative(t.Context(), &elsewhere))
		},
	},
	{
		Name:   "get-a-missing-initiative-gives-not-found",
		Covers: []string{"GetInitiative"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.GetInitiative(t.Context(), 987654)
			wantErr(t, "GetInitiative", err, store.ErrNotFound)
		},
	},
	{
		Name:   "update-writes-the-editable-fields-only",
		Covers: []string{"UpdateInitiative", "GetInitiative"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := newProject(t, st)
			before := newInitiative(t, st, p.ID)

			edit := before
			edit.Slug = unique("renamed")
			edit.Title = "Renamed"
			edit.Brief = "Rewritten brief"
			edit.StableID = newStableID(t)
			edit.ProjectID = other.ID
			edit.CreatedAt = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
			noErr(t, "UpdateInitiative", st.UpdateInitiative(t.Context(), &edit))

			got, err := st.GetInitiative(t.Context(), before.ID)
			noErr(t, "GetInitiative", err)
			notBefore(t, "UpdatedAt", got.UpdatedAt, before.UpdatedAt)
			want := before
			want.Slug, want.Title, want.Brief = edit.Slug, edit.Title, edit.Brief
			want.UpdatedAt = got.UpdatedAt
			sameValue(t, "initiative", got, want)
		},
	},
	{
		Name:   "parent-card-and-sprint-round-trip",
		Covers: []string{"CreateInitiative", "GetInitiative", "UpdateInitiative", "ListInitiatives"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := initiativeValue(p.ID)
			i.ParentCard, i.Sprint = "PROJ-123", "Sprint 42"
			noErr(t, "CreateInitiative", st.CreateInitiative(t.Context(), &i))
			got, err := st.GetInitiative(t.Context(), i.ID)
			noErr(t, "GetInitiative", err)
			sameValue(t, "created initiative", got, i)

			bare := newInitiative(t, st, p.ID)
			if bare.ParentCard != "" || bare.Sprint != "" {
				t.Fatalf("defaults = %q, %q, want empty", bare.ParentCard, bare.Sprint)
			}

			edit := i
			edit.ParentCard, edit.Sprint = "A_B-9", ""
			noErr(t, "UpdateInitiative", st.UpdateInitiative(t.Context(), &edit))
			list := listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID})
			if len(list) != 2 || list[0].ParentCard != "A_B-9" || list[0].Sprint != "" || list[1].ParentCard != "" {
				t.Errorf("listed = %+v", list)
			}
		},
	},
	{
		Name:   "implicit-round-trips-and-filters-the-list",
		Covers: []string{"CreateInitiative", "GetInitiative", "ListInitiatives"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			hidden := initiativeValue(p.ID)
			hidden.Implicit = true
			noErr(t, "CreateInitiative", st.CreateInitiative(t.Context(), &hidden))
			got, err := st.GetInitiative(t.Context(), hidden.ID)
			noErr(t, "GetInitiative", err)
			sameValue(t, "implicit initiative", got, hidden)
			normal := newInitiative(t, st, p.ID)
			if normal.Implicit {
				t.Fatal("a normal initiative came back implicit")
			}

			list := func(mode store.ImplicitMode) []int64 {
				return initiativeIDs(listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID, Implicit: mode}))
			}
			wantIDs(t, "any", list(store.ImplicitAny), []int64{hidden.ID, normal.ID})
			wantIDs(t, "exclude", list(store.ImplicitExclude), []int64{normal.ID})
			wantIDs(t, "only", list(store.ImplicitOnly), []int64{hidden.ID})
		},
	},
	{
		Name:   "git-record-round-trips-and-clears",
		Covers: []string{"SetInitiativeGit", "GetInitiative", "ListInitiatives"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			before := newInitiative(t, st, p.ID)
			if before.Git != (domain.InitiativeGit{}) {
				t.Fatalf("default git record = %+v, want empty", before.Git)
			}

			git := domain.InitiativeGit{Branch: "ralph/initiative/i", BaseCommit: commitHash('a')}
			noErr(t, "SetInitiativeGit", st.SetInitiativeGit(t.Context(), before.ID, git))
			got, err := st.GetInitiative(t.Context(), before.ID)
			noErr(t, "GetInitiative", err)
			want := before
			want.Git = git
			sameValue(t, "initiative", got, want)
			list := listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID})
			if len(list) != 1 || list[0].Git != git {
				t.Errorf("listed = %+v", list)
			}

			noErr(t, "SetInitiativeGit clearing", st.SetInitiativeGit(t.Context(), before.ID, domain.InitiativeGit{}))
			got, err = st.GetInitiative(t.Context(), before.ID)
			noErr(t, "GetInitiative cleared", err)
			sameValue(t, "initiative", got, before)
		},
	},
	{
		Name:   "create-keeps-the-git-record-and-update-leaves-it",
		Covers: []string{"CreateInitiative", "GetInitiative", "UpdateInitiative"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := initiativeValue(p.ID)
			i.Git = domain.InitiativeGit{Branch: "ralph/initiative/i", BaseCommit: commitHash('a')}
			noErr(t, "CreateInitiative", st.CreateInitiative(t.Context(), &i))
			got, err := st.GetInitiative(t.Context(), i.ID)
			noErr(t, "GetInitiative", err)
			sameValue(t, "created initiative", got, i)

			edit := i
			edit.Title = "Renamed"
			edit.Git = domain.InitiativeGit{}
			noErr(t, "UpdateInitiative", st.UpdateInitiative(t.Context(), &edit))
			got, err = st.GetInitiative(t.Context(), i.ID)
			noErr(t, "GetInitiative", err)
			if got.Git != i.Git {
				t.Errorf("git record after an update = %+v, want %+v", got.Git, i.Git)
			}
		},
	},
	{
		Name:   "git-record-on-a-missing-initiative-gives-not-found",
		Covers: []string{"SetInitiativeGit"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "SetInitiativeGit", st.SetInitiativeGit(t.Context(), 987654, domain.InitiativeGit{Branch: "b"}), store.ErrNotFound)
		},
	},
	{
		Name:   "update-validation-failure-writes-nothing",
		Covers: []string{"UpdateInitiative", "GetInitiative"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			before := newInitiative(t, st, p.ID)
			edit := before
			edit.Title = ""
			wantErr(t, "UpdateInitiative", st.UpdateInitiative(t.Context(), &edit), domain.ErrInvalid)
			got, err := st.GetInitiative(t.Context(), before.ID)
			noErr(t, "GetInitiative", err)
			sameValue(t, "initiative", got, before)
		},
	},
	{
		Name:   "update-refuses-a-taken-slug",
		Covers: []string{"UpdateInitiative", "GetInitiative"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			first := newInitiative(t, st, p.ID)
			second := newInitiative(t, st, p.ID)
			edit := second
			edit.Slug = first.Slug
			wantErr(t, "UpdateInitiative", st.UpdateInitiative(t.Context(), &edit), store.ErrConflict)
			got, err := st.GetInitiative(t.Context(), second.ID)
			noErr(t, "GetInitiative", err)
			sameValue(t, "initiative", got, second)
		},
	},
	{
		Name:   "update-a-missing-initiative-gives-not-found",
		Covers: []string{"UpdateInitiative"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := initiativeValue(p.ID)
			i.ID = 987654
			wantErr(t, "UpdateInitiative", st.UpdateInitiative(t.Context(), &i), store.ErrNotFound)
		},
	},
	{
		Name:   "archive-and-unarchive-leave-updated-at-alone",
		Covers: []string{"SetInitiativeArchived", "GetInitiative"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			before := newInitiative(t, st, p.ID)

			noErr(t, "archive", st.SetInitiativeArchived(t.Context(), before.ID, archivedAt))
			got, err := st.GetInitiative(t.Context(), before.ID)
			noErr(t, "GetInitiative archived", err)
			sameTime(t, "ArchivedAt", got.ArchivedAt, archivedAt)
			sameTime(t, "UpdatedAt", got.UpdatedAt, before.UpdatedAt)

			noErr(t, "unarchive", st.SetInitiativeArchived(t.Context(), before.ID, time.Time{}))
			got, err = st.GetInitiative(t.Context(), before.ID)
			noErr(t, "GetInitiative unarchived", err)
			if !got.ArchivedAt.IsZero() {
				t.Fatalf("ArchivedAt = %v after unarchive, want zero", got.ArchivedAt)
			}
			sameValue(t, "initiative", got, before)
		},
	},
	{
		Name:   "archive-a-missing-initiative-gives-not-found",
		Covers: []string{"SetInitiativeArchived"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "SetInitiativeArchived", st.SetInitiativeArchived(t.Context(), 987654, archivedAt), store.ErrNotFound)
		},
	},
	{
		Name:   "clear-implicit-unhides-the-initiative-and-keeps-updated-at",
		Covers: []string{"ClearInitiativeImplicit", "GetInitiative", "ListInitiatives"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			hidden := initiativeValue(p.ID)
			hidden.Implicit = true
			noErr(t, "CreateInitiative", st.CreateInitiative(t.Context(), &hidden))
			wantIDs(t, "before", initiativeIDs(listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID, Implicit: store.ImplicitExclude})), nil)

			noErr(t, "ClearInitiativeImplicit", st.ClearInitiativeImplicit(t.Context(), hidden.ID))
			got, err := st.GetInitiative(t.Context(), hidden.ID)
			noErr(t, "GetInitiative", err)
			if got.Implicit {
				t.Fatal("Implicit = true after ClearInitiativeImplicit")
			}
			sameTime(t, "UpdatedAt", got.UpdatedAt, hidden.UpdatedAt)
			wantIDs(t, "after", initiativeIDs(listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID, Implicit: store.ImplicitExclude})), []int64{hidden.ID})
		},
	},
	{
		Name:   "clear-implicit-on-a-missing-initiative-gives-not-found",
		Covers: []string{"ClearInitiativeImplicit"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "ClearInitiativeImplicit", st.ClearInitiativeImplicit(t.Context(), 987654), store.ErrNotFound)
		},
	},
	{
		Name:   "list-orders-by-ascending-id-within-a-project",
		Covers: []string{"ListInitiatives"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := newProject(t, st)
			var want []int64
			for range 3 {
				want = append(want, newInitiative(t, st, p.ID).ID)
				newInitiative(t, st, other.ID)
			}
			wantIDs(t, "initiatives", initiativeIDs(listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID})), want)
		},
	},
	{
		Name:   "list-can-exclude-archived",
		Covers: []string{"ListInitiatives", "SetInitiativeArchived"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			live := newInitiative(t, st, p.ID)
			archived := newInitiative(t, st, p.ID)
			noErr(t, "SetInitiativeArchived", st.SetInitiativeArchived(t.Context(), archived.ID, archivedAt))

			wantIDs(t, "all", initiativeIDs(listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID})), []int64{live.ID, archived.ID})
			wantIDs(t, "live", initiativeIDs(listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID, ExcludeArchived: true})), []int64{live.ID})
		},
	},
	{
		Name:   "list-needs-a-project-id",
		Covers: []string{"ListInitiatives"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.ListInitiatives(t.Context(), store.InitiativeFilter{})
			wantErr(t, "ListInitiatives", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "delete-removes-the-initiative",
		Covers: []string{"DeleteInitiative", "GetInitiative", "ListInitiatives"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			keep := newInitiative(t, st, p.ID)
			gone := newInitiative(t, st, p.ID)
			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), gone.ID))
			_, err := st.GetInitiative(t.Context(), gone.ID)
			wantErr(t, "GetInitiative", err, store.ErrNotFound)
			wantIDs(t, "initiatives", initiativeIDs(listInitiatives(t, st, store.InitiativeFilter{ProjectID: p.ID})), []int64{keep.ID})
		},
	},
	{
		Name:   "delete-a-missing-initiative-gives-not-found",
		Covers: []string{"DeleteInitiative"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), 987654), store.ErrNotFound)
		},
	},
	{
		Name:   "create-keeps-a-given-creation-time-and-stable-id",
		Covers: []string{"CreateInitiative", "GetInitiative"},
		Run: func(t *testing.T, st store.Store) {
			i := initiativeValue(newProject(t, st).ID)
			i.StableID, i.CreatedAt = newStableID(t), givenTime
			sid := i.StableID
			noErr(t, "CreateInitiative", st.CreateInitiative(t.Context(), &i))
			got, err := st.GetInitiative(t.Context(), i.ID)
			noErr(t, "GetInitiative", err)
			sameValue(t, "initiative", got, i)
			checkGiven(t, got.StableID, sid, got.CreatedAt, got.UpdatedAt)
		},
	},
	{
		Name:   "set-implicit-hides-the-initiative-and-keeps-updated-at",
		Covers: []string{"SetInitiativeImplicit", "GetInitiative"},
		Run: func(t *testing.T, st store.Store) {
			before := newInitiative(t, st, newProject(t, st).ID)
			noErr(t, "SetInitiativeImplicit", st.SetInitiativeImplicit(t.Context(), before.ID))
			got, err := st.GetInitiative(t.Context(), before.ID)
			noErr(t, "GetInitiative", err)
			want := before
			want.Implicit = true
			sameValue(t, "initiative", got, want)
			wantErr(t, "missing", st.SetInitiativeImplicit(t.Context(), 987654), store.ErrNotFound)
		},
	},
	{
		Name:   "set-created-at-changes-only-the-creation-time",
		Covers: []string{"SetCreatedAt", "GetInitiative"},
		Run: func(t *testing.T, st store.Store) {
			before := newInitiative(t, st, newProject(t, st).ID)
			noErr(t, "SetCreatedAt", st.SetCreatedAt(t.Context(), domain.KindInitiative, before.ID, givenTime))
			got, err := st.GetInitiative(t.Context(), before.ID)
			noErr(t, "GetInitiative", err)
			want := before
			want.CreatedAt = givenTime
			sameValue(t, "initiative", got, want)
			wantErr(t, "missing", st.SetCreatedAt(t.Context(), domain.KindInitiative, 987654, givenTime), store.ErrNotFound)
			wantErr(t, "zero time", st.SetCreatedAt(t.Context(), domain.KindInitiative, before.ID, time.Time{}), domain.ErrInvalid)
			wantErr(t, "another kind", st.SetCreatedAt(t.Context(), domain.KindProject, before.ID, givenTime), domain.ErrInvalid)
		},
	},
}
