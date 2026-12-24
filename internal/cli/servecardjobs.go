package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// defaultCardJobLease is how long a job stays claimed after its server last
// renewed it, and so how soon the job of a server that died is run again.
const defaultCardJobLease = 5 * time.Minute

// runCardJobs runs the project's queued card jobs in turn until none is left or
// ctx is done, working under work.
func (s *serverProcessor) runCardJobs(ctx, work context.Context, p domain.Project, entry *projectProcessor) {
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		entry.jobBusy = false
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case s.jobSlots <- struct{}{}:
		}
		if !s.runCardJob(ctx, work, p, entry.app) {
			return
		}
	}
}

// runCardJob runs one job in the slot the caller took, frees the slot and
// reports whether to look for another.
func (s *serverProcessor) runCardJob(ctx, work context.Context, p domain.Project, a *app) bool {
	defer func() { <-s.jobSlots }()
	if ctx.Err() != nil {
		return false
	}
	job, ok, err := s.st.ClaimCardJob(work, p.ID, time.Now().UTC(), s.jobLease)
	if err != nil {
		if work.Err() == nil {
			s.log.Error("claiming a card job failed", "project", p.Slug, "error", err)
		}
		return false
	}
	if !ok {
		return false
	}
	log := s.log.With("project", p.Slug, "job", job.ID, "kind", job.Kind)

	jobCtx, cancel := context.WithCancel(work)
	defer cancel()
	var renewing sync.WaitGroup
	finished := make(chan struct{})
	renewing.Go(func() { s.renewCardJob(jobCtx, cancel, finished, job) })
	report, failed, err := a.performCardJobSafely(jobCtx, job, ctx.Done())
	close(finished)
	renewing.Wait()

	// The outcome is recorded even when the job was cut off.
	record := context.WithoutCancel(work)
	if errors.Is(err, cards.ErrStopped) || work.Err() != nil && (err != nil || failed > 0) {
		if err := s.st.ReleaseCardJob(record, job.ID, job.Attempts); err != nil && !errors.Is(err, store.ErrNotFound) {
			log.Warn("releasing a card job failed; it is run again once its claim expires", "error", err)
		}
		return false
	}
	job.State, job.Report, job.FinishedAt = taskmanager.JobDone, report, time.Now().UTC()
	switch {
	case err != nil:
		job.State, job.Error = taskmanager.JobFailed, domain.CleanText(err.Error())
	case failed > 0:
		action := "sync"
		if job.Kind == taskmanager.JobReconcile {
			action = "cancel"
		}
		job.State, job.Error = taskmanager.JobFailed, fmt.Sprintf("%d card(s) failed to %s", failed, action)
	}
	switch err := s.st.FinishCardJob(record, job); {
	case errors.Is(err, store.ErrNotFound):
		log.Debug("card job gone or claimed elsewhere before it finished")
	case err != nil:
		log.Error("recording a card job failed; it is run again once its claim expires", "error", err)
		return false
	case job.State == taskmanager.JobFailed:
		log.Warn("card job failed", "error", job.Error)
	default:
		log.Info("card job finished")
	}
	return true
}

// renewCardJob keeps the job claimed until finished is closed. It cancels a job
// whose claim is lost, as when its project is deleted.
func (s *serverProcessor) renewCardJob(ctx context.Context, cancel context.CancelFunc, finished <-chan struct{}, job taskmanager.Job) {
	tick := time.NewTicker(s.jobLease / 3)
	defer tick.Stop()
	for {
		select {
		case <-finished:
			return
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		err := s.st.RenewCardJob(ctx, job.ID, job.Attempts, time.Now().UTC().Add(s.jobLease))
		switch {
		case errors.Is(err, store.ErrNotFound):
			cancel()
			return
		case err != nil && ctx.Err() == nil:
			s.log.Warn("renewing a card job's claim failed", "job", job.ID, "error", err)
		}
	}
}

// performCardJobSafely runs the job, turning a panic into its error.
func (a *app) performCardJobSafely(ctx context.Context, job taskmanager.Job, stop <-chan struct{}) (
	report json.RawMessage, failed int, err error,
) {
	defer func() {
		if r := recover(); r != nil {
			a.log.Error("card job panicked", "job", job.ID, "panic", r, "stack", string(debug.Stack()))
			report, failed, err = nil, 0, fmt.Errorf("card job panicked: %v", r)
		}
	}()
	return a.performCardJob(ctx, job, stop)
}

// performCardJob does what "cards sync" or "cards reconcile" would. It returns
// the report, when one was made, and the number of items in it that failed.
func (a *app) performCardJob(ctx context.Context, job taskmanager.Job, stop <-chan struct{}) (json.RawMessage, int, error) {
	if job.Kind == taskmanager.JobSync || job.Params.Apply {
		if err := a.application.CheckProjectWritable(ctx); err != nil {
			return nil, 0, err
		}
	}
	engine, err := a.newCardEngine()
	if err != nil {
		return nil, 0, err
	}
	var report any
	var failed int
	var made bool
	switch job.Kind {
	case taskmanager.JobSync:
		r, rerr := (&cards.Syncer{Engine: engine, Lister: a.application}).Sync(ctx, cards.SyncOptions{
			InitiativeID: job.Params.InitiativeID, IncludeArchived: job.Params.IncludeArchived, Stop: stop,
		})
		report, failed, made, err = r, r.Failed, r.Items != nil, rerr
	case taskmanager.JobReconcile:
		opts := cards.ReconcileOptions{Apply: job.Params.Apply, Stop: stop}
		if job.Params.CreatedAfter != "" {
			if opts.CreatedAfter, err = time.Parse(time.DateOnly, job.Params.CreatedAfter); err != nil {
				return nil, 0, fmt.Errorf("%w: created_after %q: %w", domain.ErrInvalid, job.Params.CreatedAfter, err)
			}
		}
		reconciler := &cards.Reconciler{Engine: engine, Finder: a.application, Elsewhere: a.application.InAnotherProject}
		r, rerr := reconciler.Reconcile(ctx, opts)
		report, failed, made, err = r, r.Failed, r.Items != nil, rerr
	default:
		return nil, 0, fmt.Errorf("%w: unknown card job kind %q", domain.ErrInvalid, job.Kind)
	}
	if !made {
		return nil, failed, err
	}
	data, merr := json.Marshal(report)
	return data, failed, errors.Join(err, merr)
}
