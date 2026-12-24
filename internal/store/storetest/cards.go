package storetest

import (
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

var cardTime = time.Date(2030, 6, 7, 12, 0, 0, 123456789, time.UTC)

func cardValue(entityID int64) taskmanager.Record {
	return taskmanager.Record{
		Kind:        domain.KindTask,
		EntityID:    entityID,
		Provider:    "jira",
		Key:         "RAL-1",
		URL:         "https://example.test/browse/RAL-1",
		ParentKey:   "RAL-0",
		ContentHash: "h1",
		LastError:   "boom",
		AttemptedAt: cardTime,
		SyncedAt:    cardTime.Add(time.Minute),
	}
}

func getCard(t *testing.T, st store.Store, kind domain.Kind, id int64, provider string) taskmanager.Record {
	t.Helper()
	r, err := st.GetCard(t.Context(), kind, id, provider)
	noErr(t, "GetCard", err)
	return r
}

func claimCard(t *testing.T, st store.Store, now time.Time, stale time.Duration) bool {
	t.Helper()
	ok, err := st.ClaimCard(t.Context(), domain.KindTask, 1, "jira", now, stale)
	noErr(t, "ClaimCard", err)
	return ok
}

func wantClaim(t *testing.T, label string, got, want bool) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: ClaimCard = %t, want %t", label, got, want)
	}
}

var cardCases = []Case{
	{
		Name:   "list-all-includes-records-of-no-resource",
		Covers: []string{"ListAllCards", "SaveCard"},
		Run: func(t *testing.T, st store.Store) {
			got, err := st.ListAllCards(t.Context())
			noErr(t, "ListAllCards", err)
			if got == nil || len(got) != 0 {
				t.Fatalf("records of a new store = %#v, want an empty slice", got)
			}
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			owned := cardValue(i.ID)
			owned.Kind = domain.KindInitiative
			gone, other := cardValue(missingID), cardValue(missingID)
			other.Provider = "linear"
			for _, r := range []taskmanager.Record{other, gone, owned} {
				noErr(t, "SaveCard", st.SaveCard(t.Context(), r))
			}
			got, err = st.ListAllCards(t.Context())
			noErr(t, "ListAllCards", err)
			if want := []taskmanager.Record{owned, gone, other}; !slices.Equal(got, want) {
				t.Fatalf("ListAllCards = %+v, want %+v", got, want)
			}
		},
	},
	{
		Name:   "save-then-get-returns-every-field",
		Covers: []string{"SaveCard", "GetCard"},
		Run: func(t *testing.T, st store.Store) {
			want := cardValue(1)
			noErr(t, "SaveCard", st.SaveCard(t.Context(), want))
			if got := getCard(t, st, want.Kind, want.EntityID, want.Provider); got != want {
				t.Fatalf("GetCard = %+v, want %+v", got, want)
			}
			zero := taskmanager.Record{Kind: domain.KindMilestone, EntityID: 2, Provider: "jira"}
			noErr(t, "SaveCard zero", st.SaveCard(t.Context(), zero))
			got := getCard(t, st, zero.Kind, zero.EntityID, zero.Provider)
			if got != zero || !got.AttemptedAt.IsZero() || !got.SyncedAt.IsZero() {
				t.Fatalf("GetCard = %+v, want %+v", got, zero)
			}
		},
	},
	{
		Name:   "get-of-a-missing-record-is-not-found",
		Covers: []string{"GetCard"},
		Run: func(t *testing.T, st store.Store) {
			noErr(t, "SaveCard", st.SaveCard(t.Context(), cardValue(1)))
			_, err := st.GetCard(t.Context(), domain.KindTask, 2, "jira")
			wantErr(t, "other entity", err, store.ErrNotFound)
			_, err = st.GetCard(t.Context(), domain.KindTask, 1, "other")
			wantErr(t, "other provider", err, store.ErrNotFound)
			_, err = st.GetCard(t.Context(), domain.KindMilestone, 1, "jira")
			wantErr(t, "other kind", err, store.ErrNotFound)
		},
	},
	{
		Name:   "save-overwrites",
		Covers: []string{"SaveCard", "GetCard"},
		Run: func(t *testing.T, st store.Store) {
			noErr(t, "SaveCard", st.SaveCard(t.Context(), cardValue(1)))
			want := taskmanager.Record{Kind: domain.KindTask, EntityID: 1, Provider: "jira", Key: "RAL-2", ContentHash: "h2"}
			noErr(t, "SaveCard again", st.SaveCard(t.Context(), want))
			if got := getCard(t, st, want.Kind, want.EntityID, want.Provider); got != want {
				t.Fatalf("GetCard = %+v, want %+v", got, want)
			}
		},
	},
	{
		Name:   "list-filters-by-provider-and-kind-and-orders-by-entity",
		Covers: []string{"SaveCard", "ListCards"},
		Run: func(t *testing.T, st store.Store) {
			for _, r := range []taskmanager.Record{
				{Kind: domain.KindTask, EntityID: 3, Provider: "jira"},
				{Kind: domain.KindTask, EntityID: 1, Provider: "jira"},
				{Kind: domain.KindTask, EntityID: 2, Provider: "other"},
				{Kind: domain.KindMilestone, EntityID: 2, Provider: "jira"},
				{Kind: domain.KindTask, EntityID: 2, Provider: "jira"},
			} {
				noErr(t, "SaveCard", st.SaveCard(t.Context(), r))
			}
			got, err := st.ListCards(t.Context(), "jira", domain.KindTask)
			noErr(t, "ListCards", err)
			ids := idsOf(got, func(r taskmanager.Record) int64 { return r.EntityID })
			if !slices.Equal(ids, []int64{1, 2, 3}) {
				t.Fatalf("ListCards entity IDs = %v, want [1 2 3]", ids)
			}
			none, err := st.ListCards(t.Context(), "nobody", domain.KindTask)
			noErr(t, "ListCards none", err)
			if none == nil || len(none) != 0 {
				t.Fatalf("ListCards of nothing = %#v, want an empty non-nil slice", none)
			}
		},
	},
	{
		Name:   "list-project-cards-returns-every-provider-of-the-project-in-order",
		Covers: []string{"SaveCard", "ListProjectCards"},
		Run: func(t *testing.T, st store.Store) {
			ctx := t.Context()
			a, b := newProject(t, st), newProject(t, st)
			ia, ib := newInitiative(t, st, a.ID), newInitiative(t, st, b.ID)
			ma, mb := newMilestone(t, st, ia.ID, 1), newMilestone(t, st, ib.ID, 1)
			ta1, ta2 := newTask(t, st, ma.ID, 1), newTask(t, st, ma.ID, 2)
			tb := newTask(t, st, mb.ID, 1)
			save := func(kind domain.Kind, id int64, provider string) {
				noErr(t, "SaveCard", st.SaveCard(ctx, taskmanager.Record{Kind: kind, EntityID: id, Provider: provider, Key: provider + "-1"}))
			}
			save(domain.KindTask, ta2.ID, "jira")
			save(domain.KindTask, ta1.ID, "jira")
			save(domain.KindTask, ta1.ID, "asana")
			save(domain.KindMilestone, ma.ID, "jira")
			save(domain.KindInitiative, ia.ID, "jira")
			save(domain.KindInitiative, ib.ID, "jira")
			save(domain.KindMilestone, mb.ID, "asana")
			save(domain.KindTask, tb.ID, "jira")
			save(domain.KindTask, tb.ID+1000, "jira")
			type ref struct {
				kind     domain.Kind
				id       int64
				provider string
			}
			refs := func(recs []taskmanager.Record) []ref {
				out := make([]ref, len(recs))
				for i, r := range recs {
					out[i] = ref{r.Kind, r.EntityID, r.Provider}
				}
				return out
			}
			got, err := st.ListProjectCards(ctx, a.ID)
			noErr(t, "ListProjectCards", err)
			want := []ref{
				{domain.KindInitiative, ia.ID, "jira"},
				{domain.KindMilestone, ma.ID, "jira"},
				{domain.KindTask, ta1.ID, "asana"},
				{domain.KindTask, ta1.ID, "jira"},
				{domain.KindTask, ta2.ID, "jira"},
			}
			if g := refs(got); !slices.Equal(g, want) {
				t.Fatalf("ListProjectCards = %v, want %v", g, want)
			}
			if got[0].Key != "jira-1" {
				t.Fatalf("ListProjectCards dropped fields: %+v", got[0])
			}
			other, err := st.ListProjectCards(ctx, b.ID)
			noErr(t, "ListProjectCards other", err)
			wantOther := []ref{
				{domain.KindInitiative, ib.ID, "jira"},
				{domain.KindMilestone, mb.ID, "asana"},
				{domain.KindTask, tb.ID, "jira"},
			}
			if g := refs(other); !slices.Equal(g, wantOther) {
				t.Fatalf("ListProjectCards other = %v, want %v", g, wantOther)
			}
			empty := newProject(t, st)
			none, err := st.ListProjectCards(ctx, empty.ID)
			noErr(t, "ListProjectCards none", err)
			if none == nil || len(none) != 0 {
				t.Fatalf("ListProjectCards of nothing = %#v, want an empty non-nil slice", none)
			}
			_, err = st.ListProjectCards(ctx, 0)
			wantErr(t, "ListProjectCards without a project", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "delete-removes-and-is-idempotent",
		Covers: []string{"SaveCard", "DeleteCard", "GetCard"},
		Run: func(t *testing.T, st store.Store) {
			r := cardValue(1)
			noErr(t, "SaveCard", st.SaveCard(t.Context(), r))
			noErr(t, "DeleteCard", st.DeleteCard(t.Context(), r.Kind, r.EntityID, r.Provider))
			_, err := st.GetCard(t.Context(), r.Kind, r.EntityID, r.Provider)
			wantErr(t, "after delete", err, store.ErrNotFound)
			noErr(t, "DeleteCard again", st.DeleteCard(t.Context(), r.Kind, r.EntityID, r.Provider))
		},
	},
	{
		Name:   "claim-inserts-an-empty-key-record",
		Covers: []string{"ClaimCard", "GetCard"},
		Run: func(t *testing.T, st store.Store) {
			wantClaim(t, "first", claimCard(t, st, cardTime, time.Minute), true)
			want := taskmanager.Record{Kind: domain.KindTask, EntityID: 1, Provider: "jira", AttemptedAt: cardTime}
			if got := getCard(t, st, want.Kind, want.EntityID, want.Provider); got != want {
				t.Fatalf("GetCard = %+v, want %+v", got, want)
			}
		},
	},
	{
		Name:   "claim-is-refused-inside-the-stale-window-and-taken-over-after-it",
		Covers: []string{"ClaimCard", "GetCard"},
		Run: func(t *testing.T, st store.Store) {
			wantClaim(t, "first", claimCard(t, st, cardTime, time.Minute), true)
			wantClaim(t, "inside the window", claimCard(t, st, cardTime.Add(30*time.Second), time.Minute), false)
			if got := getCard(t, st, domain.KindTask, 1, "jira"); !got.AttemptedAt.Equal(cardTime) {
				t.Fatalf("AttemptedAt after a refused claim = %v, want %v", got.AttemptedAt, cardTime)
			}
			later := cardTime.Add(2 * time.Minute)
			wantClaim(t, "after the window", claimCard(t, st, later, time.Minute), true)
			if got := getCard(t, st, domain.KindTask, 1, "jira"); !got.AttemptedAt.Equal(later) {
				t.Fatalf("AttemptedAt after a takeover = %v, want %v", got.AttemptedAt, later)
			}
		},
	},
	{
		Name:   "claim-takes-over-a-recorded-failure-once-and-clears-it",
		Covers: []string{"ClaimCard", "SaveCard", "GetCard"},
		Run: func(t *testing.T, st store.Store) {
			failed := cardValue(1)
			failed.Key, failed.URL = "", ""
			noErr(t, "SaveCard", st.SaveCard(t.Context(), failed))
			later := cardTime.Add(time.Second)
			wantClaim(t, "failed", claimCard(t, st, later, time.Minute), true)
			want := failed
			want.LastError, want.AttemptedAt = "", later
			if got := getCard(t, st, want.Kind, want.EntityID, want.Provider); got != want {
				t.Fatalf("GetCard = %+v, want %+v", got, want)
			}
			wantClaim(t, "straight after", claimCard(t, st, later.Add(time.Second), time.Minute), false)
		},
	},
	{
		Name:   "claim-of-a-record-with-a-key-is-refused",
		Covers: []string{"ClaimCard", "SaveCard"},
		Run: func(t *testing.T, st store.Store) {
			noErr(t, "SaveCard", st.SaveCard(t.Context(), cardValue(1)))
			wantClaim(t, "keyed", claimCard(t, st, cardTime.Add(24*time.Hour), time.Minute), false)
		},
	},
	{
		Name:   "claim-compares-times-that-differ-in-fractional-digits",
		Covers: []string{"ClaimCard"},
		Run: func(t *testing.T, st store.Store) {
			start := time.Date(2030, 6, 7, 12, 0, 0, 500_000_000, time.UTC)
			wantClaim(t, "first", claimCard(t, st, start, time.Second), true)
			wantClaim(t, "within a second", claimCard(t, st, start.Add(400*time.Millisecond), time.Second), false)
			wantClaim(t, "at 12:00:01", claimCard(t, st, time.Date(2030, 6, 7, 12, 0, 1, 0, time.UTC), time.Second), false)
			wantClaim(t, "after a second", claimCard(t, st, time.Date(2030, 6, 7, 12, 0, 2, 0, time.UTC), time.Second), true)
		},
	},
}
