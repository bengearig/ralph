package storetest

import (
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

var projectCases = []Case{
	{
		Name:   "create-assigns-identity",
		Covers: []string{"CreateProject", "GetProject"},
		Run: func(t *testing.T, st store.Store) {
			p := projectValue()
			noErr(t, "CreateProject", st.CreateProject(t.Context(), &p))
			checkStamped(t, "project", p.ID, p.StableID, p.CreatedAt, p.UpdatedAt)

			got, err := st.GetProject(t.Context(), p.ID)
			noErr(t, "GetProject", err)
			sameValue(t, "project", got, p)
		},
	},
	{
		Name:   "create-keeps-given-stable-id",
		Covers: []string{"CreateProject", "GetProject"},
		Run: func(t *testing.T, st store.Store) {
			p := projectValue()
			p.StableID = newStableID(t)
			want := p.StableID
			noErr(t, "CreateProject", st.CreateProject(t.Context(), &p))
			if p.StableID != want {
				t.Fatalf("StableID = %q, want %q", p.StableID, want)
			}
			got, err := st.GetProject(t.Context(), p.ID)
			noErr(t, "GetProject", err)
			if got.StableID != want {
				t.Fatalf("stored StableID = %q, want %q", got.StableID, want)
			}
		},
	},
	{
		Name:   "create-refuses-duplicate-stable-id",
		Covers: []string{"CreateProject", "ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			first := newProject(t, st)
			second := projectValue()
			second.StableID = first.StableID
			wantErr(t, "CreateProject", st.CreateProject(t.Context(), &second), store.ErrConflict)

			list, err := st.ListProjects(t.Context())
			noErr(t, "ListProjects", err)
			wantIDs(t, "project IDs", projectIDs(list), []int64{first.ID})
		},
	},
	{
		Name:   "create-refuses-malformed-stable-id",
		Covers: []string{"CreateProject", "ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			p := projectValue()
			p.StableID = "not-a-uuid"
			wantErr(t, "CreateProject", st.CreateProject(t.Context(), &p), domain.ErrInvalid)

			list, err := st.ListProjects(t.Context())
			noErr(t, "ListProjects", err)
			wantIDs(t, "project IDs", projectIDs(list), nil)
		},
	},
	{
		Name:   "create-validation-failure-writes-nothing",
		Covers: []string{"CreateProject", "ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			invalid := map[string]func(*domain.Project){
				"empty slug":    func(p *domain.Project) { p.Slug = "" },
				"slug not slug": func(p *domain.Project) { p.Slug = "Not A Slug" },
				"blank name":    func(p *domain.Project) { p.Name = "  " },
			}
			for name, mutate := range invalid {
				p := projectValue()
				mutate(&p)
				wantErr(t, name, st.CreateProject(t.Context(), &p), domain.ErrInvalid)
				if p.ID != 0 {
					t.Errorf("%s: ID = %d after a failed create, want 0", name, p.ID)
				}
			}
			list, err := st.ListProjects(t.Context())
			noErr(t, "ListProjects", err)
			wantIDs(t, "project IDs", projectIDs(list), nil)
		},
	},
	{
		Name:   "create-refuses-duplicate-slug",
		Covers: []string{"CreateProject", "ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			first := newProject(t, st)
			second := projectValue()
			second.Slug = first.Slug
			wantErr(t, "CreateProject", st.CreateProject(t.Context(), &second), store.ErrConflict)

			list, err := st.ListProjects(t.Context())
			noErr(t, "ListProjects", err)
			wantIDs(t, "project IDs", projectIDs(list), []int64{first.ID})
		},
	},
	{
		Name:   "get-missing-gives-not-found",
		Covers: []string{"GetProject", "GetProjectBySlug"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.GetProject(t.Context(), 987654)
			wantErr(t, "GetProject", err, store.ErrNotFound)
			_, err = st.GetProjectBySlug(t.Context(), "no-such-project")
			wantErr(t, "GetProjectBySlug", err, store.ErrNotFound)
		},
	},
	{
		Name:   "get-by-slug-finds-the-project",
		Covers: []string{"GetProjectBySlug"},
		Run: func(t *testing.T, st store.Store) {
			newProject(t, st)
			want := newProject(t, st)
			got, err := st.GetProjectBySlug(t.Context(), want.Slug)
			noErr(t, "GetProjectBySlug", err)
			sameValue(t, "project", got, want)
		},
	},
	{
		Name:   "list-is-empty-for-an-empty-store",
		Covers: []string{"ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			list, err := st.ListProjects(t.Context())
			noErr(t, "ListProjects", err)
			wantIDs(t, "project IDs", projectIDs(list), nil)
		},
	},
	{
		Name:   "list-orders-by-ascending-id",
		Covers: []string{"ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			var want []int64
			for range 3 {
				want = append(want, newProject(t, st).ID)
			}
			list, err := st.ListProjects(t.Context())
			noErr(t, "ListProjects", err)
			wantIDs(t, "project IDs", projectIDs(list), want)
		},
	},
}
