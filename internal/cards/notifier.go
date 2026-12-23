// Package cards makes a task tracker card match its resource from the events
// the processor delivers.
package cards

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// NotifierName is the consumer name of the card notifier.
const NotifierName = "cards"

// Source reads a resource as it is now and builds its card request.
type Source interface {
	CardRequest(ctx context.Context, kind domain.Kind, id int64) (service.CardSource, error)
	PullRequestLink(ctx context.Context, milestoneID int64) (taskmanager.PullRequestLink, bool, error)
}

// Notifier makes the card of an event's resource match the resource.
type Notifier struct {
	Store store.Store
	// Source builds card requests; the service satisfies it.
	Source Source
	// ProviderName keys the card records, such as jira.
	ProviderName string
	// Provider builds and validates the task manager provider. It is called
	// on the first event that needs the provider and again after a failure.
	Provider func() (taskmanager.Provider, error)
	Config   config.TaskManagerConfig
	Now      func() time.Time
	// Log receives warnings; nil discards them.
	Log *slog.Logger

	built *builtProvider
}

var _ notifier.Notifier = (*Notifier)(nil)

// New returns a Notifier, defaulting Now to the current time in UTC.
func New(n Notifier) (*Notifier, error) {
	switch {
	case n.Store == nil:
		return nil, fmt.Errorf("%w: card notifier needs a store", domain.ErrInvalid)
	case n.Source == nil:
		return nil, fmt.Errorf("%w: card notifier needs a source", domain.ErrInvalid)
	case n.ProviderName == "":
		return nil, fmt.Errorf("%w: card notifier needs a provider name", domain.ErrInvalid)
	case n.Provider == nil:
		return nil, fmt.Errorf("%w: card notifier needs a provider function", domain.ErrInvalid)
	}
	if n.Now == nil {
		n.Now = func() time.Time { return time.Now().UTC() }
	}
	if n.Log == nil {
		n.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	n.built = &builtProvider{}
	return &n, nil
}

// Name returns the consumer name.
func (n *Notifier) Name() string { return NotifierName }

// Types lists the events that can change a card.
func (n *Notifier) Types() []event.Type {
	return []event.Type{
		event.InitiativeCreated, event.InitiativeUpdated,
		event.MilestoneCreated, event.MilestoneUpdated, event.MilestoneStatusChanged,
		event.TaskCreated, event.TaskUpdated, event.TaskStatusChanged,
		event.InitiativeDeleted, event.MilestoneDeleted, event.TaskDeleted,
		event.PullRequestRecorded,
	}
}

// Notify makes the card of e's resource match the resource as it is now. It
// never applies the event's payload.
func (n *Notifier) Notify(ctx context.Context, e event.Event) error {
	kind := e.Type.Kind()
	listed := n.Config.HasCardKind(string(kind))
	switch e.Type {
	case event.InitiativeCreated, event.MilestoneCreated, event.TaskCreated:
		if !listed {
			return nil
		}
	case event.InitiativeUpdated, event.MilestoneUpdated, event.MilestoneStatusChanged,
		event.TaskUpdated, event.TaskStatusChanged:
		rec, err := n.Store.GetCard(ctx, kind, e.ResourceID, n.ProviderName)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil
		case err != nil:
			return fmt.Errorf("get card record of %s: %w", domain.FormatID(kind, e.ResourceID), err)
		case rec.Key == "" && !listed:
			return nil
		}
	case event.InitiativeDeleted, event.MilestoneDeleted, event.TaskDeleted:
		return n.cancel(ctx, kind, e.ResourceID)
	case event.PullRequestRecorded:
		return n.linkPullRequest(ctx, e.ResourceID)
	default:
		return nil
	}
	_, err := n.engine().Ensure(ctx, kind, e.ResourceID, EnsureOptions{
		CreateMissing: true,
		AddToSprint:   true,
		started:       e.Type == event.MilestoneStatusChanged,
	})
	return err
}

// engine returns the engine over the notifier's current fields, sharing its
// built provider.
func (n *Notifier) engine() *Engine {
	return &Engine{
		Store: n.Store, Source: n.Source, ProviderName: n.ProviderName, Provider: n.Provider,
		Config: n.Config, Now: n.Now, Log: n.Log, built: n.built,
	}
}

// linkPullRequest shows the milestone's recorded pull request on its card. It
// never creates a card, and a pull request cleared since is left alone.
func (n *Notifier) linkPullRequest(ctx context.Context, milestoneID int64) error {
	name := domain.FormatID(domain.KindMilestone, milestoneID)
	rec, err := n.Store.GetCard(ctx, domain.KindMilestone, milestoneID, n.ProviderName)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("get card record of %s: %w", name, err)
	case rec.Key == "":
		return nil
	}
	link, ok, err := n.Source.PullRequestLink(ctx, milestoneID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("build pull request link of %s: %w", name, err)
	case !ok:
		return nil
	}
	p, err := n.engine().provider()
	if err != nil {
		return err
	}
	linker, ok := p.(taskmanager.PullRequestLinker)
	if !ok {
		return nil
	}
	if err := linker.LinkPullRequest(ctx, rec.Key, link); err != nil {
		return n.engine().fail(ctx, rec, n.Now(), fmt.Errorf("%s%s for %s: %w", linkFailure, rec.Key, name, err))
	}
	if strings.HasPrefix(rec.LastError, linkFailure) {
		rec.LastError = ""
		if err := n.Store.SaveCard(context.WithoutCancel(ctx), rec); err != nil {
			return fmt.Errorf("save card record of %s: %w", name, err)
		}
	}
	return nil
}

// linkFailure starts the LastError of a failed pull request link.
const linkFailure = "link pull request to card "

// cancel moves the card of a deleted resource to the cancelled status and
// removes its record. The card itself is never deleted.
func (n *Notifier) cancel(ctx context.Context, kind domain.Kind, id int64) error {
	name := domain.FormatID(kind, id)
	rec, err := n.Store.GetCard(ctx, kind, id, n.ProviderName)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("get card record of %s: %w", name, err)
	}
	if rec.Key != "" {
		p, err := n.engine().provider()
		if err != nil {
			return err
		}
		if err := p.SetStatus(ctx, rec.Key, string(domain.StatusCancelled)); err != nil {
			return n.engine().fail(ctx, rec, n.Now(), fmt.Errorf("cancel card %s for %s: %w", rec.Key, name, err))
		}
	}
	if err := n.Store.DeleteCard(context.WithoutCancel(ctx), kind, id, n.ProviderName); err != nil {
		return fmt.Errorf("delete card record of %s: %w", name, err)
	}
	return nil
}
