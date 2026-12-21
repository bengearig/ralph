package storetest

import (
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

var sourceTime = time.Date(2030, 6, 7, 12, 0, 0, 123456789, time.UTC)

func sourceValue(initiativeID int64) domain.InitiativeSource {
	return domain.InitiativeSource{
		InitiativeID: initiativeID,
		Provider:     "github",
		Namespace:    "acme",
		Repository:   "widgets",
		IssueNumber:  7,
		URL:          "https://github.example/acme/widgets/issues/7",
		SnapshotHash: "h1",
		Revision:     "r1",
		CheckedAt:    sourceTime,
	}
}

func newSource(t *testing.T, st store.Store, initiativeID int64, mutate func(*domain.InitiativeSource)) domain.InitiativeSource {
	t.Helper()
	src := sourceValue(initiativeID)
	if mutate != nil {
		mutate(&src)
	}
	noErr(t, "CreateInitiativeSource", st.CreateInitiativeSource(t.Context(), &src))
	return src
}

func sourceInitiativeIDs(list []domain.InitiativeSource) []int64 {
	ids := make([]int64, len(list))
	for i, src := range list {
		ids[i] = src.InitiativeID
	}
	return ids
}

var sourceCases = []Case{
	{
		Name:   "create-then-get-returns-every-field",
		Covers: []string{"CreateInitiativeSource", "GetInitiativeSource"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			want := newSource(t, st, i.ID, func(s *domain.InitiativeSource) { s.DriftFlaggedAt = sourceTime.Add(time.Hour) })
			if want.CreatedAt.IsZero() || want.UpdatedAt.IsZero() || want.CreatedAt.Location() != time.UTC {
				t.Fatalf("create stamped CreatedAt %v and UpdatedAt %v, want UTC times", want.CreatedAt, want.UpdatedAt)
			}
			got, err := st.GetInitiativeSource(t.Context(), i.ID)
			noErr(t, "GetInitiativeSource", err)
			sameValue(t, "source", got, want)
		},
	},
	{
		Name:   "zero-times-round-trip",
		Covers: []string{"CreateInitiativeSource", "GetInitiativeSource"},
		Run: func(t *testing.T, st store.Store) {
			i := newInitiative(t, st, newProject(t, st).ID)
			want := newSource(t, st, i.ID, func(s *domain.InitiativeSource) { s.CheckedAt = time.Time{} })
			got, err := st.GetInitiativeSource(t.Context(), i.ID)
			noErr(t, "GetInitiativeSource", err)
			sameValue(t, "source", got, want)
			if got.DriftFlagged() || !got.CheckedAt.IsZero() {
				t.Fatalf("source = %+v, want zero check and drift times", got)
			}
		},
	},
	{
		Name:   "second-create-conflicts",
		Covers: []string{"CreateInitiativeSource", "GetInitiativeSource"},
		Run: func(t *testing.T, st store.Store) {
			i := newInitiative(t, st, newProject(t, st).ID)
			first := newSource(t, st, i.ID, nil)
			again := sourceValue(i.ID)
			again.IssueNumber = 8
			wantErr(t, "CreateInitiativeSource again", st.CreateInitiativeSource(t.Context(), &again), store.ErrConflict)
			got, err := st.GetInitiativeSource(t.Context(), i.ID)
			noErr(t, "GetInitiativeSource", err)
			sameValue(t, "source", got, first)
		},
	},
	{
		Name:   "create-for-a-missing-initiative-gives-not-found",
		Covers: []string{"CreateInitiativeSource"},
		Run: func(t *testing.T, st store.Store) {
			src := sourceValue(987654)
			wantErr(t, "CreateInitiativeSource", st.CreateInitiativeSource(t.Context(), &src), store.ErrNotFound)
		},
	},
	{
		Name:   "get-of-none-gives-not-found",
		Covers: []string{"GetInitiativeSource"},
		Run: func(t *testing.T, st store.Store) {
			i := newInitiative(t, st, newProject(t, st).ID)
			_, err := st.GetInitiativeSource(t.Context(), i.ID)
			wantErr(t, "GetInitiativeSource", err, store.ErrNotFound)
		},
	},
	{
		Name:   "update-changes-the-fields-and-bumps-updated-at",
		Covers: []string{"CreateInitiativeSource", "UpdateInitiativeSource", "GetInitiativeSource"},
		Run: func(t *testing.T, st store.Store) {
			i := newInitiative(t, st, newProject(t, st).ID)
			src := newSource(t, st, i.ID, nil)
			created, before := src.CreatedAt, src.UpdatedAt
			src.Provider, src.Namespace, src.Repository, src.IssueNumber = "gitlab", "other", "gadgets", 9
			src.URL, src.SnapshotHash, src.Revision = "https://gitlab.example/9", "h2", "r2"
			src.CheckedAt, src.DriftFlaggedAt = sourceTime.Add(time.Minute), sourceTime.Add(2*time.Minute)
			src.CreatedAt = time.Time{}
			noErr(t, "UpdateInitiativeSource", st.UpdateInitiativeSource(t.Context(), &src))
			if src.UpdatedAt.Before(before) {
				t.Fatalf("UpdatedAt = %v, before %v", src.UpdatedAt, before)
			}
			got, err := st.GetInitiativeSource(t.Context(), i.ID)
			noErr(t, "GetInitiativeSource", err)
			src.CreatedAt = created
			sameValue(t, "source", got, src)
			if !got.DriftFlagged() {
				t.Fatal("DriftFlagged = false after the update")
			}
		},
	},
	{
		Name:   "update-of-none-gives-not-found",
		Covers: []string{"UpdateInitiativeSource"},
		Run: func(t *testing.T, st store.Store) {
			i := newInitiative(t, st, newProject(t, st).ID)
			src := sourceValue(i.ID)
			wantErr(t, "UpdateInitiativeSource", st.UpdateInitiativeSource(t.Context(), &src), store.ErrNotFound)
		},
	},
	{
		Name:   "list-orders-by-initiative-and-scopes-to-the-project",
		Covers: []string{"CreateInitiativeSource", "ListInitiativeSources", "SetInitiativeArchived"},
		Run: func(t *testing.T, st store.Store) {
			mine, other := newProject(t, st), newProject(t, st)
			a, b, c := newInitiative(t, st, mine.ID), newInitiative(t, st, mine.ID), newInitiative(t, st, mine.ID)
			foreign := newInitiative(t, st, other.ID)
			newSource(t, st, c.ID, nil)
			newSource(t, st, a.ID, nil)
			newSource(t, st, b.ID, nil)
			newSource(t, st, foreign.ID, nil)
			noErr(t, "SetInitiativeArchived", st.SetInitiativeArchived(t.Context(), c.ID, sourceTime))
			got, err := st.ListInitiativeSources(t.Context(), mine.ID)
			noErr(t, "ListInitiativeSources", err)
			wantIDs(t, "sources", sourceInitiativeIDs(got), []int64{a.ID, b.ID, c.ID})
			none, err := st.ListInitiativeSources(t.Context(), newProject(t, st).ID)
			noErr(t, "ListInitiativeSources empty", err)
			wantIDs(t, "sources of an empty project", sourceInitiativeIDs(none), []int64{})
		},
	},
	{
		Name:   "list-by-issue-returns-only-that-issues-initiatives",
		Covers: []string{"CreateInitiativeSource", "ListInitiativeSourcesByIssue"},
		Run: func(t *testing.T, st store.Store) {
			mine, other := newProject(t, st), newProject(t, st)
			a, b, c, d := newInitiative(t, st, mine.ID), newInitiative(t, st, mine.ID), newInitiative(t, st, mine.ID), newInitiative(t, st, mine.ID)
			foreign := newInitiative(t, st, other.ID)
			newSource(t, st, b.ID, nil)
			newSource(t, st, a.ID, nil)
			newSource(t, st, c.ID, func(s *domain.InitiativeSource) { s.IssueNumber = 8 })
			newSource(t, st, d.ID, func(s *domain.InitiativeSource) { s.Repository = "gadgets" })
			newSource(t, st, foreign.ID, nil)
			got, err := st.ListInitiativeSourcesByIssue(t.Context(), mine.ID, "github", "acme", "widgets", 7)
			noErr(t, "ListInitiativeSourcesByIssue", err)
			wantIDs(t, "sources of the issue", sourceInitiativeIDs(got), []int64{a.ID, b.ID})
			got, err = st.ListInitiativeSourcesByIssue(t.Context(), mine.ID, "gitlab", "acme", "widgets", 7)
			noErr(t, "ListInitiativeSourcesByIssue other provider", err)
			wantIDs(t, "sources of another provider", sourceInitiativeIDs(got), []int64{})
		},
	},
	{
		Name:   "deleting-the-initiative-deletes-its-source",
		Covers: []string{"CreateInitiativeSource", "GetInitiativeSource", "ListInitiativeSources", "DeleteInitiative"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			gone, kept := newInitiative(t, st, p.ID), newInitiative(t, st, p.ID)
			newSource(t, st, gone.ID, nil)
			newSource(t, st, kept.ID, nil)
			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), gone.ID))
			_, err := st.GetInitiativeSource(t.Context(), gone.ID)
			wantErr(t, "GetInitiativeSource", err, store.ErrNotFound)
			got, err := st.ListInitiativeSources(t.Context(), p.ID)
			noErr(t, "ListInitiativeSources", err)
			wantIDs(t, "sources", sourceInitiativeIDs(got), []int64{kept.ID})
		},
	},
	{
		Name:   "create-keeps-a-given-creation-time",
		Covers: []string{"CreateInitiativeSource", "GetInitiativeSource"},
		Run: func(t *testing.T, st store.Store) {
			i := newInitiative(t, st, newProject(t, st).ID)
			src := newSource(t, st, i.ID, func(s *domain.InitiativeSource) { s.CreatedAt = givenTime })
			got, err := st.GetInitiativeSource(t.Context(), i.ID)
			noErr(t, "GetInitiativeSource", err)
			sameValue(t, "source", got, src)
			sameTime(t, "CreatedAt", got.CreatedAt, givenTime)
			notBefore(t, "UpdatedAt", got.UpdatedAt, givenTime)
		},
	},
	{
		Name:   "set-created-at-changes-only-the-creation-time",
		Covers: []string{"SetInitiativeSourceCreatedAt", "GetInitiativeSource"},
		Run: func(t *testing.T, st store.Store) {
			i := newInitiative(t, st, newProject(t, st).ID)
			before := newSource(t, st, i.ID, nil)
			noErr(t, "SetInitiativeSourceCreatedAt", st.SetInitiativeSourceCreatedAt(t.Context(), i.ID, givenTime))
			got, err := st.GetInitiativeSource(t.Context(), i.ID)
			noErr(t, "GetInitiativeSource", err)
			want := before
			want.CreatedAt = givenTime
			sameValue(t, "source", got, want)
			wantErr(t, "missing", st.SetInitiativeSourceCreatedAt(t.Context(), 987654, givenTime), store.ErrNotFound)
			wantErr(t, "zero time", st.SetInitiativeSourceCreatedAt(t.Context(), i.ID, time.Time{}), domain.ErrInvalid)
		},
	},
}
