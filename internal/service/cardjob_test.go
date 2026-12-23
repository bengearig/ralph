package service

import (
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/search"
)

func TestInAnotherProject(t *testing.T) {
	t.Parallel()
	st := openTestStore(t)
	ix := &search.Index{Chunker: search.Chunker{MaxChars: 1000}}
	a, b := seedTenant(t, st, ix, "alpha"), seedTenant(t, st, ix, "beta")
	for _, c := range []struct {
		kind domain.Kind
		id   int64
		want bool
	}{
		{domain.KindInitiative, a.initiative, false},
		{domain.KindMilestone, a.milestone, false},
		{domain.KindTask, a.task, false},
		{domain.KindTask, a.oneOff, false},
		{domain.KindInitiative, b.initiative, true},
		{domain.KindMilestone, b.milestone, true},
		{domain.KindTask, b.task, true},
		{domain.KindTask, b.oneOff, true},
		{domain.KindInitiative, 999, false},
		{domain.KindMilestone, 999, false},
		{domain.KindTask, 999, false},
	} {
		got, err := a.svc.InAnotherProject(t.Context(), c.kind, c.id)
		if err != nil || got != c.want {
			t.Errorf("InAnotherProject(%s %d) = %t, %v; want %t", c.kind, c.id, got, err, c.want)
		}
	}
}
