package fake

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
)

func TestFakeRecordsCallsInOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := New()
	req := taskmanager.CardRequest{Kind: domain.KindTask, ID: "T-1", Title: "t"}
	card, err := p.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Update(ctx, card.Key, req); err != nil {
		t.Fatal(err)
	}
	if err := p.SetStatus(ctx, card.Key, "DONE"); err != nil {
		t.Fatal(err)
	}
	want := []Call{
		{Op: OpCreate, Request: req},
		{Op: OpUpdate, Key: "FAKE-1", Request: req},
		{Op: OpSetStatus, Key: "FAKE-1", Status: "DONE"},
	}
	if got := p.Calls(); !slices.Equal(got, want) {
		t.Errorf("calls = %+v, want %+v", got, want)
	}
	if p.Name() != "fake" || p.Validate() != nil {
		t.Errorf("Name = %q, Validate = %v", p.Name(), p.Validate())
	}
}

func TestFakeKeysIncrease(t *testing.T) {
	t.Parallel()
	p := New()
	for i, wantKey := range []string{"FAKE-1", "FAKE-2", "FAKE-3"} {
		card, err := p.Create(context.Background(), taskmanager.CardRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if card.Key != wantKey || card.URL != "https://fake.example/browse/"+wantKey {
			t.Errorf("card %d = %+v, want key %s", i, card, wantKey)
		}
	}
}

func TestFakeFailNextFailsOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := New()
	boom := errors.New("boom")
	p.FailNext(OpCreate, boom)
	if _, err := p.Create(ctx, taskmanager.CardRequest{}); !errors.Is(err, boom) {
		t.Fatalf("first create err = %v, want boom", err)
	}
	card, err := p.Create(ctx, taskmanager.CardRequest{})
	if err != nil {
		t.Fatalf("second create: %v", err)
	}
	if card.Key != "FAKE-1" {
		t.Errorf("key = %s, want FAKE-1 (a failed create hands out no key)", card.Key)
	}
	if err := p.Update(ctx, card.Key, taskmanager.CardRequest{}); err != nil {
		t.Errorf("update after a create failure: %v", err)
	}
}

func TestFakePreflightFailsOnceWhenArmed(t *testing.T) {
	t.Parallel()
	p := New()
	if err := p.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	p.FailNext(OpPreflight, boom)
	if err := p.Preflight(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("Preflight = %v, want %v", err, boom)
	}
	if err := p.Preflight(context.Background()); err != nil {
		t.Fatalf("second Preflight = %v, want success", err)
	}
}

func TestFindOpenCardsReturnsSetCandidates(t *testing.T) {
	t.Parallel()
	p := New()
	if got, err := p.FindOpenCards(t.Context(), taskmanager.CardSearch{}); err != nil || len(got) != 0 {
		t.Fatalf("empty = %v, %v", got, err)
	}
	want := []taskmanager.CardCandidate{{Key: "FAKE-1", Summary: "S"}}
	p.SetOpenCards(want)
	after := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	got, err := p.FindOpenCards(t.Context(), taskmanager.CardSearch{CreatedAfter: after})
	if err != nil || len(got) != 1 || got[0] != want[0] {
		t.Fatalf("got = %v, %v", got, err)
	}
	if s := p.Searches(); len(s) != 2 || !s[1].CreatedAfter.Equal(after) {
		t.Errorf("searches = %v", s)
	}
}
