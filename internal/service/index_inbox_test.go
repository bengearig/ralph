package service

import (
	"errors"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

var inboxNow = time.Date(2031, 3, 4, 5, 6, 7, 0, time.UTC)

func inboxEnv(t *testing.T) indexedEnv {
	t.Helper()
	env := newIndexedService(t)
	env.svc.now = func() time.Time { return inboxNow }
	return env
}

func queueLen(t *testing.T, env indexedEnv) int {
	t.Helper()
	n, err := env.st.CountIndexQueue(t.Context(), env.svc.projectID)
	if err != nil {
		t.Fatalf("CountIndexQueue: %v", err)
	}
	return n
}

func queuedItems(t *testing.T, env indexedEnv) []store.IndexItem {
	t.Helper()
	items, err := env.st.ClaimIndexItems(t.Context(), store.ClaimIndexOptions{
		ProjectID: env.svc.projectID, Now: inboxNow, Lease: time.Minute, IgnoreWait: true,
	})
	if err != nil {
		t.Fatalf("ClaimIndexItems: %v", err)
	}
	return items
}

func TestWriteQueuesOwnerInTransaction(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := inboxEnv(t)
	env.fake.FailWith(errEmbed)
	str := func(s string) *string { return &s }

	f := createAll(t, env.svc)
	iid, mid, tid, did, pid := f.ids(t)
	if got := queueLen(t, env); got != 5 {
		t.Fatalf("queue after the creates = %d, want one row per owner (5)", got)
	}
	owners := map[store.Owner]bool{}
	for _, it := range queuedItems(t, env) {
		owners[it.Owner] = true
	}
	for _, o := range []store.Owner{
		{Kind: domain.KindInitiative, ID: iid}, {Kind: domain.KindMilestone, ID: mid}, {Kind: domain.KindTask, ID: tid},
		{Kind: domain.KindDocument, ID: did}, {Kind: domain.KindDocument, ID: pid},
	} {
		if !owners[o] {
			t.Errorf("owner %v is not queued", o)
		}
	}

	_, err := env.svc.UpdateInitiative(ctx, iid, InitiativePatch{Brief: str("changed brief")})
	mustCreate(t, err)
	_, err = env.svc.UpdateMilestone(ctx, mid, MilestonePatch{Description: str("changed description")})
	mustCreate(t, err)
	_, err = env.svc.UpdateTask(ctx, tid, TaskPatch{Description: str("changed description")})
	mustCreate(t, err)
	_, err = env.svc.UpdateDocument(ctx, did, DocumentPatch{Body: str("changed body")})
	mustCreate(t, err)
	if got := queueLen(t, env); got != 5 {
		t.Fatalf("queue after the updates = %d, want still one row per owner (5)", got)
	}

	t.Run("a failed write queues nothing", func(t *testing.T) {
		t.Parallel()
		env := inboxEnv(t)
		env.fake.FailWith(errEmbed)
		sentinel := errors.New("abort")
		err := env.svc.InTx(t.Context(), func(tx *Service) error {
			if _, err := tx.CreateInitiative(t.Context(), InitiativeInput{Title: "Doomed", Brief: "never kept"}); err != nil {
				return err
			}
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("InTx = %v, want the sentinel", err)
		}
		if got := queueLen(t, env); got != 0 {
			t.Fatalf("queue after a failed write = %d, want 0", got)
		}
	})

	t.Run("a refused write queues nothing", func(t *testing.T) {
		t.Parallel()
		env := inboxEnv(t)
		env.fake.FailWith(errEmbed)
		if _, err := env.svc.CreateInitiative(t.Context(), InitiativeInput{Title: " "}); err == nil {
			t.Fatal("CreateInitiative with a blank title succeeded")
		}
		if got := queueLen(t, env); got != 0 {
			t.Fatalf("queue after a refused write = %d, want 0", got)
		}
	})
}

func TestNoQueueWithoutEmbedder(t *testing.T) {
	t.Parallel()
	env := inboxEnv(t)
	env.index.Embedder = nil
	createAll(t, env.svc)
	if got := queueLen(t, env); got != 0 {
		t.Fatalf("queue without an embedder = %d, want 0", got)
	}
}

func TestSuccessfulEmbedClearsRow(t *testing.T) {
	t.Parallel()
	env := inboxEnv(t)
	f := createAll(t, env.svc)
	if f.initiative.IndexWarning != "" {
		t.Fatalf("IndexWarning = %q, want none", f.initiative.IndexWarning)
	}
	if got := queueLen(t, env); got != 0 {
		t.Fatalf("queue after embedded writes = %d, want 0", got)
	}
}

func TestFailedEmbedKeepsRowWithError(t *testing.T) {
	t.Parallel()
	env := inboxEnv(t)
	env.fake.FailWith(errEmbed)
	i, err := env.svc.CreateInitiative(t.Context(), InitiativeInput{Title: "Search", Brief: "Build semantic search"})
	mustCreate(t, err)
	if i.IndexWarning == "" {
		t.Fatal("the write result carries no index warning")
	}
	items := queuedItems(t, env)
	if len(items) != 1 {
		t.Fatalf("%d rows, want 1", len(items))
	}
	it := items[0]
	if it.Owner != (store.Owner{Kind: domain.KindInitiative, ID: idOf(t, domain.KindInitiative, i.ID)}) {
		t.Errorf("owner = %v, want the initiative", it.Owner)
	}
	if it.LastError != errEmbed.Error() {
		t.Errorf("last error = %q, want %q", it.LastError, errEmbed.Error())
	}
	if it.Attempts != 1 {
		t.Errorf("attempts after this claim = %d, want 1 (0 before it)", it.Attempts)
	}
	if !it.NextAttemptAt.Equal(inboxNow.Add(30 * time.Second)) {
		t.Errorf("next attempt = %v, want 30 seconds after the write", it.NextAttemptAt)
	}
}

func TestUnchangedEmbeddedOwnerIsNotQueuedAgain(t *testing.T) {
	t.Parallel()
	env := inboxEnv(t)
	f := createAll(t, env.svc)
	env.fake.FailWith(errEmbed)
	iid, _, _, _, _ := f.ids(t)
	same := f.initiative.Brief
	_, err := env.svc.UpdateInitiative(t.Context(), iid, InitiativePatch{Brief: &same})
	mustCreate(t, err)
	if got := queueLen(t, env); got != 0 {
		t.Fatalf("queue after an update that changed no chunk = %d, want 0", got)
	}
}
