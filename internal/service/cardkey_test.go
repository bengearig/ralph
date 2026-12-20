package service

import (
	"context"
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

type failingCards struct{ store.Store }

func (failingCards) GetCard(context.Context, domain.Kind, int64, string) (taskmanager.Record, error) {
	return taskmanager.Record{}, errors.New("disk gone")
}

func TestCardKey(t *testing.T) {
	t.Parallel()
	key := func(t *testing.T, svc *Service, kind domain.Kind, id int64) string {
		t.Helper()
		got, err := svc.CardKey(t.Context(), kind, id)
		if err != nil {
			t.Fatalf("CardKey: %v", err)
		}
		return got
	}

	t.Run("no provider", func(t *testing.T) {
		t.Parallel()
		svc, st := cardSvc(t, "")
		in, ms := taskMilestone(t, svc)
		saveCard(t, st, domain.KindInitiative, in, "PROJ-1", "")
		saveCard(t, st, domain.KindMilestone, ms, "PROJ-2", "")
		if got := key(t, svc, domain.KindInitiative, in); got != "" {
			t.Errorf("initiative = %q, want empty", got)
		}
		if got := key(t, svc, domain.KindMilestone, ms); got != "" {
			t.Errorf("milestone = %q, want empty", got)
		}
	})

	t.Run("no record and no key", func(t *testing.T) {
		t.Parallel()
		svc, st := cardSvc(t, testProvider, "initiative", "milestone", "task")
		in, ms := taskMilestone(t, svc)
		task := readyTask(t, svc, ms, "A")
		if got := key(t, svc, domain.KindMilestone, ms); got != "" {
			t.Errorf("without a record = %q, want empty", got)
		}
		saveCard(t, st, domain.KindMilestone, ms, "", "")
		saveCard(t, st, domain.KindInitiative, in, "", "")
		for kind, id := range map[domain.Kind]int64{domain.KindInitiative: in, domain.KindMilestone: ms, domain.KindTask: task} {
			if got := key(t, svc, kind, id); got != "" {
				t.Errorf("%s without a key = %q, want empty", kind, got)
			}
		}
	})

	t.Run("keys and the task fallback", func(t *testing.T) {
		t.Parallel()
		svc, st := cardSvc(t, testProvider, "initiative", "milestone", "task")
		in, ms := taskMilestone(t, svc)
		own, bare := readyTask(t, svc, ms, "A"), readyTask(t, svc, ms, "B")
		saveCard(t, st, domain.KindInitiative, in, "ABC-1", "")
		saveCard(t, st, domain.KindMilestone, ms, "ABC-2", "")
		saveCard(t, st, domain.KindTask, own, "ABC-3", "")
		for _, tc := range []struct {
			kind domain.Kind
			id   int64
			want string
		}{
			{domain.KindInitiative, in, "ABC-1"},
			{domain.KindMilestone, ms, "ABC-2"},
			{domain.KindTask, own, "ABC-3"},
			{domain.KindTask, bare, "ABC-2"},
		} {
			if got := key(t, svc, tc.kind, tc.id); got != tc.want {
				t.Errorf("%s = %q, want %q", domain.FormatID(tc.kind, tc.id), got, tc.want)
			}
		}
	})

	t.Run("lookup failure", func(t *testing.T) {
		t.Parallel()
		svc, st := cardSvc(t, testProvider, "milestone")
		_, ms := taskMilestone(t, svc)
		broken, err := New(failingCards{st}, Options{ProjectID: svc.projectID, CardProvider: testProvider})
		if err != nil {
			t.Fatal(err)
		}
		got, err := broken.CardKey(t.Context(), domain.KindMilestone, ms)
		if err == nil || got != "" {
			t.Errorf("CardKey = %q, %v; want empty and an error", got, err)
		}
	})
}
