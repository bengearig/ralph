package postgres

import (
	"errors"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

func queueCardJob(t *testing.T, st store.Store, projectID int64) taskmanager.Job {
	t.Helper()
	j := taskmanager.Job{ProjectID: projectID, Kind: taskmanager.JobSync, CreatedAt: claimTime}
	if err := st.CreateCardJob(t.Context(), &j); err != nil {
		t.Fatalf("CreateCardJob: %v", err)
	}
	return j
}

func claimJob(t *testing.T, st store.Store, projectID int64) (taskmanager.Job, bool) {
	t.Helper()
	j, ok, err := st.ClaimCardJob(t.Context(), projectID, claimTime, time.Hour)
	if err != nil {
		t.Errorf("ClaimCardJob: %v", err)
	}
	return j, ok
}

func TestASecondStoreWaitsForTheFirstCardJobClaim(t *testing.T) {
	t.Parallel()
	a, b := twoStores(t, time.Minute)
	p := testProject(t, a, "p").ID
	first := queueCardJob(t, a, p)
	queueCardJob(t, a, p)

	var other bool
	done := make(chan error, 1)
	err := a.inTx(t.Context(), func(tx *Store) error {
		if j, ok := claimJob(t, tx, p); !ok || j.ID != first.ID {
			t.Errorf("first claim = %+v, %t", j, ok)
		}
		pid := count(t, tx, `SELECT pg_backend_pid()`)
		go func() {
			_, ok, err := b.ClaimCardJob(t.Context(), p, claimTime, time.Hour)
			other = ok
			done <- err
		}()
		return untilBlockedBy(t, a, pid, done)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if other {
		t.Error("the second store claimed a job of a project with a live claim")
	}
}

func TestStoresClaimingAtOnceGiveOneCardJob(t *testing.T) {
	t.Parallel()
	a, b := twoStores(t, time.Minute)
	for _, slug := range []string{"p1", "p2", "p3", "p4", "p5", "p6", "p7", "p8"} {
		p := testProject(t, a, slug).ID
		queueCardJob(t, a, p)
		queueCardJob(t, a, p)
		start := make(chan struct{})
		claimed := make(chan bool)
		for _, s := range []*Store{a, b} {
			go func() {
				<-start
				_, ok := claimJob(t, s, p)
				claimed <- ok
			}()
		}
		close(start)
		if first, second := <-claimed, <-claimed; first == second {
			t.Errorf("project %s: claimed %t and %t, want exactly one", slug, first, second)
		}
	}
}

func TestWhichCardJobCallsTakeTheWriteLock(t *testing.T) {
	t.Parallel()
	a, b := twoStores(t, 100*time.Millisecond)
	ctx := t.Context()
	idle := testProject(t, a, "idle").ID
	p := testProject(t, a, "p").ID
	queueCardJob(t, a, p)
	j, _ := claimJob(t, a, p)
	err := a.InTx(ctx, func(store.Store) error {
		if _, ok := claimJob(t, b, idle); ok {
			t.Error("claimed a job of an idle project")
		}
		if _, err := b.GetCardJob(ctx, p, j.ID); err != nil {
			t.Errorf("GetCardJob: %v", err)
		}
		if _, err := b.ListCardJobs(ctx, p, taskmanager.JobFilter{}); err != nil {
			t.Errorf("ListCardJobs: %v", err)
		}
		_, _, claimErr := b.ClaimCardJob(ctx, p, claimTime, time.Hour)
		done := j
		done.State = taskmanager.JobDone
		for name, err := range map[string]error{
			"CreateCardJob":  b.CreateCardJob(ctx, &taskmanager.Job{ProjectID: p, Kind: taskmanager.JobSync}),
			"ClaimCardJob":   claimErr,
			"RenewCardJob":   b.RenewCardJob(ctx, j.ID, j.Attempts, claimTime),
			"ReleaseCardJob": b.ReleaseCardJob(ctx, j.ID, j.Attempts),
			"FinishCardJob":  b.FinishCardJob(ctx, done),
		} {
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

func TestCardJobRequester(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	p := testProject(t, s, "p").ID
	principal := int64(count(t, s, `INSERT INTO principals (name, kind, is_admin, created_at)
		VALUES ('ada', 'user', false, '2030-01-02T03:04:05Z') RETURNING id`))
	j := taskmanager.Job{ProjectID: p, Kind: taskmanager.JobSync, RequestedBy: principal}
	err := s.InTx(ctx, func(tx store.Store) error {
		missing := taskmanager.Job{ProjectID: p, Kind: taskmanager.JobSync, RequestedBy: principal + 1}
		if err := tx.CreateCardJob(ctx, &missing); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("unknown requester: err = %v, want store.ErrNotFound", err)
		}
		return tx.CreateCardJob(ctx, &j)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetCardJob(ctx, p, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := s.ListCardJobs(ctx, p, taskmanager.JobFilter{})
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListCardJobs = %+v, %v, want one", listed, err)
	}
	claimed, ok := claimJob(t, s, p)
	if !ok {
		t.Fatal("nothing claimed")
	}
	for name, job := range map[string]taskmanager.Job{"get": got, "list": listed[0], "claim": claimed} {
		if job.RequestedBy != principal || job.Requester != "ada" {
			t.Errorf("%s: requester = %d %q, want %d %q", name, job.RequestedBy, job.Requester, principal, "ada")
		}
	}
}

func TestCardJobTextPostgresCannotHold(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	p := testProject(t, s, "p").ID
	queueCardJob(t, s, p)
	j, _ := claimJob(t, s, p)
	for name, bad := range map[string]taskmanager.Job{
		"error":  {ID: j.ID, Attempts: j.Attempts, State: taskmanager.JobFailed, Error: "a\x00b"},
		"report": {ID: j.ID, Attempts: j.Attempts, State: taskmanager.JobDone, Report: []byte("\"\xff\"")},
	} {
		if err := s.FinishCardJob(ctx, bad); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want domain.ErrInvalid", name, err)
		}
	}
	got, err := s.GetCardJob(ctx, p, j.ID)
	if err != nil || got.State != taskmanager.JobRunning {
		t.Errorf("job = %+v, %v, want it still running", got, err)
	}
	listed, err := s.ListCardJobs(ctx, p, taskmanager.JobFilter{State: "a\x00b"})
	if err != nil || listed == nil || len(listed) != 0 {
		t.Errorf("ListCardJobs = %#v, %v, want an empty slice", listed, err)
	}
}
