package postgres

import (
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
)

func TestClaimCardGivesOneClaimant(t *testing.T) {
	t.Parallel()
	a, url, schema := migratedStore(t)
	b := openStore(t, url, schema)
	ctx := t.Context()
	now := time.Date(2030, 1, 2, 3, 4, 5, 6, time.UTC)
	const stale = time.Minute

	for id, seed := range map[int64]*taskmanager.Record{
		1: nil,
		2: {AttemptedAt: now.Add(-time.Hour)},
		3: {AttemptedAt: now, LastError: "failed"},
	} {
		if seed != nil {
			seed.Kind, seed.EntityID, seed.Provider = domain.KindTask, id, "jira"
			if err := a.SaveCard(ctx, *seed); err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		claims := make(chan bool, 8)
		for n := range cap(claims) {
			s := []*Store{a, b}[n%2]
			wg.Go(func() {
				claimed, err := s.ClaimCard(ctx, domain.KindTask, id, "jira", now, stale)
				if err != nil {
					t.Error(err)
				}
				claims <- claimed
			})
		}
		wg.Wait()
		close(claims)
		won := 0
		for claimed := range claims {
			if claimed {
				won++
			}
		}
		if won != 1 {
			t.Errorf("card %d: %d claimants, want 1", id, won)
		}
	}
}
