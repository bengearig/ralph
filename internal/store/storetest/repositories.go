package storetest

import (
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func listRepositories(t *testing.T, st store.Store, projectID int64) []domain.Repository {
	t.Helper()
	list, err := st.ListRepositories(t.Context(), projectID)
	noErr(t, "ListRepositories", err)
	return list
}

func primaries(repos []domain.Repository) []int64 {
	var out []int64
	for _, r := range repos {
		if r.Primary {
			out = append(out, r.ID)
		}
	}
	return out
}

var repositoryCases = []Case{
	{
		Name:   "create-assigns-identity",
		Covers: []string{"CreateRepository", "GetRepository"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			r := repositoryValue(p.ID)
			noErr(t, "CreateRepository", st.CreateRepository(t.Context(), &r))
			checkStamped(t, "repository", r.ID, r.StableID, r.CreatedAt)

			got, err := st.GetRepository(t.Context(), r.ID)
			noErr(t, "GetRepository", err)
			sameValue(t, "repository", got, r)
		},
	},
	{
		Name:   "create-keeps-given-stable-id-and-refuses-a-duplicate",
		Covers: []string{"CreateRepository", "GetRepository"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := newProject(t, st)
			r := repositoryValue(p.ID)
			r.StableID = newStableID(t)
			noErr(t, "CreateRepository", st.CreateRepository(t.Context(), &r))
			got, err := st.GetRepository(t.Context(), r.ID)
			noErr(t, "GetRepository", err)
			if got.StableID != r.StableID {
				t.Fatalf("StableID = %q, want %q", got.StableID, r.StableID)
			}

			dup := repositoryValue(other.ID)
			dup.StableID = r.StableID
			wantErr(t, "CreateRepository duplicate", st.CreateRepository(t.Context(), &dup), store.ErrConflict)
			wantIDs(t, "repositories of the other project", repositoryIDs(listRepositories(t, st, other.ID)), nil)
		},
	},
	{
		Name:   "create-validation-failure-writes-nothing",
		Covers: []string{"CreateRepository", "ListRepositories"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			invalid := map[string]func(*domain.Repository){
				"blank name":        func(r *domain.Repository) { r.Name = "" },
				"blank base branch": func(r *domain.Repository) { r.BaseBranch = " " },
				"malformed stable":  func(r *domain.Repository) { r.StableID = "nope" },
			}
			for name, mutate := range invalid {
				r := repositoryValue(p.ID)
				mutate(&r)
				wantErr(t, name, st.CreateRepository(t.Context(), &r), domain.ErrInvalid)
			}
			wantIDs(t, "repositories", repositoryIDs(listRepositories(t, st, p.ID)), nil)
		},
	},
	{
		Name:   "create-in-a-missing-project-gives-not-found",
		Covers: []string{"CreateRepository"},
		Run: func(t *testing.T, st store.Store) {
			r := repositoryValue(987654)
			wantErr(t, "CreateRepository", st.CreateRepository(t.Context(), &r), store.ErrNotFound)
		},
	},
	{
		Name:   "name-is-unique-within-a-project-only",
		Covers: []string{"CreateRepository", "ListRepositories"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := newProject(t, st)
			first := newRepository(t, st, p.ID)

			dup := repositoryValue(p.ID)
			dup.Name = first.Name
			wantErr(t, "same project", st.CreateRepository(t.Context(), &dup), store.ErrConflict)
			wantIDs(t, "repositories", repositoryIDs(listRepositories(t, st, p.ID)), []int64{first.ID})

			elsewhere := repositoryValue(other.ID)
			elsewhere.Name = first.Name
			noErr(t, "other project", st.CreateRepository(t.Context(), &elsewhere))
		},
	},
	{
		Name:   "first-repository-is-primary",
		Covers: []string{"CreateRepository", "GetRepository"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			first := repositoryValue(p.ID)
			first.Primary = false
			noErr(t, "CreateRepository first", st.CreateRepository(t.Context(), &first))
			got, err := st.GetRepository(t.Context(), first.ID)
			noErr(t, "GetRepository first", err)
			if !got.Primary {
				t.Fatal("the first repository of a project must be stored as primary")
			}

			second := newRepository(t, st, p.ID)
			got, err = st.GetRepository(t.Context(), second.ID)
			noErr(t, "GetRepository second", err)
			if got.Primary {
				t.Fatal("a later non-primary repository must not be primary")
			}
		},
	},
	{
		Name:   "each-project-has-its-own-primary",
		Covers: []string{"CreateRepository", "ListRepositories"},
		Run: func(t *testing.T, st store.Store) {
			a := newProject(t, st)
			b := newProject(t, st)
			ra := newRepository(t, st, a.ID)
			rb := newRepository(t, st, b.ID)
			wantIDs(t, "primary of a", primaries(listRepositories(t, st, a.ID)), []int64{ra.ID})
			wantIDs(t, "primary of b", primaries(listRepositories(t, st, b.ID)), []int64{rb.ID})
		},
	},
	{
		Name:   "create-primary-moves-the-flag",
		Covers: []string{"CreateRepository", "ListRepositories"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			first := newRepository(t, st, p.ID)
			wantIDs(t, "initial primary", primaries(listRepositories(t, st, p.ID)), []int64{first.ID})
			second := repositoryValue(p.ID)
			second.Primary = true
			noErr(t, "CreateRepository", st.CreateRepository(t.Context(), &second))
			if !second.Primary {
				t.Fatal("the created primary repository lost its flag")
			}
			wantIDs(t, "primary", primaries(listRepositories(t, st, p.ID)), []int64{second.ID})
		},
	},
	{
		Name:   "set-primary-moves-the-flag",
		Covers: []string{"SetPrimaryRepository", "ListRepositories"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			first := newRepository(t, st, p.ID)
			second := newRepository(t, st, p.ID)
			third := newRepository(t, st, p.ID)
			wantIDs(t, "initial primary", primaries(listRepositories(t, st, p.ID)), []int64{first.ID})

			noErr(t, "SetPrimaryRepository", st.SetPrimaryRepository(t.Context(), third.ID))
			wantIDs(t, "primary", primaries(listRepositories(t, st, p.ID)), []int64{third.ID})

			noErr(t, "SetPrimaryRepository again", st.SetPrimaryRepository(t.Context(), third.ID))
			wantIDs(t, "primary after repeating", primaries(listRepositories(t, st, p.ID)), []int64{third.ID})

			noErr(t, "SetPrimaryRepository second", st.SetPrimaryRepository(t.Context(), second.ID))
			wantIDs(t, "primary after moving", primaries(listRepositories(t, st, p.ID)), []int64{second.ID})
		},
	},
	{
		Name:   "set-primary-leaves-other-projects-alone",
		Covers: []string{"SetPrimaryRepository", "ListRepositories"},
		Run: func(t *testing.T, st store.Store) {
			a := newProject(t, st)
			b := newProject(t, st)
			newRepository(t, st, a.ID)
			second := newRepository(t, st, a.ID)
			rb := newRepository(t, st, b.ID)
			noErr(t, "SetPrimaryRepository", st.SetPrimaryRepository(t.Context(), second.ID))
			wantIDs(t, "primary of b", primaries(listRepositories(t, st, b.ID)), []int64{rb.ID})
		},
	},
	{
		Name:   "set-primary-on-a-missing-repository-gives-not-found",
		Covers: []string{"SetPrimaryRepository"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "SetPrimaryRepository", st.SetPrimaryRepository(t.Context(), 987654), store.ErrNotFound)
		},
	},
	{
		Name:   "update-writes-the-editable-fields-only",
		Covers: []string{"UpdateRepository", "GetRepository"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := newProject(t, st)
			newRepository(t, st, p.ID)
			before := newRepository(t, st, p.ID)

			edit := before
			edit.Name = unique("renamed")
			edit.RemoteURL = "https://example.com/renamed.git"
			edit.BaseBranch = "trunk"
			edit.StableID = newStableID(t)
			edit.ProjectID = other.ID
			edit.CreatedAt = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
			noErr(t, "UpdateRepository", st.UpdateRepository(t.Context(), &edit))

			got, err := st.GetRepository(t.Context(), before.ID)
			noErr(t, "GetRepository", err)
			want := before
			want.Name, want.RemoteURL, want.BaseBranch = edit.Name, edit.RemoteURL, edit.BaseBranch
			sameValue(t, "repository", got, want)
		},
	},
	{
		Name:   "update-validation-failure-writes-nothing",
		Covers: []string{"UpdateRepository", "GetRepository"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			before := newRepository(t, st, p.ID)
			edit := before
			edit.Name = ""
			wantErr(t, "UpdateRepository", st.UpdateRepository(t.Context(), &edit), domain.ErrInvalid)
			got, err := st.GetRepository(t.Context(), before.ID)
			noErr(t, "GetRepository", err)
			sameValue(t, "repository", got, before)
		},
	},
	{
		Name:   "update-refuses-a-taken-name",
		Covers: []string{"UpdateRepository", "GetRepository"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			first := newRepository(t, st, p.ID)
			second := newRepository(t, st, p.ID)
			edit := second
			edit.Name = first.Name
			wantErr(t, "UpdateRepository", st.UpdateRepository(t.Context(), &edit), store.ErrConflict)
			got, err := st.GetRepository(t.Context(), second.ID)
			noErr(t, "GetRepository", err)
			sameValue(t, "repository", got, second)
		},
	},
	{
		Name:   "update-a-missing-repository-gives-not-found",
		Covers: []string{"UpdateRepository"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			r := repositoryValue(p.ID)
			r.ID = 987654
			wantErr(t, "UpdateRepository", st.UpdateRepository(t.Context(), &r), store.ErrNotFound)
		},
	},
	{
		Name:   "get-a-missing-repository-gives-not-found",
		Covers: []string{"GetRepository"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.GetRepository(t.Context(), 987654)
			wantErr(t, "GetRepository", err, store.ErrNotFound)
		},
	},
	{
		Name:   "list-orders-by-ascending-id-within-a-project",
		Covers: []string{"ListRepositories"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := newProject(t, st)
			var want []int64
			for range 3 {
				want = append(want, newRepository(t, st, p.ID).ID)
				newRepository(t, st, other.ID)
			}
			wantIDs(t, "repositories", repositoryIDs(listRepositories(t, st, p.ID)), want)
		},
	},
	{
		Name:   "list-is-empty-for-a-project-without-repositories",
		Covers: []string{"ListRepositories"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			wantIDs(t, "repositories", repositoryIDs(listRepositories(t, st, p.ID)), nil)
		},
	},
	{
		Name:   "delete-removes-a-non-primary-repository",
		Covers: []string{"DeleteRepository", "GetRepository", "ListRepositories"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			first := newRepository(t, st, p.ID)
			second := newRepository(t, st, p.ID)
			noErr(t, "DeleteRepository", st.DeleteRepository(t.Context(), second.ID))
			_, err := st.GetRepository(t.Context(), second.ID)
			wantErr(t, "GetRepository", err, store.ErrNotFound)
			wantIDs(t, "repositories", repositoryIDs(listRepositories(t, st, p.ID)), []int64{first.ID})
		},
	},
	{
		Name:   "delete-refuses-the-primary-repository",
		Covers: []string{"DeleteRepository", "GetRepository"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			first := newRepository(t, st, p.ID)
			newRepository(t, st, p.ID)
			wantErr(t, "DeleteRepository", st.DeleteRepository(t.Context(), first.ID), store.ErrConflict)
			_, err := st.GetRepository(t.Context(), first.ID)
			noErr(t, "GetRepository", err)
		},
	},
	{
		Name:   "delete-allows-a-former-primary",
		Covers: []string{"DeleteRepository", "SetPrimaryRepository", "GetRepository"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			first := newRepository(t, st, p.ID)
			second := newRepository(t, st, p.ID)
			noErr(t, "SetPrimaryRepository", st.SetPrimaryRepository(t.Context(), second.ID))
			noErr(t, "DeleteRepository", st.DeleteRepository(t.Context(), first.ID))
			_, err := st.GetRepository(t.Context(), first.ID)
			wantErr(t, "GetRepository", err, store.ErrNotFound)
		},
	},
	{
		Name:   "delete-a-missing-repository-gives-not-found",
		Covers: []string{"DeleteRepository"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "DeleteRepository", st.DeleteRepository(t.Context(), 987654), store.ErrNotFound)
		},
	},
}
