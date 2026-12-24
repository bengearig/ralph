package postgres

import (
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

var claimTime = time.Date(2030, 1, 2, 3, 4, 5, 6, time.UTC)

const claimedOwners = 40

// twoStores returns two independently opened stores on one schema. A statement
// of the second that waits for a lock fails after the timeout.
func twoStores(t *testing.T, timeout time.Duration) (a, b *Store) {
	t.Helper()
	a, url, schema := migratedStore(t)
	return a, openStore(t, url, schema, WithLockTimeout(timeout))
}

func taskOwner(id int) store.Owner { return store.Owner{Kind: domain.KindTask, ID: int64(id)} }

func enqueueOwner(t *testing.T, st store.Store, projectID int64, owner store.Owner) {
	t.Helper()
	if err := st.EnqueueIndex(t.Context(), projectID, owner, claimTime); err != nil {
		t.Fatalf("EnqueueIndex: %v", err)
	}
}

func testEvent(t *testing.T, st store.Store, projectID int64) event.Event {
	t.Helper()
	e := event.Event{
		ProjectID: projectID, Type: event.TaskCreated, Version: 1, Kind: domain.KindTask, ResourceID: 1,
		Payload: json.RawMessage(`{}`), CreatedAt: claimTime,
	}
	if err := st.AppendEvent(t.Context(), &e); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	return e
}

// claimer claims up to limit rows, 0 meaning all, and returns their IDs.
type claimer func(t *testing.T, st store.Store, limit int) []int64

func claimIndexIDs(projectID int64) claimer {
	return func(t *testing.T, st store.Store, limit int) []int64 {
		t.Helper()
		items, err := st.ClaimIndexItems(t.Context(), store.ClaimIndexOptions{
			ProjectID: projectID, Now: claimTime, Lease: time.Hour, Limit: limit,
		})
		if err != nil {
			t.Errorf("ClaimIndexItems: %v", err)
		}
		ids := make([]int64, len(items))
		for i, it := range items {
			ids[i] = it.ID
		}
		return ids
	}
}

func claimDeliveryIDs(projectID int64) claimer {
	return func(t *testing.T, st store.Store, limit int) []int64 {
		t.Helper()
		ds, err := st.ClaimDeliveries(t.Context(), event.ClaimOptions{
			ProjectID: projectID, Consumers: []string{"hook"}, Now: claimTime, Lease: time.Hour, Limit: limit,
		})
		if err != nil {
			t.Errorf("ClaimDeliveries: %v", err)
		}
		ids := make([]int64, len(ds))
		for i, d := range ds {
			ids[i] = d.ID
		}
		return ids
	}
}

func TestConcurrentClaimsAreDisjoint(t *testing.T) {
	t.Parallel()
	queues := map[string]func(t *testing.T, st store.Store, projectID int64) claimer{
		"index items": func(t *testing.T, st store.Store, projectID int64) claimer {
			for i := 1; i <= claimedOwners; i++ {
				enqueueOwner(t, st, projectID, taskOwner(i))
			}
			return claimIndexIDs(projectID)
		},
		"deliveries": func(t *testing.T, st store.Store, projectID int64) claimer {
			var ds []event.Delivery
			for range claimedOwners {
				ds = append(ds, event.Delivery{EventID: testEvent(t, st, projectID).ID, Consumer: "hook"})
			}
			if err := st.CreateDeliveries(t.Context(), ds); err != nil {
				t.Fatalf("CreateDeliveries: %v", err)
			}
			return claimDeliveryIDs(projectID)
		},
	}
	check := func(t *testing.T, got []int64) {
		t.Helper()
		slices.Sort(got)
		if len(got) != claimedOwners || len(slices.Compact(got)) != claimedOwners {
			t.Errorf("claimed %v, want %d different rows", got, claimedOwners)
		}
	}
	for name, fill := range queues {
		t.Run(name+" while a claim is open", func(t *testing.T) {
			t.Parallel()
			a, b := twoStores(t, time.Second)
			claim := fill(t, a, testProject(t, a, "p").ID)
			var first, second []int64
			err := a.InTx(t.Context(), func(tx store.Store) error {
				first = claim(t, tx, 5)
				second = claim(t, b, 0)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(first) != 5 {
				t.Errorf("first claim = %v, want 5 rows", first)
			}
			check(t, append(first, second...))
		})
		t.Run(name+" in parallel", func(t *testing.T) {
			t.Parallel()
			a, b := twoStores(t, time.Minute)
			claim := fill(t, a, testProject(t, a, "p").ID)
			var mu sync.Mutex
			var got []int64
			var wg sync.WaitGroup
			start := make(chan struct{})
			for _, s := range []*Store{a, b} {
				wg.Go(func() {
					<-start
					for {
						ids := claim(t, s, 3)
						if len(ids) == 0 {
							return
						}
						mu.Lock()
						got = append(got, ids...)
						mu.Unlock()
					}
				})
			}
			close(start)
			wg.Wait()
			check(t, got)
		})
	}
}

func claimAfterLeases(t *testing.T, st store.Store, projectID int64) []store.IndexItem {
	t.Helper()
	items, err := st.ClaimIndexItems(t.Context(), store.ClaimIndexOptions{
		ProjectID: projectID, Now: claimTime.Add(24 * time.Hour), Lease: time.Minute,
	})
	if err != nil {
		t.Fatalf("ClaimIndexItems: %v", err)
	}
	return items
}

func owners(items []store.IndexItem) []store.Owner {
	var out []store.Owner
	for _, it := range items {
		out = append(out, it.Owner)
	}
	return out
}

func queuedRow(t *testing.T, st store.Store, projectID int64) store.IndexItem {
	t.Helper()
	items, err := st.ListIndexItems(t.Context(), projectID, false, 0)
	if err != nil || len(items) != 1 {
		t.Fatalf("rows = %+v, %v, want one", items, err)
	}
	return items[0]
}

func TestNoClaimTakesAnOwnerBeingQueued(t *testing.T) {
	t.Parallel()
	states := map[string]func(t *testing.T, st store.Store, projectID int64){
		"with no row": func(*testing.T, store.Store, int64) {},
		"with an unclaimed row": func(t *testing.T, st store.Store, projectID int64) {
			enqueueOwner(t, st, projectID, taskOwner(1))
		},
		// The later claims are made after this one's lease, so only the writer
		// keeps them off the row.
		"with a claimed row": func(t *testing.T, st store.Store, projectID int64) {
			enqueueOwner(t, st, projectID, taskOwner(1))
			claimIndexIDs(projectID)(t, st, 0)
		},
	}
	for name, prepare := range states {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, b := twoStores(t, time.Second)
			p := testProject(t, a, "p").ID
			prepare(t, a, p)
			before, err := a.ListIndexItems(t.Context(), p, false, 0)
			if err != nil {
				t.Fatal(err)
			}
			enqueueOwner(t, a, p, taskOwner(2))
			err = a.InTx(t.Context(), func(tx store.Store) error {
				enqueueOwner(t, tx, p, taskOwner(1))
				if got, want := owners(claimAfterLeases(t, b, p)), []store.Owner{taskOwner(2)}; !slices.Equal(got, want) {
					t.Errorf("claim before the commit = %v, want %v", got, want)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, old := range before {
				if err := b.CompleteIndexItem(t.Context(), old.ID); !errors.Is(err, store.ErrNotFound) {
					t.Errorf("completing the old ID: err = %v, want store.ErrNotFound", err)
				}
			}
			if n, err := b.CountIndexQueue(t.Context(), p); err != nil || n != 2 {
				t.Errorf("CountIndexQueue = %d, %v, want 2", n, err)
			}
			// The other owner is still claimed from before the commit.
			got := owners(claimAfterLeases(t, b, p))
			if !slices.Equal(got, []store.Owner{taskOwner(1)}) {
				t.Errorf("claim after the commit = %v, want the queued owner", got)
			}
		})
	}
}

// untilBlockedBy returns when a session waits for a lock that the session pid
// holds, and fails when done reports first.
func untilBlockedBy(t *testing.T, observer *Store, pid int, done <-chan error) error {
	t.Helper()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(30 * time.Second)
	for count(t, observer, `SELECT COUNT(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, pid) == 0 {
		select {
		case err := <-done:
			return errors.Join(errors.New("the other write did not wait"), err)
		case <-deadline:
			return errors.New("the other write never waited")
		case <-tick.C:
		}
	}
	return nil
}

func TestAnOutcomeOfAReplacedRowWaitsForTheCommit(t *testing.T) {
	t.Parallel()
	outcomes := map[string]func(t *testing.T, st store.Store, id int64) error{
		"completion": func(t *testing.T, st store.Store, id int64) error {
			return st.CompleteIndexItem(t.Context(), id)
		},
		"failure": func(t *testing.T, st store.Store, id int64) error {
			return st.FailIndexItem(t.Context(), id, "boom", claimTime)
		},
	}
	for name, outcome := range outcomes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, b := twoStores(t, time.Minute)
			p := testProject(t, a, "p").ID
			enqueueOwner(t, a, p, taskOwner(1))
			old := claimIndexIDs(p)(t, a, 0)
			done := make(chan error, 1)
			err := a.inTx(t.Context(), func(tx *Store) error {
				enqueueOwner(t, tx, p, taskOwner(1))
				pid := count(t, tx, `SELECT pg_backend_pid()`)
				go func() { done <- outcome(t, b, old[0]) }()
				return untilBlockedBy(t, a, pid, done)
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, store.ErrNotFound) {
				t.Errorf("err = %v, want store.ErrNotFound", err)
			}
			if row := queuedRow(t, a, p); row.ID == old[0] || row.LastError != "" {
				t.Errorf("row = %+v, want the new one untouched", row)
			}
		})
	}
}

func TestEnqueueIndexWaitsOutAClaimInProgress(t *testing.T) {
	t.Parallel()
	a, b := twoStores(t, time.Minute)
	p := testProject(t, a, "p").ID
	enqueueOwner(t, a, p, taskOwner(1))
	old := queuedRow(t, a, p)
	done := make(chan error, 1)
	// A claim holds its row only while its statement runs, unless a transaction
	// that takes no write lock keeps it open.
	err := a.transaction(t.Context(), func(tx *Store) error {
		claimIndexIDs(p)(t, tx, 0)
		pid := count(t, tx, `SELECT pg_backend_pid()`)
		go func() { done <- b.EnqueueIndex(t.Context(), p, taskOwner(1), claimTime.Add(time.Hour)) }()
		return untilBlockedBy(t, a, pid, done)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if row := queuedRow(t, a, p); row.ID == old.ID || row.Attempts != 1 || !row.ClaimedUntil.IsZero() {
		t.Errorf("row = %+v, want a new unclaimed one with the claim's attempt", row)
	}
}

func TestWhichQueueWritesSkipTheWriteLock(t *testing.T) {
	t.Parallel()
	a, b := twoStores(t, 100*time.Millisecond)
	ctx := t.Context()
	p := testProject(t, a, "p").ID
	e := testEvent(t, a, p)
	if err := a.CreateDeliveries(ctx, []event.Delivery{{EventID: e.ID, Consumer: "hook"}}); err != nil {
		t.Fatal(err)
	}
	hook := webhook.Subscription{ProjectID: p, Name: "hook", URL: "https://example.test", SecretEnv: "SECRET"}
	if err := a.CreateWebhook(ctx, &hook); err != nil {
		t.Fatal(err)
	}
	enqueueOwner(t, a, p, taskOwner(1))
	err := a.InTx(ctx, func(store.Store) error {
		deliveries := claimDeliveryIDs(p)(t, b, 0)
		items := claimIndexIDs(p)(t, b, 0)
		if len(deliveries) != 1 || len(items) != 1 {
			t.Fatalf("claimed %v and %v, want one of each", deliveries, items)
		}
		exempt := map[string]error{
			"CompleteDelivery":    b.CompleteDelivery(ctx, deliveries[0], claimTime),
			"FailIndexItem":       b.FailIndexItem(ctx, items[0], "boom", claimTime),
			"FailIndexOwner":      b.FailIndexOwner(ctx, taskOwner(1), "boom", claimTime),
			"CompleteIndexItem":   b.CompleteIndexItem(ctx, items[0]),
			"CompleteIndexOwner":  b.CompleteIndexOwner(ctx, taskOwner(1)),
			"SaveWebhookDelivery": b.SaveWebhookDelivery(ctx, &webhook.Delivery{EventID: e.ID, SubscriptionID: hook.ID}),
		}
		for name, err := range exempt {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		locked := map[string]error{
			"SetConsumerMark":   b.SetConsumerMark(ctx, p, "hook", 1),
			"CreateDeliveries":  b.CreateDeliveries(ctx, []event.Delivery{{EventID: e.ID, Consumer: "other"}}),
			"FailDelivery":      b.FailDelivery(ctx, deliveries[0], "boom", claimTime),
			"ReleaseDelivery":   b.ReleaseDelivery(ctx, deliveries[0]),
			"UpdateDeliveryDue": b.UpdateDeliveryDue(ctx, p, e.ID, "hook", claimTime),
			"EnqueueIndex":      b.EnqueueIndex(ctx, p, taskOwner(2), claimTime),
			"ReleaseIndexItem":  b.ReleaseIndexItem(ctx, items[0]),
			"SetWebhookActive":  b.SetWebhookActive(ctx, hook.ID, false),
			"DeleteWebhook":     b.DeleteWebhook(ctx, hook.ID),
		}
		for name, err := range locked {
			if !errors.Is(err, store.ErrBusy) {
				t.Errorf("%s: err = %v, want store.ErrBusy", name, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestARefusedWebhookDeliveryLeavesTheTransactionUsable(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	p := testProject(t, s, "p").ID
	err := s.InTx(ctx, func(tx store.Store) error {
		err := tx.SaveWebhookDelivery(ctx, &webhook.Delivery{EventID: 99, SubscriptionID: 99})
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want store.ErrNotFound", err)
		}
		return tx.SetConsumerMark(ctx, p, "hook", 1)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestQueueTextPostgresCannotHold(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	const bad = "a\x00b"
	p := testProject(t, s, "p").ID
	testEvent(t, s, p)

	for name, err := range map[string]error{
		"SetConsumerMark":     s.SetConsumerMark(ctx, p, bad, 1),
		"CreateDeliveries":    s.CreateDeliveries(ctx, []event.Delivery{{EventID: 1, Consumer: bad}}),
		"FailDelivery":        s.FailDelivery(ctx, 1, bad, claimTime),
		"FailIndexItem":       s.FailIndexItem(ctx, 1, "\xff", claimTime),
		"FailIndexOwner":      s.FailIndexOwner(ctx, taskOwner(1), bad, claimTime),
		"SaveWebhookDelivery": s.SaveWebhookDelivery(ctx, &webhook.Delivery{EventID: 1, SubscriptionID: 1, LastError: bad}),
	} {
		if !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want domain.ErrInvalid", name, err)
		}
	}

	_, err := s.GetWebhookByName(ctx, p, bad)
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetWebhookByName: err = %v, want store.ErrNotFound", err)
	}
	if err := s.UpdateDeliveryDue(ctx, p, 1, bad, claimTime); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UpdateDeliveryDue: err = %v, want store.ErrNotFound", err)
	}
	if _, found, err := s.ConsumerMark(ctx, p, bad); found || err != nil {
		t.Errorf("ConsumerMark = %v, %v, want not found", found, err)
	}
	for _, f := range []event.Filter{{Types: []event.Type{bad}}, {Kind: bad}} {
		if got, err := s.ListEvents(ctx, p, f); err != nil || got == nil || len(got) != 0 {
			t.Errorf("ListEvents(%+v) = %v, %v, want an empty slice", f, got, err)
		}
	}
	if got, err := s.ClaimDeliveries(ctx, event.ClaimOptions{ProjectID: p, Consumers: []string{bad}}); err != nil || got == nil || len(got) != 0 {
		t.Errorf("ClaimDeliveries = %v, %v, want an empty slice", got, err)
	}
	kind := store.Owner{Kind: bad, ID: 1}
	if err := errors.Join(s.CompleteIndexOwner(ctx, kind), s.FailIndexOwner(ctx, kind, "boom", claimTime)); err != nil {
		t.Errorf("outcomes of an owner that cannot be queued: %v", err)
	}
}
