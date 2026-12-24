package storetest

import (
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

var inboxTime = time.Date(2030, 6, 7, 8, 9, 10, 123456789, time.UTC)

func enqueue(t *testing.T, st store.Store, projectID int64, owner store.Owner, at time.Time) {
	t.Helper()
	noErr(t, "EnqueueIndex", st.EnqueueIndex(t.Context(), projectID, owner, at))
}

func claimIndex(t *testing.T, st store.Store, o store.ClaimIndexOptions) []store.IndexItem {
	t.Helper()
	got, err := st.ClaimIndexItems(t.Context(), o)
	noErr(t, "ClaimIndexItems", err)
	if got == nil {
		t.Fatal("ClaimIndexItems returned a nil slice")
	}
	return got
}

func claimIndexOptions(projectID int64) store.ClaimIndexOptions {
	return store.ClaimIndexOptions{ProjectID: projectID, Now: inboxTime.Add(time.Hour), Lease: time.Minute}
}

func indexOwners(items []store.IndexItem) []store.Owner {
	out := make([]store.Owner, len(items))
	for i, it := range items {
		out[i] = it.Owner
	}
	return out
}

func wantOwners(t *testing.T, label string, got, want []store.Owner) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", label, got, want)
		}
	}
}

func wantQueue(t *testing.T, st store.Store, projectID int64, want int) {
	t.Helper()
	n, err := st.CountIndexQueue(t.Context(), projectID)
	noErr(t, "CountIndexQueue", err)
	if n != want {
		t.Fatalf("CountIndexQueue = %d, want %d", n, want)
	}
}

func onlyIndexItem(t *testing.T, st store.Store, projectID int64) store.IndexItem {
	t.Helper()
	got, err := st.ListIndexItems(t.Context(), projectID, false, 0)
	noErr(t, "ListIndexItems", err)
	if len(got) != 1 {
		t.Fatalf("rows = %+v, want one", got)
	}
	return got[0]
}

// requeueCase queues an owner again after prepare has used its row.
func requeueCase(state string, prepare func(*testing.T, store.Store, store.ClaimIndexOptions)) Case {
	return Case{
		Name:   "enqueue-replaces-a-" + state + "-row-keeping-its-times-and-retry-state",
		Covers: []string{"EnqueueIndex", "ClaimIndexItems", "FailIndexItem", "CompleteIndexItem", "ReleaseIndexItem", "ListIndexItems"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owner := w.owners()["task"]
			enqueue(t, st, w.project.ID, owner, inboxTime)
			o := claimIndexOptions(w.project.ID)
			prepare(t, st, o)
			before := onlyIndexItem(t, st, w.project.ID)

			enqueue(t, st, w.project.ID, owner, inboxTime.Add(3*time.Hour))
			check := func(label string) int64 {
				t.Helper()
				it := onlyIndexItem(t, st, w.project.ID)
				if it.ID <= before.ID || it.Owner != owner || it.ProjectID != w.project.ID || !it.ClaimedUntil.IsZero() ||
					it.Attempts != before.Attempts || it.LastError != before.LastError {
					t.Fatalf("%s: row = %+v, want an unclaimed row with a new ID and the retry state of %+v", label, it, before)
				}
				sameTime(t, label+": queued at", it.QueuedAt, before.QueuedAt)
				sameTime(t, label+": next attempt", it.NextAttemptAt, before.NextAttemptAt)
				return it.ID
			}
			id := check("after enqueueing")
			wantErr(t, "CompleteIndexItem of the replaced row", st.CompleteIndexItem(t.Context(), before.ID), store.ErrNotFound)
			wantErr(t, "FailIndexItem of the replaced row", st.FailIndexItem(t.Context(), before.ID, "late", o.Now), store.ErrNotFound)
			wantErr(t, "ReleaseIndexItem of the replaced row", st.ReleaseIndexItem(t.Context(), before.ID), store.ErrNotFound)
			if got := check("after using the old ID"); got != id {
				t.Fatalf("row ID = %d, want %d", got, id)
			}
			o.IgnoreWait = true
			if got := claimIndex(t, st, o); len(got) != 1 || got[0].ID != id {
				t.Fatalf("claim of the new row = %+v, want ID %d", got, id)
			}
		},
	}
}

// lateCompletionCase has a first holder complete its item after its lease ran
// out, a second holder gave the row up and the owner was queued again.
func lateCompletionCase(name string, giveUp func(t *testing.T, st store.Store, id int64, now time.Time)) Case {
	return Case{
		Name:   "a-late-completion-leaves-the-owner-queued-after-the-second-holder-" + name + "-it",
		Covers: []string{"EnqueueIndex", "ClaimIndexItems", "FailIndexItem", "ReleaseIndexItem", "CompleteIndexItem", "CountIndexQueue"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owner := w.owners()["task"]
			enqueue(t, st, w.project.ID, owner, inboxTime)
			o := claimIndexOptions(w.project.ID)
			first := claimIndex(t, st, o)
			o.Now = o.Now.Add(2 * o.Lease)
			second := claimIndex(t, st, o)
			if len(first) != 1 || len(second) != 1 || first[0].ID != second[0].ID {
				t.Fatalf("claims = %+v and %+v, want the same row twice", first, second)
			}
			giveUp(t, st, second[0].ID, o.Now)
			enqueue(t, st, w.project.ID, owner, o.Now)

			wantErr(t, "CompleteIndexItem by the first holder", st.CompleteIndexItem(t.Context(), first[0].ID), store.ErrNotFound)
			wantQueue(t, st, w.project.ID, 1)
			wantOwners(t, "claim after the late completion", indexOwners(claimIndex(t, st, o)), []store.Owner{owner})
		},
	}
}

var indexInboxCases = []Case{
	{
		Name:   "enqueue-is-idempotent-and-keeps-the-retry-state",
		Covers: []string{"EnqueueIndex", "ClaimIndexItems", "FailIndexOwner", "CountIndexQueue"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owner := w.owners()["task"]
			enqueue(t, st, w.project.ID, owner, inboxTime)
			o := claimIndexOptions(w.project.ID)
			first := claimIndex(t, st, o)
			if len(first) != 1 || first[0].Attempts != 1 {
				t.Fatalf("first claim = %+v, want one row with 1 attempt", first)
			}
			later := inboxTime.Add(2 * time.Hour)
			noErr(t, "FailIndexOwner", st.FailIndexOwner(t.Context(), owner, "boom", later))
			enqueue(t, st, w.project.ID, owner, inboxTime.Add(3*time.Hour))
			wantQueue(t, st, w.project.ID, 1)
			o.IgnoreWait = true
			got := claimIndex(t, st, o)
			if len(got) != 1 {
				t.Fatalf("%d rows, want 1", len(got))
			}
			it := got[0]
			if it.Attempts != 2 || it.LastError != "boom" || it.ProjectID != w.project.ID || it.Owner != owner {
				t.Fatalf("row = %+v, want attempts 2, error boom, the project and owner", it)
			}
			sameTime(t, "next attempt", it.NextAttemptAt, later)
			sameTime(t, "queued at", it.QueuedAt, inboxTime)
		},
	},
	requeueCase("never-claimed", func(*testing.T, store.Store, store.ClaimIndexOptions) {}),
	requeueCase("claimed", func(t *testing.T, st store.Store, o store.ClaimIndexOptions) {
		claimIndex(t, st, o)
	}),
	requeueCase("released", func(t *testing.T, st store.Store, o store.ClaimIndexOptions) {
		noErr(t, "ReleaseIndexItem", st.ReleaseIndexItem(t.Context(), claimIndex(t, st, o)[0].ID))
	}),
	requeueCase("failed", func(t *testing.T, st store.Store, o store.ClaimIndexOptions) {
		noErr(t, "FailIndexItem", st.FailIndexItem(t.Context(), claimIndex(t, st, o)[0].ID, "boom", o.Now.Add(time.Hour)))
	}),
	requeueCase("claimed-again-after-a-failure", func(t *testing.T, st store.Store, o store.ClaimIndexOptions) {
		noErr(t, "FailIndexItem", st.FailIndexItem(t.Context(), claimIndex(t, st, o)[0].ID, "boom", o.Now.Add(time.Hour)))
		o.IgnoreWait = true
		claimIndex(t, st, o)
	}),
	lateCompletionCase("failed", func(t *testing.T, st store.Store, id int64, now time.Time) {
		noErr(t, "FailIndexItem", st.FailIndexItem(t.Context(), id, "boom", now))
	}),
	lateCompletionCase("released", func(t *testing.T, st store.Store, id int64, _ time.Time) {
		noErr(t, "ReleaseIndexItem", st.ReleaseIndexItem(t.Context(), id))
	}),
	{
		Name:   "enqueue-in-a-missing-project-leaves-the-queued-row",
		Covers: []string{"EnqueueIndex", "ClaimIndexItems", "CompleteIndexItem", "ListIndexItems"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owner := w.owners()["task"]
			enqueue(t, st, w.project.ID, owner, inboxTime)
			id := onlyIndexItem(t, st, w.project.ID).ID
			fail := func() {
				t.Helper()
				wantErr(t, "EnqueueIndex in a missing project", st.EnqueueIndex(t.Context(), 999999, owner, inboxTime), store.ErrNotFound)
				if got := onlyIndexItem(t, st, w.project.ID).ID; got != id {
					t.Fatalf("row ID = %d, want %d", got, id)
				}
			}
			fail()
			claimIndex(t, st, claimIndexOptions(w.project.ID))
			fail()
			noErr(t, "CompleteIndexItem", st.CompleteIndexItem(t.Context(), id))
		},
	},
	{
		Name:   "list-index-items-shows-failed-ones-newest-first-up-to-the-limit",
		Covers: []string{"ListIndexItems", "EnqueueIndex", "ClaimIndexItems", "FailIndexOwner"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owners := w.owners()
			order := []store.Owner{owners["task"], owners["initiative"], owners["document"]}
			for _, o := range order {
				enqueue(t, st, w.project.ID, o, inboxTime)
			}
			claimIndex(t, st, claimIndexOptions(w.project.ID))
			later := inboxTime.Add(2 * time.Hour)
			noErr(t, "FailIndexOwner", st.FailIndexOwner(t.Context(), order[0], "boom", later))
			noErr(t, "FailIndexOwner", st.FailIndexOwner(t.Context(), order[2], "bang", later))
			noErr(t, "FailIndexOwner", st.FailIndexOwner(t.Context(), order[1], "", later))

			all, err := st.ListIndexItems(t.Context(), w.project.ID, false, 0)
			noErr(t, "ListIndexItems", err)
			wantOwners(t, "all", indexOwners(all), []store.Owner{order[2], order[1], order[0]})
			failed, err := st.ListIndexItems(t.Context(), w.project.ID, true, 0)
			noErr(t, "ListIndexItems failed", err)
			wantOwners(t, "failed", indexOwners(failed), []store.Owner{order[2], order[0]})
			if it := failed[0]; it.Attempts != 1 || it.LastError != "bang" || it.ProjectID != w.project.ID {
				t.Fatalf("failed[0] = %+v, want attempt 1, error bang and the project", it)
			}
			sameTime(t, "next attempt", failed[0].NextAttemptAt, later)
			limited, err := st.ListIndexItems(t.Context(), w.project.ID, true, 1)
			noErr(t, "ListIndexItems limited", err)
			wantOwners(t, "limited", indexOwners(limited), []store.Owner{order[2]})
			_, err = st.ListIndexItems(t.Context(), w.project.ID, false, -1)
			wantErr(t, "ListIndexItems with a negative limit", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "list-index-items-is-empty-and-non-nil-for-another-project",
		Covers: []string{"ListIndexItems", "EnqueueIndex"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			enqueue(t, st, w.project.ID, w.owners()["task"], inboxTime)
			got, err := st.ListIndexItems(t.Context(), w.project.ID+1000, false, 0)
			noErr(t, "ListIndexItems", err)
			if got == nil || len(got) != 0 {
				t.Fatalf("items = %v, want an empty, non-nil slice", got)
			}
		},
	},
	{
		Name:   "enqueue-refuses-a-bad-owner-and-a-missing-project",
		Covers: []string{"EnqueueIndex", "CountIndexQueue"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			wantErr(t, "EnqueueIndex of a bad kind", st.EnqueueIndex(t.Context(), w.project.ID, store.Owner{Kind: "project", ID: 1}, inboxTime), domain.ErrInvalid)
			wantErr(t, "EnqueueIndex in a missing project", st.EnqueueIndex(t.Context(), 999999, w.owners()["task"], inboxTime), store.ErrNotFound)
			wantQueue(t, st, w.project.ID, 0)
		},
	},
	{
		Name:   "claim-returns-due-unclaimed-rows-oldest-first-and-only-once",
		Covers: []string{"ClaimIndexItems", "EnqueueIndex"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owners := w.owners()
			order := []store.Owner{owners["task"], owners["initiative"], owners["document"]}
			for _, o := range order {
				enqueue(t, st, w.project.ID, o, inboxTime)
			}
			o := claimIndexOptions(w.project.ID)
			got := claimIndex(t, st, o)
			wantOwners(t, "claimed owners", indexOwners(got), order)
			for _, it := range got {
				if it.Attempts != 1 {
					t.Fatalf("attempts = %d after a claim, want 1", it.Attempts)
				}
				sameTime(t, "claimed until", it.ClaimedUntil, o.Now.Add(o.Lease))
			}
			if again := claimIndex(t, st, o); len(again) != 0 {
				t.Fatalf("%d rows on a second claim, want none", len(again))
			}
			o.Now = o.Now.Add(2 * o.Lease)
			if expired := claimIndex(t, st, o); len(expired) != 3 || expired[0].Attempts != 2 {
				t.Fatalf("after the lease expired, claim = %+v, want 3 rows with 2 attempts", expired)
			}
		},
	},
	{
		Name:   "claim-honours-the-limit-the-wait-and-the-project",
		Covers: []string{"ClaimIndexItems", "EnqueueIndex"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			other := newProject(t, st)
			owners := w.owners()
			o := claimIndexOptions(w.project.ID)
			enqueue(t, st, w.project.ID, owners["initiative"], o.Now.Add(time.Second))
			enqueue(t, st, w.project.ID, owners["milestone"], o.Now)
			enqueue(t, st, w.project.ID, owners["task"], inboxTime)
			enqueue(t, st, w.project.ID, owners["document"], inboxTime)
			enqueue(t, st, other.ID, owners["wide"], inboxTime)

			o.Limit = 1
			wantOwners(t, "first claim", indexOwners(claimIndex(t, st, o)), []store.Owner{owners["milestone"]})
			wantOwners(t, "second claim", indexOwners(claimIndex(t, st, o)), []store.Owner{owners["task"]})
			o.Limit = 0
			wantOwners(t, "rest", indexOwners(claimIndex(t, st, o)), []store.Owner{owners["document"]})
			o.IgnoreWait = true
			wantOwners(t, "claim ignoring the wait", indexOwners(claimIndex(t, st, o)), []store.Owner{owners["initiative"]})
			o.Limit = -1
			_, err := st.ClaimIndexItems(t.Context(), o)
			wantErr(t, "ClaimIndexItems with a negative limit", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "claim-leaves-the-rows-up-to-the-cursor",
		Covers: []string{"ClaimIndexItems", "EnqueueIndex", "FailIndexItem", "ListIndexItems"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owners := w.owners()
			order := []store.Owner{owners["task"], owners["initiative"], owners["document"], owners["milestone"]}
			for _, o := range order {
				enqueue(t, st, w.project.ID, o, inboxTime)
			}
			o := claimIndexOptions(w.project.ID)
			all := claimIndex(t, st, o)
			wantOwners(t, "claim from the start", indexOwners(all), order)
			for _, it := range all {
				noErr(t, "FailIndexItem", st.FailIndexItem(t.Context(), it.ID, "boom", o.Now))
			}

			o.AfterID, o.Limit = all[1].ID, 1
			wantOwners(t, "limited claim after the cursor", indexOwners(claimIndex(t, st, o)), order[2:3])
			o.Limit = 0
			wantOwners(t, "rest after the cursor", indexOwners(claimIndex(t, st, o)), order[3:])
			o.AfterID = all[3].ID
			o.Now = o.Now.Add(2 * o.Lease)
			if got := claimIndex(t, st, o); len(got) != 0 {
				t.Fatalf("claim after the last row = %+v, want none", got)
			}

			listed, err := st.ListIndexItems(t.Context(), w.project.ID, false, 0)
			noErr(t, "ListIndexItems", err)
			for _, it := range listed {
				if it.ID > all[1].ID {
					continue
				}
				if it.Attempts != 1 || !it.ClaimedUntil.IsZero() {
					t.Fatalf("row at or before the cursor = %+v, want 1 attempt and no claim", it)
				}
			}
		},
	},
	{
		Name:   "complete-removes-the-row-by-id-and-by-owner",
		Covers: []string{"CompleteIndexItem", "CompleteIndexOwner", "ClaimIndexItems", "EnqueueIndex", "CountIndexQueue"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owners := w.owners()
			enqueue(t, st, w.project.ID, owners["task"], inboxTime)
			enqueue(t, st, w.project.ID, owners["document"], inboxTime)
			enqueue(t, st, w.project.ID, owners["wide"], inboxTime)
			got := claimIndex(t, st, claimIndexOptions(w.project.ID))
			noErr(t, "CompleteIndexItem", st.CompleteIndexItem(t.Context(), got[0].ID))
			wantErr(t, "CompleteIndexItem again", st.CompleteIndexItem(t.Context(), got[0].ID), store.ErrNotFound)
			wantQueue(t, st, w.project.ID, 2)
			noErr(t, "CompleteIndexOwner", st.CompleteIndexOwner(t.Context(), owners["document"]))
			noErr(t, "CompleteIndexOwner again", st.CompleteIndexOwner(t.Context(), owners["document"]))
			noErr(t, "CompleteIndexOwner without a row", st.CompleteIndexOwner(t.Context(), owners["milestone"]))
			wantQueue(t, st, w.project.ID, 1)
		},
	},
	{
		Name:   "fail-keeps-the-message-moves-the-attempt-and-clears-the-claim",
		Covers: []string{"FailIndexItem", "FailIndexOwner", "ClaimIndexItems", "EnqueueIndex"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owners := w.owners()
			enqueue(t, st, w.project.ID, owners["task"], inboxTime)
			enqueue(t, st, w.project.ID, owners["document"], inboxTime)
			o := claimIndexOptions(w.project.ID)
			got := claimIndex(t, st, o)
			next := o.Now.Add(30 * time.Second)
			noErr(t, "FailIndexItem", st.FailIndexItem(t.Context(), got[0].ID, "by id", next))
			noErr(t, "FailIndexOwner", st.FailIndexOwner(t.Context(), owners["document"], "by owner", next))
			noErr(t, "FailIndexOwner without a row", st.FailIndexOwner(t.Context(), owners["milestone"], "none", next))
			wantErr(t, "FailIndexItem of an unknown ID", st.FailIndexItem(t.Context(), got[1].ID+100, "x", next), store.ErrNotFound)

			if early := claimIndex(t, st, o); len(early) != 0 {
				t.Fatalf("%d rows before the next attempt, want none", len(early))
			}
			o.Now = next
			again := claimIndex(t, st, o)
			wantOwners(t, "rows at the next attempt", indexOwners(again), []store.Owner{owners["task"], owners["document"]})
			for i, want := range []string{"by id", "by owner"} {
				if again[i].LastError != want || again[i].Attempts != 2 {
					t.Fatalf("row = %+v, want error %q and 2 attempts", again[i], want)
				}
				sameTime(t, "next attempt", again[i].NextAttemptAt, next)
			}
		},
	},
	{
		Name:   "release-undoes-the-claim-and-its-attempt",
		Covers: []string{"ReleaseIndexItem", "ClaimIndexItems", "EnqueueIndex"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			enqueue(t, st, w.project.ID, w.owners()["task"], inboxTime)
			o := claimIndexOptions(w.project.ID)
			got := claimIndex(t, st, o)
			noErr(t, "ReleaseIndexItem", st.ReleaseIndexItem(t.Context(), got[0].ID))
			noErr(t, "ReleaseIndexItem again", st.ReleaseIndexItem(t.Context(), got[0].ID))
			again := claimIndex(t, st, o)
			if len(again) != 1 || again[0].Attempts != 1 {
				t.Fatalf("claimed again = %+v, want the row with 1 attempt", again)
			}
			wantErr(t, "ReleaseIndexItem of an unknown ID", st.ReleaseIndexItem(t.Context(), got[0].ID+100), store.ErrNotFound)
		},
	},
	{
		Name:   "deleting-the-owner-removes-its-row",
		Covers: []string{"EnqueueIndex", "CountIndexQueue", "DeleteInitiative", "DeleteMilestone", "DeleteTask", "DeleteDocument"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owners := w.owners()
			for _, name := range []string{"initiative", "milestone", "task", "document", "wide"} {
				enqueue(t, st, w.project.ID, owners[name], inboxTime)
			}
			wantQueue(t, st, w.project.ID, 5)
			noErr(t, "DeleteDocument", st.DeleteDocument(t.Context(), w.wide.ID))
			wantQueue(t, st, w.project.ID, 4)
			noErr(t, "DeleteDocument", st.DeleteDocument(t.Context(), w.document.ID))
			wantQueue(t, st, w.project.ID, 3)
			noErr(t, "DeleteTask", st.DeleteTask(t.Context(), w.task.ID))
			wantQueue(t, st, w.project.ID, 2)
			noErr(t, "DeleteMilestone", st.DeleteMilestone(t.Context(), w.milestone.ID))
			wantQueue(t, st, w.project.ID, 1)
			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), w.initiative.ID))
			wantQueue(t, st, w.project.ID, 0)
		},
	},
	{
		Name:   "deleting-an-initiative-removes-the-rows-of-what-it-holds",
		Covers: []string{"EnqueueIndex", "CountIndexQueue", "DeleteInitiative"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owners := w.owners()
			for _, name := range []string{"initiative", "milestone", "task", "document", "wide"} {
				enqueue(t, st, w.project.ID, owners[name], inboxTime)
			}
			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), w.initiative.ID))
			wantQueue(t, st, w.project.ID, 1)
		},
	},
	{
		Name:   "count-covers-only-the-projects-rows",
		Covers: []string{"CountIndexQueue", "EnqueueIndex"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			other := newProject(t, st)
			owners := w.owners()
			enqueue(t, st, w.project.ID, owners["task"], inboxTime)
			enqueue(t, st, w.project.ID, owners["document"], inboxTime)
			enqueue(t, st, other.ID, owners["wide"], inboxTime)
			wantQueue(t, st, w.project.ID, 2)
			wantQueue(t, st, other.ID, 1)
			wantQueue(t, st, 999999, 0)
		},
	},
	{
		Name:   "a-row-enqueued-in-a-failed-transaction-is-not-stored",
		Covers: []string{"InTx", "EnqueueIndex", "CountIndexQueue"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			err := st.InTx(t.Context(), func(tx store.Store) error {
				if err := tx.EnqueueIndex(t.Context(), w.project.ID, w.owners()["task"], inboxTime); err != nil {
					return err
				}
				return errSentinel
			})
			wantErr(t, "InTx", err, errSentinel)
			wantQueue(t, st, w.project.ID, 0)
		},
	},
}
