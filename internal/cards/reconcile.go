package cards

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// Outcomes of a reconcile item.
const (
	ReconcileOrphan    = "orphan"
	ReconcileCancelled = "cancelled"
	ReconcileFailed    = "failed"
	ReconcileSkipped   = "skipped"
)

// cancelledCard is the ralph status an orphan's card is moved to.
const cancelledCard = string(domain.StatusCancelled)

// summaryID reads the optional store stamp and the ralph ID from the start of
// a card summary.
var summaryID = regexp.MustCompile(`^(?:\[([a-z0-9]{2,6})\] )?([IMT]-[0-9]+): `)

// Finder looks up ralph work and this clone's identifier; the service
// satisfies it. Getters read archived and cancelled work too.
type Finder interface {
	StoreID(ctx context.Context, create bool) (id, source string, err error)
	GetInitiative(ctx context.Context, id int64) (service.InitiativeView, error)
	GetMilestone(ctx context.Context, id int64) (service.MilestoneView, error)
	GetTask(ctx context.Context, id int64) (service.TaskView, error)
}

// Reconciler finds open cards in the tracker that nothing in ralph owns and
// cancels them on request.
type Reconciler struct {
	Engine *Engine
	Finder Finder
	// Elsewhere, when set, reports whether work belongs to another project
	// sharing the store. The cards of such work are left alone and out of the
	// report.
	Elsewhere func(ctx context.Context, kind domain.Kind, id int64) (bool, error)
}

// ReconcileOptions selects what a reconcile covers and whether it changes
// anything.
type ReconcileOptions struct {
	// CreatedAfter limits the search to cards created on or after it. Apply
	// requires it.
	CreatedAfter time.Time
	// Apply cancels the orphans; without it nothing changes.
	Apply bool
	// OnItem, when set, is called with each item as it is handled.
	OnItem func(ReconcileItem)
	// Stop, when closed, ends the reconcile before its next card with
	// ErrStopped.
	Stop <-chan struct{}
}

// ReconcileItem is the outcome for one candidate card. Store is the stamp
// read from the summary, empty when there is none.
type ReconcileItem struct {
	Outcome string `json:"outcome"`
	Key     string `json:"key"`
	URL     string `json:"url,omitempty"`
	ID      string `json:"id,omitempty"`
	Store   string `json:"store,omitempty"`
	Summary string `json:"summary"`
	Status  string `json:"status,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// ReconcileReport counts the outcomes of a reconcile.
type ReconcileReport struct {
	Orphans   int             `json:"orphans"`
	Cancelled int             `json:"cancelled"`
	Skipped   int             `json:"skipped"`
	Failed    int             `json:"failed"`
	Items     []ReconcileItem `json:"items"`
}

// Reconcile classifies the open cards of the tracker against the store. With
// Apply it moves each orphan to the cancelled status; a failure is recorded in
// the report and never stops the run. Nothing is written to the store.
func (r *Reconciler) Reconcile(ctx context.Context, o ReconcileOptions) (ReconcileReport, error) {
	switch {
	case r.Engine == nil:
		return ReconcileReport{}, fmt.Errorf("%w: card reconcile needs an engine", domain.ErrInvalid)
	case r.Finder == nil:
		return ReconcileReport{}, fmt.Errorf("%w: card reconcile needs a finder", domain.ErrInvalid)
	}
	e := r.Engine
	if p := e.Config.Provider; p == "" || p == "none" {
		return ReconcileReport{}, fmt.Errorf("%w: task_manager.provider is none: configure a task manager to reconcile cards", domain.ErrInvalid)
	}
	p, err := e.provider()
	if err != nil {
		return ReconcileReport{}, err
	}
	finder, ok := p.(taskmanager.CardFinder)
	if !ok {
		return ReconcileReport{}, fmt.Errorf("%w: task manager provider %s cannot search for cards", domain.ErrInvalid, e.ProviderName)
	}
	if o.Apply {
		switch {
		case o.CreatedAfter.IsZero():
			return ReconcileReport{}, fmt.Errorf("%w: applying a reconcile needs a created-after date", domain.ErrInvalid)
		case e.Config.Jira.CanceledStatus == "":
			return ReconcileReport{}, fmt.Errorf("%w: applying a reconcile needs task_manager.jira.canceled_status", domain.ErrInvalid)
		}
	}
	own, _, err := r.Finder.StoreID(ctx, false)
	if err != nil {
		return ReconcileReport{}, fmt.Errorf("read store identifier: %w", err)
	}
	recorded, err := r.recordedKeys(ctx)
	if err != nil {
		return ReconcileReport{}, err
	}
	found, err := finder.FindOpenCards(ctx, taskmanager.CardSearch{CreatedAfter: o.CreatedAfter})
	if err != nil {
		return ReconcileReport{}, fmt.Errorf("find open cards: %w", err)
	}
	report := ReconcileReport{Items: []ReconcileItem{}}
	for _, c := range found {
		if stopped(o.Stop) {
			return report, ErrStopped
		}
		it, foreign, err := r.classify(ctx, c, own, recorded)
		if err != nil {
			return report, err
		}
		if foreign {
			continue
		}
		if it.Outcome == ReconcileOrphan && o.Apply {
			if err := p.SetStatus(ctx, c.Key, cancelledCard); err != nil {
				it.Outcome, it.Reason = ReconcileFailed, err.Error()
			} else {
				it.Outcome = ReconcileCancelled
			}
		}
		switch it.Outcome {
		case ReconcileOrphan:
			report.Orphans++
		case ReconcileCancelled:
			report.Cancelled++
		case ReconcileFailed:
			report.Failed++
		default:
			report.Skipped++
		}
		report.Items = append(report.Items, it)
		if o.OnItem != nil {
			o.OnItem(it)
		}
	}
	return report, nil
}

type resourceRef struct {
	kind domain.Kind
	id   int64
}

// recordedKeys maps each card key recorded for the provider to its resource.
func (r *Reconciler) recordedKeys(ctx context.Context) (map[string]resourceRef, error) {
	keys := map[string]resourceRef{}
	for _, kind := range []domain.Kind{domain.KindInitiative, domain.KindMilestone, domain.KindTask} {
		recs, err := r.Engine.Store.ListCards(ctx, r.Engine.ProviderName, kind)
		if err != nil {
			return nil, fmt.Errorf("list %s card records: %w", kind, err)
		}
		for _, rec := range recs {
			if rec.Key != "" {
				keys[rec.Key] = resourceRef{kind, rec.EntityID}
			}
		}
	}
	return keys, nil
}

// classify applies the first matching rule to the candidate. foreign reports a
// card of another project's work.
func (r *Reconciler) classify(ctx context.Context, c taskmanager.CardCandidate, own string, recorded map[string]resourceRef) (
	it ReconcileItem, foreign bool, err error,
) {
	it = ReconcileItem{Key: c.Key, URL: c.URL, Summary: c.Summary, Status: c.Status}
	skip := func(reason string) (ReconcileItem, bool, error) {
		it.Outcome, it.Reason = ReconcileSkipped, reason
		return it, false, nil
	}
	m := summaryID.FindStringSubmatch(c.Summary)
	if m != nil {
		it.Store, it.ID = m[1], m[2]
	}
	if ref, ok := recorded[c.Key]; ok {
		if foreign, err = r.elsewhere(ctx, ref.kind, ref.id); err != nil || foreign {
			return it, foreign, err
		}
		return skip("card of " + domain.FormatID(ref.kind, ref.id))
	}
	switch {
	case m == nil:
		return skip("summary has no ralph ID")
	case it.Store != "" && it.Store != own:
		return skip("belongs to store " + it.Store)
	}
	kind := map[byte]domain.Kind{'I': domain.KindInitiative, 'M': domain.KindMilestone, 'T': domain.KindTask}[it.ID[0]]
	n, err := domain.ParseID(kind, it.ID)
	if err != nil {
		return skip("summary has no ralph ID")
	}
	exists, err := r.exists(ctx, kind, n)
	switch {
	case err != nil:
		return it, false, err
	case exists:
		return skip(it.ID + " exists in ralph without this card")
	}
	if foreign, err = r.elsewhere(ctx, kind, n); err != nil || foreign {
		return it, foreign, err
	}
	it.Outcome = ReconcileOrphan
	return it, false, nil
}

func (r *Reconciler) elsewhere(ctx context.Context, kind domain.Kind, id int64) (bool, error) {
	if r.Elsewhere == nil {
		return false, nil
	}
	other, err := r.Elsewhere(ctx, kind, id)
	if err != nil {
		return false, fmt.Errorf("look up %s: %w", domain.FormatID(kind, id), err)
	}
	return other, nil
}

// exists reports whether the work is in ralph, archived and cancelled work
// included.
func (r *Reconciler) exists(ctx context.Context, kind domain.Kind, id int64) (bool, error) {
	var err error
	switch kind {
	case domain.KindInitiative:
		_, err = r.Finder.GetInitiative(ctx, id)
	case domain.KindMilestone:
		_, err = r.Finder.GetMilestone(ctx, id)
	default:
		_, err = r.Finder.GetTask(ctx, id)
	}
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, store.ErrNotFound):
		return false, nil
	}
	return false, fmt.Errorf("look up %s: %w", domain.FormatID(kind, id), err)
}
