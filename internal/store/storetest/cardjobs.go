package storetest

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

const jobLease = time.Minute

func newCardJob(t *testing.T, st store.Store, project int64) taskmanager.Job {
	t.Helper()
	j := taskmanager.Job{ProjectID: project, Kind: taskmanager.JobSync, CreatedAt: cardTime}
	noErr(t, "CreateCardJob", st.CreateCardJob(t.Context(), &j))
	return j
}

func getCardJob(t *testing.T, st store.Store, j taskmanager.Job) taskmanager.Job {
	t.Helper()
	got, err := st.GetCardJob(t.Context(), j.ProjectID, j.ID)
	noErr(t, "GetCardJob", err)
	return got
}

func claimCardJob(t *testing.T, st store.Store, project int64, now time.Time) (taskmanager.Job, bool) {
	t.Helper()
	j, ok, err := st.ClaimCardJob(t.Context(), project, now, jobLease)
	noErr(t, "ClaimCardJob", err)
	return j, ok
}

func sameJob(t *testing.T, got, want taskmanager.Job) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("job = %+v, want %+v", got, want)
	}
}

func jobIDs(jobs []taskmanager.Job) []int64 {
	return idsOf(jobs, func(j taskmanager.Job) int64 { return j.ID })
}

var cardJobCases = []Case{
	{
		Name:   "create-queues-and-get-returns-every-field",
		Covers: []string{"CreateCardJob", "GetCardJob"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			want := taskmanager.Job{
				ProjectID: p.ID, Kind: taskmanager.JobReconcile, CreatedAt: cardTime,
				Params: taskmanager.JobParams{InitiativeID: 3, IncludeArchived: true, CreatedAfter: "2030-01-02", Apply: true},
			}
			noErr(t, "CreateCardJob", st.CreateCardJob(t.Context(), &want))
			if want.ID == 0 || want.State != taskmanager.JobQueued {
				t.Fatalf("created %+v, want an ID and a queued state", want)
			}
			sameJob(t, getCardJob(t, st, want), want)

			stamped := taskmanager.Job{ProjectID: p.ID, Kind: taskmanager.JobSync}
			noErr(t, "CreateCardJob", st.CreateCardJob(t.Context(), &stamped))
			if stamped.CreatedAt.IsZero() || stamped.ID <= want.ID {
				t.Fatalf("created %+v, want a time and a later ID", stamped)
			}
		},
	},
	{
		Name:   "create-refuses-an-unknown-kind-or-project",
		Covers: []string{"CreateCardJob"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			wantErr(t, "kind", st.CreateCardJob(t.Context(), &taskmanager.Job{ProjectID: p.ID, Kind: "purge"}), domain.ErrInvalid)
			wantErr(t, "project", st.CreateCardJob(t.Context(), &taskmanager.Job{ProjectID: p.ID + 1, Kind: taskmanager.JobSync}),
				store.ErrNotFound)
		},
	},
	{
		Name:   "get-is-scoped-to-the-project",
		Covers: []string{"CreateCardJob", "GetCardJob"},
		Run: func(t *testing.T, st store.Store) {
			a, b := newProject(t, st), newProject(t, st)
			j := newCardJob(t, st, a.ID)
			_, err := st.GetCardJob(t.Context(), b.ID, j.ID)
			wantErr(t, "another project", err, store.ErrNotFound)
			_, err = st.GetCardJob(t.Context(), a.ID, j.ID+1)
			wantErr(t, "unknown ID", err, store.ErrNotFound)
		},
	},
	{
		Name:   "list-is-newest-first-and-filtered",
		Covers: []string{"CreateCardJob", "ListCardJobs", "ClaimCardJob"},
		Run: func(t *testing.T, st store.Store) {
			a, b := newProject(t, st), newProject(t, st)
			first, second, third := newCardJob(t, st, a.ID), newCardJob(t, st, a.ID), newCardJob(t, st, a.ID)
			newCardJob(t, st, b.ID)
			claimCardJob(t, st, a.ID, cardTime)
			for _, c := range []struct {
				name string
				f    taskmanager.JobFilter
				want []int64
			}{
				{"all", taskmanager.JobFilter{}, []int64{third.ID, second.ID, first.ID}},
				{"queued", taskmanager.JobFilter{State: taskmanager.JobQueued}, []int64{third.ID, second.ID}},
				{"from an ID", taskmanager.JobFilter{MaxID: second.ID}, []int64{second.ID, first.ID}},
				{"limit", taskmanager.JobFilter{Limit: 2}, []int64{third.ID, second.ID}},
			} {
				got, err := st.ListCardJobs(t.Context(), a.ID, c.f)
				noErr(t, "ListCardJobs "+c.name, err)
				wantIDs(t, c.name, jobIDs(got), c.want)
			}
			none, err := st.ListCardJobs(t.Context(), newProject(t, st).ID, taskmanager.JobFilter{})
			noErr(t, "ListCardJobs none", err)
			if none == nil || len(none) != 0 {
				t.Fatalf("ListCardJobs of nothing = %#v, want an empty non-nil slice", none)
			}
			_, err = st.ListCardJobs(t.Context(), 0, taskmanager.JobFilter{})
			wantErr(t, "without a project", err, domain.ErrInvalid)
			_, err = st.ListCardJobs(t.Context(), a.ID, taskmanager.JobFilter{Limit: -1})
			wantErr(t, "negative limit", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "claim-takes-the-oldest-one-at-a-time-per-project",
		Covers: []string{"ClaimCardJob", "FinishCardJob", "GetCardJob"},
		Run: func(t *testing.T, st store.Store) {
			a, b := newProject(t, st), newProject(t, st)
			if _, ok := claimCardJob(t, st, a.ID, cardTime); ok {
				t.Fatal("claimed a job of an empty queue")
			}
			first, second := newCardJob(t, st, a.ID), newCardJob(t, st, a.ID)
			other := newCardJob(t, st, b.ID)

			got, ok := claimCardJob(t, st, a.ID, cardTime)
			want := first
			want.State, want.Attempts = taskmanager.JobRunning, 1
			want.StartedAt, want.ClaimedUntil = cardTime, cardTime.Add(jobLease)
			if !ok {
				t.Fatal("nothing claimed")
			}
			sameJob(t, got, want)
			sameJob(t, getCardJob(t, st, first), want)
			if _, ok := claimCardJob(t, st, a.ID, cardTime.Add(time.Second)); ok {
				t.Fatal("claimed a second job of the project")
			}
			if j, ok := claimCardJob(t, st, b.ID, cardTime); !ok || j.ID != other.ID {
				t.Fatalf("other project claimed %+v, %t", j, ok)
			}

			got.State = taskmanager.JobDone
			noErr(t, "FinishCardJob", st.FinishCardJob(t.Context(), got))
			if j, ok := claimCardJob(t, st, a.ID, cardTime.Add(time.Second)); !ok || j.ID != second.ID {
				t.Fatalf("after finishing claimed %+v, %t", j, ok)
			}
		},
	},
	{
		Name:   "an-expired-claim-is-taken-over-and-the-old-one-refused",
		Covers: []string{"ClaimCardJob", "RenewCardJob", "ReleaseCardJob", "FinishCardJob"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			j := newCardJob(t, st, p.ID)
			newCardJob(t, st, p.ID)
			old, _ := claimCardJob(t, st, p.ID, cardTime)

			until := cardTime.Add(3 * jobLease)
			noErr(t, "RenewCardJob", st.RenewCardJob(t.Context(), j.ID, old.Attempts, until))
			if _, ok := claimCardJob(t, st, p.ID, cardTime.Add(2*jobLease)); ok {
				t.Fatal("claimed past a renewed claim")
			}
			got, ok := claimCardJob(t, st, p.ID, until)
			if !ok || got.ID != j.ID || got.Attempts != old.Attempts+1 {
				t.Fatalf("takeover claimed %+v, %t", got, ok)
			}

			wantErr(t, "renew", st.RenewCardJob(t.Context(), j.ID, old.Attempts, until), store.ErrNotFound)
			wantErr(t, "release", st.ReleaseCardJob(t.Context(), j.ID, old.Attempts), store.ErrNotFound)
			old.State = taskmanager.JobDone
			wantErr(t, "finish", st.FinishCardJob(t.Context(), old), store.ErrNotFound)
			sameJob(t, getCardJob(t, st, j), got)
		},
	},
	{
		Name:   "release-queues-again",
		Covers: []string{"ClaimCardJob", "ReleaseCardJob", "RenewCardJob"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			j := newCardJob(t, st, p.ID)
			got, _ := claimCardJob(t, st, p.ID, cardTime)
			noErr(t, "ReleaseCardJob", st.ReleaseCardJob(t.Context(), j.ID, got.Attempts))
			want := j
			want.Attempts = got.Attempts
			sameJob(t, getCardJob(t, st, j), want)
			wantErr(t, "renew a queued job", st.RenewCardJob(t.Context(), j.ID, got.Attempts, cardTime), store.ErrNotFound)
			if again, ok := claimCardJob(t, st, p.ID, cardTime); !ok || again.ID != j.ID || again.Attempts != got.Attempts+1 {
				t.Fatalf("claimed again %+v, %t", again, ok)
			}
		},
	},
	{
		Name:   "finish-records-the-outcome-once",
		Covers: []string{"ClaimCardJob", "FinishCardJob", "GetCardJob"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			newCardJob(t, st, p.ID)
			got, _ := claimCardJob(t, st, p.ID, cardTime)
			wantErr(t, "still running", st.FinishCardJob(t.Context(), got), domain.ErrInvalid)

			want := got
			want.State, want.Error = taskmanager.JobFailed, "1 card(s) failed to sync"
			want.Report = json.RawMessage(`{"failed":1}`)
			want.FinishedAt, want.ClaimedUntil = cardTime.Add(time.Second), time.Time{}
			noErr(t, "FinishCardJob", st.FinishCardJob(t.Context(), want))
			sameJob(t, getCardJob(t, st, got), want)
			wantErr(t, "finish again", st.FinishCardJob(t.Context(), want), store.ErrNotFound)
			if _, ok := claimCardJob(t, st, p.ID, cardTime.Add(time.Hour)); ok {
				t.Fatal("claimed a finished job")
			}
		},
	},
}
