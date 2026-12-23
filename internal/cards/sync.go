package cards

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// ErrStopped is returned when a sync or reconcile was told to stop.
var ErrStopped = errors.New("stopped before finishing")

func stopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

// Outcomes of a sync item beyond those of Engine.Ensure.
const ResultFailed = "failed"

// Reasons a sync leaves a resource without a card.
const (
	reasonKindNotListed = "kind not in task_manager.card_kinds"
	reasonCancelled     = "cancelled work has no card"
)

// Lister lists the work a sync walks; the service satisfies it.
type Lister interface {
	GetInitiative(ctx context.Context, id int64) (service.InitiativeView, error)
	ListInitiatives(ctx context.Context, opts service.ListOptions) ([]service.InitiativeView, error)
	ListMilestones(ctx context.Context, initiativeID int64, opts service.ListOptions) ([]service.MilestoneView, error)
	ListTasks(ctx context.Context, f service.TaskFilter) ([]service.TaskView, error)
}

// Syncer brings the cards of existing work in line with ralph: it creates
// missing cards, retries failed ones and updates stale ones.
type Syncer struct {
	Engine *Engine
	Lister Lister
}

// SyncOptions selects what a sync covers.
type SyncOptions struct {
	// InitiativeID limits the sync to one initiative; zero means all.
	InitiativeID    int64
	IncludeArchived bool
	// IncludeInSync lists the work that was already in sync in the report.
	IncludeInSync bool
	// Progress, when set, is called with each item as it is handled,
	// including work that is in sync and is not listed in the report.
	Progress func(SyncItem)
	// Stop, when closed, ends the sync before its next item with ErrStopped.
	Stop <-chan struct{}
}

// SyncItem is the outcome for one resource. Outcome is one of the Result
// constants; Reason says why an item was skipped or failed.
type SyncItem struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Outcome string `json:"outcome"`
	Key     string `json:"key,omitempty"`
	URL     string `json:"url,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// SyncReport counts the outcomes of a sync. Items omits the work that was in
// sync unless the sync asked for it.
type SyncReport struct {
	Created int        `json:"created"`
	Updated int        `json:"updated"`
	InSync  int        `json:"in_sync"`
	Skipped int        `json:"skipped"`
	Failed  int        `json:"failed"`
	Items   []SyncItem `json:"items"`
}

type syncRun struct {
	s      *Syncer
	o      SyncOptions
	report SyncReport
	// failed holds the error of each initiative and milestone that failed
	// without getting a card, by display ID. The work under it fails with it
	// instead of trying to create the parent again.
	failed map[string]error
}

// Sync walks the initiatives, then each one's milestones and their tasks in
// position order, and makes each card match. The failure of one item is
// recorded in the report and never stops the run. A provider that cannot be
// reached by its preflight check is an error and nothing is changed.
func (s *Syncer) Sync(ctx context.Context, o SyncOptions) (SyncReport, error) {
	switch {
	case s.Engine == nil:
		return SyncReport{}, fmt.Errorf("%w: card sync needs an engine", domain.ErrInvalid)
	case s.Lister == nil:
		return SyncReport{}, fmt.Errorf("%w: card sync needs a lister", domain.ErrInvalid)
	}
	if p := s.Engine.Config.Provider; p == "" || p == config.TaskManagerNone {
		return SyncReport{}, fmt.Errorf("%w: task_manager.provider is none: configure a task manager to sync cards", domain.ErrInvalid)
	}
	initiatives, err := s.initiatives(ctx, o)
	if err != nil {
		return SyncReport{}, err
	}
	p, err := s.Engine.provider()
	if err != nil {
		return SyncReport{}, err
	}
	if pf, ok := p.(taskmanager.Preflighter); ok {
		if err := pf.Preflight(ctx); err != nil {
			return SyncReport{}, fmt.Errorf("preflight %s: %w", s.Engine.ProviderName, err)
		}
	}
	run := &syncRun{s: s, o: o, failed: map[string]error{}, report: SyncReport{Items: []SyncItem{}}}
	for _, i := range initiatives {
		if err := run.initiative(ctx, i); err != nil {
			return run.report, err
		}
	}
	return run.report, nil
}

func (s *Syncer) initiatives(ctx context.Context, o SyncOptions) ([]service.InitiativeView, error) {
	if o.InitiativeID == 0 {
		return s.Lister.ListInitiatives(ctx, service.ListOptions{IncludeArchived: o.IncludeArchived})
	}
	i, err := s.Lister.GetInitiative(ctx, o.InitiativeID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("initiative %s does not exist: %w", domain.FormatID(domain.KindInitiative, o.InitiativeID), err)
	}
	if err != nil {
		return nil, err
	}
	if i.ArchivedAt != "" && !o.IncludeArchived {
		return nil, fmt.Errorf("%w: initiative %s is archived: include archived work to sync it", domain.ErrInvalid, i.ID)
	}
	return []service.InitiativeView{i}, nil
}

// initiative syncs the initiative, then its milestones and their tasks. An
// error is a failure to list the work, not of one card.
func (r *syncRun) initiative(ctx context.Context, i service.InitiativeView) error {
	id, err := domain.ParseID(domain.KindInitiative, i.ID)
	if err != nil {
		return err
	}
	if stopped(r.o.Stop) {
		return ErrStopped
	}
	r.item(ctx, domain.KindInitiative, id, false)
	milestones, err := r.s.Lister.ListMilestones(ctx, id, service.ListOptions{IncludeArchived: true})
	if err != nil {
		return fmt.Errorf("list milestones of %s: %w", i.ID, err)
	}
	for _, m := range milestones {
		mid, err := domain.ParseID(domain.KindMilestone, m.ID)
		if err != nil {
			return err
		}
		if stopped(r.o.Stop) {
			return ErrStopped
		}
		r.item(ctx, domain.KindMilestone, mid, false, i.ID)
		tasks, err := r.s.Lister.ListTasks(ctx, service.TaskFilter{MilestoneID: mid, IncludeArchived: true})
		if err != nil {
			return fmt.Errorf("list tasks of %s: %w", m.ID, err)
		}
		for _, t := range tasks {
			tid, err := domain.ParseID(domain.KindTask, t.ID)
			if err != nil {
				return err
			}
			if stopped(r.o.Stop) {
				return ErrStopped
			}
			r.item(ctx, domain.KindTask, tid, t.Status == string(domain.StatusCancelled), i.ID, m.ID)
		}
	}
	return nil
}

// item ensures one resource's card and records the outcome. parents are the
// display IDs of the resource's ancestors, outermost first.
func (r *syncRun) item(ctx context.Context, kind domain.Kind, id int64, cancelled bool, parents ...string) {
	e := r.s.Engine
	name := domain.FormatID(kind, id)
	it := SyncItem{ID: name, Kind: string(kind)}

	rec, err := e.Store.GetCard(ctx, kind, id, e.ProviderName)
	hasRecord := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		r.record(it, Outcome{}, fmt.Errorf("get card record of %s: %w", name, err))
		return
	}
	keyed := hasRecord && rec.Key != ""
	if !keyed {
		switch {
		case !e.Config.HasCardKind(string(kind)):
			r.record(it, Outcome{Result: ResultSkipped, Reason: reasonKindNotListed}, nil)
			return
		case cancelled && !hasRecord:
			r.record(it, Outcome{Result: ResultSkipped, Reason: reasonCancelled}, nil)
			return
		}
	}
	if parent := r.failedParent(parents); parent != "" {
		r.record(it, Outcome{}, fmt.Errorf("parent card %s: %w", parent, r.failed[parent]))
		return
	}
	out, err := e.Ensure(ctx, kind, id, EnsureOptions{CreateMissing: true, AddToSprint: hasRecord})
	r.record(it, out, err)
	if err != nil && out.Key == "" {
		r.failed[name] = err
	}
}

// failedParent returns the nearest ancestor whose card failed, if any.
func (r *syncRun) failedParent(parents []string) string {
	for i := len(parents) - 1; i >= 0; i-- {
		if _, ok := r.failed[parents[i]]; ok {
			return parents[i]
		}
	}
	return ""
}

// record adds the outcome to the report.
func (r *syncRun) record(it SyncItem, out Outcome, err error) {
	it.Key, it.URL = out.Key, out.URL
	switch {
	case err != nil:
		it.Outcome, it.Reason = ResultFailed, err.Error()
		r.report.Failed++
	default:
		it.Outcome, it.Reason = out.Result, out.Reason
		switch out.Result {
		case ResultCreated:
			r.report.Created++
		case ResultUpdated:
			r.report.Updated++
		case ResultInSync:
			r.report.InSync++
		default:
			r.report.Skipped++
		}
	}
	if r.o.Progress != nil {
		r.o.Progress(it)
	}
	if it.Outcome == ResultInSync && !r.o.IncludeInSync {
		return
	}
	r.report.Items = append(r.report.Items, it)
}
