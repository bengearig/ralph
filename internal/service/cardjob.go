package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// CardJobView is a queued, running or finished card sync or reconcile.
type CardJobView struct {
	ID     int64             `json:"id"`
	Kind   string            `json:"kind"`
	Params CardJobParamsView `json:"params"`
	State  string            `json:"state"`
	// Report is the JSON report of "cards sync" or "cards reconcile".
	Report      json.RawMessage `json:"report,omitempty"`
	Error       string          `json:"error,omitempty"`
	RequestedBy string          `json:"requested_by,omitempty"`
	CreatedAt   string          `json:"created_at"`
	StartedAt   string          `json:"started_at,omitempty"`
	FinishedAt  string          `json:"finished_at,omitempty"`
}

// CardJobParamsView is what a card job was asked to do.
type CardJobParamsView struct {
	InitiativeID    string `json:"initiative_id,omitempty"`
	IncludeArchived bool   `json:"include_archived,omitempty"`
	IncludeInSync   bool   `json:"include_in_sync,omitempty"`
	CreatedAfter    string `json:"created_after,omitempty"`
	Apply           bool   `json:"apply,omitempty"`
}

func cardJobView(j taskmanager.Job) CardJobView {
	params := CardJobParamsView{
		IncludeArchived: j.Params.IncludeArchived, IncludeInSync: j.Params.IncludeInSync,
		CreatedAfter: j.Params.CreatedAfter, Apply: j.Params.Apply,
	}
	if j.Params.InitiativeID != 0 {
		params.InitiativeID = domain.FormatID(domain.KindInitiative, j.Params.InitiativeID)
	}
	return CardJobView{
		ID: j.ID, Kind: string(j.Kind), Params: params, State: string(j.State), Report: j.Report, Error: j.Error,
		RequestedBy: j.Requester, CreatedAt: ts(j.CreatedAt), StartedAt: tsIfSet(j.StartedAt), FinishedAt: tsIfSet(j.FinishedAt),
	}
}

// CardSyncInput selects what a queued sync covers; a zero InitiativeID means all.
type CardSyncInput struct {
	InitiativeID    int64
	IncludeArchived bool
	// IncludeInSync lists the work already in sync in the report.
	IncludeInSync bool
}

// QueueCardSync queues a sync of the project's cards, or returns the queued job
// that asks for the same.
func (s *Service) QueueCardSync(ctx context.Context, in CardSyncInput) (CardJobView, error) {
	params := taskmanager.JobParams{
		InitiativeID: in.InitiativeID, IncludeArchived: in.IncludeArchived, IncludeInSync: in.IncludeInSync,
	}
	return s.queueCardJob(ctx, taskmanager.JobSync, params, func(tx *Service) error {
		if tx.cardProvider == "" {
			return errNoTaskManager("sync")
		}
		if in.InitiativeID == 0 {
			return nil
		}
		i, err := tx.ownInitiative(ctx, in.InitiativeID)
		if errors.Is(err, store.ErrNotFound) {
			// As a sync run here words it.
			return fmt.Errorf("initiative %s does not exist: %w", domain.FormatID(domain.KindInitiative, in.InitiativeID), err)
		}
		if err != nil {
			return err
		}
		if !i.ArchivedAt.IsZero() && !in.IncludeArchived {
			return fmt.Errorf("%w: initiative %s is archived: include archived work to sync it",
				domain.ErrInvalid, domain.FormatID(domain.KindInitiative, i.ID))
		}
		return nil
	})
}

// CardReconcileInput is a reconcile to queue. CreatedAfter is a date,
// YYYY-MM-DD, or empty.
type CardReconcileInput struct {
	CreatedAfter string
	Apply        bool
}

// QueueCardReconcile queues a reconcile of the tracker's cards, or returns the
// queued job that asks for the same.
func (s *Service) QueueCardReconcile(ctx context.Context, in CardReconcileInput) (CardJobView, error) {
	params := taskmanager.JobParams{CreatedAfter: in.CreatedAfter, Apply: in.Apply}
	return s.queueCardJob(ctx, taskmanager.JobReconcile, params, func(tx *Service) error {
		return tx.checkReconcile(in)
	})
}

func (s *Service) checkReconcile(in CardReconcileInput) error {
	if s.cardProvider == "" {
		return errNoTaskManager("reconcile")
	}
	var after time.Time
	if in.CreatedAfter != "" {
		var err error
		if after, err = time.Parse(time.DateOnly, in.CreatedAfter); err != nil {
			return fmt.Errorf("%w: created_after %q is not a date in the layout YYYY-MM-DD", domain.ErrInvalid, in.CreatedAfter)
		}
	}
	if in.Apply {
		switch {
		case after.IsZero():
			return fmt.Errorf("%w: applying a reconcile needs a created-after date", domain.ErrInvalid)
		case s.cardCanceledStatus == "":
			return fmt.Errorf("%w: applying a reconcile needs task_manager.jira.canceled_status", domain.ErrInvalid)
		}
	}
	return nil
}

func errNoTaskManager(action string) error {
	return fmt.Errorf("%w: task_manager.provider is none: configure a task manager to %s cards", domain.ErrInvalid, action)
}

// queueCardJob runs check and queues the job in one transaction.
func (s *Service) queueCardJob(ctx context.Context, kind taskmanager.JobKind, params taskmanager.JobParams,
	check func(tx *Service) error,
) (CardJobView, error) {
	var view CardJobView
	err := s.InTx(ctx, func(tx *Service) error {
		if err := check(tx); err != nil {
			return err
		}
		queued, err := tx.store.ListCardJobs(ctx, tx.projectID, taskmanager.JobFilter{State: taskmanager.JobQueued})
		if err != nil {
			return err
		}
		same := func(j taskmanager.Job) bool { return j.Kind == kind && j.Params == params }
		if i := slices.IndexFunc(queued, same); i >= 0 {
			view = cardJobView(queued[i])
			return nil
		}
		job := taskmanager.Job{
			ProjectID: tx.projectID, Kind: kind, Params: params, RequestedBy: tx.actor.ID, CreatedAt: tx.now().UTC(),
		}
		if err := tx.store.CreateCardJob(ctx, &job); err != nil {
			return err
		}
		stored, err := tx.store.GetCardJob(ctx, tx.projectID, job.ID)
		if err != nil {
			return err
		}
		view = cardJobView(stored)
		return nil
	})
	if err != nil {
		return CardJobView{}, err
	}
	return view, nil
}

// ListCardJobs returns up to limit of the project's card jobs, newest first,
// starting at the one with ID maxID when that is not zero. A zero limit means
// no limit.
func (s *Service) ListCardJobs(ctx context.Context, maxID int64, limit int) ([]CardJobView, error) {
	jobs, err := s.store.ListCardJobs(ctx, s.projectID, taskmanager.JobFilter{MaxID: maxID, Limit: limit})
	if err != nil {
		return nil, err
	}
	views := make([]CardJobView, len(jobs))
	for i, j := range jobs {
		views[i] = cardJobView(j)
	}
	return views, nil
}

// GetCardJob returns one of the project's card jobs.
func (s *Service) GetCardJob(ctx context.Context, id int64) (CardJobView, error) {
	j, err := s.store.GetCardJob(ctx, s.projectID, id)
	if err != nil {
		return CardJobView{}, err
	}
	return cardJobView(j), nil
}

// InAnotherProject reports whether the initiative, milestone or task is in the
// store but belongs to another project.
func (s *Service) InAnotherProject(ctx context.Context, kind domain.Kind, id int64) (bool, error) {
	var err error
	if kind == domain.KindTask {
		var t domain.Task
		if t, err = s.store.GetTask(ctx, id); err == nil {
			kind, id = domain.KindMilestone, t.MilestoneID
		}
	}
	if err == nil && kind == domain.KindMilestone {
		var m domain.Milestone
		if m, err = s.store.GetMilestone(ctx, id); err == nil {
			id = m.InitiativeID
		}
	}
	var i domain.Initiative
	if err == nil {
		i, err = s.store.GetInitiative(ctx, id)
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return i.ProjectID != s.projectID, nil
}
