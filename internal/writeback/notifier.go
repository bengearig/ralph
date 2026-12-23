// Package writeback keeps an initiative's source issue in step with its plan
// from the events the processor delivers.
package writeback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// NotifierName is the consumer name of the issue notifier.
const NotifierName = "issues"

// Source reads the plan the issue is written from.
type Source interface {
	StatusComment(ctx context.Context, initiativeID int64) (service.StatusComment, error)
	GetSource(ctx context.Context, initiativeID int64) (service.SourceView, bool, error)
	InitiativeOf(ctx context.Context, e event.Event) (int64, bool, error)
	CheckSource(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker, now time.Time) (service.CheckResult, error)
	IssueFullyMerged(ctx context.Context, ref issuetracker.Ref) (bool, error)
}

// Notifier makes the status comment on an initiative's issue match its plan.
type Notifier struct {
	Store store.Store
	// Source renders comments and finds sources; the service satisfies it.
	Source Source
	// Tracker builds the issue tracker. It is called on every event that
	// needs the tracker, so a failure is retried with the next delivery.
	Tracker func() (issuetracker.Tracker, error)
	Now     func() time.Time
}

var _ notifier.Notifier = (*Notifier)(nil)

// New returns a Notifier, defaulting Now to the current time in UTC.
func New(n Notifier) (*Notifier, error) {
	switch {
	case n.Store == nil:
		return nil, fmt.Errorf("%w: issue notifier needs a store", domain.ErrInvalid)
	case n.Source == nil:
		return nil, fmt.Errorf("%w: issue notifier needs a source", domain.ErrInvalid)
	case n.Tracker == nil:
		return nil, fmt.Errorf("%w: issue notifier needs a tracker function", domain.ErrInvalid)
	}
	if n.Now == nil {
		n.Now = func() time.Time { return time.Now().UTC() }
	}
	return &n, nil
}

// Name returns the consumer name.
func (n *Notifier) Name() string { return NotifierName }

// Types lists the events that change what the status comment shows.
func (n *Notifier) Types() []event.Type {
	return []event.Type{
		event.InitiativeSourceLinked, event.InitiativeUpdated,
		event.MilestoneCreated, event.MilestoneUpdated, event.MilestoneDeleted,
		event.MilestoneStatusChanged, event.MilestoneMerged,
		event.PullRequestRecorded, event.PullRequestCleared,
		event.TaskCreated, event.TaskStatusChanged, event.TaskDeleted,
		event.TaskUpdated, event.TaskMerged,
	}
}

// Notify makes the status comment of e's initiative match its plan as it is
// now, checks its source issue for drift, and closes the issue once a merge
// completes all the work sourced from it. It never applies the event's payload, so repeated and out-of-order
// events are harmless.
func (n *Notifier) Notify(ctx context.Context, e event.Event) error {
	if e.Type == event.TaskUpdated {
		oneOff, err := isOneOff(e)
		switch {
		case err != nil:
			return err
		case !oneOff:
			return nil
		}
	}
	id, ok, err := n.Source.InitiativeOf(ctx, e)
	switch {
	case err != nil:
		return fmt.Errorf("find the initiative of event %d: %w", e.ID, err)
	case !ok:
		return nil
	}
	name := domain.FormatID(domain.KindInitiative, id)
	in, err := n.Store.GetInitiative(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("get %s: %w", name, err)
	case !in.ArchivedAt.IsZero():
		return nil
	}
	if in.Implicit && e.Type.Kind() == domain.KindTask {
		name = domain.FormatID(domain.KindTask, e.ResourceID)
	}
	src, ok, err := n.Source.GetSource(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("get the source of %s: %w", name, err)
	case !ok:
		return nil
	}
	tracker, err := n.Tracker()
	if err != nil {
		return fmt.Errorf("build the issue tracker: %w", err)
	}
	if src.Provider != tracker.Name() {
		return fmt.Errorf("%s is linked to a %s issue but issue_tracker.provider is %s", name, src.Provider, tracker.Name())
	}
	comment, err := n.Source.StatusComment(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("render the status comment of %s: %w", name, err)
	}
	ref := issuetracker.Ref{Provider: src.Provider, Namespace: src.Namespace, Repository: src.Repository, Number: src.Number}
	if err := tracker.UpsertStatusComment(ctx, ref, comment.Marker, comment.Body); err != nil {
		return fmt.Errorf("update the status comment of %s on %s: %w", name, ref, err)
	}
	// The comment is current, so a failed check only retries the check. An
	// archived project cannot record one.
	if _, err := n.Source.CheckSource(ctx, id, tracker, n.Now()); err != nil && !errors.Is(err, service.ErrArchived) {
		return fmt.Errorf("check the source of %s for drift: %w", name, err)
	}
	if e.Type != event.MilestoneMerged && e.Type != event.TaskMerged {
		return nil
	}
	done, err := n.Source.IssueFullyMerged(ctx, ref)
	switch {
	case err != nil:
		return fmt.Errorf("check whether %s is fully merged: %w", ref, err)
	case !done:
		return nil
	}
	if err := tracker.Close(ctx, ref); err != nil {
		return fmt.Errorf("close %s: %w", ref, err)
	}
	return nil
}

// isOneOff reports whether a task event's resource view is a one-off's.
func isOneOff(e event.Event) (bool, error) {
	p, err := event.DecodePayload(e.Version, e.Payload)
	if err != nil {
		return false, fmt.Errorf("read %s payload of event %d: %w", e.Type, e.ID, err)
	}
	var r struct {
		OneOff bool `json:"one_off"`
	}
	if err := json.Unmarshal(p.Resource, &r); err != nil {
		return false, fmt.Errorf("read %s resource of event %d: %w", e.Type, e.ID, err)
	}
	return r.OneOff, nil
}
