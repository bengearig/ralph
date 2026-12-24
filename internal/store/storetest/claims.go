package storetest

import (
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

var claimStart = time.Date(2030, 3, 4, 5, 6, 7, 123456789, time.UTC)

func claimValue(milestoneID int64, holder string) domain.MilestoneClaim {
	return domain.MilestoneClaim{
		MilestoneID: milestoneID, Holder: holder, Host: "host of " + holder,
		Work: domain.FormatID(domain.KindMilestone, milestoneID), StartedAt: claimStart,
	}
}

func claimMilestone(t *testing.T, st store.Store, milestoneID int64, holder string) domain.MilestoneClaim {
	t.Helper()
	got, err := st.ClaimMilestone(t.Context(), claimValue(milestoneID, holder))
	noErr(t, "ClaimMilestone", err)
	return got
}

func claimedMilestone(t *testing.T, st store.Store, projectID int64) domain.Milestone {
	t.Helper()
	return newMilestone(t, st, newInitiative(t, st, projectID).ID, 1)
}

func listClaims(t *testing.T, st store.Store, projectID int64) []domain.MilestoneClaim {
	t.Helper()
	list, err := st.ListMilestoneClaims(t.Context(), projectID)
	noErr(t, "ListMilestoneClaims", err)
	if list == nil {
		t.Fatal("ListMilestoneClaims returned nil, want a non-nil slice")
	}
	return list
}

var milestoneClaimCases = []Case{
	{
		Name:   "claim-stores-every-field",
		Covers: []string{"ClaimMilestone", "GetMilestoneClaim"},
		Run: func(t *testing.T, st store.Store) {
			m := claimedMilestone(t, st, newProject(t, st).ID)
			principal := newPrincipal(t, identityOf(t, st), false)
			want := claimValue(m.ID, "a")
			want.Work, want.PrincipalID = "T-7", principal.ID

			got, err := st.ClaimMilestone(t.Context(), want)
			noErr(t, "ClaimMilestone", err)
			want.Principal = principal.Name
			sameValue(t, "claimed", got, want)
			got, err = st.GetMilestoneClaim(t.Context(), m.ID)
			noErr(t, "GetMilestoneClaim", err)
			sameValue(t, "read", got, want)
		},
	},
	{
		Name:   "claim-without-a-principal-or-time",
		Covers: []string{"ClaimMilestone"},
		Run: func(t *testing.T, st store.Store) {
			m := claimedMilestone(t, st, newProject(t, st).ID)
			c := claimValue(m.ID, "a")
			c.StartedAt = time.Time{}
			got, err := st.ClaimMilestone(t.Context(), c)
			noErr(t, "ClaimMilestone", err)
			if got.PrincipalID != 0 || got.Principal != "" || got.StartedAt.IsZero() {
				t.Fatalf("claim = %+v, want no principal and a start time", got)
			}
		},
	},
	{
		Name:   "same-holder-replaces-its-claim-and-another-changes-nothing",
		Covers: []string{"ClaimMilestone", "GetMilestoneClaim"},
		Run: func(t *testing.T, st store.Store) {
			m := claimedMilestone(t, st, newProject(t, st).ID)
			claimMilestone(t, st, m.ID, "a")

			again := claimValue(m.ID, "a")
			again.Host, again.StartedAt = "renamed", claimStart.Add(time.Hour)
			got, err := st.ClaimMilestone(t.Context(), again)
			noErr(t, "claiming again", err)
			sameValue(t, "claimed again", got, again)

			got, err = st.ClaimMilestone(t.Context(), claimValue(m.ID, "b"))
			noErr(t, "claiming a claimed milestone", err)
			sameValue(t, "returned to another holder", got, again)
			got, err = st.GetMilestoneClaim(t.Context(), m.ID)
			noErr(t, "GetMilestoneClaim", err)
			sameValue(t, "kept", got, again)
		},
	},
	{
		Name:   "concurrent-claims-leave-one",
		Covers: []string{"ClaimMilestone", "ListMilestoneClaims"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			m := claimedMilestone(t, st, p.ID)
			holders := []string{"a", "b", "c", "d"}
			got := make([]domain.MilestoneClaim, len(holders))
			errs := make([]error, len(holders))
			var wg sync.WaitGroup
			for i, holder := range holders {
				wg.Add(1)
				go func() {
					defer wg.Done()
					got[i], errs[i] = st.ClaimMilestone(t.Context(), claimValue(m.ID, holder))
				}()
			}
			wg.Wait()
			list := listClaims(t, st, p.ID)
			if len(list) != 1 {
				t.Fatalf("claims = %+v, want one", list)
			}
			for i := range holders {
				noErr(t, "ClaimMilestone", errs[i])
				sameValue(t, "returned to "+holders[i], got[i], list[0])
			}
		},
	},
	{
		Name:   "claim-refuses-an-invalid-claim-or-a-missing-parent",
		Covers: []string{"ClaimMilestone", "ListMilestoneClaims"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			m := claimedMilestone(t, st, p.ID)
			blank := claimValue(m.ID, "a")
			blank.Holder = " "
			_, err := st.ClaimMilestone(t.Context(), blank)
			wantErr(t, "blank holder", err, domain.ErrInvalid)
			_, err = st.ClaimMilestone(t.Context(), claimValue(missingID, "a"))
			wantErr(t, "milestone", err, store.ErrNotFound)
			unknown := claimValue(m.ID, "a")
			unknown.PrincipalID = missingID
			_, err = st.ClaimMilestone(t.Context(), unknown)
			wantErr(t, "principal", err, store.ErrNotFound)
			if list := listClaims(t, st, p.ID); len(list) != 0 {
				t.Fatalf("claims = %+v, want none", list)
			}
		},
	},
	{
		Name:   "list-is-the-projects-in-milestone-order",
		Covers: []string{"ListMilestoneClaims"},
		Run: func(t *testing.T, st store.Store) {
			p, other := newProject(t, st), newProject(t, st)
			first, second := claimedMilestone(t, st, p.ID), claimedMilestone(t, st, p.ID)
			claimMilestone(t, st, second.ID, "a")
			claimMilestone(t, st, first.ID, "b")
			claimMilestone(t, st, claimedMilestone(t, st, other.ID).ID, "a")
			wantIDs(t, "milestone IDs", idsOf(listClaims(t, st, p.ID),
				func(c domain.MilestoneClaim) int64 { return c.MilestoneID }), []int64{first.ID, second.ID})

			_, err := st.ListMilestoneClaims(t.Context(), 0)
			wantErr(t, "no project", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "delete-frees-the-milestone",
		Covers: []string{"DeleteMilestoneClaim", "GetMilestoneClaim"},
		Run: func(t *testing.T, st store.Store) {
			m := claimedMilestone(t, st, newProject(t, st).ID)
			claimMilestone(t, st, m.ID, "a")
			noErr(t, "DeleteMilestoneClaim", st.DeleteMilestoneClaim(t.Context(), m.ID))
			_, err := st.GetMilestoneClaim(t.Context(), m.ID)
			wantErr(t, "GetMilestoneClaim", err, store.ErrNotFound)
			wantErr(t, "again", st.DeleteMilestoneClaim(t.Context(), m.ID), store.ErrNotFound)
			if got := claimMilestone(t, st, m.ID, "b"); got.Holder != "b" {
				t.Fatalf("claim = %+v, want b's", got)
			}
		},
	},
	{
		Name:   "deleting-the-milestone-removes-its-claim",
		Covers: []string{"DeleteMilestone", "GetMilestoneClaim"},
		Run: func(t *testing.T, st store.Store) {
			m := claimedMilestone(t, st, newProject(t, st).ID)
			claimMilestone(t, st, m.ID, "a")
			noErr(t, "DeleteMilestone", st.DeleteMilestone(t.Context(), m.ID))
			_, err := st.GetMilestoneClaim(t.Context(), m.ID)
			wantErr(t, "GetMilestoneClaim", err, store.ErrNotFound)
		},
	},
}
