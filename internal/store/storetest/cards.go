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
