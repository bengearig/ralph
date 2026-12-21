package storetest

import (
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func listMilestones(t *testing.T, st store.Store, f store.MilestoneFilter) []domain.Milestone {
	t.Helper()
	list, err := st.ListMilestones(t.Context(), f)
	noErr(t, "ListMilestones", err)
	return list
}

var milestoneCases = []Case{
	{
		Name:   "create-assigns-identity",
		Covers: []string{"CreateMilestone", "GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			m := milestoneValue(i.ID, 1)
			noErr(t, "CreateMilestone", st.CreateMilestone(t.Context(), &m))
			checkStamped(t, "milestone", m.ID, m.StableID, m.CreatedAt, m.UpdatedAt)

			got, err := st.GetMilestone(t.Context(), m.ID)
			noErr(t, "GetMilestone", err)
			sameValue(t, "milestone", got, m)
		},
	},
	{
		Name:   "create-keeps-given-stable-id-and-refuses-a-duplicate",
		Covers: []string{"CreateMilestone", "GetMilestone", "ListMilestones"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			m := milestoneValue(i.ID, 1)
			m.StableID = newStableID(t)
			noErr(t, "CreateMilestone", st.CreateMilestone(t.Context(), &m))
			got, err := st.GetMilestone(t.Context(), m.ID)
			noErr(t, "GetMilestone", err)
			if got.StableID != m.StableID {
				t.Fatalf("StableID = %q, want %q", got.StableID, m.StableID)
			}

			dup := milestoneValue(i.ID, 2)
			dup.StableID = m.StableID
			wantErr(t, "CreateMilestone duplicate", st.CreateMilestone(t.Context(), &dup), store.ErrConflict)
			wantIDs(t, "milestones", milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID})), []int64{m.ID})
		},
	},
	{
		Name:   "create-validation-failure-writes-nothing",
		Covers: []string{"CreateMilestone", "ListMilestones"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			invalid := map[string]func(*domain.Milestone){
				"empty slug":       func(m *domain.Milestone) { m.Slug = "" },
				"slug not slug":    func(m *domain.Milestone) { m.Slug = "Not A Slug" },
				"blank title":      func(m *domain.Milestone) { m.Title = "" },
				"zero position":    func(m *domain.Milestone) { m.Position = 0 },
				"bad base commit":  func(m *domain.Milestone) { m.Git.BaseCommit = "abc" },
				"partial PR":       func(m *domain.Milestone) { m.PullRequest = domain.PullRequestRecord{Provider: "github"} },
				"malformed stable": func(m *domain.Milestone) { m.StableID = "nope" },
			}
			for name, mutate := range invalid {
				m := milestoneValue(i.ID, 1)
				mutate(&m)
				wantErr(t, name, st.CreateMilestone(t.Context(), &m), domain.ErrInvalid)
			}
			wantIDs(t, "milestones", milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID})), nil)
		},
	},
	{
		Name:   "create-under-a-missing-initiative-gives-not-found",
		Covers: []string{"CreateMilestone"},
		Run: func(t *testing.T, st store.Store) {
			m := milestoneValue(987654, 1)
			wantErr(t, "CreateMilestone", st.CreateMilestone(t.Context(), &m), store.ErrNotFound)
		},
	},
	{
		Name:   "create-with-a-missing-repository-gives-not-found",
		Covers: []string{"CreateMilestone", "ListMilestones"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			m := milestoneValue(i.ID, 1)
			m.RepositoryID = ptr(987654)
			wantErr(t, "CreateMilestone", st.CreateMilestone(t.Context(), &m), store.ErrNotFound)
			wantIDs(t, "milestones", milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID})), nil)
		},
	},
	{
		Name:   "create-with-a-repository-of-the-project-keeps-it",
		Covers: []string{"CreateMilestone", "GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			r := newRepository(t, st, p.ID)
			i := newInitiative(t, st, p.ID)
			m := milestoneValue(i.ID, 1)
			m.RepositoryID = &r.ID
			noErr(t, "CreateMilestone", st.CreateMilestone(t.Context(), &m))
			got, err := st.GetMilestone(t.Context(), m.ID)
			noErr(t, "GetMilestone", err)
			sameValue(t, "milestone", got, m)
			if got.RepositoryID == nil || *got.RepositoryID != r.ID {
				t.Fatalf("RepositoryID = %v, want %d", got.RepositoryID, r.ID)
			}
		},
	},
	{
		Name:   "create-with-a-repository-of-another-project-is-invalid",
		Covers: []string{"CreateMilestone", "ListMilestones"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := newProject(t, st)
			foreign := newRepository(t, st, other.ID)
			i := newInitiative(t, st, p.ID)
			m := milestoneValue(i.ID, 1)
			m.RepositoryID = &foreign.ID
			wantErr(t, "CreateMilestone", st.CreateMilestone(t.Context(), &m), domain.ErrInvalid)
			wantIDs(t, "milestones", milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID})), nil)
		},
	},
	{
		Name:   "slug-is-unique-within-an-initiative-only",
		Covers: []string{"CreateMilestone", "ListMilestones"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			a := newInitiative(t, st, p.ID)
			b := newInitiative(t, st, p.ID)
			first := newMilestone(t, st, a.ID, 1)

			dup := milestoneValue(a.ID, 2)
			dup.Slug = first.Slug
			wantErr(t, "same initiative", st.CreateMilestone(t.Context(), &dup), store.ErrConflict)
			wantIDs(t, "milestones of a", milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID, InitiativeID: a.ID})), []int64{first.ID})

			elsewhere := milestoneValue(b.ID, 1)
			elsewhere.Slug = first.Slug
			noErr(t, "other initiative", st.CreateMilestone(t.Context(), &elsewhere))
		},
	},
	{
		Name:   "get-a-missing-milestone-gives-not-found",
		Covers: []string{"GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.GetMilestone(t.Context(), 987654)
			wantErr(t, "GetMilestone", err, store.ErrNotFound)
		},
	},
	{
		Name:   "update-writes-the-editable-fields-only",
		Covers: []string{"UpdateMilestone", "GetMilestone", "SetMilestoneGit", "SetMilestonePullRequest"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := newInitiative(t, st, newProject(t, st).ID)
			r := newRepository(t, st, p.ID)
			i := newInitiative(t, st, p.ID)
			m := newMilestone(t, st, i.ID, 1)
			git := domain.MilestoneGit{Branch: "ralph/m", BaseCommit: commitHash('a'), HeadCommit: commitHash('b')}
			pr := domain.PullRequestRecord{Provider: "github", Namespace: "org", Repository: "repo", Number: 7}
			noErr(t, "SetMilestoneGit", st.SetMilestoneGit(t.Context(), m.ID, git))
			noErr(t, "SetMilestonePullRequest", st.SetMilestonePullRequest(t.Context(), m.ID, pr))
			before, err := st.GetMilestone(t.Context(), m.ID)
			noErr(t, "GetMilestone before", err)

			edit := before
			edit.RepositoryID = &r.ID
			edit.Slug = unique("renamed")
			edit.Title = "Renamed"
			edit.Description = "Rewritten"
			edit.Position = 4
			edit.Git = domain.MilestoneGit{}
			edit.PullRequest = domain.PullRequestRecord{}
			edit.StableID = newStableID(t)
			edit.InitiativeID = other.ID
			edit.CreatedAt = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
			noErr(t, "UpdateMilestone", st.UpdateMilestone(t.Context(), &edit))

			got, err := st.GetMilestone(t.Context(), m.ID)
			noErr(t, "GetMilestone", err)
			notBefore(t, "UpdatedAt", got.UpdatedAt, before.UpdatedAt)
			want := before
			want.RepositoryID = &r.ID
			want.Slug, want.Title, want.Description, want.Position = edit.Slug, edit.Title, edit.Description, edit.Position
			want.UpdatedAt = got.UpdatedAt
			sameValue(t, "milestone", got, want)

			edit.RepositoryID = nil
			noErr(t, "UpdateMilestone clearing the repository", st.UpdateMilestone(t.Context(), &edit))
			got, err = st.GetMilestone(t.Context(), m.ID)
			noErr(t, "GetMilestone cleared", err)
			if got.RepositoryID != nil {
				t.Fatalf("RepositoryID = %d after clearing, want nil", *got.RepositoryID)
			}
		},
	},
	{
		Name:   "update-validation-failure-writes-nothing",
		Covers: []string{"UpdateMilestone", "GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			before := newMilestone(t, st, i.ID, 1)
			edit := before
			edit.Position = 0
			wantErr(t, "UpdateMilestone", st.UpdateMilestone(t.Context(), &edit), domain.ErrInvalid)
			got, err := st.GetMilestone(t.Context(), before.ID)
			noErr(t, "GetMilestone", err)
			sameValue(t, "milestone", got, before)
		},
	},
	{
		Name:   "update-refuses-a-taken-slug",
		Covers: []string{"UpdateMilestone", "GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			first := newMilestone(t, st, i.ID, 1)
			second := newMilestone(t, st, i.ID, 2)
			edit := second
			edit.Slug = first.Slug
			wantErr(t, "UpdateMilestone", st.UpdateMilestone(t.Context(), &edit), store.ErrConflict)
			got, err := st.GetMilestone(t.Context(), second.ID)
			noErr(t, "GetMilestone", err)
			sameValue(t, "milestone", got, second)
		},
	},
	{
		Name:   "update-a-missing-milestone-gives-not-found",
		Covers: []string{"UpdateMilestone"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			m := milestoneValue(i.ID, 1)
			m.ID = 987654
			wantErr(t, "UpdateMilestone", st.UpdateMilestone(t.Context(), &m), store.ErrNotFound)
		},
	},
	{
		Name:   "git-record-round-trips-and-clears",
		Covers: []string{"SetMilestoneGit", "GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			before := newMilestone(t, st, i.ID, 1)

			git := domain.MilestoneGit{Branch: "ralph/m-1", BaseCommit: commitHash('a'), HeadCommit: commitHash('b')}
			noErr(t, "SetMilestoneGit", st.SetMilestoneGit(t.Context(), before.ID, git))
			got, err := st.GetMilestone(t.Context(), before.ID)
			noErr(t, "GetMilestone", err)
			want := before
			want.Git = git
			sameValue(t, "milestone", got, want)

			noErr(t, "SetMilestoneGit clearing", st.SetMilestoneGit(t.Context(), before.ID, domain.MilestoneGit{}))
			got, err = st.GetMilestone(t.Context(), before.ID)
			noErr(t, "GetMilestone cleared", err)
			sameValue(t, "milestone", got, before)
		},
	},
	{
		Name:   "git-record-on-a-missing-milestone-gives-not-found",
		Covers: []string{"SetMilestoneGit"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "SetMilestoneGit", st.SetMilestoneGit(t.Context(), 987654, domain.MilestoneGit{Branch: "b"}), store.ErrNotFound)
		},
	},
	{
		Name:   "pull-request-record-round-trips-and-clears",
		Covers: []string{"SetMilestonePullRequest", "GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			before := newMilestone(t, st, i.ID, 1)

			pr := domain.PullRequestRecord{Provider: "github", Namespace: "org", Repository: "repo", Number: 12}
			noErr(t, "SetMilestonePullRequest", st.SetMilestonePullRequest(t.Context(), before.ID, pr))
			got, err := st.GetMilestone(t.Context(), before.ID)
			noErr(t, "GetMilestone", err)
			want := before
			want.PullRequest = pr
			sameValue(t, "milestone", got, want)

			noErr(t, "SetMilestonePullRequest clearing", st.SetMilestonePullRequest(t.Context(), before.ID, domain.PullRequestRecord{}))
			got, err = st.GetMilestone(t.Context(), before.ID)
			noErr(t, "GetMilestone cleared", err)
			sameValue(t, "milestone", got, before)
		},
	},
	{
		Name:   "pull-request-record-on-a-missing-milestone-gives-not-found",
		Covers: []string{"SetMilestonePullRequest"},
		Run: func(t *testing.T, st store.Store) {
			pr := domain.PullRequestRecord{Provider: "github", Namespace: "org", Repository: "repo", Number: 1}
			wantErr(t, "SetMilestonePullRequest", st.SetMilestonePullRequest(t.Context(), 987654, pr), store.ErrNotFound)
		},
	},
	{
		Name:   "merged-at-round-trips-and-the-first-time-stands",
		Covers: []string{"SetMilestoneMerged", "GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			before := newMilestone(t, st, i.ID, 1)
			if !before.MergedAt.IsZero() {
				t.Fatalf("new milestone MergedAt = %v, want zero", before.MergedAt)
			}

			first := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
			noErr(t, "SetMilestoneMerged", st.SetMilestoneMerged(t.Context(), before.ID, first))
			got, err := st.GetMilestone(t.Context(), before.ID)
			noErr(t, "GetMilestone", err)
			want := before
			want.MergedAt = first
			sameValue(t, "milestone", got, want)

			noErr(t, "SetMilestoneMerged again", st.SetMilestoneMerged(t.Context(), before.ID, first.Add(time.Hour)))
			got, err = st.GetMilestone(t.Context(), before.ID)
			noErr(t, "GetMilestone again", err)
			sameValue(t, "milestone", got, want)
		},
	},
	{
		Name:   "merged-at-on-a-missing-milestone-gives-not-found",
		Covers: []string{"SetMilestoneMerged"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "SetMilestoneMerged", st.SetMilestoneMerged(t.Context(), 987654, time.Now()), store.ErrNotFound)
		},
	},
	{
		Name:   "list-orders-by-initiative-position-then-id",
		Covers: []string{"ListMilestones"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			a := newInitiative(t, st, p.ID)
			b := newInitiative(t, st, p.ID)
			inB := newMilestone(t, st, b.ID, 1)
			late := newMilestone(t, st, a.ID, 2)
			early := newMilestone(t, st, a.ID, 1)
			tied := newMilestone(t, st, a.ID, 1)
			got := listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID})
			wantIDs(t, "milestones", milestoneIDs(got), []int64{early.ID, tied.ID, late.ID, inB.ID})
		},
	},
	{
		Name:   "list-filters-by-project-and-initiative",
		Covers: []string{"ListMilestones"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			a := newInitiative(t, st, p.ID)
			b := newInitiative(t, st, p.ID)
			ma := newMilestone(t, st, a.ID, 1)
			mb := newMilestone(t, st, b.ID, 1)
			elsewhere := newInitiative(t, st, newProject(t, st).ID)
			newMilestone(t, st, elsewhere.ID, 1)

			wantIDs(t, "project", milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID})), []int64{ma.ID, mb.ID})
			wantIDs(t, "initiative b", milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID, InitiativeID: b.ID})), []int64{mb.ID})
		},
	},
	{
		Name:   "list-can-exclude-milestones-of-archived-initiatives",
		Covers: []string{"ListMilestones", "SetInitiativeArchived"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			live := newInitiative(t, st, p.ID)
			archived := newInitiative(t, st, p.ID)
			ml := newMilestone(t, st, live.ID, 1)
			ma := newMilestone(t, st, archived.ID, 1)
			noErr(t, "SetInitiativeArchived", st.SetInitiativeArchived(t.Context(), archived.ID, archivedAt))

			wantIDs(t, "all", milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID})), []int64{ml.ID, ma.ID})
			wantIDs(t, "live", milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID, ExcludeArchived: true})), []int64{ml.ID})
		},
	},
	{
		Name:   "list-selects-by-the-implicit-flag-of-the-initiative",
		Covers: []string{"ListMilestones"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			hidden := initiativeValue(p.ID)
			hidden.Implicit = true
			noErr(t, "CreateInitiative", st.CreateInitiative(t.Context(), &hidden))
			normal := newInitiative(t, st, p.ID)
			mh := newMilestone(t, st, hidden.ID, 1)
			mn := newMilestone(t, st, normal.ID, 1)

			list := func(mode store.ImplicitMode) []int64 {
				return milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID, Implicit: mode}))
			}
			wantIDs(t, "any", list(store.ImplicitAny), []int64{mh.ID, mn.ID})
			wantIDs(t, "exclude", list(store.ImplicitExclude), []int64{mn.ID})
			wantIDs(t, "only", list(store.ImplicitOnly), []int64{mh.ID})
		},
	},
	{
		Name:   "list-needs-a-project-id",
		Covers: []string{"ListMilestones"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.ListMilestones(t.Context(), store.MilestoneFilter{})
			wantErr(t, "ListMilestones", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "delete-removes-the-milestone",
		Covers: []string{"DeleteMilestone", "GetMilestone", "ListMilestones"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			keep := newMilestone(t, st, i.ID, 1)
			gone := newMilestone(t, st, i.ID, 2)
			noErr(t, "DeleteMilestone", st.DeleteMilestone(t.Context(), gone.ID))
			_, err := st.GetMilestone(t.Context(), gone.ID)
			wantErr(t, "GetMilestone", err, store.ErrNotFound)
			wantIDs(t, "milestones", milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID})), []int64{keep.ID})
		},
	},
	{
		Name:   "delete-a-missing-milestone-gives-not-found",
		Covers: []string{"DeleteMilestone"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "DeleteMilestone", st.DeleteMilestone(t.Context(), 987654), store.ErrNotFound)
		},
	},
	{
		Name:   "deleting-an-initiative-deletes-its-milestones",
		Covers: []string{"DeleteInitiative", "GetMilestone", "ListMilestones"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			gone := newInitiative(t, st, p.ID)
			keep := newInitiative(t, st, p.ID)
			m1 := newMilestone(t, st, gone.ID, 1)
			m2 := newMilestone(t, st, gone.ID, 2)
			survivor := newMilestone(t, st, keep.ID, 1)
			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), gone.ID))

			for _, id := range []int64{m1.ID, m2.ID} {
				_, err := st.GetMilestone(t.Context(), id)
				wantErr(t, "GetMilestone", err, store.ErrNotFound)
			}
			wantIDs(t, "milestones", milestoneIDs(listMilestones(t, st, store.MilestoneFilter{ProjectID: p.ID})), []int64{survivor.ID})
		},
	},
	{
		Name:   "deleting-a-referenced-repository-is-a-conflict",
		Covers: []string{"DeleteRepository", "DeleteMilestone", "GetRepository"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			newRepository(t, st, p.ID)
			r := newRepository(t, st, p.ID)
			i := newInitiative(t, st, p.ID)
			m := milestoneValue(i.ID, 1)
			m.RepositoryID = &r.ID
			noErr(t, "CreateMilestone", st.CreateMilestone(t.Context(), &m))

			wantErr(t, "DeleteRepository", st.DeleteRepository(t.Context(), r.ID), store.ErrConflict)
			_, err := st.GetRepository(t.Context(), r.ID)
			noErr(t, "GetRepository", err)

			noErr(t, "DeleteMilestone", st.DeleteMilestone(t.Context(), m.ID))
			noErr(t, "DeleteRepository after the milestone is gone", st.DeleteRepository(t.Context(), r.ID))
		},
	},
	{
		Name:   "create-keeps-a-given-creation-time-and-stable-id",
		Covers: []string{"CreateMilestone", "GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			i := newInitiative(t, st, newProject(t, st).ID)
			m := milestoneValue(i.ID, 1)
			m.StableID, m.CreatedAt = newStableID(t), givenTime
			sid := m.StableID
			noErr(t, "CreateMilestone", st.CreateMilestone(t.Context(), &m))
			got, err := st.GetMilestone(t.Context(), m.ID)
			noErr(t, "GetMilestone", err)
			sameValue(t, "milestone", got, m)
			checkGiven(t, got.StableID, sid, got.CreatedAt, got.UpdatedAt)
		},
	},
	{
		Name:   "set-created-at-changes-only-the-creation-time",
		Covers: []string{"SetCreatedAt", "GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			before := newMilestone(t, st, newInitiative(t, st, newProject(t, st).ID).ID, 1)
			noErr(t, "SetCreatedAt", st.SetCreatedAt(t.Context(), domain.KindMilestone, before.ID, givenTime))
			got, err := st.GetMilestone(t.Context(), before.ID)
			noErr(t, "GetMilestone", err)
			want := before
			want.CreatedAt = givenTime
			sameValue(t, "milestone", got, want)
		},
	},
	{
		Name:   "replace-merged-overwrites-and-clears-the-time",
		Covers: []string{"ReplaceMilestoneMerged", "SetMilestoneMerged", "GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			before := newMilestone(t, st, newInitiative(t, st, newProject(t, st).ID).ID, 1)
			noErr(t, "SetMilestoneMerged", st.SetMilestoneMerged(t.Context(), before.ID, archivedAt))
			for _, at := range []time.Time{givenTime, {}} {
				noErr(t, "ReplaceMilestoneMerged", st.ReplaceMilestoneMerged(t.Context(), before.ID, at))
				got, err := st.GetMilestone(t.Context(), before.ID)
				noErr(t, "GetMilestone", err)
				want := before
				want.MergedAt = at
				sameValue(t, "milestone", got, want)
			}
			wantErr(t, "missing", st.ReplaceMilestoneMerged(t.Context(), 987654, givenTime), store.ErrNotFound)
		},
	},
	{
		Name:   "set-initiative-moves-within-a-project",
		Covers: []string{"SetMilestoneInitiative", "GetMilestone"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			from, to := newInitiative(t, st, p.ID), newInitiative(t, st, p.ID)
			before := newMilestone(t, st, from.ID, 1)
			noErr(t, "SetMilestoneInitiative", st.SetMilestoneInitiative(t.Context(), before.ID, to.ID))
			got, err := st.GetMilestone(t.Context(), before.ID)
			noErr(t, "GetMilestone", err)
			want := before
			want.InitiativeID = to.ID
			sameValue(t, "milestone", got, want)

			taken := milestoneValue(from.ID, 2)
			taken.Slug = before.Slug
			noErr(t, "CreateMilestone", st.CreateMilestone(t.Context(), &taken))
			wantErr(t, "taken slug", st.SetMilestoneInitiative(t.Context(), taken.ID, to.ID), store.ErrConflict)
			elsewhere := newInitiative(t, st, newProject(t, st).ID)
			wantErr(t, "another project", st.SetMilestoneInitiative(t.Context(), before.ID, elsewhere.ID), domain.ErrInvalid)
			wantErr(t, "missing initiative", st.SetMilestoneInitiative(t.Context(), before.ID, 987654), store.ErrNotFound)
			wantErr(t, "missing milestone", st.SetMilestoneInitiative(t.Context(), 987654, to.ID), store.ErrNotFound)
		},
	},
}
