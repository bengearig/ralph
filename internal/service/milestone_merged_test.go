package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

var mergedTime = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

func TestRecordMilestoneMerged(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	pid := projectOf(t, e)
	base := len(eventsOf(t, e.st, pid))
	before := e.milestoneRecord(t)

	ok, err := e.svc.RecordMilestoneMerged(ctx, e.milestone, mergedTime)
	if err != nil || !ok {
		t.Fatalf("first call = %v, %v, want true", ok, err)
	}
	es := eventsAfter(t, e.st, pid, base)
	requireTypes(t, es, event.MilestoneMerged)
	pl := requireEvent(t, es[0], domain.KindMilestone, e.milestone)
	if got := resourceField(t, pl, "merged_at"); got != "2026-12-20T10:00:00Z" {
		t.Errorf("payload merged_at = %v", got)
	}
	after := e.milestoneRecord(t)
	if !after.MergedAt.Equal(mergedTime) || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("milestone = merged %v updated %v, want merged %v updated %v", after.MergedAt, after.UpdatedAt, mergedTime, before.UpdatedAt)
	}

	base = len(eventsOf(t, e.st, pid))
	ok, err = e.svc.RecordMilestoneMerged(ctx, e.milestone, mergedTime.Add(time.Hour))
	if err != nil || ok {
		t.Fatalf("second call = %v, %v, want false", ok, err)
	}
	if n := len(eventsAfter(t, e.st, pid, base)); n != 0 {
		t.Errorf("second call recorded %d events", n)
	}
	if got := e.milestoneRecord(t).MergedAt; !got.Equal(mergedTime) {
		t.Errorf("second call changed merged_at to %v", got)
	}

	if _, err := e.svc.RecordMilestoneMerged(ctx, 987654, mergedTime); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown milestone: err = %v, want ErrNotFound", err)
	}
}

// failAppend refuses every event, so a merge recorded in the same
// transaction must roll back.
type failAppend struct{ store.Store }

func (f failAppend) AppendEvent(context.Context, *event.Event) error {
	return errors.New("append refused")
}

func (f failAppend) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(in store.Store) error { return fn(failAppend{in}) })
}

func TestRecordMilestoneMergedRollsBack(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	pid := projectOf(t, e)
	base := len(eventsOf(t, e.st, pid))

	svc := newService(t, failAppend{e.st}, pid)
	if ok, err := svc.RecordMilestoneMerged(t.Context(), e.milestone, mergedTime); err == nil || ok {
		t.Fatalf("RecordMilestoneMerged = %v, %v, want an error", ok, err)
	}
	if got := e.milestoneRecord(t).MergedAt; !got.IsZero() {
		t.Errorf("merged_at = %v after a failed transaction", got)
	}
	if n := len(eventsAfter(t, e.st, pid, base)); n != 0 {
		t.Errorf("%d events after a failed transaction", n)
	}
}

func TestRecordMilestoneMergedArchived(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	pid := projectOf(t, e)
	e.archive(t)
	base := len(eventsOf(t, e.st, pid))

	ok, err := e.svc.RecordMilestoneMerged(t.Context(), e.milestone, mergedTime)
	if !errors.Is(err, ErrArchived) || ok {
		t.Fatalf("RecordMilestoneMerged = %v, %v, want ErrArchived", ok, err)
	}
	if got := e.milestoneRecord(t).MergedAt; !got.IsZero() {
		t.Errorf("merged_at = %v on an archived initiative", got)
	}
	if n := len(eventsAfter(t, e.st, pid, base)); n != 0 {
		t.Errorf("%d events recorded", n)
	}
}

func TestMilestoneViewMergedAt(t *testing.T) {
	t.Parallel()
	m := domain.Milestone{ID: 1, InitiativeID: 1, CreatedAt: mergedTime, UpdatedAt: mergedTime}
	if v := milestoneView(m, nil, false, false); v.MergedAt != "" {
		t.Errorf("unmerged MergedAt = %q, want empty", v.MergedAt)
	}
	if _, ok := jsonKeys(t, milestoneView(m, nil, false, false))["merged_at"]; ok {
		t.Error("unmerged view carries merged_at")
	}
	m.MergedAt = time.Date(2026, 12, 20, 12, 0, 0, 0, time.FixedZone("x", 2*3600))
	v := milestoneView(m, nil, false, false)
	if v.MergedAt != "2026-12-20T10:00:00Z" {
		t.Errorf("MergedAt = %q", v.MergedAt)
	}
	if got := jsonKeys(t, v)["merged_at"]; got != "2026-12-20T10:00:00Z" {
		t.Errorf("JSON merged_at = %v", got)
	}
}
